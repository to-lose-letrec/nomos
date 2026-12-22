// Package repair derives the VERIFIED repair menu for a contradiction defect.
//
// The idea: when two requirements
// contradict, the UNSAT core names EXACTLY the conflicting constraints, so the
// principled structural repairs are derivable — not vibes — and each can be
// PROVEN to resolve the conflict before it is offered. Verification is the same
// lower -> solve -> classify the detector uses: sound by construction, $0, no
// model.
//
// It enumerates two structural moves per conflicting constraint:
//
//   - retract — remove the constraint from its paragraph (drop the requirement).
//     UNIVERSAL: applies to any contradiction shape.
//   - weaken_modal — obligation/prohibition -> permission (RFC 2119 MAY), which
//     is inert for contradiction. Applies only to the modal-opposition case.
//
// The load-bearing invariant: a candidate is offered ONLY IF, after applying it
// and re-lower -> re-solve, the post-transform solve left NOTHING undecided
// (solve.Result.AllDecided), the target defect D is GONE, and NO new defect was
// introduced (new-set identities subset of old-set identities minus D). A
// candidate that cannot be verified on an AllDecided solve is dropped — the menu
// never contains an unverified repair. If z3 is unavailable, or the ORIGINAL
// document does not solve AllDecided, Enumerate returns nil: there is no decided
// baseline to verify against.
//
// scope_antecedent and gap repairs are deferred (they need prose-level semantics
// the structural layer lacks); the model-prose-drafting layer sits on top and is
// currently out of scope.
package repair

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// Kind names a structural repair move. scope_antecedent is deferred.
type Kind string

const (
	// KindRetract removes the conflicting constraint from its paragraph.
	KindRetract Kind = "retract"
	// KindWeakenModal turns an obligation/prohibition into a permission (MAY),
	// which is inert for contradiction. N/A for permission/mutual_exclusion/
	// timing/domain constraints.
	KindWeakenModal Kind = "weaken_modal"
	// KindScopeAntecedent NARROWS the UNCONDITIONAL side of an
	// unconditional-vs-conditional 2-party contradiction by adding a When = ¬C
	// (the op-flipped condition of the conditional side), so the two rules no
	// longer co-apply. It is the ONLY structurally-derivable scope: ¬C is
	// mechanically the other side's negated condition, not a guess. Offered ONLY
	// for the clean unconditional-vs-conditional split (see Enumerate's gates),
	// and only when ¬C is LOCALLY SATISFIABLE in the candidate (the scoped rule
	// can still fire — not a dead/neutered rule). Carries the new When in
	// Repair.ScopedWhen.
	KindScopeAntecedent Kind = "scope_antecedent"
)

// Repair is one VERIFIED structural move that resolves a contradiction. Only
// verified repairs are returned by Enumerate, so Verified is always true in the
// returned slice. ParagraphHash/StartLine/EndLine locate the edited paragraph in
// the source so a report can cite it; the prose realization of the change is the
// deferred model layer — this returns the structural change plus the human-readable
// Description.
type Repair struct {
	Kind               Kind
	TargetConstraintID string
	ParagraphHash      string
	StartLine, EndLine int
	Description        string
	Verified           bool
	// ScopedWhen is the structural payload of a KindScopeAntecedent repair: the
	// FRESH When condition (¬C, the conditional side's op-flipped condition) the
	// repair sets on the unconditional TargetConstraintID. nil for every other
	// kind (retract/weaken_modal carry no structural payload). A programmatic
	// consumer recovers the exact edit from this field, not by parsing
	// Description.
	ScopedWhen *dsl.Condition
}

// Enumerate returns the VERIFIED repair menu for ONE contradiction defect d in
// doc, using the z3 binary at the given path (empty means the default PATH
// lookup, like solve.Options.Binary).
//
// It is pure and deterministic given (doc, d, z3). A non-contradiction defect
// yields nil. z3 unavailable, or the ORIGINAL doc's solve not AllDecided, also
// yields nil — there is no decided baseline to verify a repair against, and an
// unverified repair must NEVER be offered.
func Enumerate(doc dsl.Document, d defect.Defect, z3 string) []Repair {
	if d.Kind != defect.KindContradiction {
		return nil
	}

	// The decided baseline. Lower+solve+classify the ORIGINAL doc once. If the
	// original solve is not AllDecided we cannot verify anything against it (a
	// repair "resolves D and adds nothing" is only meaningful relative to a
	// fully-decided before-state), so refuse the whole menu.
	oldResult, ok := solveDecided(doc, z3)
	if !ok {
		return nil
	}
	oldScript := lower.Lower(doc.Paragraphs)
	oldDefects := defect.Classify(doc, oldResult, oldScript)

	dID := identityOf(d)
	// The set of identities the original doc legitimately carries, MINUS D. A
	// verified repair's post-transform defect set must be a subset of this (D
	// gone, no NEW defect; an UNRELATED contradiction E that already existed may
	// remain).
	allowed := map[string]bool{}
	for _, od := range oldDefects {
		id := identityOf(od)
		if id == dID {
			continue
		}
		allowed[id] = true
	}

	// Resolve the conflicting constraints named by the defect, in document order,
	// so the menu is deterministic.
	conflicting := resolveConstraints(doc, d.ConstraintIDs)

	var repairs []Repair
	for _, rc := range conflicting {
		// retract is UNIVERSAL — always a candidate.
		if r, ok := verify(doc, retract(doc, rc.constraintID), KindRetract, rc, dID, allowed, z3); ok {
			repairs = append(repairs, r)
		}
		// weaken_modal applies only to a modal constraint (obligation/prohibition).
		if rc.constraint.Kind == dsl.KindObligation || rc.constraint.Kind == dsl.KindProhibition {
			if r, ok := verify(doc, weakenModal(doc, rc.constraintID), KindWeakenModal, rc, dID, allowed, z3); ok {
				repairs = append(repairs, r)
			}
		}
	}

	// scope_antecedent is offered ONCE per defect (not per conflicting
	// constraint): it operates on the RESOLVED PAIR and narrows the unconditional
	// side, so it is keyed off the pair, not a single rc. The structural gates and
	// the positive-satisfiability gate live in enumerateScope.
	if r, ok := enumerateScope(doc, conflicting, dID, allowed, z3); ok {
		repairs = append(repairs, r)
	}
	return repairs
}

// Apply materialises a CHOSEN, ALREADY-VERIFIED repair r against doc and returns
// the rewritten document. It dispatches on r.Kind to the SAME pure deep-copy
// transforms Enumerate verified — retract / weakenModal / scopeAntecedent — so an
// applied repair reproduces exactly the candidate the verifier proved D-gone on.
//
// It is the apply primitive the agent-loop and the /apply transport drive.
// r MUST come from Enumerate (it carries Enumerate's verified
// ScopedWhen, never client bytes — the /apply path re-derives the menu and matches
// r by value before calling Apply, so Apply never constructs a Repair from
// untrusted input). Apply itself does NOT re-verify; verification is Enumerate's
// job and the caller's match-by-value gate.
//
// Guards, mirroring interpret.ApplyRewrite's
// clone-on-no-op discipline so the input is NEVER aliased or mutated and a
// malformed repair fails loudly rather than silently:
//   - KindScopeAntecedent with a nil ScopedWhen → an unchanged DEEP COPY + error
//     (no nil-deref: scopeAntecedent would dereference *r.ScopedWhen).
//   - an unknown or zero Kind → an unchanged DEEP COPY + error (never silently
//     apply a default transform, never alias doc).
//
// retract and weakenModal carry no structural payload, so a nil ScopedWhen is
// fine there; only KindScopeAntecedent reads it.
func Apply(doc dsl.Document, r Repair) (dsl.Document, error) {
	switch r.Kind {
	case KindRetract:
		return retract(doc, r.TargetConstraintID), nil
	case KindWeakenModal:
		return weakenModal(doc, r.TargetConstraintID), nil
	case KindScopeAntecedent:
		if r.ScopedWhen == nil {
			return cloneDocument(doc), fmt.Errorf("repair.Apply: scope_antecedent repair on %q has nil ScopedWhen", r.TargetConstraintID)
		}
		return scopeAntecedent(doc, r.TargetConstraintID, *r.ScopedWhen), nil
	default:
		return cloneDocument(doc), fmt.Errorf("repair.Apply: unknown repair kind %q", r.Kind)
	}
}

// cloneDocument returns a deep copy of doc with every paragraph's Constraints
// slice reallocated, mutating nothing. Apply uses it on its error paths so the
// returned document never aliases the caller's input even when no transform runs —
// the same no-op clone interpret.ApplyRewrite returns on an unknown rewrite.
func cloneDocument(doc dsl.Document) dsl.Document {
	out := doc
	out.Paragraphs = make([]dsl.Paragraph, len(doc.Paragraphs))
	for pi, p := range doc.Paragraphs {
		np := p
		np.Constraints = cloneConstraints(p.Constraints)
		out.Paragraphs[pi] = np
	}
	return out
}

// IdentityOf renders a defect's identity as (Kind, sorted ParagraphHash set) — the
// SAME key the verifier's D-gone test, the scorer, and interpret use to match a
// defect across re-solves. It is exported so the agent-loop's /apply path can cite a
// defect by a stable defect_id and re-locate it after a re-check: a move names the defect by this identity, the server re-runs
// check, and finds the defect whose IdentityOf equals the cited id.
func IdentityOf(d defect.Defect) string {
	return identityOf(d)
}

// enumerateScope offers the scope_antecedent repair for the clean
// unconditional-vs-conditional 2-party contradiction, or reports ok == false.
//
// Structural gates — ALL must hold:
//   - EXACTLY 2 conflicting constraints (n-party deferred).
//   - EXACTLY ONE has When == nil and the OTHER a non-nil When (the clean split;
//     both-unconditional and both-conditional deferred).
//   - the conditional side's When.Op is a recognised enum op (a non-enum op
//     negates to itself → ¬C == C → a vacuous no-op scope, rejected up front
//     rather than relying on the verify gate).
//   - the two conflict on the SAME canonical act (same actor|antonym-folded
//     action key — the same Bool the lowering collides them on).
//
// The narrowing: scope the UNCONDITIONAL side to ¬C = dsl.NegateOp(C). This works
// in BOTH orientations (the unconditional side may be the obligation or the
// prohibition; either way it gains the When and the two no longer co-apply).
//
// Then TWO independent gates, both required:
//   - POSITIVE SATISFIABILITY (highest-risk): ¬C must be LOCALLY
//     SATISFIABLE in the candidate document, or the scoped rule is dead/vacuous
//     (never fires) — verify alone cannot see this. satisfiable solves the
//     candidate with ¬C asserted and requires SAT on an AllDecided solve.
//   - verify (unchanged): the candidate's defect set is D-gone and introduces no
//     new defect, on an AllDecided solve.
func enumerateScope(doc dsl.Document, conflicting []resolved, dID string, allowed map[string]bool, z3 string) (Repair, bool) {
	if len(conflicting) != 2 {
		return Repair{}, false // only the 2-party split is structurally derivable
	}

	// Identify the unconditional side and the conditional side; require EXACTLY
	// one of each (the clean split).
	var uncond, condRC resolved
	nilCount := 0
	for _, rc := range conflicting {
		if rc.constraint.When == nil {
			uncond = rc
			nilCount++
		} else {
			condRC = rc
		}
	}
	if nilCount != 1 {
		return Repair{}, false // both-unconditional or both-conditional → no scope
	}

	c := condRC.constraint.When
	if dsl.NegateOp(c.Op) == c.Op {
		return Repair{}, false // non-enum op: ¬C == C, a vacuous no-op
	}

	// Same canonical act: the unconditional and conditional sides must collide on
	// the SAME act Bool (actor + antonym-folded action), or there is no shared
	// rule to narrow apart.
	if canonicalAct(uncond.constraint) != canonicalAct(condRC.constraint) {
		return Repair{}, false
	}

	negC := dsl.Condition{Variable: c.Variable, Op: dsl.NegateOp(c.Op), Value: c.Value}

	// POSITIVE SATISFIABILITY GATE. ¬C must be locally satisfiable in the
	// candidate, or the scoped rule is a dead rule that vacuously passes verify.
	candidate := scopeAntecedent(doc, uncond.constraintID, negC)
	if !satisfiable(candidate, negC, z3) {
		return Repair{}, false
	}

	// verify (unchanged gate): D gone, no new defect, AllDecided.
	r, ok := verify(doc, candidate, KindScopeAntecedent, uncond, dID, allowed, z3)
	if !ok {
		return Repair{}, false
	}
	r.ScopedWhen = &negC
	r.Description = describeScope(uncond, condRC, negC)
	return r, true
}

// canonicalAct returns the act-collision key the lowering keys two constraints on
// (actor surface-canon + antonym/synonym-folded action representative). Two
// constraints with the same key target the SAME act Bool — the basis of the
// modal-opposition contradiction. It mirrors lower.ensureBoolAct's key exactly so
// the repair's same-act gate agrees with the detector's collision.
func canonicalAct(c dsl.Constraint) string {
	rep, _ := dsl.ResolveAntonym(dsl.CanonicalizeAction(c.Action))
	return dsl.CanonicalizeActor(c.Actor) + "|" + rep
}

// satisfiable reports whether cond is SATISFIABLE within the full candidate
// document: it lowers the candidate with cond asserted unconditionally
// (lower.SatProbe) and requires the solve to be AllDecided AND SAT. A solve that
// is not AllDecided (z3 absent / under-decided) is treated as NOT satisfiable —
// the conservative posture: a scope that cannot be PROVEN to leave its ¬C
// reachable is not offered. This is the positive-satisfiability gate's engine.
func satisfiable(candidate dsl.Document, cond dsl.Condition, z3 string) bool {
	script := lower.SatProbe(candidate.Paragraphs, cond)
	result, err := solve.Check(context.Background(), script, solve.Options{Binary: z3})
	if err != nil || !result.AllDecided {
		return false
	}
	return result.Status == solve.StatusSat
}

// resolved pairs a conflicting constraint ID with the constraint and the
// paragraph that owns it, resolved against the document.
type resolved struct {
	constraintID string
	constraint   dsl.Constraint
	paragraph    dsl.Paragraph
}

// resolveConstraints scans doc for each ID in ids and returns the matching
// constraints with their owning paragraph, preserving document order (the order
// paragraphs/constraints appear in doc), deduped by ID. IDs that do not resolve
// to a constraint are skipped.
func resolveConstraints(doc dsl.Document, ids []string) []resolved {
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var out []resolved
	seen := map[string]bool{}
	for _, p := range doc.Paragraphs {
		for _, c := range p.Constraints {
			if !want[c.ID] || seen[c.ID] {
				continue
			}
			seen[c.ID] = true
			out = append(out, resolved{constraintID: c.ID, constraint: c, paragraph: p})
		}
	}
	return out
}

// retract returns a DEEP COPY of doc with the constraint of the given ID removed
// from its paragraph. Pure: doc is not mutated.
func retract(doc dsl.Document, constraintID string) dsl.Document {
	return transform(doc, constraintID, func(cs []dsl.Constraint, i int) []dsl.Constraint {
		out := make([]dsl.Constraint, 0, len(cs)-1)
		out = append(out, cs[:i]...)
		out = append(out, cs[i+1:]...)
		return out
	})
}

// weakenModal returns a DEEP COPY of doc with the constraint of the given ID's
// Kind set to permission. The caller restricts this to obligation/prohibition
// constraints; this function changes only the Kind. Pure: doc is not mutated.
func weakenModal(doc dsl.Document, constraintID string) dsl.Document {
	return transform(doc, constraintID, func(cs []dsl.Constraint, i int) []dsl.Constraint {
		out := cloneConstraints(cs)
		out[i].Kind = dsl.KindPermission
		return out
	})
}

// scopeAntecedent returns a DEEP COPY of doc with the constraint of the given ID
// scoped to newWhen: out[i].When is set to a FRESH *dsl.Condition (a copy of
// *newWhen), never the caller's pointer and never a mutation of any shared
// pointee — cloneConstraints shares the When pointer, so this path must allocate
// its own. The caller restricts this to the UNCONDITIONAL side of a clean
// unconditional-vs-conditional split, passing ¬C (the conditional side's
// op-flipped condition). Pure: doc is not mutated.
func scopeAntecedent(doc dsl.Document, constraintID string, newWhen dsl.Condition) dsl.Document {
	return transform(doc, constraintID, func(cs []dsl.Constraint, i int) []dsl.Constraint {
		out := cloneConstraints(cs)
		fresh := newWhen // copy the value …
		out[i].When = &fresh
		return out
	})
}

// transform deep-copies doc and rewrites the Constraints slice of the paragraph
// owning constraintID via edit(constraints, index). Every paragraph is copied
// (Constraints slices reallocated) so the original doc and its constraint slices
// are never aliased or mutated. A constraintID that does not resolve yields an
// unchanged deep copy.
func transform(doc dsl.Document, constraintID string, edit func([]dsl.Constraint, int) []dsl.Constraint) dsl.Document {
	out := doc
	out.Paragraphs = make([]dsl.Paragraph, len(doc.Paragraphs))
	for pi, p := range doc.Paragraphs {
		np := p
		idx := -1
		for ci, c := range p.Constraints {
			if c.ID == constraintID {
				idx = ci
				break
			}
		}
		if idx >= 0 {
			np.Constraints = edit(p.Constraints, idx)
		} else {
			np.Constraints = cloneConstraints(p.Constraints)
		}
		out.Paragraphs[pi] = np
	}
	return out
}

// cloneConstraints returns a fresh slice with a shallow copy of each constraint.
// The pointer fields (When, Timing, Bound) and Excludes slice are intentionally
// shared: the transforms only remove a constraint or change its Kind, never
// mutate those sub-objects, so sharing is safe and keeps the copy cheap.
func cloneConstraints(cs []dsl.Constraint) []dsl.Constraint {
	out := make([]dsl.Constraint, len(cs))
	copy(out, cs)
	return out
}

// verify is the load-bearing gate. It lowers the candidate doc, solves it, and
// offers the repair ONLY IF the solve is AllDecided, the target defect identity
// dID is GONE from the post-transform defect set, and every remaining defect's
// identity is in allowed (no NEW defect). A candidate that fails any clause is
// dropped (ok == false). The returned Repair carries Verified = true.
func verify(doc dsl.Document, candidate dsl.Document, kind Kind, rc resolved, dID string, allowed map[string]bool, z3 string) (Repair, bool) {
	result, ok := solveDecided(candidate, z3)
	if !ok {
		return Repair{}, false // cannot verify on an under-decided solve
	}
	script := lower.Lower(candidate.Paragraphs)
	newDefects := defect.Classify(candidate, result, script)

	for _, nd := range newDefects {
		id := identityOf(nd)
		if id == dID {
			return Repair{}, false // D still present — not resolved
		}
		if !allowed[id] {
			return Repair{}, false // a NEW defect was introduced
		}
	}

	return Repair{
		Kind:               kind,
		TargetConstraintID: rc.constraintID,
		ParagraphHash:      rc.paragraph.Hash,
		StartLine:          rc.paragraph.StartLine,
		EndLine:            rc.paragraph.EndLine,
		Description:        describe(kind, rc),
		Verified:           true,
	}, true
}

// solveDecided lowers paragraphs, runs z3, and reports the result together with
// whether the solve left NOTHING undecided. ok is true ONLY when solve.Check
// returns no error AND result.AllDecided — z3 absent / crashed / under-decided
// all yield ok == false, which the callers treat as "cannot verify".
func solveDecided(doc dsl.Document, z3 string) (solve.Result, bool) {
	script := lower.Lower(doc.Paragraphs)
	result, err := solve.Check(context.Background(), script, solve.Options{Binary: z3})
	if err != nil || !result.AllDecided {
		return solve.Result{}, false
	}
	return result, true
}

// identityOf renders a defect's identity as (Kind, sorted ParagraphHash set) —
// the same identity the scorer/gate use to match a defect across re-solves. Two
// defects with the same kind over the same set of source paragraphs are "the
// same finding" for the verifier's D-gone / no-new test.
func identityOf(d defect.Defect) string {
	hashes := append([]string(nil), d.ParagraphHashes...)
	sort.Strings(hashes)
	return string(d.Kind) + "\x00" + strings.Join(hashes, "\x00")
}

// describe renders a human-actionable description of the repair, quoting the
// constraint's action and citing the paragraph and line span.
func describe(kind Kind, rc resolved) string {
	c := rc.constraint
	modal := string(c.Kind)
	act := c.Action
	if act == "" {
		act = c.ID
	}
	lines := lineSpan(rc.paragraph)
	switch kind {
	case KindRetract:
		return fmt.Sprintf(
			"Retract the %s %q (paragraph %s) — verified to resolve the conflict.",
			modal, act, lines,
		)
	case KindWeakenModal:
		return fmt.Sprintf(
			"Weaken the %s %q (paragraph %s) to a permission (MAY) — verified to resolve the conflict.",
			modal, act, lines,
		)
	default:
		return fmt.Sprintf("Apply %s to %q (paragraph %s).", kind, act, lines)
	}
}

// describeScope renders the scope_antecedent action. It quotes the UNCONDITIONAL
// side's VERBATIM actor/action and the rendered ¬C, and cites the conditional
// side's paragraph as the rule the narrowing separates it from. The verbatim
// prose is used even when the act collision was found via the antonym fold:
// the canonical key drove detection,
// but the human-facing text never shows the folded representative.
func describeScope(uncond, condRC resolved, negC dsl.Condition) string {
	uc := uncond.constraint
	cc := condRC.constraint
	act := uc.Action
	if act == "" {
		act = uc.ID
	}
	actor := uc.Actor
	if actor == "" {
		actor = "the actor"
	}
	return fmt.Sprintf(
		"Narrow the %s %q by %q (paragraph %s) to apply only when %s, so it no longer co-applies with the %s %q at %s (paragraph %s) — verified to resolve the conflict, and ¬-condition confirmed satisfiable (the narrowed rule still fires).",
		uc.Kind, act, actor, lineSpan(uncond.paragraph),
		renderCondition(negC),
		cc.Kind, condActDescr(cc), renderCondition(*cc.When),
		lineSpan(condRC.paragraph),
	)
}

// condActDescr renders the conditional side's action (or its ID when the action
// is empty), for the describeScope citation.
func condActDescr(c dsl.Constraint) string {
	if c.Action != "" {
		return c.Action
	}
	return c.ID
}

// renderCondition renders a flat condition as "<variable> <op> <value>" for human
// description text (e.g. "role != admin").
func renderCondition(c dsl.Condition) string {
	return fmt.Sprintf("%s %s %s", c.Variable, c.Op, c.Value)
}

// lineSpan renders a paragraph's source line span as "L" or "L-M".
func lineSpan(p dsl.Paragraph) string {
	if p.StartLine == p.EndLine {
		return fmt.Sprintf("line %d", p.StartLine)
	}
	return fmt.Sprintf("lines %d-%d", p.StartLine, p.EndLine)
}
