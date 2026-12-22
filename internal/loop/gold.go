package loop

import (
	"sort"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interpret"
	"github.com/to-lose-letrec/nomos/internal/repair"
)

// GoldPicker is the deterministic oracle the demo drives. It
// is stateless and pure given its inputs, and exhausts the intent channel before
// the structural one so the demo SHOWS the full answer→reveal→repair arc:
//
//   - It ANSWERS open intent questions FIRST: while any flippable-question remains,
//     the first one (in a total order on ConstraintID) becomes a MoveAnswer on that
//     constraint. Answering sets only_if, so the constraint is no longer flippable
//     and Probe never re-emits the question — the once-per-constraint bound
//     holds WITHOUT the picker tracking state (the doc itself records the
//     answer). An answer may REVEAL a hidden contradiction (the only-if reading is
//     solver-proven to conflict), which then enters the defect set for the repair
//     arm to clear. The answer set is bounded by |flippable₀| because the set only
//     ever shrinks.
//   - Then it REPAIRS: for the first contradiction defect (in classify order) whose
//     verified menu is non-empty, it returns the FIRST menu member as a MoveRepair,
//     citing the defect by identity and the repair by value (RepairKind +
//     TargetConstraintID + ScopedWhen). Every menu member is Verified, so the gold
//     move always re-derives+matches in the loop.
//   - With neither a question nor a repairable defect available while defects
//     remain, it DECLINES (ok=false) → the loop reports `stuck`, honest, non-looping.
//
// "Answer each flippable question once, then first verified repair" — the
// contract, ordered answer-first so the near-miss arc is demonstrated. Determinism
// is total: questions and menus are in a stable order, and the picker takes the
// first eligible one.
type GoldPicker struct{}

// Pick implements Picker.
func (GoldPicker) Pick(doc dsl.Document, defects []defect.Defect, menus map[string][]repair.Repair, questions []interpret.Question) (Move, bool) {
	// Answer the first open intent question, revealing any hidden conflict before
	// repairing. Answering sets only_if (Probe won't re-surface it), so citing the
	// first question each call is safe and terminating.
	if len(questions) > 0 {
		q := firstQuestion(questions)
		return Move{
			Kind:         MoveAnswer,
			ConstraintID: q.Rewrite.ConstraintID,
		}, true
	}

	// No open question: take a verified repair, scanning defects in classify order.
	for _, d := range defects {
		if d.Kind != defect.KindContradiction {
			continue
		}
		id := repair.IdentityOf(d)
		menu := menus[id]
		if len(menu) == 0 {
			continue
		}
		r := menu[0]
		return Move{
			Kind:               MoveRepair,
			DefectID:           id,
			RepairKind:         r.Kind,
			TargetConstraintID: r.TargetConstraintID,
			ScopedWhen:         cloneCond(r.ScopedWhen),
		}, true
	}

	// Defects remain but nothing can act on them → decline → stuck.
	return Move{}, false
}

// firstQuestion returns the Probe-order-stable first question. Probe already orders
// questions deterministically (first-seen new-defect identity); we additionally
// pin a total order on ConstraintID so the gold pick is independent of any future
// Probe ordering nuance.
func firstQuestion(questions []interpret.Question) interpret.Question {
	out := append([]interpret.Question(nil), questions...)
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Rewrite.ConstraintID < out[j].Rewrite.ConstraintID
	})
	return out[0]
}

// cloneCond returns a fresh copy of an optional condition so the Move never aliases
// the menu member's ScopedWhen pointee.
func cloneCond(c *dsl.Condition) *dsl.Condition {
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}
