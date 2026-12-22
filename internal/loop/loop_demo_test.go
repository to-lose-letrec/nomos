package loop_test

import (
	"context"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/corpusgen"
	"github.com/to-lose-letrec/nomos/internal/loop"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// TestLoopDemo is the capstone demo: a MESSY
// synthesized spec converges to certified-sound in N rounds, EVERY step carrying
// its proof.
//
// It synthesizes the messy Spec.Doc via corpusgen (three planted contradictions
// across flavors + an only-if near-miss), runs loop.Converge with the deterministic
// gold picker on Spec.Doc DIRECTLY (lift is out of scope here — the doc is the
// structural fixture), and asserts the load-bearing properties:
//
//   - it reaches certified;
//   - the FINAL state is certified AND AllDecided AND 0 defects (NOT a
//     mere len(defects)==0 — a z3-absent solve is never certified);
//   - the answer step REVEALS the near-miss's hidden contradiction (defects
//     increase) — the answer→reveal arc;
//   - EACH repair step's applied repair was RE-DERIVED from Enumerate AND Verified,
//     and its post-step defect set is a STRICT SUBSET of the pre-step's (the monotone
//     shrink — every repair step carries its proof);
//   - rounds-to-sound == N (answer once + one retract per contradiction).
func TestLoopDemo(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available; the demo needs a live solver to prove convergence")
	}

	ms := corpusgen.SynthesizeMessyDoc(7)

	// The round budget must be ≥ |D₀| + |flippable₀| so hitting it
	// signals a bug, not an undersized cap. We give a generous backstop.
	const maxRounds = 50
	conv, err := loop.Converge(context.Background(), ms.Doc, loop.GoldPicker{}, "", maxRounds)
	if err != nil {
		t.Fatalf("Converge returned an unexpected error: %v", err)
	}

	// [LOAD-BEARING] The FINAL assertion is certified AND AllDecided, not
	// len(defects)==0: a 0-defect classification on a z3-absent / under-decided solve
	// must never count as certified.
	if conv.Status != loop.StatusCertified {
		t.Fatalf("expected certified, got status=%q (rounds=%d, finalDefects=%d)",
			conv.Status, conv.Rounds, len(conv.FinalDefects))
	}
	if !conv.FinalAllDecided {
		t.Fatal("certified but FinalAllDecided is false — the certified gate must require a fully-decided solve")
	}
	if len(conv.FinalDefects) != 0 {
		t.Fatalf("certified but %d final defects remain", len(conv.FinalDefects))
	}

	// rounds-to-sound: one answer (revealing the near-miss conflict) plus one retract
	// per contradiction (the 3 planted + the 1 revealed). This is the headline metric.
	wantRounds := ms.OnlyIfNearMisses + ms.PlantedContradictions + ms.OnlyIfNearMisses
	if conv.Rounds != wantRounds {
		t.Fatalf("rounds-to-sound = %d, want %d (answers=%d, contradictions=%d planted + %d revealed)",
			conv.Rounds, wantRounds, ms.OnlyIfNearMisses, ms.PlantedContradictions, ms.OnlyIfNearMisses)
	}
	if len(conv.Steps) != conv.Rounds {
		t.Fatalf("Steps length %d != Rounds %d", len(conv.Steps), conv.Rounds)
	}

	// Per-step proof.
	answers := 0
	repairs := 0
	for i, s := range conv.Steps {
		switch s.Move.Kind {
		case loop.MoveAnswer:
			answers++
			// The answer REVEALS a hidden contradiction: defects increase (the
			// only-if reading is solver-proven to conflict). An answer is not a
			// strict-subset step — that is the point.
			if s.AfterDefectCount <= s.BeforeDefectCount {
				t.Errorf("step %d (answer): expected the answer to REVEAL a contradiction (after > before), got before=%d after=%d",
					i, s.BeforeDefectCount, s.AfterDefectCount)
			}
		case loop.MoveRepair:
			repairs++
			// EACH repair was re-derived from Enumerate AND Verified.
			if !s.RepairVerified {
				t.Errorf("step %d (repair on %q): RepairVerified is false — every applied repair must be a re-derived, verified menu member",
					i, s.Move.TargetConstraintID)
			}
			// The post-step defect set is a STRICT SUBSET of the pre-step's (the
			// monotone shrink — D gone, no NEW defect; an unrelated E may remain).
			if !strictSubset(s.AfterIdentities, s.BeforeIdentities) {
				t.Errorf("step %d (repair on %q): post-step defect set is not a STRICT SUBSET of the pre-step (before=%v after=%v)",
					i, s.Move.TargetConstraintID, s.BeforeIdentities, s.AfterIdentities)
			}
		default:
			t.Errorf("step %d: unexpected move kind %q", i, s.Move.Kind)
		}
	}

	// The near-miss was answered exactly once (the once-per-flippable bound) and
	// every contradiction (planted + revealed) was repaired.
	if answers != ms.OnlyIfNearMisses {
		t.Errorf("answers = %d, want %d (each flippable question answered exactly once)", answers, ms.OnlyIfNearMisses)
	}
	wantRepairs := ms.PlantedContradictions + ms.OnlyIfNearMisses
	if repairs != wantRepairs {
		t.Errorf("repairs = %d, want %d (one retract per contradiction)", repairs, wantRepairs)
	}

	// question-precision is 1.0 BY CONSTRUCTION on the planted near-miss: the gold
	// picker accepts the synthesized near-miss question as meaningful, and answering
	// it reveals a planted-by-construction conflict. This is a TAUTOLOGY on the
	// synthesized fixture — NOT a real-world precision claim,
	// which requires a human-labeled benchmark (the NAMED deferral). We assert the
	// tautology holds (every answered question revealed a real, solver-proven
	// contradiction) so the metric is wired and measurable, framed as a tautology.
	if answers > 0 && repairs <= ms.PlantedContradictions {
		t.Errorf("question-precision tautology violated: %d answers revealed no new contradiction to repair", answers)
	}
}

// strictSubset reports whether a is a STRICT subset of b (every element of a is in
// b, and |a| < |b|). The demo uses it on repair steps: post ⊂ pre.
func strictSubset(a, b []string) bool {
	if len(a) >= len(b) {
		return false
	}
	inB := make(map[string]bool, len(b))
	for _, x := range b {
		inB[x] = true
	}
	for _, x := range a {
		if !inB[x] {
			return false
		}
	}
	return true
}
