package loop

import (
	"context"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/corpusgen"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interpret"
	"github.com/to-lose-letrec/nomos/internal/repair"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// loop_test.go proves the convergence loop's load-bearing properties: the gold
// picker reaches certified with a monotone per-repair shrink, certified REQUIRES a
// fully-decided solve (a z3-absent run is never falsely certified), and a defect
// with no repair and no flippable question is honestly `stuck`.

// modalContradictionDoc builds a single-flavor modal contradiction document via
// corpusgen, in one domain, for the loop tests.
func modalContradictionDoc(t *testing.T, dom string) dsl.Document {
	t.Helper()
	specs := corpusgen.Generate(11, 1, corpusgen.Options{
		DefectMix:            map[string]int{corpusgen.KindContradiction: 1},
		ContradictionFlavors: []string{"modal"},
		Domains:              []string{dom},
		MinFiller:            0,
		MaxFiller:            0,
	})
	return specs[0].Doc
}

func TestConvergeGoldReachesCertified(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available")
	}
	doc := modalContradictionDoc(t, "auth")
	conv, err := Converge(context.Background(), doc, GoldPicker{}, "", 50)
	if err != nil {
		t.Fatalf("Converge error: %v", err)
	}
	if conv.Status != StatusCertified {
		t.Fatalf("expected certified, got %q (finalDefects=%d)", conv.Status, len(conv.FinalDefects))
	}
	if !conv.FinalAllDecided {
		t.Error("certified but FinalAllDecided is false")
	}
	if len(conv.FinalDefects) != 0 {
		t.Errorf("certified but %d final defects remain", len(conv.FinalDefects))
	}
}

func TestConvergeMonotoneStrictSubsetPerRepairStep(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available")
	}
	ms := corpusgen.SynthesizeMessyDoc(7)
	conv, err := Converge(context.Background(), ms.Doc, GoldPicker{}, "", 50)
	if err != nil {
		t.Fatalf("Converge error: %v", err)
	}
	if conv.Status != StatusCertified {
		t.Fatalf("expected certified, got %q", conv.Status)
	}
	sawRepair := false
	for i, s := range conv.Steps {
		if s.Move.Kind != MoveRepair {
			continue
		}
		sawRepair = true
		if !s.RepairVerified {
			t.Errorf("step %d: repair not verified", i)
		}
		// post ⊂ pre: strictly smaller, every after-identity present in before.
		if len(s.AfterIdentities) >= len(s.BeforeIdentities) {
			t.Errorf("step %d: repair did not strictly shrink the defect set (before=%d after=%d)",
				i, len(s.BeforeIdentities), len(s.AfterIdentities))
		}
		inBefore := map[string]bool{}
		for _, id := range s.BeforeIdentities {
			inBefore[id] = true
		}
		for _, id := range s.AfterIdentities {
			if !inBefore[id] {
				t.Errorf("step %d: repair introduced a NEW defect identity %q (not a subset of pre)", i, id)
			}
		}
	}
	if !sawRepair {
		t.Fatal("expected at least one repair step")
	}
}

// TestConvergeZ3AbsentIsNotCertified is the LOAD-BEARING soundness test:
// a contradiction-bearing doc solved with z3 ABSENT yields zero classified
// contradictions (the classifier's precision-safe unknown→not-a-contradiction
// posture), but the solve is NOT decided — so the loop must NEVER certify it. With
// no defects to repair and no flippable question, the gold picker declines and the
// run is `stuck` (not certified), and FinalAllDecided is false.
func TestConvergeZ3AbsentIsNotCertified(t *testing.T) {
	doc := modalContradictionDoc(t, "auth")
	// Point the solver at a binary that does not exist, forcing the z3-absent path
	// deterministically regardless of whether z3 is installed.
	const noZ3 = "/nonexistent/definitely-not-z3"

	// Sanity: with z3 absent the classifier reports no contradiction (Unknown solve).
	conv, err := Converge(context.Background(), doc, GoldPicker{}, noZ3, 50)
	if err != nil {
		t.Fatalf("Converge error: %v", err)
	}
	if conv.Status == StatusCertified {
		t.Fatal("FALSE CERTIFICATION: a z3-absent solve of a contradiction-bearing doc was certified")
	}
	if conv.FinalAllDecided {
		t.Error("z3-absent run reported FinalAllDecided=true; an under-decided solve is never decided")
	}
	// The honest disposition is stuck: nothing decidable, nothing to act on.
	if conv.Status != StatusStuck {
		t.Errorf("expected stuck on a z3-absent run, got %q", conv.Status)
	}
}

// stuckPicker always declines, modelling a picker that finds no usable move.
type stuckPicker struct{}

func (stuckPicker) Pick(dsl.Document, []defect.Defect, map[string][]repair.Repair, []interpret.Question) (Move, bool) {
	return Move{}, false
}

// TestConvergeStuckOnRepairlessDefect proves the loop reports `stuck` (never loops)
// when a defect remains but no move resolves it. A gap defect carries no repair menu
// (Enumerate returns nil for non-contradictions) and no flippable question, so the
// gold picker declines → stuck.
func TestConvergeStuckOnRepairlessDefect(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available")
	}
	// A gap-flavored spec: a lone defined-state conditional with no negative branch.
	specs := corpusgen.Generate(3, 50, corpusgen.Options{
		DefectMix: map[string]int{corpusgen.KindGap: 1},
		MinFiller: 0,
		MaxFiller: 0,
	})
	var gapDoc dsl.Document
	found := false
	for _, s := range specs {
		if s.Kind != corpusgen.KindGap {
			continue
		}
		script := lowerSolveClassify(t, s.Doc)
		if len(script) == 0 {
			continue
		}
		gapDoc = s.Doc
		found = true
		break
	}
	if !found {
		t.Skip("no gap-only spec with a detected gap in the sample")
	}

	conv, err := Converge(context.Background(), gapDoc, GoldPicker{}, "", 50)
	if err != nil {
		t.Fatalf("Converge error: %v", err)
	}
	if conv.Status != StatusStuck {
		t.Fatalf("expected stuck on a gap-only (repair-less) doc, got %q (finalDefects=%d)",
			conv.Status, len(conv.FinalDefects))
	}
	if len(conv.FinalDefects) == 0 {
		t.Error("stuck but reported no remaining defects")
	}
}

// TestConvergeStuckPickerDeclines proves an explicit decline while defects remain is
// `stuck`, independent of the gold picker's policy.
func TestConvergeStuckPickerDeclines(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available")
	}
	doc := modalContradictionDoc(t, "auth")
	conv, err := Converge(context.Background(), doc, stuckPicker{}, "", 50)
	if err != nil {
		t.Fatalf("Converge error: %v", err)
	}
	if conv.Status != StatusStuck {
		t.Fatalf("expected stuck when the picker declines, got %q", conv.Status)
	}
	if len(conv.FinalDefects) == 0 {
		t.Error("stuck but no remaining defects reported")
	}
}

// lowerSolveClassify returns the constraint IDs of any gap defect in doc, or nil. A
// helper to pick a doc the detector actually flags as a gap.
func lowerSolveClassify(t *testing.T, doc dsl.Document) []string {
	t.Helper()
	ds := classify(doc, mustSolve(t, doc))
	for _, d := range ds {
		if d.Kind == defect.KindGap {
			return d.ConstraintIDs
		}
	}
	return nil
}

func mustSolve(t *testing.T, doc dsl.Document) solve.Result {
	t.Helper()
	res, decided := solveDecided(context.Background(), doc, "")
	if !decided {
		t.Skip("doc did not solve AllDecided")
	}
	return res
}
