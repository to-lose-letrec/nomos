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

// loop_extra_test.go extends the loop coverage
// past the gold-path demo into three under-covered load-bearing arms:
//
//   - the ANSWER-ONCE bound: a constraint is answered AT MOST once, so the
//     answer arm provably terminates (an adversarial always-answer picker cannot
//     re-answer the same flippable constraint to livelock);
//   - the StatusMaxRounds backstop: an undersized budget halts at max_rounds and
//     never falsely certifies a still-defective doc;
//   - loop.ApplyMove (the STATELESS primitive both /apply transports share) DIRECTLY
//     at the loop layer — no-laundering, unmatched-move, stale-defect, and
//     non-flippable-answer rejection enforced in-process, not only over the wire.

// firstFlippableConstraintID probes doc and returns the ConstraintID of the first
// flippable only-if question, or "" if none. Used to drive the answer-arm tests
// against the synthesized messy doc's planted near-miss without hardcoding IDs.
func firstFlippableConstraintID(t *testing.T, doc dsl.Document) string {
	t.Helper()
	qs := interpret.Probe(context.Background(), doc, "")
	if len(qs) == 0 {
		return ""
	}
	return firstQuestion(qs).Rewrite.ConstraintID
}

// alwaysAnswerPicker always answers the SAME constraint, modelling an adversarial
// (or buggy) agent that would livelock the answer arm if the once-per-constraint
// bound did not hold. After the first answer sets only_if, the constraint is no
// longer flippable AND the loop's `answered` set records it, so the SECOND such
// move must be rejected — the loop cannot re-answer it forever.
type alwaysAnswerPicker struct{ constraintID string }

func (p alwaysAnswerPicker) Pick(dsl.Document, []defect.Defect, map[string][]repair.Repair, []interpret.Question) (Move, bool) {
	return Move{Kind: MoveAnswer, ConstraintID: p.constraintID}, true
}

// TestConvergeAnswerOncePerConstraintBound is the termination proof for the
// ANSWER arm: an always-answer picker pinned to one flippable constraint cannot
// answer it twice. The first answer applies (sets only_if); the second is rejected
// by the once-per-constraint bound (the `answered` set / the now-non-flippable
// constraint), so Converge surfaces the move error rather than looping. The answer
// arm is therefore bounded by |flippable₀|, never infinite.
func TestConvergeAnswerOncePerConstraintBound(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available")
	}
	ms := corpusgen.SynthesizeMessyDoc(7)
	cid := firstFlippableConstraintID(t, ms.Doc)
	if cid == "" {
		t.Skip("no flippable question in the synthesized messy doc")
	}

	// A generous budget: if the once-bound did NOT hold, the picker would answer the
	// same constraint every round and only stop at maxRounds (a livelock signature).
	conv, err := Converge(context.Background(), ms.Doc, alwaysAnswerPicker{constraintID: cid}, "", 50)

	// The loop must NOT spin: the second answer attempt is an invalid move, surfaced
	// as a MoveError (Converge returns it), and crucially the run never reaches the
	// maxRounds budget by re-answering. Either disposition (an error on the repeated
	// answer, or a clean stuck/terminal short of maxRounds) proves the bound; what is
	// NOT allowed is StatusMaxRounds via repeated answers.
	if err != nil {
		if _, ok := err.(*MoveError); !ok {
			t.Fatalf("expected a *MoveError (or clean termination), got %v", err)
		}
		// A MoveError means the repeated answer was rejected — the once-bound held.
		return
	}
	if conv.Status == StatusMaxRounds {
		t.Fatalf("ANSWER-ARM LIVELOCK: the picker re-answered one constraint to exhaust the budget (rounds=%d) — the once-per-constraint bound did not hold", conv.Rounds)
	}
	// If it terminated cleanly, the answer must have been applied at most once.
	answers := 0
	for _, s := range conv.Steps {
		if s.Move.Kind == MoveAnswer && s.Move.ConstraintID == cid {
			answers++
		}
	}
	if answers > 1 {
		t.Fatalf("constraint %q was answered %d times; the once-per-constraint bound permits at most 1", cid, answers)
	}
}

// budgetPicker delegates to the gold picker; it exists only to make the
// max_rounds-backstop test read intent-first. The gold picker makes real progress
// each round, so an undersized budget is genuine exhaustion, not a stall.
type oneRepairPerRoundBudgetPicker struct{ inner GoldPicker }

func (p oneRepairPerRoundBudgetPicker) Pick(doc dsl.Document, defects []defect.Defect, menus map[string][]repair.Repair, questions []interpret.Question) (Move, bool) {
	return p.inner.Pick(doc, defects, menus, questions)
}

// TestConvergeMaxRoundsExhaustionNeverCertifies is the StatusMaxRounds backstop: a
// budget SMALLER than |D₀| + |flippable₀| must halt at max_rounds with the doc
// still defective — and MUST NOT report certified or claim FinalAllDecided over a
// non-empty defect set. This guards the budget-exhaustion arm (untested by the
// gold-path demo, which always sizes the budget generously).
func TestConvergeMaxRoundsExhaustionNeverCertifies(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available")
	}
	ms := corpusgen.SynthesizeMessyDoc(7)

	// The demo certifies in 5 rounds; a budget of 2 cannot. The gold picker still
	// makes real progress each round, so this is genuine exhaustion, not a stall.
	const tinyBudget = 2
	conv, err := Converge(context.Background(), ms.Doc, oneRepairPerRoundBudgetPicker{}, "", tinyBudget)
	if err != nil {
		t.Fatalf("Converge error: %v", err)
	}
	if conv.Status != StatusMaxRounds {
		t.Fatalf("expected max_rounds on an undersized budget, got %q (rounds=%d)", conv.Status, conv.Rounds)
	}
	if conv.Rounds != tinyBudget {
		t.Errorf("max_rounds run used %d rounds, want the full budget %d", conv.Rounds, tinyBudget)
	}
	// LOAD-BEARING: a budget-exhausted run with defects remaining must NEVER read as
	// certified or fully-decided-clean.
	if len(conv.FinalDefects) == 0 {
		t.Fatal("max_rounds but reported zero final defects — the run should still be defective")
	}
	if conv.FinalAllDecided {
		t.Error("max_rounds with defects remaining reported FinalAllDecided=true — a non-empty defect set is never decided-clean")
	}
}

// --- loop.ApplyMove: the stateless single-move primitive both /apply transports
// share. These exercise it DIRECTLY (no HTTP/MCP), so the no-laundering / matching
// invariants are proven at the loop layer, where the soundness actually lives.

// messyDocDefects lowers/solves/classifies the synthesized messy doc and returns
// its defect set plus a chosen contradiction defect (the first one) for ApplyMove
// move construction.
func messyDocContradiction(t *testing.T) (dsl.Document, []defect.Defect, defect.Defect) {
	t.Helper()
	ms := corpusgen.SynthesizeMessyDoc(7)
	res, decided := solveDecided(context.Background(), ms.Doc, "")
	if !decided {
		t.Skip("messy doc did not solve AllDecided")
	}
	defects := classify(ms.Doc, res)
	for _, d := range defects {
		if d.Kind == defect.KindContradiction {
			return ms.Doc, defects, d
		}
	}
	t.Fatal("no contradiction defect in the synthesized messy doc")
	return ms.Doc, defects, defect.Defect{}
}

// TestApplyMoveMatchedRepairApplies: the happy path — a move citing a VERIFIED menu
// member (re-derived by ApplyMove itself) applies and reports verified=true.
func TestApplyMoveMatchedRepairApplies(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available")
	}
	doc, defects, d := messyDocContradiction(t)
	id := repair.IdentityOf(d)
	menu := repair.Enumerate(doc, d, "")
	if len(menu) == 0 {
		t.Skip("chosen contradiction has an empty verified menu")
	}
	r := menu[0]
	move := Move{
		Kind:               MoveRepair,
		DefectID:           id,
		RepairKind:         r.Kind,
		TargetConstraintID: r.TargetConstraintID,
		ScopedWhen:         cloneCond(r.ScopedWhen),
	}
	out, verified, err := ApplyMove(doc, move, defects, "")
	if err != nil {
		t.Fatalf("matched verified move errored: %v", err)
	}
	if !verified {
		t.Error("matched verified repair must report verified=true")
	}
	// The re-derived repair was applied: re-solve/classify shows the target defect's
	// identity gone (strict-subset shrink, the monotone proof at the primitive layer).
	res2, _ := solveDecided(context.Background(), out, "")
	for _, d2 := range classify(out, res2) {
		if repair.IdentityOf(d2) == id {
			t.Errorf("ApplyMove did not resolve the cited defect %q", id)
		}
	}
}

// TestApplyMoveBogusScopedWhenCannotLaunder is the LOAD-BEARING anti-laundering
// proof at the primitive: a scope_antecedent move with a scoped_when the menu never
// verified matches NO member → MoveError, so the client's arbitrary condition is
// never applied. Only Enumerate's ¬C is ever applicable.
func TestApplyMoveBogusScopedWhenCannotLaunder(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available")
	}
	doc, defects, d := messyDocContradiction(t)
	id := repair.IdentityOf(d)
	menu := repair.Enumerate(doc, d, "")
	if len(menu) == 0 {
		t.Skip("chosen contradiction has an empty verified menu")
	}
	// Pick any real target from the menu so ONLY the scoped_when is bogus.
	target := menu[0].TargetConstraintID
	bogus := &dsl.Condition{Variable: "laundered_var", Op: dsl.OpEq, Value: "laundered_val"}
	move := Move{
		Kind:               MoveRepair,
		DefectID:           id,
		RepairKind:         repair.KindScopeAntecedent,
		TargetConstraintID: target,
		ScopedWhen:         bogus,
	}
	out, verified, err := ApplyMove(doc, move, defects, "")
	if err == nil {
		t.Fatal("LAUNDERING: a bogus scoped_when matched a verified repair — the by-value match must reject it")
	}
	if _, ok := err.(*MoveError); !ok {
		t.Fatalf("expected a *MoveError for the bogus scoped_when, got %v", err)
	}
	if verified {
		t.Error("a rejected laundering move must report verified=false")
	}
	// The doc is returned unchanged (no edit applied).
	if len(out.Paragraphs) != len(doc.Paragraphs) {
		t.Error("a rejected move altered the document paragraph count")
	}
}

// TestApplyMoveUnmatchedRepairKindIsError: a move whose repair_kind/target match no
// verified member (here a target not in the menu) is a MoveError, never a silent
// no-op edit.
func TestApplyMoveUnmatchedRepairKindIsError(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available")
	}
	doc, defects, d := messyDocContradiction(t)
	id := repair.IdentityOf(d)
	move := Move{
		Kind:               MoveRepair,
		DefectID:           id,
		RepairKind:         repair.KindRetract,
		TargetConstraintID: "definitely-not-a-real-constraint-id",
	}
	_, verified, err := ApplyMove(doc, move, defects, "")
	if err == nil {
		t.Fatal("an unmatched repair target must be a MoveError, never a silent no-op")
	}
	if _, ok := err.(*MoveError); !ok {
		t.Fatalf("expected *MoveError, got %v", err)
	}
	if verified {
		t.Error("an unmatched move must report verified=false")
	}
}

// TestApplyMoveStaleDefectIDIsError: a repair move whose DefectID names no
// contradiction defect in the supplied set is a MoveError (the move cites a stale or
// fabricated defect), never a constructed-from-bytes repair.
func TestApplyMoveStaleDefectIDIsError(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available")
	}
	doc, defects, _ := messyDocContradiction(t)
	move := Move{
		Kind:               MoveRepair,
		DefectID:           "contradiction\x00fabricated-identity",
		RepairKind:         repair.KindRetract,
		TargetConstraintID: "whatever",
	}
	_, _, err := ApplyMove(doc, move, defects, "")
	if err == nil {
		t.Fatal("a stale/fabricated defect_id must be a MoveError")
	}
	if _, ok := err.(*MoveError); !ok {
		t.Fatalf("expected *MoveError, got %v", err)
	}
}

// TestApplyMoveAnswerNonFlippableIsError: a stateless answer move on a constraint
// that is not a plain flippable conditional is a MoveError — the same gate the
// transport relies on, proven at the primitive.
func TestApplyMoveAnswerNonFlippableIsError(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available")
	}
	doc, defects, _ := messyDocContradiction(t)
	move := Move{Kind: MoveAnswer, ConstraintID: "no-such-constraint"}
	_, _, err := ApplyMove(doc, move, defects, "")
	if err == nil {
		t.Fatal("an answer on a non-flippable/non-existent constraint must be a MoveError")
	}
	if _, ok := err.(*MoveError); !ok {
		t.Fatalf("expected *MoveError, got %v", err)
	}
}

// TestApplyMoveUnknownKindIsError: a move with an unrecognised kind is a MoveError,
// never a panic or a silent default.
func TestApplyMoveUnknownKindIsError(t *testing.T) {
	doc := corpusgen.SynthesizeMessyDoc(7).Doc
	move := Move{Kind: MoveKind("teleport")}
	_, _, err := ApplyMove(doc, move, nil, "")
	if err == nil {
		t.Fatal("an unknown move kind must be a MoveError")
	}
	if _, ok := err.(*MoveError); !ok {
		t.Fatalf("expected *MoveError, got %v", err)
	}
}
