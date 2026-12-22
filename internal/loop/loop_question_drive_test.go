package loop_test

import (
	"context"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interpret"
	"github.com/to-lose-letrec/nomos/internal/loop"
	"github.com/to-lose-letrec/nomos/internal/repair"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// nearMissDoc is the ssh-shaped near-miss (interpret's sshDoc, rebuilt here):
// paragraph A obliges "respond" when unrecognized==true (plain), paragraph B
// obliges "respond" when want_reply==true (plain). Both PLAIN → NO baseline
// contradiction (0 defects); reading either "if" as "only if" derives a collision
// under the reachable joint antecedent → exactly one only-if question. This is the
// pure-question shape the old loop certified at 0 rounds without ever consulting the
// picker (the bug the question-drive refinement fixes).
func nearMissDoc() dsl.Document {
	obl := func(id, variable, val string) dsl.Constraint {
		return dsl.Constraint{
			ID:     id,
			Kind:   dsl.KindObligation,
			Actor:  "the server",
			Action: "respond to the peer",
			When:   &dsl.Condition{Variable: variable, Op: dsl.OpEq, Value: val},
		}
	}
	return dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		SourceFile:    "nearmiss.md",
		Paragraphs: []dsl.Paragraph{
			{Hash: "hashA", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{obl("A.1", "unrecognized", "true")}},
			{Hash: "hashB", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{obl("B.1", "want_reply", "true")}},
		},
	}
}

// declinePicker always declines — the stand-in for a real agent that accepts the
// near-miss reading rather than adjudicating it. On a 0-defect decided solve it must
// drive the loop to CERTIFIED (not stuck), carrying the open questions on the record.
type declinePicker struct{}

func (declinePicker) Pick(dsl.Document, []defect.Defect, map[string][]repair.Repair, []interpret.Question) (loop.Move, bool) {
	return loop.Move{}, false
}

// TestConvergeAnswersOpenQuestionAtZeroDefects is the question-drive refinement:
// a 0-defect doc with an open only-if question
// no longer certifies at round 0 — the GoldPicker (answer-everything oracle) is now
// consulted, answers the question, REVEALS the hidden contradiction, and the repair
// arm clears it → certified in 2 rounds. This is the real ssh/tls13 arc.
func TestConvergeAnswersOpenQuestionAtZeroDefects(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available; the arc needs a live solver")
	}
	d := nearMissDoc()
	conv, err := loop.Converge(context.Background(), d, loop.GoldPicker{}, "", 16)
	if err != nil {
		t.Fatalf("Converge: %v", err)
	}
	if conv.Status != loop.StatusCertified {
		t.Fatalf("expected certified, got %q (rounds=%d, finalDefects=%d)", conv.Status, conv.Rounds, len(conv.FinalDefects))
	}
	if !conv.FinalAllDecided {
		t.Fatal("certified but FinalAllDecided is false")
	}
	// One answer (revealing the conflict) + one retract (clearing it) = 2 rounds.
	if conv.Rounds != 2 {
		t.Fatalf("rounds-to-sound = %d, want 2 (answer→reveal→repair)", conv.Rounds)
	}
	// The GoldPicker answered the question, so NO open questions remain on the record.
	if len(conv.FinalQuestions) != 0 {
		t.Errorf("GoldPicker-driven certify must leave FinalQuestions empty, got %d", len(conv.FinalQuestions))
	}
	// Step 0 is the answer that revealed a contradiction (0→1); step 1 is the verified
	// repair that cleared it (1→0).
	if len(conv.Steps) != 2 {
		t.Fatalf("want 2 steps, got %d", len(conv.Steps))
	}
	if conv.Steps[0].Move.Kind != loop.MoveAnswer || conv.Steps[0].AfterDefectCount <= conv.Steps[0].BeforeDefectCount {
		t.Errorf("step 0 must be an answer that reveals a contradiction (after>before), got %+v", conv.Steps[0])
	}
	if conv.Steps[1].Move.Kind != loop.MoveRepair || !conv.Steps[1].RepairVerified {
		t.Errorf("step 1 must be a verified repair, got %+v", conv.Steps[1])
	}
}

// TestConvergeDecliningPickerCertifiesWithOpenQuestions is the BACKWARD-COMPATIBLE
// half: a picker that declines the open question on a 0-defect decided solve must
// CERTIFY (the doc is contradiction-free; the question is optional intent), carrying
// the unadjudicated question on FinalQuestions — never `stuck`, never an extra round.
// This is byte-identical to the pre-refinement behavior for any non-answering picker.
func TestConvergeDecliningPickerCertifiesWithOpenQuestions(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available; the baseline solve must be decided")
	}
	d := nearMissDoc()
	conv, err := loop.Converge(context.Background(), d, declinePicker{}, "", 16)
	if err != nil {
		t.Fatalf("Converge: %v", err)
	}
	if conv.Status != loop.StatusCertified {
		t.Fatalf("a declining picker on a 0-defect decided solve must certify, got %q", conv.Status)
	}
	if conv.Rounds != 0 {
		t.Errorf("declining picker must certify in 0 rounds, got %d", conv.Rounds)
	}
	if !conv.FinalAllDecided {
		t.Error("certified but FinalAllDecided is false")
	}
	// The open question is carried on the record — "certified-sound, K open questions".
	if len(conv.FinalQuestions) != 1 {
		t.Errorf("want 1 open question carried on FinalQuestions, got %d", len(conv.FinalQuestions))
	}
}
