package check

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// rfc7234Client is a deterministic stub lifter that reproduces the exact
// RFC 7234 false positive at the WHOLE-PIPELINE seam: a public
// caching rule and a no-store caching rule, lifted to a guarded permission +
// guarded prohibition on the SAME folded act over two INDEPENDENT,
// co-satisfiable guard variables. Before the permission-collision reversal this
// shape produced a false `contradiction` at high confidence; after the reversal
// it must certify CLEAN end-to-end through check.Check (a permission is a
// liberty never violated by a co-applicable prohibition — the holder simply
// declines to exercise it). The lift is keyed off the paragraph text so the two
// cache rules lift distinctly and deterministically with NO real LLM in the
// loop.
type rfc7234Client struct{}

func (rfc7234Client) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	p := dsl.Paragraph{
		Hash:       chunk.Hash,
		SourceFile: chunk.SourceFile,
		StartLine:  chunk.StartLine,
		EndLine:    chunk.EndLine,
		Text:       chunk.Text,
	}
	switch {
	case strings.Contains(chunk.Text, "MAY store") || strings.Contains(chunk.Text, "is public"):
		// "a cache MAY store the response when the response is public"
		p.Constraints = []dsl.Constraint{{
			ID: chunk.Hash + ":0", Kind: dsl.KindPermission,
			Actor: "the cache", Action: "store the response",
			When: &dsl.Condition{Variable: "public", Op: dsl.OpEq, Value: "true"},
		}}
	case strings.Contains(chunk.Text, "MUST NOT store") || strings.Contains(chunk.Text, "no-store"):
		// "a cache MUST NOT store the response when no-store is present"
		p.Constraints = []dsl.Constraint{{
			ID: chunk.Hash + ":0", Kind: dsl.KindProhibition,
			Actor: "the cache", Action: "store the response",
			When: &dsl.Condition{Variable: "no_store", Op: dsl.OpEq, Value: "true"},
		}}
	default:
		// Any other paragraph lifts to an inert lone obligation so the fixture's
		// only cross-paragraph interaction is the permission/prohibition pair.
		p.Constraints = []dsl.Constraint{{
			ID: chunk.Hash + ":0", Kind: dsl.KindObligation,
			Actor: "the origin", Action: "act_" + chunk.Hash[:4],
		}}
	}
	bs, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return string(bs), nil
}

// Normalize lets check.Check's canon.Normalizer assertion succeed; the fixture
// carries explicit guard variables, so it is never actually called.
func (rfc7234Client) Normalize(ctx context.Context, phrases []string, schema string) (string, error) {
	return `{"aliases":[]}`, nil
}

// rfc7234Content mirrors the RFC 7234 §3 (store-the-response permission) vs
// §5.2 (no-store prohibition) pair that produced the live false positive: a MAY
// store gated on public, a MUST NOT store gated on no-store. The two guards are
// independent and jointly satisfiable, so the prose is genuinely consistent — a
// cache that is both public AND no-store simply declines to store.
const rfc7234Content = `When the response is public, a cache MAY store the response.

When the no-store directive is present, a cache MUST NOT store the response.
`

// TestCheckRFC7234PublicVsNoStoreCertifiesClean is the END-TO-END reversal guard:
// the RFC 7234 public-vs-no-store cache pair must
// certify CLEAN through the FULL shipped check.Check pipeline (parse → lift →
// lower → solve → classify), yielding ZERO contradiction defects. This pins the
// reversal at the outermost public seam — a regression that re-introduced the
// permission contradiction anywhere in the stack trips CI here with the exact
// live FP shape. Needs the real z3 solver (the FP was a solver verdict).
func TestCheckRFC7234PublicVsNoStoreCertifiesClean(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the RFC 7234 end-to-end FP guard needs the live solver")
	}

	res, err := Check(context.Background(), "rfc7234.md", []byte(rfc7234Content), Options{
		SampleCount:     1,
		NoCache:         true,
		NormalizeActors: true,
		ConflationCheck: true,
	}, rfc7234Client{}, nil)
	if err != nil {
		t.Fatalf("Check returned error: %v", err)
	}

	// Non-vacuity: the fixture must actually lift the guarded permission AND the
	// guarded prohibition on the SAME folded act, or a zero-contradiction reading
	// proves nothing. Confirm both halves are present in the lifted document.
	var sawPerm, sawProhib bool
	for _, p := range res.Document.Paragraphs {
		for _, c := range p.Constraints {
			if c.Action != "store the response" {
				continue
			}
			switch c.Kind {
			case dsl.KindPermission:
				sawPerm = true
				if c.When == nil || c.When.Variable != "public" {
					t.Errorf("permission must be guarded on public, got %+v", c.When)
				}
			case dsl.KindProhibition:
				sawProhib = true
				if c.When == nil || c.When.Variable != "no_store" {
					t.Errorf("prohibition must be guarded on no_store, got %+v", c.When)
				}
			}
		}
	}
	if !sawPerm || !sawProhib {
		t.Fatalf("fixture must lift a guarded permission AND a guarded prohibition on \"store the response\" (sawPerm=%v sawProhib=%v); the clean assertion would be vacuous", sawPerm, sawProhib)
	}

	// THE ASSERTION: zero contradictions. The permission-collision class is
	// reversed — this MAY-store/MUST-NOT-store pair must certify clean.
	for _, d := range res.Defects {
		if d.Kind == defect.KindContradiction {
			t.Errorf("RFC 7234 public-vs-no-store must yield ZERO contradictions end-to-end (reversed class); got %+v.\nThe live false positive has regressed.", d)
		}
	}
}

// TestCheckObligationProhibitionStillCaughtEndToEnd is the load-bearing INVARIANT
// at the SAME end-to-end seam: removing the perm probe
// must NOT gut genuine obligation∧prohibition detection. A MUST store / MUST NOT
// store pair on the same act + same UNGUARDED reachability is a real D ∧ ¬D clash
// and MUST still surface as a contradiction through the full check.Check
// pipeline. This proves the reversal carved out ONLY the permission-involving
// verdicts and left the sound contradiction class intact. Needs the real solver.
func TestCheckObligationProhibitionStillCaughtEndToEnd(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the obligation∧prohibition invariant needs the live solver")
	}

	res, err := Check(context.Background(), "must-clash.md", []byte(mustClashContent), Options{
		SampleCount:     1,
		NoCache:         true,
		NormalizeActors: true,
		ConflationCheck: true,
	}, mustClashClient{}, nil)
	if err != nil {
		t.Fatalf("Check returned error: %v", err)
	}

	var contradictions int
	for _, d := range res.Defects {
		if d.Kind == defect.KindContradiction {
			contradictions++
		}
	}
	if contradictions == 0 {
		t.Fatalf("obligation∧prohibition on the same act MUST still be caught end-to-end (the reversal must not gut real detection); got 0 contradictions. INVARIANT VIOLATED. Defects: %+v", res.Defects)
	}
}

// mustClashContent is the genuine-defect twin of rfc7234Content: a MUST store
// and a MUST NOT store on the same act with no distinguishing guard — a real
// contradiction that must still fire.
const mustClashContent = `A cache MUST store the response.

A cache MUST NOT store the response.
`

type mustClashClient struct{}

func (mustClashClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	p := dsl.Paragraph{
		Hash:       chunk.Hash,
		SourceFile: chunk.SourceFile,
		StartLine:  chunk.StartLine,
		EndLine:    chunk.EndLine,
		Text:       chunk.Text,
	}
	if strings.Contains(chunk.Text, "MUST NOT") {
		p.Constraints = []dsl.Constraint{{
			ID: chunk.Hash + ":0", Kind: dsl.KindProhibition,
			Actor: "the cache", Action: "store the response",
		}}
	} else {
		p.Constraints = []dsl.Constraint{{
			ID: chunk.Hash + ":0", Kind: dsl.KindObligation,
			Actor: "the cache", Action: "store the response",
		}}
	}
	bs, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return string(bs), nil
}

func (mustClashClient) Normalize(ctx context.Context, phrases []string, schema string) (string, error) {
	return `{"aliases":[]}`, nil
}
