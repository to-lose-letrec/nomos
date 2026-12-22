package check

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// TestRFC7234WholeDocFalsePositivesStayClean replays the SEVEN real false
// positives from the whole-document RFC 7234 run through the production detection
// chain (lower → solve → classify) and asserts ZERO contradictions.
//
// Provenance: the fixture testdata/real/whole/rfc7234-permission-fp-lifts.json
// is the EXACT lifted_dsl the reference lifter produced for the 6 paragraphs that
// yielded the 7 false `contradiction` defects on the OLD binary (each a guarded
// permission + guarded prohibition on the same folded act over two independent,
// co-satisfiable guard variables). After the permission-collision reversal
// ([[permission-collision-reversal-design]]) this entire class certifies clean.
//
// This GENERALISES the canonical single-pair guard
// (TestCheckRFC7234PublicVsNoStoreCertifiesClean) to all of the real-world FP
// shapes — varied actors/actions/guards as they actually lifted — so a regression
// that re-introduces the permission-collision verdict anywhere in lower/solve/
// classify trips CI here against authentic data, not a hand-simplified pair.
func TestRFC7234WholeDocFalsePositivesStayClean(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the RFC 7234 whole-doc FP replay needs the live solver")
	}

	path := filepath.Join("..", "..", "testdata", "real", "whole", "rfc7234-permission-fp-lifts.json")
	bs, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var doc dsl.Document
	if err := json.Unmarshal(bs, &doc); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}

	// Non-vacuity: the fixture must actually carry guarded permission∧prohibition
	// pairs on a shared act, or "zero contradictions" proves nothing. Confirm a
	// permission and a prohibition co-occur on the same canonical act within a
	// paragraph, both guarded.
	var sawPair bool
	for _, p := range doc.Paragraphs {
		perms := map[string]*dsl.Condition{}
		prohibs := map[string]bool{}
		for i := range p.Constraints {
			c := p.Constraints[i]
			act := dsl.CanonicalizeAction(c.Action)
			switch c.Kind {
			case dsl.KindPermission:
				perms[act] = c.When
			case dsl.KindProhibition:
				prohibs[act] = true
			}
		}
		for act := range prohibs {
			if when, ok := perms[act]; ok && when != nil {
				sawPair = true
			}
		}
	}
	if !sawPair {
		t.Fatalf("fixture must carry a guarded permission∧prohibition pair on a shared act, else the clean assertion is vacuous")
	}

	// Run the PRODUCTION detector over the whole fixture, exactly as ProveClash /
	// check do: lower → solve → classify.
	script := lower.Lower(doc.Paragraphs)
	result, err := solve.Check(context.Background(), script, solve.Options{})
	if err != nil {
		t.Fatalf("solve: %v", err)
	}
	if !result.AllDecided {
		t.Fatalf("solve did not fully decide the replayed FP lifts; a clean reading would be unsound (AllDecided=false)")
	}

	defects := defect.Classify(doc, result, script)
	var contradictions int
	for _, d := range defects {
		if d.Kind == defect.KindContradiction {
			contradictions++
			t.Errorf("real RFC 7234 whole-doc FP regressed to a contradiction: %s", d.Explanation)
		}
	}
	if contradictions != 0 {
		t.Fatalf("expected 0 contradictions on the 7 real permission-collision FP shapes; got %d. The whole-doc false positives have regressed.", contradictions)
	}
}
