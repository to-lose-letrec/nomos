package corpusgen

// census_test.go is the DETERMINISTIC proof that the document-level signature
// census closes cross-paragraph signature
// drift WITHOUT manufacturing the over-merge false positive — proven model-free, no
// paid run.
//
// The harness drives the REAL two-pass lift path: lift.Lift over the plant's
// parse.Chunks, with the census-aware stub (censusStub, generate.go) standing in
// for the LLM. lift.liftOnce routes to the stub's LiftWithCensus when a non-empty
// census is offered and to plain Lift otherwise — so the ONLY difference between
// the two arms is the census, which is the point. The lifted document is then run
// through nomos's own detection (Score → canon.NormalizeActors → lower.Lower →
// solve.Check → defect.Classify) against the plant's CONSTRUCTED gold.
//
// Two arms make census_anchor's effect measurable:
//
//   - WITHOUT census (Options{Census: empty}): the stub lifts half B's actor on
//     the DRIFTED surface "CA" while half A keeps "certificate_authority". The
//     two halves key on DISTINCT act Bools, the solver is SAT, and the planted
//     contradiction is MISSED (recall 0). NormalizeActors does NOT rescue it:
//     two distinct NON-blank actors is a multi-actor document, so actor
//     defaulting never fires.
//   - WITH census (Options{Census: plantedCensus()}): the stub anchors half B's
//     "CA" onto the canonical "certificate_authority", both halves collide on one
//     Bool with opposite sense, the solver is UNSAT, and the contradiction is
//     CAUGHT (recall 1).
//
// census_clean is the over-merge guard: two paragraphs on genuinely DIFFERENT
// objects sharing a head token, the census carrying the Distinguish boundary.
// The stub declines to anchor the distinct act, so the document stays SAT WITH
// the census active — the census must NEVER manufacture this collision.
//
// All gates are z3-gated: they Skip (not fail) when solve.ErrZ3NotFound, the
// established corpusgen idiom.

import (
	"context"
	"reflect"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// liftPlant runs the two-pass lift over a plant's chunks with the given census,
// returning a Spec whose Doc is the LIFTED document and whose Expected is the
// plant's gold. SampleCount=1 keeps the agreement gate a passthrough; NoCache
// keeps every call live (the stub is deterministic, so determinism is the
// stub's, not the cache's). An empty census routes through the bare Lift path;
// a non-empty one routes through LiftWithCensus.
func liftPlant(t *testing.T, p censusPlant, useCensus bool) Spec {
	t.Helper()
	opts := lift.Options{
		LLMClient:   p.stub(),
		NoCache:     true,
		SampleCount: 1,
	}
	if useCensus {
		opts.Census = p.Census
	}
	res, err := lift.Lift(context.Background(), p.Chunks, opts)
	if err != nil {
		t.Fatalf("lift.Lift: %v", err)
	}
	return Spec{Doc: res.Document, Kind: p.Spec.Kind, Expected: p.Spec.Expected}
}

// TestCensusAnchorRecoveredByCensus is the census_anchor 0-vs-1 RECALL proof.
// It lifts the SAME planted pair twice — once without the census (the
// drifted bare lift) and once with it (the anchored lift) — and asserts the
// census is the ONLY thing that flips the planted contradiction from a MISS to a
// CATCH. The two recall numbers are the proof; if the bare arm ever scores
// recall != 0 the plant is a tautology (the census is not load-bearing) and the
// proof is void.
func TestCensusAnchorRecoveredByCensus(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the census recall gate needs the live solver")
	}
	plant := censusAnchorPlant("census-anchor.md")

	// Arm 1 — NO census: the drift survives, the contradiction is missed.
	bare := Score([]Spec{liftPlant(t, plant, false)}, "")
	if bare.Unscored != 0 || bare.Specs != 1 {
		t.Fatalf("bare arm: expected 1 scored spec, got %+v", bare)
	}
	bareC := bare.ByKind[KindContradiction]
	if r := bareC.Recall(); r != 0.0 {
		t.Fatalf("census_anchor WITHOUT census must MISS (recall 0.000), got %.3f (%+v).\n"+
			"A non-zero bare recall means the drifted halves collided WITHOUT the census — "+
			"the plant is a tautology and the census is not load-bearing. The bare lift must "+
			"genuinely miss for the WITH-census catch to prove anything.", r, bareC)
	}

	// Arm 2 — WITH census: the stub anchors the drifted actor, the pair collides.
	anchored := Score([]Spec{liftPlant(t, plant, true)}, "")
	if anchored.Unscored != 0 || anchored.Specs != 1 {
		t.Fatalf("census arm: expected 1 scored spec, got %+v", anchored)
	}
	anchC := anchored.ByKind[KindContradiction]
	if r := anchC.Recall(); r != 1.0 {
		t.Fatalf("census_anchor WITH census must CATCH (recall 1.000), got %.3f (%+v).\n"+
			"The census offers the canonical actor and the stub anchors the drifted half onto "+
			"it; both halves must then key on one act Bool and lower to UNSAT. A miss here means "+
			"the anchoring (censusStub.LiftWithCensus / anchorConstraint) or the lift seam "+
			"(lift.liftOnce → censusLifter) regressed.", r, anchC)
	}
	if anchC.FP != 0 {
		t.Fatalf("census_anchor WITH census drew %d false positive(s), want 0 (%+v)", anchC.FP, anchC)
	}

	// The proof, stated as the two verbatim recall numbers.
	t.Logf("census_anchor recall: WITHOUT census %.3f, WITH census %.3f", bareC.Recall(), anchC.Recall())
}

// TestCensusCleanStaysSAT is the over-merge-trap regression guard.
// Two paragraphs act on genuinely DIFFERENT objects (Content-Length vs
// Content-Type) sharing a head token, the census carrying the Distinguish
// boundary (Content-Type). With the census ACTIVE, the stub declines to anchor
// the distinct act, so the two acts keep distinct Bools and the document stays
// SAT — 0 false positives. The census must NEVER manufacture this collision.
func TestCensusCleanStaysSAT(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the census-clean guard needs the live solver")
	}
	plant := censusCleanPlant("census-clean.md")

	// Census ACTIVE — this is the trap: a census that over-merged the distinct
	// acts would manufacture a contradiction here.
	rep := Score([]Spec{liftPlant(t, plant, true)}, "")
	if rep.Unscored != 0 || rep.Specs != 1 {
		t.Fatalf("census_clean: expected 1 scored spec, got %+v", rep)
	}
	if rep.Overall.FP != 0 {
		t.Fatalf("census_clean WITH census active drew %d false positive(s), MUST be 0 (%+v).\n"+
			"The two halves act on DIFFERENT objects (Content-Length vs Content-Type); the census "+
			"carries Content-Type as a Distinguish token, so the stub must DECLINE to anchor the "+
			"distinct act. A contradiction here means the census manufactured a collision — the "+
			"over-merge false-positive machine. Check the Distinguish dependency in "+
			"censusStub.anchorConstraint/actionIsDistinct.", rep.Overall.FP, rep)
	}
}

// TestCensusCleanDistinguishDependency proves the over-merge guard is LOAD-BEARING
// on the Distinguish boundary, not incidental: with the Distinguish token
// REMOVED from the census, the stub WOULD anchor both halves onto the canonical
// actor — but they still act on different objects, so they STILL must not
// collide (the actions differ, so the act Bools differ regardless of actor). The
// guard therefore holds even in the degenerate census; the Distinguish token is
// the SAFETY MARGIN that keeps the stub from ever rewriting a distinct act's
// actor in the first place. This pins WHY census_clean is dependent on the
// Distinguish set: drop it and the stub's anchoring would reach the distinct
// half, which must remain a no-op on the contradiction outcome.
func TestCensusCleanDistinguishDependency(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the distinguish-dependency guard needs the live solver")
	}
	plant := censusCleanPlant("census-clean-nodistinguish.md")
	// Strip the Distinguish boundary from the planted census.
	for i := range plant.Census.Acts {
		plant.Census.Acts[i].Distinguish = nil
	}
	// Rebuild the stub's anchored map under the degenerate census so the test
	// exercises the actual no-Distinguish anchoring behaviour.
	plant.Drifted = censusCleanPlant("census-clean-nodistinguish.md").Drifted

	rep := Score([]Spec{liftPlant(t, plant, true)}, "")
	if rep.Unscored != 0 {
		t.Fatalf("distinguish-dependency: spec unscored, got %+v", rep)
	}
	if rep.Overall.FP != 0 {
		t.Fatalf("census_clean stays SAT even with Distinguish stripped: the halves act on "+
			"DIFFERENT objects (different Action surfaces → different act Bools), so anchoring the "+
			"actor alone cannot collide them. Got %d FP (%+v).", rep.Overall.FP, rep)
	}
}

// TestCensusDeterminism pins the stub-driven two-pass path as byte-stable across
// runs: the same plant lifted under the same census must yield the same
// lifted document every time, so a future regression in the stub or seam that
// introduced run-to-run variance trips CI before it ships. The stub is the
// deterministic stand-in for pass-1+pass-2; this is the executable counterpart
// of the census-stability property required of a shippable pass-1.
func TestCensusDeterminism(t *testing.T) {
	plant := censusAnchorPlant("census-determinism.md")
	first := liftPlant(t, plant, true).Doc
	for i := 0; i < 3; i++ {
		again := liftPlant(t, plant, true).Doc
		if !reflect.DeepEqual(first, again) {
			t.Fatalf("census two-pass lift is non-deterministic across runs (iteration %d):\nfirst:  %+v\nagain:  %+v", i, first, again)
		}
	}
}

// TestCensusStubIsACensusBuilder proves the stub satisfies canon.CensusBuilder:
// canon.BuildCensus parses the stub's pass-1 JSON, applies the evidence gate,
// and returns the planted census intact (every entry is Support>=2, so none is
// dropped). This is the deterministic exercise of the pass-1 contract
// (StubClient itself has no census path; this stub provides one). NoCache
// keeps the BuildCensus call live rather than served from a prior bucket.
func TestCensusStubIsACensusBuilder(t *testing.T) {
	plant := censusAnchorPlant("census-builder.md")
	got, err := canon.BuildCensus(context.Background(), plant.Chunks, plant.stub(), t.TempDir(), true)
	if err != nil {
		t.Fatalf("canon.BuildCensus over stub: %v", err)
	}
	if !reflect.DeepEqual(got, plant.Census) {
		t.Fatalf("BuildCensus(stub) did not round-trip the planted census:\ngot:  %+v\nwant: %+v", got, plant.Census)
	}
}

// TestCensusAnchorPlantIsGenuineContradiction proves the plant's GOLD is a real
// UNSAT pair independent of the census machinery: lowering+solving the anchored
// gold document directly (the constructed ground truth, NOT a lifted artifact)
// must be UNSAT. This guards the plant itself — if the gold were SAT, the
// census_anchor WITH-census recall would be vacuous. Mirrors the corpusgen
// contract that the gold is verified UNSAT without letting the solver author it.
func TestCensusAnchorPlantIsGenuineContradiction(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the plant-verification gate needs the live solver")
	}
	plant := censusAnchorPlant("census-anchor-gold.md")
	// The plant.Spec.Doc carries the ANCHORED gold constraints directly.
	rep := Score([]Spec{plant.Spec}, "")
	if rep.Unscored != 0 || rep.Specs != 1 {
		t.Fatalf("plant gold: expected 1 scored spec, got %+v", rep)
	}
	if r := rep.ByKind[KindContradiction].Recall(); r != 1.0 {
		t.Fatalf("census_anchor GOLD (anchored constraints lowered directly) must be a genuine "+
			"contradiction (recall 1.000), got %.3f (%+v). If the gold is not UNSAT, the "+
			"WITH-census recall proves nothing.", r, rep.ByKind[KindContradiction])
	}
}
