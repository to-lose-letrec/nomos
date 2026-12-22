package repair

import (
	"context"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// wouldbe_test.go covers WouldBeRepairs — the counterfactual repair menu for a
// would-be action-identity contradiction. The unit under test materialises a
// proposed unification (two opposing requirements over the SAME actor, whose
// DIFFERENT surface actions a lift-canonicalization layer suspects name the SAME
// act) on a CLONE, runs the production detect chain, and — only if the unified
// pair PROVABLY clashes — returns the verified repair menu keyed off the ORIGINAL
// constraint ids. Every firing test gates on solve.Available(): the proof needs
// the live z3, exactly like repair.Enumerate and actionidentity.Probe.

// wbActor is the shared actor both would-be sides are stated for. Identity of the
// actor is what makes the two requirements collide once their acts are unified.
const wbActor = "the controller"

// wbCond builds a single-When equality condition.
func wbCond(variable, val string) *dsl.Condition {
	return &dsl.Condition{Variable: variable, Op: dsl.OpEq, Value: val}
}

// wbObl / wbPro build a single-When obligation / prohibition on the shared actor.
func wbObl(id, action string, c *dsl.Condition) dsl.Constraint {
	return dsl.Constraint{ID: id, Kind: dsl.KindObligation, Actor: wbActor, Action: action, When: c}
}

func wbPro(id, action string, c *dsl.Condition) dsl.Constraint {
	return dsl.Constraint{ID: id, Kind: dsl.KindProhibition, Actor: wbActor, Action: action, When: c}
}

func wbPara(hash string, line int, cs ...dsl.Constraint) dsl.Paragraph {
	return dsl.Paragraph{Hash: hash, StartLine: line, EndLine: line, Text: hash, Constraints: cs}
}

func wbDoc(paras ...dsl.Paragraph) dsl.Document {
	return dsl.Document{SchemaVersion: dsl.SchemaVersion, SourceFile: "wouldbe.md", Paragraphs: paras}
}

// retentionDeleteDoc is the headline would-be near-miss: an OBLIGATION to "purge
// the record" when retention has elapsed, and a PROHIBITION to "delete the record"
// when a legal hold is active. The two actions are DIFFERENT surfaces (so the
// detector does NOT collide them as-is — there is no defect at baseline), but the
// guards are over INDEPENDENT variables and so are CO-SATISFIABLE: when the two
// acts are unified onto one canonical action, the obligation∧prohibition clash is
// jointly reachable and z3-proven. The two sides are constraints O.1 (hashPurge)
// and P.1 (hashDelete).
func retentionDeleteDoc() dsl.Document {
	return wbDoc(
		wbPara("hashPurge", 1, wbObl("O.1", "purge the record", wbCond("retention", "elapsed"))),
		wbPara("hashDelete", 3, wbPro("P.1", "delete the record", wbCond("legal_hold", "active"))),
	)
}

// TestWouldBeRepairsVerifiedMenuForWouldBeClash is the headline: two opposing
// requirements over the same actor with DIFFERENT actions that do NOT collide as
// they stand (no baseline defect), under co-satisfiable guards. Unifying their
// acts onto one canonical action PROVABLY creates a contradiction, so WouldBe
// returns a NON-EMPTY verified menu. Every repair targets one of the two ORIGINAL
// input constraint ids (not a synthetic clone id), and is marked Verified.
func TestWouldBeRepairsVerifiedMenuForWouldBeClash(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the would-be proof needs the live solver")
	}
	doc := retentionDeleteDoc()

	// Sanity: the two actions are DIFFERENT as-is, so there is no defect to repair
	// at baseline — the menu must come purely from the would-be unification.
	if doc.Paragraphs[0].Constraints[0].Action == doc.Paragraphs[1].Constraints[0].Action {
		t.Fatal("fixture invalid: the two actions must differ as-is so the clash is only would-be")
	}

	menu := WouldBeRepairs(
		context.Background(), doc,
		"hashPurge", "O.1",
		"hashDelete", "P.1",
		"purge the record", // unify onto side A's surface
		"",
	)
	if len(menu) == 0 {
		t.Fatal("WouldBeRepairs returned an empty menu for a co-satisfiable would-be contradiction")
	}

	validIDs := map[string]bool{"O.1": true, "P.1": true}
	sawRetract := false
	for _, r := range menu {
		if !r.Verified {
			t.Errorf("returned would-be repair %+v has Verified=false; only verified repairs may be returned", r)
		}
		if !validIDs[r.TargetConstraintID] {
			t.Errorf("repair targets %q, want one of the ORIGINAL input ids {O.1,P.1} (not a synthetic clone id)", r.TargetConstraintID)
		}
		if r.Kind == KindRetract {
			sawRetract = true
		}
	}
	if !sawRetract {
		t.Errorf("menu has no retract repair; retract is universal for a 2-party contradiction: %+v", menu)
	}
}

// TestWouldBeRepairsDoesNotMutateCallerDoc proves the purity contract: the input
// document is NEVER mutated by the unification. After a firing call, the caller's
// two constraints must STILL carry their distinct, un-unified actions.
func TestWouldBeRepairsDoesNotMutateCallerDoc(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the would-be proof needs the live solver")
	}
	doc := retentionDeleteDoc()
	beforeA := doc.Paragraphs[0].Constraints[0].Action
	beforeB := doc.Paragraphs[1].Constraints[0].Action

	_ = WouldBeRepairs(
		context.Background(), doc,
		"hashPurge", "O.1",
		"hashDelete", "P.1",
		"purge the record",
		"",
	)

	if got := doc.Paragraphs[0].Constraints[0].Action; got != beforeA {
		t.Errorf("caller doc side A action mutated: %q != %q", got, beforeA)
	}
	if got := doc.Paragraphs[1].Constraints[0].Action; got != beforeB {
		t.Errorf("caller doc side B action mutated: %q != %q", got, beforeB)
	}
	if doc.Paragraphs[0].Constraints[0].Action == doc.Paragraphs[1].Constraints[0].Action {
		t.Errorf("caller doc's two actions are no longer distinct after WouldBeRepairs (the clone leaked the unification): both = %q",
			doc.Paragraphs[0].Constraints[0].Action)
	}
}

// TestWouldBeRepairsAlreadyIdenticalActions: the two opposing requirements ALREADY
// state the SAME action under co-satisfiable guards. This is a genuine would-be
// contradiction (unifying a no-op), so the menu is NON-EMPTY and verified, keyed
// off the original ids. It pins that WouldBe fires when the suspected unification
// is the trivial one.
func TestWouldBeRepairsAlreadyIdenticalActions(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the would-be proof needs the live solver")
	}
	doc := wbDoc(
		wbPara("hashA", 1, wbObl("O.1", "delete the record", wbCond("retention", "elapsed"))),
		wbPara("hashB", 3, wbPro("P.1", "delete the record", wbCond("legal_hold", "active"))),
	)

	menu := WouldBeRepairs(
		context.Background(), doc,
		"hashA", "O.1",
		"hashB", "P.1",
		"delete the record",
		"",
	)
	if len(menu) == 0 {
		t.Fatal("already-identical actions with co-satisfiable guards is a real would-be contradiction; menu must be non-empty")
	}
	validIDs := map[string]bool{"O.1": true, "P.1": true}
	for _, r := range menu {
		if !r.Verified {
			t.Errorf("repair %+v has Verified=false", r)
		}
		if !validIDs[r.TargetConstraintID] {
			t.Errorf("repair targets %q, want one of {O.1,P.1}", r.TargetConstraintID)
		}
	}
}

// TestWouldBeRepairsMutuallyExclusiveGuardsEmpty is the precision control: the
// actions unify, but the guards are MUTUALLY EXCLUSIVE (mode==normal vs
// mode==emergency on the SAME variable). The would-be clash is not jointly
// reachable, so no contradiction is proven and the menu is empty/nil — WouldBe
// never invents a repair for an unreachable clash.
func TestWouldBeRepairsMutuallyExclusiveGuardsEmpty(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the would-be proof needs the live solver")
	}
	doc := wbDoc(
		wbPara("hashA", 1, wbObl("O.1", "purge the record", wbCond("mode", "normal"))),
		wbPara("hashB", 3, wbPro("P.1", "delete the record", wbCond("mode", "emergency"))),
	)

	menu := WouldBeRepairs(
		context.Background(), doc,
		"hashA", "O.1",
		"hashB", "P.1",
		"purge the record",
		"",
	)
	if len(menu) != 0 {
		t.Fatalf("mutually-exclusive guards are not co-satisfiable; no clash → no menu, got %d: %+v", len(menu), menu)
	}
}

// TestWouldBeRepairsSameModalityNoClashEmpty is a second negative control: the two
// requirements are BOTH obligations on the shared actor with co-satisfiable
// guards. Unifying the act forces the same Bool TRUE from both — SAT, no
// obligation∧prohibition opposition — so no contradiction is created and the menu
// is empty. It proves WouldBe keys off a PROVEN clash, not merely a unification.
func TestWouldBeRepairsSameModalityNoClashEmpty(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the would-be proof needs the live solver")
	}
	doc := wbDoc(
		wbPara("hashA", 1, wbObl("O.1", "purge the record", wbCond("retention", "elapsed"))),
		wbPara("hashB", 3, wbObl("O.2", "delete the record", wbCond("legal_hold", "active"))),
	)

	menu := WouldBeRepairs(
		context.Background(), doc,
		"hashA", "O.1",
		"hashB", "O.2",
		"purge the record",
		"",
	)
	if len(menu) != 0 {
		t.Fatalf("two obligations cannot clash once unified (both force the act TRUE); menu must be empty, got %d: %+v", len(menu), menu)
	}
}

// TestWouldBeRepairsNoSolverNil is the z3-absent contract, asserted WITHOUT a
// skip: with an unresolvable solver path the clone cannot solve AllDecided, so
// WouldBe cannot PROVE the would-be clash and must return nil rather than an
// unverified menu.
func TestWouldBeRepairsNoSolverNil(t *testing.T) {
	doc := retentionDeleteDoc()
	menu := WouldBeRepairs(
		context.Background(), doc,
		"hashPurge", "O.1",
		"hashDelete", "P.1",
		"purge the record",
		"/nonexistent/z3-binary-wouldbe-7f1c2a",
	)
	if menu != nil {
		t.Fatalf("an unresolvable solver cannot prove a would-be clash; want nil, got %d: %+v", len(menu), menu)
	}
}
