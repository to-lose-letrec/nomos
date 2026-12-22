// Package loop is the agent-drivable convergence spine: submit → verdicts/menus/prompts → apply/answer
// → re-check → certified. It is PURE ORCHESTRATION of the existing verified
// primitives — internal/check (lower→solve→classify), internal/repair (the
// VERIFIED repair menu via Enumerate + the Apply transforms), internal/interpret
// (the only-if questions + ApplyRewrite), internal/defect (the identity) — and
// adds NO new analysis. Nothing here imports the CLI/transport layer; check,
// repair, interpret, and defect do not import loop, so there is no cycle.
//
// THE THESIS the loop proves: a messy spec converges to certified-sound in N
// rounds, every step carrying its proof. Each applied repair was VERIFIED by
// repair.Enumerate BEFORE it was offered, and every round re-checks through the
// SAME production gate, so `certified` is a real 0-defect, fully-decided solve —
// never laundered.
//
// The three load-bearing soundness/termination properties:
//
//   - [LOAD-BEARING] `certified` ⇔ defects == ∅ AND AllDecided. The
//     per-round solve goes through a solveDecided-equivalent gate (mirroring
//     repair.Enumerate); a z3-absent / Unknown solve yields zero contradictions
//     but is NOT decided, so it can NEVER be certified. A round on an
//     under-decided solve with no move is `stuck`, never `certified`. REFINEMENT:
//     a 0-defect decided solve with OPEN
//     intent questions does not certify until the picker is consulted — it MAY
//     answer one (revealing more, e.g. the ssh near-miss) or DECLINE, in which
//     case the doc certifies with the unadjudicated questions on the record.
//     Questions are optional intent, so a declining picker certifies EXACTLY as
//     before; only the answer-everything GoldPicker drives the reveal arc.
//   - [LOAD-BEARING] Question termination is the FLIPPABLE-CONSTRAINT count:
//     each constraint is answered AT MOST ONCE (the `seen` set keys on
//     ConstraintID), and answering it sets only_if → it is permanently
//     non-flippable, so the flippable set only ever SHRINKS. Combined budget
//     maxRounds ≥ |D₀| + |flippable₀|; hitting maxRounds signals a bug, not an
//     undersized cap.
//   - [termination] A verified repair's post-transform defect set is a STRICT
//     SUBSET of the pre-transform set (Enumerate's invariant: post ⊆ base − D, the
//     transforms only WEAKEN), so the repair arm strictly shrinks the defect
//     lattice → ≤ |defects| repair rounds.
package loop

import (
	"context"
	"errors"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interpret"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/repair"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// MoveKind discriminates the two move shapes the picker may choose.
type MoveKind string

const (
	// MoveRepair applies a VERIFIED structural repair to a contradiction defect.
	// The loop re-derives the menu via repair.Enumerate and applies the member
	// matching DefectID + RepairKind + TargetConstraintID + ScopedWhen by value —
	// it NEVER constructs a Repair from the move's raw fields.
	MoveRepair MoveKind = "repair"
	// MoveAnswer answers an only-if interpretation question: set only_if on the
	// cited (flippable) constraint via interpret.ApplyRewrite. Answering a
	// non-flippable / non-existent constraint is an ERROR, never
	// a silent no-op.
	MoveAnswer MoveKind = "answer"
)

// Move is one step the picker chooses. For MoveRepair, DefectID identifies the
// defect to repair (repair.IdentityOf) and RepairKind/TargetConstraintID/ScopedWhen
// identify which verified menu member to apply (matched BY VALUE against
// repair.Enumerate's re-derived menu). For MoveAnswer, ConstraintID names the
// flippable constraint to set only_if on.
type Move struct {
	Kind MoveKind

	// Repair-move fields.
	DefectID           string
	RepairKind         repair.Kind
	TargetConstraintID string
	ScopedWhen         *dsl.Condition

	// Answer-move field.
	ConstraintID string
}

// Picker chooses the next move given the current document, its defects, the
// per-defect verified repair menus (keyed by defect identity, repair.IdentityOf),
// and the open interpretation questions. It returns (move, true) to act or
// (_, false) to decline — a decline with defects still present is `stuck`. The
// loop is agnostic to WHO picks: the deterministic gold picker here, or a real
// agent over MCP.
type Picker interface {
	Pick(doc dsl.Document, defects []defect.Defect, menus map[string][]repair.Repair, questions []interpret.Question) (Move, bool)
}

// Status is the terminal disposition of a Converge run.
type Status string

const (
	// StatusCertified: a round reached 0 defects on a fully-decided solve, with
	// either no open questions or a picker that declined to adjudicate them (the
	// latter carried on Convergence.FinalQuestions).
	StatusCertified Status = "certified"
	// StatusStuck: the picker declined while defects remain, OR proposed an invalid
	// move (no matching verified repair / already-answered / non-flippable / a stray
	// repair-move at 0 defects), OR no progress was available (every remaining
	// defect's menu is empty AND no flippable question remains, OR the per-round
	// solve is under-decided so no verified menu exists). A 0-defect decided solve on
	// which the picker declines is CERTIFIED, not stuck (the questions are optional).
	StatusStuck Status = "stuck"
	// StatusMaxRounds: the round budget was exhausted before certifying. With a
	// correctly sized budget (≥ |D₀| + |flippable₀|) this signals a bug.
	StatusMaxRounds Status = "max_rounds"
)

// Step records one applied move and its before/after proof. RepairVerified is true
// IFF the move was a MoveRepair whose applied repair was re-derived from
// repair.Enumerate AND carried Verified == true (every Enumerate member does). The
// demo asserts, per step, RepairVerified AND AfterDefectCount < BeforeDefectCount
// for repair moves (the strict-subset shrink).
type Step struct {
	Move              Move
	BeforeDefectCount int
	AfterDefectCount  int
	RepairVerified    bool
	// AfterIdentities is the defect-identity set after the move, captured so a
	// caller (the demo) can assert the strict-subset property — post ⊂ pre — not
	// merely a count decrease.
	BeforeIdentities []string
	AfterIdentities  []string
}

// Convergence is the full record of a Converge run: the terminal Status, the
// number of rounds taken (each round = one applied move; the certifying check
// itself is not a round), the ordered Steps with their proofs, and the final
// defect set (empty on certified).
type Convergence struct {
	Status       Status
	Rounds       int
	Steps        []Step
	FinalDefects []defect.Defect
	// FinalAllDecided is the AllDecided verdict of the FINAL solve. certified
	// requires it true (with FinalDefects empty); it is surfaced so the demo can
	// assert `certified AND AllDecided`, not merely len(defects)==0.
	FinalAllDecided bool
	// FinalQuestions are the open intent questions on a CERTIFIED doc that the
	// picker DECLINED to adjudicate (questions are optional intent — a contradiction-
	// free doc is certified whether or not its near-miss questions are answered). It
	// is non-empty ONLY on the decline-at-0-defects path: an answer-everything picker
	// (GoldPicker) drives every question to its reveal, so it certifies with
	// FinalQuestions == nil. The "certified-sound, K open intent questions" state,
	// rendered as a first-class field, never an out-of-band count.
	FinalQuestions []interpret.Question
}

// Converge drives the document to certified-sound, picking one move per round via
// picker, re-checking through the production gate each round. z3 is the solver
// binary path (empty = the default `z3` lookup, like solve.Options.Binary).
// maxRounds bounds the loop; pass ≥ |D₀| + |flippable₀| so
// hitting it is a bug signal.
//
// Each round:
//  1. solveDecided the current doc → (result, decided); classify → defects; probe
//     → questions. If the solve is NOT decided, the round cannot certify:
//     it proceeds to pick a move, and if none is available it is `stuck` (never
//     `certified` on an under-decided solve).
//  2. [certified gate] defects == ∅ AND decided AND no open question →
//     StatusCertified, stop. With open questions, fall through to the picker (it
//     answers → continue, or declines → certify with FinalQuestions set).
//  3. Build the per-defect verified menus (repair.Enumerate per contradiction) and
//     ask the picker. No move while defects remain → StatusStuck.
//  4. Apply the move (repair.Apply for a re-derived+matched verified repair, or
//     interpret.ApplyRewrite for an answer), record the Step, advance.
//
// The answer arm enforces the once-per-constraint bound itself (the `seen` set):
// a constraint may be answered at most once, so answers ≤ |flippable₀| and the
// loop cannot livelock re-answering. The picker decides answer-vs-repair; the loop
// owns the bounds.
func Converge(ctx context.Context, doc dsl.Document, picker Picker, z3 string, maxRounds int) (Convergence, error) {
	conv := Convergence{Status: StatusMaxRounds}
	answered := map[string]bool{} // ConstraintID → answered (the once-per bound)

	for round := 0; round < maxRounds; round++ {
		result, decided := solveDecided(ctx, doc, z3)
		defects := classify(doc, result)
		questions := interpret.Probe(ctx, doc, z3)

		// [LOAD-BEARING] The IMMEDIATE certified path: no defects AND a
		// fully-decided solve AND no open questions. A z3-absent / under-decided solve
		// yields zero contradictions but `decided` is false, so it can never certify.
		// With open intent questions we do NOT certify here — the round falls through
		// to the picker, which MAY answer one (revealing more) or decline (the decline
		// branch below then certifies, since questions are optional intent). A
		// declining picker on a 0-defect doc behaves EXACTLY as before this refinement
		// (it certifies via that branch, one solve later, with the questions recorded).
		if len(defects) == 0 && decided && len(questions) == 0 {
			conv.Status = StatusCertified
			conv.FinalDefects = nil
			conv.FinalAllDecided = true
			return conv, nil
		}

		// Build the verified repair menus for every contradiction defect, keyed by
		// defect identity. An under-decided solve yields nil menus (Enumerate
		// refuses without a decided baseline) — the picker then has no repair to
		// offer and, absent a flippable question, the run is stuck.
		menus := buildMenus(doc, defects, z3)

		move, ok := picker.Pick(doc, defects, menus, questions)
		if !ok {
			// Picker declined. Dispatch on the solve state:
			//   - defects remain (or under-decided) → no progress available → stuck.
			//   - 0 defects on a fully-decided solve → the doc IS certified-sound
			//     (defects==∅ AND AllDecided); the open questions are optional
			//     intent the picker chose not to adjudicate, carried on the record.
			//     Gated on `decided` EXPLICITLY so an under-decided 0-defect solve
			//     can never falsely certify on decline.
			if len(defects) == 0 && decided {
				conv.Status = StatusCertified
				conv.FinalDefects = nil
				conv.FinalAllDecided = true
				conv.FinalQuestions = questions
				return conv, nil
			}
			conv.Status = StatusStuck
			conv.FinalDefects = defects
			conv.FinalAllDecided = decided
			return conv, nil
		}

		before := defects
		beforeIDs := identitySet(before)

		newDoc, verified, err := apply(doc, move, menus, answered)
		if err != nil {
			// An invalid move (no matching verified repair, an already-answered /
			// non-flippable constraint, a stray repair-move at 0 defects) is honest
			// NON-PROGRESS, not a pipeline failure: the picker proposed something the
			// loop's soundness gate rejected. Report it as `stuck`, never a crash —
			// the GoldPicker never trips this (it only returns valid moves), but an
			// arbitrary picker must not be able to abort Converge. A genuine pipeline
			// error (solver crash mid-apply) still propagates.
			var me *MoveError
			if errors.As(err, &me) {
				conv.Status = StatusStuck
				conv.FinalDefects = defects
				conv.FinalAllDecided = decided
				return conv, nil
			}
			return conv, err
		}
		doc = newDoc

		// Re-classify after the move to record the step's after-count. This is the
		// SAME solve the next round opens with conceptually; computing it here lets
		// the Step carry the before/after proof without coupling rounds.
		afterResult, _ := solveDecided(ctx, doc, z3)
		after := classify(doc, afterResult)

		conv.Steps = append(conv.Steps, Step{
			Move:              move,
			BeforeDefectCount: len(before),
			AfterDefectCount:  len(after),
			RepairVerified:    verified,
			BeforeIdentities:  beforeIDs,
			AfterIdentities:   identitySet(after),
		})
		conv.Rounds++
	}

	// Budget exhausted. Surface the final state so a caller sees what remained.
	result, decided := solveDecided(ctx, doc, z3)
	conv.FinalDefects = classify(doc, result)
	conv.FinalAllDecided = decided && len(conv.FinalDefects) == 0
	conv.Status = StatusMaxRounds
	return conv, nil
}

// apply materialises a move and reports whether it applied a VERIFIED repair.
//
//   - MoveRepair: locate the move's defect menu by DefectID, find the member
//     matching RepairKind + TargetConstraintID + ScopedWhen BY VALUE, and
//     repair.Apply ONLY that verified member. No matching
//     verified member → error. The applied ScopedWhen is Enumerate's, never the
//     move's raw bytes — apply never constructs a Repair from the move.
//   - MoveAnswer: the constraint must be flippable and not already answered
//
// . interpret.ApplyRewrite sets only_if; a non-flippable /
//
//	already-answered / non-existent constraint is an ERROR, not a silent no-op.
func apply(doc dsl.Document, move Move, menus map[string][]repair.Repair, answered map[string]bool) (dsl.Document, bool, error) {
	switch move.Kind {
	case MoveRepair:
		r, ok := matchVerifiedRepair(menus[move.DefectID], move)
		if !ok {
			return doc, false, &MoveError{Reason: "no verified repair matches the move (kind/target/scoped_when) for the cited defect"}
		}
		out, err := repair.Apply(doc, r)
		if err != nil {
			return doc, false, err
		}
		return out, true, nil
	case MoveAnswer:
		if answered[move.ConstraintID] {
			return doc, false, &MoveError{Reason: "constraint already answered (each flippable constraint is answered at most once)"}
		}
		if !flippableConstraint(doc, move.ConstraintID) {
			return doc, false, &MoveError{Reason: "answer move cites a non-flippable or non-existent constraint"}
		}
		answered[move.ConstraintID] = true
		return interpret.ApplyRewrite(doc, interpret.Rewrite{
			Kind:         interpret.RewriteSetOnlyIf,
			ConstraintID: move.ConstraintID,
		}), false, nil
	default:
		return doc, false, &MoveError{Reason: "unknown move kind"}
	}
}

// ApplyMove is the STATELESS single-move apply the /apply transport drives:
// it re-derives the verified repair menu itself and applies exactly
// one move, returning the rewritten document and whether a VERIFIED repair was
// applied. It shares the loop's re-derive-and-match discipline so the in-process
// loop and the over-the-wire /apply path enforce IDENTICAL soundness.
//
//   - MoveRepair: locate the cited defect in defects by DefectID (repair.IdentityOf),
//     repair.Enumerate to RE-DERIVE its verified menu, match the move BY VALUE, and
//     repair.Apply ONLY that verified member. A move whose DefectID names no
//     contradiction defect, or whose (kind/target/scoped_when) matches no verified
//     member, is a MoveError — never a constructed-from-bytes repair. The applied
//     ScopedWhen is Enumerate's, so a bogus client scoped_when cannot launder an edit.
//   - MoveAnswer: flippable-gated interpret.ApplyRewrite (a non-flippable /
//     non-existent constraint is a MoveError). Statelessly, the once-per bound is the
//     doc itself: an already-answered constraint is no longer flippable, so a repeat
//     answer is rejected by the flippable gate.
//
// defects is the CURRENT classified defect set (the caller's check.Result.Defects)
// over doc; z3 is the solver path. It performs no re-check — the caller re-checks
// the returned document.
func ApplyMove(doc dsl.Document, move Move, defects []defect.Defect, z3 string) (dsl.Document, bool, error) {
	switch move.Kind {
	case MoveRepair:
		menu, ok := menuForDefectID(doc, defects, move.DefectID, z3)
		if !ok {
			return doc, false, &MoveError{Reason: "move cites a defect_id that names no contradiction defect in the current check"}
		}
		r, ok := matchVerifiedRepair(menu, move)
		if !ok {
			return doc, false, &MoveError{Reason: "no verified repair matches the move (kind/target/scoped_when) for the cited defect"}
		}
		out, err := repair.Apply(doc, r)
		if err != nil {
			return doc, false, err
		}
		return out, true, nil
	case MoveAnswer:
		if !flippableConstraint(doc, move.ConstraintID) {
			return doc, false, &MoveError{Reason: "answer move cites a non-flippable or non-existent constraint (already-answered constraints are non-flippable)"}
		}
		return interpret.ApplyRewrite(doc, interpret.Rewrite{
			Kind:         interpret.RewriteSetOnlyIf,
			ConstraintID: move.ConstraintID,
		}), false, nil
	default:
		return doc, false, &MoveError{Reason: "unknown move kind"}
	}
}

// menuForDefectID re-derives the verified repair menu for the contradiction defect
// in defects whose identity equals defectID. ok is false when no contradiction
// defect matches the id (the move cites a stale or non-existent defect).
func menuForDefectID(doc dsl.Document, defects []defect.Defect, defectID, z3 string) ([]repair.Repair, bool) {
	for _, d := range defects {
		if d.Kind != defect.KindContradiction {
			continue
		}
		if repair.IdentityOf(d) != defectID {
			continue
		}
		return repair.Enumerate(doc, d, z3), true
	}
	return nil, false
}

// matchVerifiedRepair finds the menu member matching move's RepairKind +
// TargetConstraintID + ScopedWhen by VALUE. Every menu member is already Verified
// (Enumerate only returns verified repairs); the match is what binds the move to a
// verified candidate, and the RETURNED repair carries Enumerate's ScopedWhen, never
// the move's — so applying it can never launder an arbitrary structural edit.
func matchVerifiedRepair(menu []repair.Repair, move Move) (repair.Repair, bool) {
	for _, r := range menu {
		if r.Kind != move.RepairKind || r.TargetConstraintID != move.TargetConstraintID {
			continue
		}
		if !condEqual(r.ScopedWhen, move.ScopedWhen) {
			continue
		}
		// Defensive: only Verified repairs are applied. Enumerate guarantees this,
		// but the gate is cheap and makes the invariant local.
		if !r.Verified {
			continue
		}
		return r, true
	}
	return repair.Repair{}, false
}

// condEqual reports value-equality of two optional conditions (both nil, or both
// non-nil with equal Variable/Op/Value). Used to match a move's ScopedWhen against
// the menu member's by value.
func condEqual(a, b *dsl.Condition) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Variable == b.Variable && a.Op == b.Op && a.Value == b.Value
}

// flippableConstraint reports whether constraintID resolves in doc to a PLAIN
// conditional obligation/prohibition — the only shape interpret can answer. It
// mirrors interpret.flippable's predicate (OnlyIf==false, When!=nil, Kind ∈
// {obligation, prohibition}); a non-existent ID is not flippable.
func flippableConstraint(doc dsl.Document, constraintID string) bool {
	for _, p := range doc.Paragraphs {
		for _, c := range p.Constraints {
			if c.ID != constraintID {
				continue
			}
			if c.OnlyIf || c.When == nil {
				return false
			}
			return c.Kind == dsl.KindObligation || c.Kind == dsl.KindProhibition
		}
	}
	return false
}

// buildMenus enumerates the verified repair menu for each contradiction defect,
// keyed by defect identity (repair.IdentityOf). Non-contradiction defects and an
// under-decided solve yield no menu (Enumerate returns nil), so the picker sees an
// empty menu for an unrepairable defect.
func buildMenus(doc dsl.Document, defects []defect.Defect, z3 string) map[string][]repair.Repair {
	menus := map[string][]repair.Repair{}
	for _, d := range defects {
		if d.Kind != defect.KindContradiction {
			continue
		}
		menus[repair.IdentityOf(d)] = repair.Enumerate(doc, d, z3)
	}
	return menus
}

// classify runs the standard classifier over a solve result. It is the production
// detection chain (lower→classify); the solve is the caller's solveDecided result.
func classify(doc dsl.Document, result solve.Result) []defect.Defect {
	script := lower.Lower(doc.Paragraphs)
	return defect.Classify(doc, result, script)
}

// solveDecided lowers and solves doc, reporting the result and whether the solve
// left NOTHING undecided (solve.Result.AllDecided). decided is false on any solver
// error (z3 absent / crashed) or an under-decided solve — the certified gate and
// the menu derivation both require decided==true. It mirrors repair.solveDecided.
func solveDecided(ctx context.Context, doc dsl.Document, z3 string) (solve.Result, bool) {
	script := lower.Lower(doc.Paragraphs)
	result, err := solve.Check(ctx, script, solve.Options{Binary: z3})
	if err != nil || !result.AllDecided {
		return result, false
	}
	return result, true
}

// identitySet renders the defect identities of a set, in defect order, for a
// Step's before/after proof. Used by the demo to assert the strict-subset shrink.
func identitySet(defects []defect.Defect) []string {
	out := make([]string, 0, len(defects))
	for _, d := range defects {
		out = append(out, repair.IdentityOf(d))
	}
	return out
}

// MoveError is a move-validation failure: a repair move with no matching verified
// repair, or an answer move citing a non-flippable / already-answered constraint.
// It is a typed error so a transport can map it to a client error (400 / isError)
// distinctly from a pipeline failure.
type MoveError struct{ Reason string }

func (e *MoveError) Error() string { return "loop: invalid move: " + e.Reason }
