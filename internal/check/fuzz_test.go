package check

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// fuzzStubClient is the deterministic in-test lifter that drives FuzzCheckPipeline.
// It mirrors the in-test stub pattern used by rfc7234Client / mustClashClient
// (permission_collision_e2e_test.go): a fixed, valid Lift keyed off the chunk so
// NO real model or network is in the loop. Crucially it never lifts a
// cross-paragraph clash — every paragraph becomes one lone obligation on a
// PER-PARAGRAPH-UNIQUE act (act_<hash-prefix>), so two paragraphs can never
// collide on the same folded act. That makes this stub a "lifts nothing
// problematic" oracle: a contradiction defect out of this fixture would be a
// false manufacture by the pipeline, which the fuzz body asserts against.
//
// We are fuzzing the PIPELINE over varied spec PROSE here; the stub stays fixed
// and always emits valid lift JSON. (Fuzzing the lift JSON itself is a separate
// target with a different invariant.)
type fuzzStubClient struct{}

func (fuzzStubClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	p := dsl.Paragraph{
		Hash:       chunk.Hash,
		SourceFile: chunk.SourceFile,
		StartLine:  chunk.StartLine,
		EndLine:    chunk.EndLine,
		Text:       chunk.Text,
	}
	// One lone obligation per paragraph on a hash-unique act. Valid, deterministic,
	// and structurally inert across paragraphs (no shared act → no possible clash).
	// chunk.Hash is a hex SHA-256, always long enough for the [:8] slice.
	if len(chunk.Hash) >= 8 {
		p.Constraints = []dsl.Constraint{{
			ID:     chunk.Hash + ":0",
			Kind:   dsl.KindObligation,
			Actor:  "the system",
			Action: "act_" + chunk.Hash[:8],
		}}
	}
	bs, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return string(bs), nil
}

// Normalize satisfies the canon.Normalizer assertion in check.Check. The stub
// carries no antecedent phrases worth aliasing, so it returns an empty alias set.
func (fuzzStubClient) Normalize(ctx context.Context, phrases []string, schema string) (string, error) {
	return `{"aliases":[]}`, nil
}

// FuzzCheckPipeline fuzzes the FULL check.Check pipeline (parse → lift → lower →
// solve → classify) over varied spec PROSE, with a fixed deterministic stub
// lifter so no model/network is involved. The load-bearing robustness invariant:
// on ANY spec text the pipeline must never panic and must terminate. Because the
// pipeline runs the live z3 solver, the body skips when z3 is absent so it is a
// no-op without the solver (z3 IS on PATH in the dev/CI image, so it actually
// runs there).
//
// Note on bounding: check.Options has no Timeout field — the solver timeout (and
// thus the whole pipeline's wall-clock bound) is governed by the context. We pass
// a SHORT context deadline so a pathological fuzz input cannot wedge the run; the
// "it returns" half of the invariant is what we assert, and the deadline backstops
// non-termination by surfacing as a returned error rather than a hang.
func FuzzCheckPipeline(f *testing.F) {
	// Seeds: a clean 2-rule spec, a 2-rule contradiction-shaped spec, empty, and
	// heading-only (no paragraphs to lift).
	cleanSpec := "When the response is public, a cache MAY store the response.\n\n" +
		"When the no-store directive is present, a cache MUST NOT store the response.\n"
	contradictionSpec := "A cache MUST store the response.\n\n" +
		"A cache MUST NOT store the response.\n"
	emptySpec := ""
	headingOnlySpec := "# Caching\n## Storage\n"

	for _, s := range []string{cleanSpec, contradictionSpec, emptySpec, headingOnlySpec} {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, spec string) {
		if !solve.Available() {
			t.Skip("z3 not on PATH; the full-pipeline fuzz target needs the live solver")
		}

		// SHORT bound on the whole pipeline (see the function-doc note: no
		// Options.Timeout exists, so the ceiling rides the context).
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		// The invariant under test is "no panic + it returns". check.Check is the
		// whole pipeline; if it panics on any input that is a real finding.
		res, err := Check(ctx, "fuzz.md", []byte(spec), Options{
			SampleCount: 1,
			NoCache:     true,
		}, fuzzStubClient{}, nil)
		if err != nil {
			// An error (including a context-deadline error on a pathological input)
			// is a legitimate outcome: we returned rather than panicking or hanging.
			return
		}

		// No-false-manufacture: the stub lifts only per-paragraph-unique lone
		// obligations, so NOTHING in this document can collide. The pipeline must
		// therefore emit ZERO contradiction defects. A contradiction here would mean
		// the pipeline invented a clash the lift never expressed.
		for _, d := range res.Defects {
			if d.Kind == defect.KindContradiction {
				t.Fatalf("pipeline manufactured a contradiction from a non-colliding lift (spec=%q): %+v", spec, d)
			}
		}

		// Soundness cross-check: if z3 decided everything (AllDecided), a clean
		// solve must agree with a clean defect set — there must be no contradiction
		// defect riding alongside a fully-decided verdict. (Re-checks the same
		// invariant under the AllDecided gate so a decided run can't hide a
		// fabricated clash.)
		if res.AllDecided {
			for _, d := range res.Defects {
				if d.Kind == defect.KindContradiction {
					t.Fatalf("AllDecided run carried a contradiction over a non-colliding lift (spec=%q): %+v", spec, d)
				}
			}
		}
	})
}
