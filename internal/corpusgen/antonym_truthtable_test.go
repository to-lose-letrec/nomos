package corpusgen

// antonym_truthtable_test.go pins the antonym sign-fold END-TO-END
// truth table through the EXACT detection chain the scorer drives:
// lower.Lower(doc.Paragraphs) -> solve.Check -> defect.Classify. The pure
// string+sign transform is unit-tested in internal/dsl/action_test.go
// (TestResolveAntonym); here we prove the four contradictory cells go UNSAT and
// the consistent cells stay SAT once the sign is folded into emission, plus the
// AUDIT INVARIANT: a recovered contradiction's explanation still cites the
// VERBATIM original action surfaces and Kind, never the representative.
//
// No LLM, no paid lift — constraints are constructed directly and run through
// the same chain boundary_test.go uses.

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// antonymCond is the shared antecedent both halves of every truth-table cell
// carry (same actor + same When is what keeps an antonym contradiction
// recoverable). A symbolic equality, lowered as a real Sym predicate.
func antonymCond() *dsl.Condition {
	return &dsl.Condition{Variable: "decision_state", Op: dsl.OpEq, Value: "pending"}
}

// twoHalfDoc builds a one-spec document with two constraints sharing actor +
// When, differing in (Kind, Action) per the cell under test.
func twoHalfDoc(file, actor string, kindA dsl.Kind, actionA string, kindB dsl.Kind, actionB string) dsl.Document {
	b := &builder{file: file}
	b.add([]dsl.Constraint{{
		ID:     cid(file, 0, 0),
		Kind:   kindA,
		Actor:  actor,
		Action: actionA,
		When:   antonymCond(),
	}})
	b.add([]dsl.Constraint{{
		ID:     cid(file, 1, 0),
		Kind:   kindB,
		Actor:  actor,
		Action: actionB,
		When:   antonymCond(),
	}})
	return b.document()
}

// solveStatus runs a document through lower -> solve and returns the status,
// skipping when z3 is absent.
func solveStatus(t *testing.T, doc dsl.Document) solve.Status {
	t.Helper()
	script := lower.Lower(doc.Paragraphs)
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if errors.Is(err, solve.ErrZ3NotFound) {
		t.Skip("z3 not on PATH; the antonym truth table needs the live solver")
	}
	if err != nil {
		t.Fatalf("solve.Check: %v", err)
	}
	return res.Status
}

// TestAntonymTruthTable_ThroughSolve walks the settled truth table for a
// same-actor, same-When antonym pair through lower -> solve. The four
// contradictory cells must go UNSAT; the two consistent cross-modality cells
// must stay SAT. If a consistent cell fires, the sign logic is inverted.
func TestAntonymTruthTable_ThroughSolve(t *testing.T) {
	const actor = "the authorization server"
	const (
		accept = "accept request"
		deny   = "deny request"
		allow  = "allow request"
		block  = "block request"
	)
	cases := []struct {
		name    string
		kindA   dsl.Kind
		actionA string
		kindB   dsl.Kind
		actionB string
		want    solve.Status
	}{
		// --- CONTRADICTORY cells (must be UNSAT) ---
		// obligation(accept) + obligation(deny): ¬D ∧ D.
		{"obl_accept_obl_deny_UNSAT", dsl.KindObligation, accept, dsl.KindObligation, deny, solve.StatusUnsat},
		// prohibition(allow) + prohibition(block): B ∧ ¬B.
		{"pro_allow_pro_block_UNSAT", dsl.KindProhibition, allow, dsl.KindProhibition, block, solve.StatusUnsat},
		// obligation(deny) + obligation(accept): same as cell 1, order-flipped.
		{"obl_deny_obl_accept_UNSAT", dsl.KindObligation, deny, dsl.KindObligation, accept, solve.StatusUnsat},
		// prohibition(block) + prohibition(allow): same as cell 2, order-flipped.
		{"pro_block_pro_allow_UNSAT", dsl.KindProhibition, block, dsl.KindProhibition, allow, solve.StatusUnsat},

		// --- CONSISTENT cells (must stay SAT) ---
		// prohibition(accept) + obligation(deny): D ∧ D — both demand DENY.
		{"pro_accept_obl_deny_SAT", dsl.KindProhibition, accept, dsl.KindObligation, deny, solve.StatusSat},
		// obligation(accept) + prohibition(deny): ¬D ∧ ¬D — both demand ACCEPT.
		{"obl_accept_pro_deny_SAT", dsl.KindObligation, accept, dsl.KindProhibition, deny, solve.StatusSat},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := twoHalfDoc(tc.name+".md", actor, tc.kindA, tc.actionA, tc.kindB, tc.actionB)
			got := solveStatus(t, doc)
			if got != tc.want {
				t.Fatalf("%s: solved %s, want %s\n"+
					"If a consistent cell fired (or a contradictory cell stayed SAT), the antonym "+
					"SIGN logic is inverted: obligation emits signed(name, positive), prohibition "+
					"emits signed(name, !positive). See lower.actLiteral / addConstraint.", tc.name, got, tc.want)
			}
		})
	}
}

// TestAntonymTruthTable_PermissionOppositeObligationCertifiesClean is the
// REVERSAL row: permission(accept) + obligation(deny) over the same actor +
// object. prohibition(accept) ≡ obligation(deny), so this is the
// permission-vs-opposite-modal class — now certified CLEAN by the reversal (a
// permission is a liberty never violated by a co-applicable opposite-sense
// obligation). The lowering emits NO perm probe and the detector reports ZERO
// contradictions; the overall Status stays SAT. (Contrast the obligation +
// obligation antonym rows below, which go UNSAT through the unsat-core path and
// are UNAFFECTED.)
func TestAntonymTruthTable_PermissionOppositeObligationCertifiesClean(t *testing.T) {
	// accept/deny must fold to one act Bool for this to be the collision class at all.
	repAccept, _ := dsl.ResolveAntonym(dsl.CanonicalizeAction("accept request"))
	repDeny, _ := dsl.ResolveAntonym(dsl.CanonicalizeAction("deny request"))
	if repAccept != repDeny {
		t.Skipf("accept/deny do not fold to one representative (%q vs %q); antonym lexicon changed", repAccept, repDeny)
	}
	const actor = "the authorization server"
	b := &builder{file: "perm-obl-antonym.md"}
	b.add([]dsl.Constraint{{ID: cid("perm-obl-antonym.md", 0, 0), Kind: dsl.KindPermission,
		Actor: actor, Action: "accept request",
		When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}})
	b.add([]dsl.Constraint{{ID: cid("perm-obl-antonym.md", 1, 0), Kind: dsl.KindObligation,
		Actor: actor, Action: "deny request",
		When: &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "maintenance"}}})
	doc := b.document()

	script := lower.Lower(doc.Paragraphs)
	if strings.Contains(script.Source, "<<CHECK:perm|") {
		t.Errorf("permission(accept)+obligation(deny) must emit NO perm probe (reversed class):\n%s", script.Source)
	}
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if errors.Is(err, solve.ErrZ3NotFound) {
		t.Skip("z3 not on PATH; the permission-obligation antonym row needs the live solver")
	}
	if err != nil {
		t.Fatalf("solve.Check: %v", err)
	}
	if res.Status != solve.StatusSat {
		t.Errorf("permission(accept)+obligation(deny) must stay SAT (reversed class); got %s; raw=%q", res.Status, res.Raw)
	}
	for _, d := range defect.Classify(doc, res, script) {
		if d.Kind == defect.KindContradiction {
			t.Fatalf("permission(accept)+obligation(deny) must yield ZERO contradictions (reversed class), got %+v", d)
		}
	}
}

// TestAntonymTruthTable_CrossObjectAndCrossActorSAT pins the two precision
// guards through solve: an antonym pair over DIFFERENT objects, or carried by
// DIFFERENT actors, must NOT collide and must stay SAT.
func TestAntonymTruthTable_CrossObjectAndCrossActorSAT(t *testing.T) {
	// Cross-object: obligation("accept request") + obligation("deny payment").
	// Different objects → different representatives → distinct Bools → SAT.
	crossObj := twoHalfDoc("cross-object.md", "the authorization server",
		dsl.KindObligation, "accept request",
		dsl.KindObligation, "deny payment")
	if got := solveStatus(t, crossObj); got != solve.StatusSat {
		t.Fatalf("cross-object antonym pair must stay SAT (remainder-preservation guard), got %s", got)
	}

	// Cross-actor: obligation("accept request") by actor A + obligation("deny
	// request") by actor B. Same object, different actors → distinct Bools → SAT.
	b := &builder{file: "cross-actor.md"}
	b.add([]dsl.Constraint{{ID: cid("cross-actor.md", 0, 0), Kind: dsl.KindObligation, Actor: "the downstream service", Action: "accept request", When: antonymCond()}})
	b.add([]dsl.Constraint{{ID: cid("cross-actor.md", 1, 0), Kind: dsl.KindObligation, Actor: "the upstream gateway", Action: "deny request", When: antonymCond()}})
	if got := solveStatus(t, b.document()); got != solve.StatusSat {
		t.Fatalf("cross-actor antonym pair must stay SAT (per-actor Bool guard), got %s", got)
	}
}

// TestAntonymAuditInvariant is the load-bearing AUDIT INVARIANT: when the antonym sign-fold
// RECOVERS an antonym contradiction (obligation(accept)+obligation(deny) → UNSAT
// → one contradiction defect), the defect's explanation must still cite the
// VERBATIM original action surfaces ("accept request" AND "deny request") and
// the original Kind ("obligation") — NOT the representative ("deny request" on
// both halves). The sign + representative live ONLY in SMT emission; the stored
// dsl.Constraint that defect.Classify renders is untouched.
func TestAntonymAuditInvariant(t *testing.T) {
	const actor = "the authorization server"
	doc := twoHalfDoc("audit-invariant.md", actor,
		dsl.KindObligation, "accept request",
		dsl.KindObligation, "deny request")

	script := lower.Lower(doc.Paragraphs)
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if errors.Is(err, solve.ErrZ3NotFound) {
		t.Skip("z3 not on PATH; the audit invariant needs the live solver")
	}
	if err != nil {
		t.Fatalf("solve.Check: %v", err)
	}
	if res.Status != solve.StatusUnsat {
		t.Fatalf("audit setup: antonym plant must solve UNSAT after the antonym sign-fold, got %s", res.Status)
	}

	var contradictions []defect.Defect
	for _, d := range defect.Classify(doc, res, script) {
		if d.Kind == defect.KindContradiction {
			contradictions = append(contradictions, d)
		}
	}
	if len(contradictions) != 1 {
		t.Fatalf("expected exactly one contradiction defect, got %d", len(contradictions))
	}
	expl := contradictions[0].Explanation

	// The VERBATIM original surfaces must both appear — the canonical
	// representative would have shown "deny request" on BOTH halves.
	if !strings.Contains(expl, "accept request") {
		t.Errorf("audit invariant violated: explanation must cite the verbatim original action %q, got:\n%s", "accept request", expl)
	}
	if !strings.Contains(expl, "deny request") {
		t.Errorf("audit invariant violated: explanation must cite the verbatim original action %q, got:\n%s", "deny request", expl)
	}
	// The original Kind must be rendered verbatim too.
	if !strings.Contains(expl, string(dsl.KindObligation)) {
		t.Errorf("audit invariant violated: explanation must cite the original Kind %q, got:\n%s", dsl.KindObligation, expl)
	}
	// And the explanation must NOT collapse both halves onto the representative
	// surface: "deny request" must not be the action cited for BOTH constraints.
	if strings.Count(expl, "deny request") >= 2 && !strings.Contains(expl, "accept request") {
		t.Errorf("audit invariant violated: both halves cite the representative %q; the original %q was lost:\n%s", "deny request", "accept request", expl)
	}
}
