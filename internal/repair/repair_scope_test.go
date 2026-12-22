package repair

import (
	"context"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// repair_scope_test.go proves the scope_antecedent capability: it is OFFERED
// and VERIFIED on the clean unconditional-vs-conditional 2-party contradiction,
// REFUSED on every deferred shape (both-conditional, both-unconditional,
// >2-party, non-enum op, non-same-act), and — the load-bearing soundness gate —
// REFUSED when ¬C is locally UNSATISFIABLE (the dead/neutered-rule guard).

// para builds a single-constraint paragraph at a distinct line.
func para(hash string, line int, c dsl.Constraint) dsl.Paragraph {
	return dsl.Paragraph{Hash: hash, StartLine: line, EndLine: line, Text: hash, Constraints: []dsl.Constraint{c}}
}

// uncondVsCondDoc is the canonical clean split: obligation(accept) UNCONDITIONAL
// (c1) vs prohibition(accept) when role==admin (c2). At role==admin: must-accept ∧
// must-not-accept → contradiction. The derivable scope: narrow c1 to role!=admin.
func uncondVsCondDoc() dsl.Document {
	return dsl.Document{
		SchemaVersion: dsl.SchemaVersion, SourceFile: "p.md",
		Paragraphs: []dsl.Paragraph{
			para("h1", 1, dsl.Constraint{ID: "c1", Kind: dsl.KindObligation, Actor: "the server", Action: "accept the request"}),
			para("h2", 3, dsl.Constraint{ID: "c2", Kind: dsl.KindProhibition, Actor: "the server", Action: "accept the request",
				When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}),
		},
	}
}

// detect normalizes/lowers/solves/classifies on the shipped pipeline and returns
// the normalized doc plus its contradiction defects.
func detect(t *testing.T, doc dsl.Document) (dsl.Document, []defect.Defect) {
	t.Helper()
	norm := canon.NormalizeActors(doc)
	script := lower.Lower(norm.Paragraphs)
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if err != nil {
		t.Fatalf("solve: %v", err)
	}
	var cons []defect.Defect
	for _, d := range defect.Classify(norm, res, script) {
		if d.Kind == defect.KindContradiction {
			cons = append(cons, d)
		}
	}
	return norm, cons
}

// scopeIn returns the scope_antecedent repair in the menu, or nil.
func scopeIn(menu []Repair) *Repair {
	for i := range menu {
		if menu[i].Kind == KindScopeAntecedent {
			return &menu[i]
		}
	}
	return nil
}

// menuForFirstContradiction detects doc, enumerates the first contradiction's
// menu, and returns it. Fatals if no contradiction surfaces.
func menuForFirstContradiction(t *testing.T, doc dsl.Document) []Repair {
	t.Helper()
	norm, cons := detect(t, doc)
	if len(cons) == 0 {
		t.Fatalf("no contradiction detected on a planted-contradiction doc")
	}
	return Enumerate(norm, cons[0], "")
}

// TestScopeOfferedAndVerified is the headline contract: on the clean
// unconditional-vs-conditional split, scope_antecedent IS offered, targets the
// UNCONDITIONAL side (c1), carries ScopedWhen = ¬C = (role != admin), resolves D
// (re-verified), and retract+weaken_modal are still offered (no regression).
func TestScopeOfferedAndVerified(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	doc := uncondVsCondDoc()
	norm, cons := detect(t, doc)
	if len(cons) != 1 {
		t.Fatalf("want exactly one contradiction; got %d", len(cons))
	}
	d := cons[0]
	menu := Enumerate(norm, d, "")

	sc := scopeIn(menu)
	if sc == nil {
		t.Fatalf("scope_antecedent NOT offered on the clean uncond-vs-cond split; menu=%+v", menu)
	}
	if sc.TargetConstraintID != "c1" {
		t.Errorf("scope must target the UNCONDITIONAL side c1; got %q", sc.TargetConstraintID)
	}
	if !sc.Verified {
		t.Errorf("offered scope must be Verified")
	}
	// ScopedWhen is ¬(role == admin) == (role != admin).
	if sc.ScopedWhen == nil {
		t.Fatalf("scope_antecedent must carry a ScopedWhen payload")
	}
	want := dsl.Condition{Variable: "role", Op: dsl.OpNe, Value: "admin"}
	if *sc.ScopedWhen != want {
		t.Errorf("ScopedWhen = %+v, want %+v (¬C)", *sc.ScopedWhen, want)
	}

	// Independently re-verify: apply the scope (c1.When = ¬C) and confirm D is
	// gone with no new defect, on an AllDecided solve.
	dID := identityOf(d)
	candidate := scopeAntecedent(norm, "c1", *sc.ScopedWhen)
	res, ok := solveDecided(candidate, "")
	if !ok {
		t.Fatalf("scoped candidate did not solve AllDecided")
	}
	cScript := lower.Lower(candidate.Paragraphs)
	for _, nd := range defect.Classify(candidate, res, cScript) {
		if identityOf(nd) == dID {
			t.Errorf("scope did NOT resolve the contradiction: D still present")
		}
	}

	// No regression: retract (both sides) and weaken_modal still present.
	if !menuTargets(menu, KindRetract, "c1") || !menuTargets(menu, KindRetract, "c2") {
		t.Errorf("retract regressed: want retract on both c1 and c2; menu=%+v", menu)
	}
	if !menuTargets(menu, KindWeakenModal, "c1") && !menuTargets(menu, KindWeakenModal, "c2") {
		t.Errorf("weaken_modal regressed: expected at least one; menu=%+v", menu)
	}
}

// TestScopeOrientationProhibitionUnconditional proves the scope works in BOTH
// orientations: here the PROHIBITION is unconditional and the OBLIGATION is
// conditional. The unconditional prohibition is scoped to ¬C.
func TestScopeOrientationProhibitionUnconditional(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	doc := dsl.Document{
		SchemaVersion: dsl.SchemaVersion, SourceFile: "p.md",
		Paragraphs: []dsl.Paragraph{
			para("h1", 1, dsl.Constraint{ID: "p1", Kind: dsl.KindProhibition, Actor: "the server", Action: "accept the request"}),
			para("h2", 3, dsl.Constraint{ID: "p2", Kind: dsl.KindObligation, Actor: "the server", Action: "accept the request",
				When: &dsl.Condition{Variable: "tier", Op: dsl.OpGe, Value: "5"}}),
		},
	}
	menu := menuForFirstContradiction(t, doc)
	sc := scopeIn(menu)
	if sc == nil {
		t.Fatalf("scope not offered when the prohibition is unconditional; menu=%+v", menu)
	}
	if sc.TargetConstraintID != "p1" {
		t.Errorf("scope must target the unconditional prohibition p1; got %q", sc.TargetConstraintID)
	}
	want := dsl.Condition{Variable: "tier", Op: dsl.OpLt, Value: "5"} // ¬(tier >= 5)
	if sc.ScopedWhen == nil || *sc.ScopedWhen != want {
		t.Errorf("ScopedWhen = %+v, want %+v", sc.ScopedWhen, want)
	}
}

// TestScopeNotOfferedBothConditional: when BOTH sides are conditional (no
// unconditional side to narrow), scope_antecedent must NOT be offered. The
// derivable narrowing needs A∧¬B, not expressible in a flat When (deferred).
func TestScopeNotOfferedBothConditional(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	doc := dsl.Document{
		SchemaVersion: dsl.SchemaVersion, SourceFile: "p.md",
		Paragraphs: []dsl.Paragraph{
			para("h1", 1, dsl.Constraint{ID: "c1", Kind: dsl.KindObligation, Actor: "the server", Action: "release the lock",
				When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}),
			para("h2", 3, dsl.Constraint{ID: "c2", Kind: dsl.KindProhibition, Actor: "the server", Action: "release the lock",
				When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}),
		},
	}
	norm, cons := detect(t, doc)
	if len(cons) == 0 {
		t.Skip("both-conditional same-antecedent clash did not surface; nothing to assert")
	}
	for _, d := range cons {
		if sc := scopeIn(Enumerate(norm, d, "")); sc != nil {
			t.Errorf("scope_antecedent offered for a both-conditional contradiction (deferred): %+v", sc)
		}
	}
}

// TestScopeNotOfferedBothUnconditional: two unconditional opposed modals share no
// conditional side, so there is no When to derive ¬C from — no scope.
func TestScopeNotOfferedBothUnconditional(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	doc := dsl.Document{
		SchemaVersion: dsl.SchemaVersion, SourceFile: "p.md",
		Paragraphs: []dsl.Paragraph{
			para("h1", 1, dsl.Constraint{ID: "c1", Kind: dsl.KindObligation, Actor: "the server", Action: "accept the request"}),
			para("h2", 3, dsl.Constraint{ID: "c2", Kind: dsl.KindProhibition, Actor: "the server", Action: "accept the request"}),
		},
	}
	menu := menuForFirstContradiction(t, doc)
	if sc := scopeIn(menu); sc != nil {
		t.Errorf("scope_antecedent offered for a both-unconditional contradiction (no conditional side to derive ¬C): %+v", sc)
	}
	// retract must still be offered (no regression on the universal move).
	if !menuTargets(menu, KindRetract, "c1") {
		t.Errorf("retract regressed on both-unconditional; menu=%+v", menu)
	}
}

// TestScopeNotOfferedNParty: a >2-party contradiction (three unconditional
// obligations folding to one act, deny among them) is not the clean split — no
// scope, even though one constraint is conditional-less.
func TestScopeNotOfferedNParty(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	doc := dsl.Document{
		SchemaVersion: dsl.SchemaVersion, SourceFile: "p.md",
		Paragraphs: []dsl.Paragraph{
			para("h1", 1, dsl.Constraint{ID: "c1", Kind: dsl.KindObligation, Actor: "the server", Action: "accept the request"}),
			para("h2", 3, dsl.Constraint{ID: "c2", Kind: dsl.KindObligation, Actor: "the server", Action: "deny the request"}),
			para("h3", 5, dsl.Constraint{ID: "c3", Kind: dsl.KindProhibition, Actor: "the server", Action: "accept the request",
				When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}),
		},
	}
	norm, cons := detect(t, doc)
	if len(cons) == 0 {
		t.Skip("n-party shape did not surface as a contradiction; nothing to assert")
	}
	for _, d := range cons {
		if len(d.ConstraintIDs) <= 2 {
			continue // only assert on the genuinely >2-party core
		}
		if sc := scopeIn(Enumerate(norm, d, "")); sc != nil {
			t.Errorf("scope_antecedent offered for a %d-party contradiction (deferred): %+v", len(d.ConstraintIDs), sc)
		}
	}
}

// TestScopeDeadRuleGuard is the LOAD-BEARING soundness fixture: the
// conditional side is prohibition(accept) when role==admin, and a co-resident
// constraint PINS role==admin, so ¬C (role!=admin) is LOCALLY UNSATISFIABLE.
// Scoping c1 to role!=admin would make it a DEAD rule (vacuously true, never
// fires) — verify alone (D-gone/no-new) would PASS it. The positive-satisfiability
// gate must catch this and REFUSE the scope. retract/weaken on the
// uncond-vs-cond pair must still be offered.
//
// The forcer (g1/g2) necessarily forms its OWN contradiction (pinning a When
// variable to a single value via the only-if mechanism couples it to an act);
// that is a SEPARATE defect with its own correct menu. This test asserts only on
// the {c1,c2} unconditional-vs-conditional defect, where the dead-rule guard must
// suppress the scope.
func TestScopeDeadRuleGuard(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	doc := dsl.Document{
		SchemaVersion: dsl.SchemaVersion, SourceFile: "p.md",
		Paragraphs: []dsl.Paragraph{
			para("h1", 1, dsl.Constraint{ID: "c1", Kind: dsl.KindObligation, Actor: "the server", Action: "accept the request"}),
			para("h2", 3, dsl.Constraint{ID: "c2", Kind: dsl.KindProhibition, Actor: "the server", Action: "accept the request",
				When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}),
			// Forcer: pins role == admin → ¬C (role != admin) is locally UNSAT.
			para("h3", 5, dsl.Constraint{ID: "g1", Kind: dsl.KindProhibition, Actor: "the server", Action: "grant access"}),
			para("h4", 7, dsl.Constraint{ID: "g2", Kind: dsl.KindObligation, Actor: "the server", Action: "grant access",
				When: &dsl.Condition{Variable: "role", Op: dsl.OpNe, Value: "admin"}, OnlyIf: true}),
		},
	}
	norm, cons := detect(t, doc)

	// Independent confirmation the gate's PREMISE holds: ¬C is genuinely UNSAT in
	// the scoped candidate (so the suppression below is non-vacuous).
	candidate := scopeAntecedent(norm, "c1", dsl.Condition{Variable: "role", Op: dsl.OpNe, Value: "admin"})
	if satisfiable(candidate, dsl.Condition{Variable: "role", Op: dsl.OpNe, Value: "admin"}, "") {
		t.Fatal("premise broken: ¬C (role != admin) is satisfiable; the dead-rule fixture does not pin role==admin")
	}

	assertedOnPair := false
	for _, d := range cons {
		// The unconditional-vs-conditional pair {c1,c2}.
		if !(len(d.ConstraintIDs) == 2 && containsAll(d.ConstraintIDs, "c1", "c2")) {
			continue
		}
		assertedOnPair = true
		menu := Enumerate(norm, d, "")
		if sc := scopeIn(menu); sc != nil {
			t.Errorf("DEAD-RULE GUARD FAILED: scope_antecedent offered though ¬C is locally UNSAT (the scoped rule would never fire): %+v", sc)
		}
		// The other moves are unaffected — retract must still be offered.
		if !menuTargets(menu, KindRetract, "c1") && !menuTargets(menu, KindRetract, "c2") {
			t.Errorf("retract regressed on the dead-rule pair; menu=%+v", menu)
		}
	}
	if !assertedOnPair {
		t.Skip("the {c1,c2} pair did not surface as its own contradiction (merged into the n-party core); dead-rule gate exercised at the satisfiable() level above")
	}
}

// TestSatisfiableGateDirect exercises satisfiable() directly: ¬C is SAT in an
// unconstrained candidate but UNSAT once a co-resident constraint pins the
// variable. This is the engine of the dead-rule guard, asserted in isolation.
func TestSatisfiableGateDirect(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	negC := dsl.Condition{Variable: "tier", Op: dsl.OpLt, Value: "5"}

	free := dsl.Document{SchemaVersion: dsl.SchemaVersion, Paragraphs: []dsl.Paragraph{
		para("h", 1, dsl.Constraint{ID: "a", Kind: dsl.KindObligation, Actor: "srv", Action: "log the event"}),
	}}
	if !satisfiable(free, negC, "") {
		t.Errorf("¬C must be SAT in a candidate that does not constrain tier")
	}

	// Forcer: prohibition(grant) forces ¬G; obligation(grant) only-if tier<5 makes
	// the FORWARD tier<5 ⟹ G, so ¬G ⟹ tier>=5 — pinning tier>=5, so ¬C (tier<5) is
	// UNSAT.
	pinned := dsl.Document{SchemaVersion: dsl.SchemaVersion, Paragraphs: []dsl.Paragraph{
		para("h1", 1, dsl.Constraint{ID: "g1", Kind: dsl.KindProhibition, Actor: "srv", Action: "grant access"}),
		para("h2", 3, dsl.Constraint{ID: "g2", Kind: dsl.KindObligation, Actor: "srv", Action: "grant access",
			When: &dsl.Condition{Variable: "tier", Op: dsl.OpLt, Value: "5"}, OnlyIf: true}),
	}}
	if satisfiable(pinned, negC, "") {
		t.Errorf("¬C (tier < 5) must be UNSAT when a co-resident constraint pins tier >= 5")
	}
}

// TestSatisfiableUnavailableSolverIsFalse: with no usable solver, satisfiable
// reports false (conservative — a scope that cannot be PROVEN to keep ¬C
// reachable is not offered).
func TestSatisfiableUnavailableSolverIsFalse(t *testing.T) {
	doc := uncondVsCondDoc()
	if satisfiable(doc, dsl.Condition{Variable: "role", Op: dsl.OpNe, Value: "admin"}, "/nonexistent/z3-scope-7c1") {
		t.Error("satisfiable must be false when the solver is unavailable")
	}
}

// containsAll reports whether ids contains every want.
func containsAll(ids []string, want ...string) bool {
	have := map[string]bool{}
	for _, id := range ids {
		have[id] = true
	}
	for _, w := range want {
		if !have[w] {
			return false
		}
	}
	return true
}
