package corpusgen

import (
	"reflect"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/solve"
)

// matrixRegressionSeed and matrixRegressionCount fix the corpus the
// detection-soundness regression runs on. count >= 100 so
// each flavor's batch is large enough for the recall/FP claim to be meaningful
// rather than an artifact of a handful of specs.
const (
	matrixRegressionSeed  int64 = 0xC0FFEE
	matrixRegressionCount int   = 120
)

// TestFlavorMatrixDetectionSoundness is THE detection-soundness regression: on a
// fixed (seed, count, all-12-flavors) FlavorMatrix run it asserts, PER FLAVOR,
// that nomos's own detection (no LLM) is both SOUND and COMPLETE on the planted
// corpus — every planted contradiction caught (recall == 1.0) and zero false
// positives (sum of FP across all kinds == 0).
//
// The assertion is PER FLAVOR by construction: a single flavor regressing to
// recall 0 (a broken lowering, a mis-wired solver, a classification change, or a
// canonicalization fold that over-merges) fails the test NAMING that flavor, and
// is never masked by a favourable average across the other eleven.
//
// This converts the one-off "precision 1.0 / recall 1.0 at scale" measurement
// into a standing, machine-checked claim. It skips cleanly (does not fail) when
// z3 is unavailable, so it is a real gate where the solver exists, not a flake.
func TestFlavorMatrixDetectionSoundness(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the detection-soundness matrix needs the live solver")
	}

	matrix := FlavorMatrix(matrixRegressionSeed, matrixRegressionCount, AllScorableFlavors)

	if len(matrix) != len(AllScorableFlavors) {
		t.Fatalf("matrix has %d flavors, want %d", len(matrix), len(AllScorableFlavors))
	}

	for _, flavor := range AllScorableFlavors {
		rep, ok := matrix[flavor]
		if !ok {
			t.Errorf("flavor %q missing from matrix", flavor)
			continue
		}

		// A z3-absent batch would surface as SkippedZ3 rather than a false
		// 0 FP / 1.0 recall. We already guarded on solve.Available above, but
		// belt-and-suspenders: an unscored batch must not read as sound.
		if rep.SkippedZ3 || rep.Specs == 0 {
			t.Errorf("flavor %q left unscored (z3 unavailable mid-run?): %+v", flavor, rep)
			continue
		}

		// Soundness FLOOR (anti-vacuity): a flavor with NO planted contradiction
		// gold (TP+FN == 0) would score recall 1.0 by KindCounts.Recall's
		// no-gold convention — a silent plant-loss regression (a flavor stops
		// planting) would then sail through the recall==1.0 check below as a
		// vacuous pass. Assert genuine plants exist FIRST so such a regression
		// FAILS naming the flavor rather than passing. The point:
		// recall's 1.0-on-empty must never be read as "caught
		// everything" when there was nothing to catch.
		c := rep.ByKind[KindContradiction]
		if c.TP+c.FN == 0 {
			t.Errorf("flavor %q: ZERO planted contradiction gold (TP+FN=0) — flavor stopped planting; recall 1.0 here is vacuous, not sound (%+v)", flavor, c)
			continue
		}

		// Completeness: every planted contradiction caught.
		if got := c.Recall(); got != 1.0 {
			t.Errorf("flavor %q: contradiction recall = %.4f, want 1.0 (%+v)", flavor, got, c)
		}

		// Soundness: no false positive on ANY kind across the whole batch
		// (clean specs carry no gold, so any defect on them is an FP).
		var totalFP int
		for _, kc := range rep.ByKind {
			totalFP += kc.FP
		}
		if totalFP != 0 {
			t.Errorf("flavor %q: total false positives = %d, want 0 (byKind=%+v)", flavor, totalFP, rep.ByKind)
		}
	}
}

// TestFlavorMatrixDeterministic pins the PURITY contract: identical
// (seed, count, flavors) inputs yield a deep-equal matrix. This holds with or
// without z3 — when z3 is absent both runs produce identical all-unscored
// reports, which are still deep-equal — so the test does not gate on the solver.
func TestFlavorMatrixDeterministic(t *testing.T) {
	const seed int64 = 4242
	const count = 8
	flavors := AllScorableFlavors

	first := FlavorMatrix(seed, count, flavors)
	second := FlavorMatrix(seed, count, flavors)

	if !reflect.DeepEqual(first, second) {
		t.Errorf("FlavorMatrix is not deterministic: two runs of (seed=%d, count=%d) differ\nfirst=%+v\nsecond=%+v",
			seed, count, first, second)
	}
}
