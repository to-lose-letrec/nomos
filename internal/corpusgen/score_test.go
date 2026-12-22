package corpusgen

import (
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// TestScoreRecoversPlantedDefects scores a small generated corpus with the
// REAL detector and asserts the planted defects are recovered: contradictions
// land as true positives with sane recall, clean specs contribute no false
// positive, and the per-kind tallies fold back into the overall total. Skips
// the solver-dependent body when z3 is absent.
func TestScoreRecoversPlantedDefects(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; Score requires the live solver")
	}
	specs := Generate(1234, 60, allKindsOpts())

	rep := Score(specs, "")
	if rep.Specs == 0 {
		t.Fatalf("no specs scored: %+v", rep)
	}
	if rep.SkippedZ3 || rep.Unscored != 0 {
		t.Fatalf("z3 available but specs were left unscored: %+v", rep)
	}

	c := rep.ByKind[KindContradiction]
	if c.TP == 0 {
		t.Fatalf("expected planted contradictions to be recovered (TP>0), got %+v", c)
	}
	// Planted contradictions are genuinely UNSAT, so recall should be strong.
	if r := c.Recall(); r < 0.8 {
		t.Errorf("contradiction recall = %.3f, want >= 0.8 (%+v)", r, c)
	}

	// Clean specs carry no gold, so any defect on them is a false positive.
	// Across the whole corpus the detector should be precise on the planted
	// contradictions; assert no spurious contradictions overall.
	if c.FP != 0 {
		t.Errorf("contradiction false positives = %d, want 0 (%+v)", c.FP, c)
	}

	// Per-kind tallies must add up to Overall.
	var sum KindCounts
	for _, kc := range rep.ByKind {
		sum.add(kc)
	}
	if sum != rep.Overall {
		t.Errorf("per-kind sum %+v != Overall %+v", sum, rep.Overall)
	}

	// String() must render without panicking and mention the kinds.
	if s := rep.String(); s == "" {
		t.Error("ScoreReport.String() returned empty")
	}
}

// TestScoreNoFalsePositiveOnCleanCorpus scores an all-clean corpus and asserts
// the detector raises nothing: zero TP (no gold to hit), zero FN (no gold to
// miss), and zero FP (a clean spec the detector flags would surface here).
func TestScoreNoFalsePositiveOnCleanCorpus(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; Score requires the live solver")
	}
	specs := Generate(77, 40, Options{DefectMix: map[string]int{KindClean: 1}})
	for _, s := range specs {
		if s.Kind != KindClean || len(s.Expected) != 0 {
			t.Fatalf("expected an all-clean corpus, got %s with %d gold", s.Kind, len(s.Expected))
		}
	}

	rep := Score(specs, "")
	if rep.Overall.FP != 0 {
		t.Errorf("clean corpus produced %d false positive(s): %+v", rep.Overall.FP, rep.Overall)
	}
	if rep.Overall.TP != 0 || rep.Overall.FN != 0 {
		t.Errorf("clean corpus should have no gold to hit or miss: %+v", rep.Overall)
	}
}

// TestScoreMatchKeyMirrorsOOD pins the match-key semantics to ood_test.go's:
// a predicted defect matches a gold iff their (kind, sorted start-line set)
// keys are equal. It exercises three cases against one synthetic spec with two
// paragraphs at known lines:
//   - exact kind + exact line set        → TP
//   - same kind, WRONG line set          → no match (1 FN + 1 FP)
//   - WRONG kind, exact line set          → no match (1 FN + 1 FP)
//
// This needs no solver: scoreSpec takes the predicted defects directly.
func TestScoreMatchKeyMirrorsOOD(t *testing.T) {
	// Build a spec with two paragraphs at lines 3 and 5 (the layout contract)
	// and a single planted contradiction citing both.
	b := &builder{file: "k.md"}
	pa := b.add([]dsl.Constraint{{
		ID: "k.md:p0:0", Kind: dsl.KindObligation, Actor: "the system", Action: "perform action a",
	}})
	pb := b.add([]dsl.Constraint{{
		ID: "k.md:p1:0", Kind: dsl.KindObligation, Actor: "the system", Action: "perform action b",
	}})
	hA := b.paragraphs[pa].Hash
	hB := b.paragraphs[pb].Hash
	spec := Spec{
		Doc:  b.document(),
		Kind: KindContradiction,
		Expected: []GoldDefect{{
			Kind:        KindContradiction,
			SourceSpans: goldSpans(b.span(pa), b.span(pb)),
		}},
	}

	t.Run("exact match is a TP", func(t *testing.T) {
		pred := []defect.Defect{{
			Kind:            defect.KindContradiction,
			ParagraphHashes: []string{hA, hB},
		}}
		per := scoreSpec(spec, pred)
		got := per[KindContradiction]
		if got != (KindCounts{TP: 1}) {
			t.Errorf("exact match: got %+v, want {TP:1}", got)
		}
	})

	t.Run("wrong line set does not match", func(t *testing.T) {
		// A defect citing only paragraph A has key contradiction@3, not
		// contradiction@3,5 — so it must NOT match the gold.
		pred := []defect.Defect{{
			Kind:            defect.KindContradiction,
			ParagraphHashes: []string{hA},
		}}
		per := scoreSpec(spec, pred)
		got := per[KindContradiction]
		if got.TP != 0 {
			t.Errorf("mismatched line set must not be a TP, got %+v", got)
		}
		if got.FN != 1 || got.FP != 1 {
			t.Errorf("mismatched line set: want 1 FN + 1 FP, got %+v", got)
		}
	})

	t.Run("wrong kind does not match", func(t *testing.T) {
		// Same lines, but kind=gap → key gap@3,5 != contradiction@3,5.
		pred := []defect.Defect{{
			Kind:            defect.KindGap,
			ParagraphHashes: []string{hA, hB},
		}}
		per := scoreSpec(spec, pred)
		if c := per[KindContradiction]; c.FN != 1 {
			t.Errorf("gold contradiction must go unmatched (FN=1), got %+v", c)
		}
		if g := per[KindGap]; g.FP != 1 {
			t.Errorf("predicted gap must be an FP, got %+v", g)
		}
	})
}

// TestScorePrecisionRecallArithmetic checks the derived metrics on a hand-built
// confusion matrix, including the empty-denominator conventions.
func TestScorePrecisionRecallArithmetic(t *testing.T) {
	cases := []struct {
		name          string
		c             KindCounts
		wantPrecision float64
		wantRecall    float64
	}{
		{"balanced", KindCounts{TP: 3, FP: 1, FN: 1}, 0.75, 0.75},
		{"no predictions", KindCounts{}, 1.0, 1.0},
		{"all FP", KindCounts{FP: 2}, 0.0, 1.0},
		{"all FN", KindCounts{FN: 2}, 1.0, 0.0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if p := tc.c.Precision(); p != tc.wantPrecision {
				t.Errorf("Precision() = %v, want %v", p, tc.wantPrecision)
			}
			if r := tc.c.Recall(); r != tc.wantRecall {
				t.Errorf("Recall() = %v, want %v", r, tc.wantRecall)
			}
		})
	}
}
