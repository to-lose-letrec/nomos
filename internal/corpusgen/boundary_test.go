package corpusgen

// boundary_test.go pins the BOUNDARY between the two recalls that nomos
// decomposes into:
//
//   - DETECTION-recall is OURS: given a faithfully lifted constraint set, does
//     the lower -> solve -> classify chain surface the contradiction that is
//     actually there?
//   - LIFT-recall is the MODEL'S: did the lift produce a constraint set that
//     still CONTAINS the contradiction, or did it drop/distort the antecedent
//     and action so there is nothing left to detect?
//
// The two fixtures below are CRAFTED stub lifts — dsl.Document/dsl.Constraint
// values constructed DIRECTLY, exactly as a real model produced them on the
// real OAuth mutant. There is NO LLM in this test and NO paid lift: the
// constraints are hand-pinned, then run through the identical detection chain
// that internal/corpusgen/score.go drives (lower.Lower -> solve.Check ->
// defect.Classify), and the resulting contradictions are counted.
//
// These fixtures pin the boundary as REGRESSION GUARDS, not aspirations:
//
//   - Fixture 1 ("oauth-mutant-as-lifted") MUST STAY a miss after EVERY recall
//     improvement. Its miss is LIFT-fidelity loss the model
//     committed (a dropped When antecedent + divergent action semantics), NOT
//     a detection gap we own. If a future synonym/antonym fold ever "catches"
//     it, that fold is over-reaching into lift territory and CI MUST FAIL.
//
//   - Fixture 2 ("oauth-antecedent-preserved") is the counterfactual where the
//     model KEPT the antecedent on both halves AND the same modality:
//     obligation(accept) + obligation(deny) under one condition (must-accept ∧
//     must-deny). the antonym sign-fold has landed and folds accept/deny onto one decision
//     Bool D with OPPOSITE sign, so this lowers to ¬D ∧ D = UNSAT and is now
//     CAUGHT (exactly one contradiction). This is the recoverable SAME-modality
//     antonym boundary.
//
//   - The 0-FP guard ("oauth-antonym-consistent") is the cross-modality
//     counterpart: prohibition(accept) + obligation(deny) under one condition.
//     Per the settled antonym truth table this shape is CONSISTENT (both halves
//     demand the deny decision: prohibition(accept) ≡ obligation(deny)), so it
//     lowers to D ∧ D = SAT and is a PERMANENT MISS. the antonym sign-fold must NEVER fire
//     here — a contradiction would be a FALSE POSITIVE.
//
// Shared code_reused condition (keep other fixtures consistent with THIS):
//
//	Variable = "code_reused", Op = "==", Value = "true"
//
// solve.Check lowers "true" as a symbolic (Sym-sort) literal, so the
// antecedent is a real SMT predicate `(= v_code_reused k_true)`, not an opaque
// sentinel — exactly the form lower.go documents for non-numeric values.

import (
	"context"
	"errors"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// codeReusedCond is the single antecedent both fixtures pivot on. Pinned here
// so the two crafted lifts (and any future fixture extending this boundary)
// share one canonical (Variable, Op, Value) triple.
func codeReusedCond() *dsl.Condition {
	return &dsl.Condition{Variable: "code_reused", Op: dsl.OpEq, Value: "true"}
}

// countContradictions runs a crafted document through the EXACT detection
// chain score.go uses — lower.Lower(doc.Paragraphs) -> solve.Check(ctx, script,
// opts) -> defect.Classify(doc, res, script) — and returns how many
// contradiction-kind defects the detector emitted. It skips (not fails) when
// z3 is unavailable, mirroring every other live-solver test in this package.
func countContradictions(t *testing.T, doc dsl.Document) int {
	t.Helper()
	script := lower.Lower(doc.Paragraphs)
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if errors.Is(err, solve.ErrZ3NotFound) {
		t.Skip("z3 not on PATH; the boundary fixtures need the live solver")
	}
	if err != nil {
		t.Fatalf("solve.Check: %v", err)
	}
	n := 0
	for _, d := range defect.Classify(doc, res, script) {
		if d.Kind == defect.KindContradiction {
			n++
		}
	}
	return n
}

// TestStubLiftBoundary_OAuthMutantAsLifted is Fixture 1.
//
// A real model, run on the real OAuth code-reuse mutant, produced these two
// constraints. The prose said roughly "the authorization server MUST reject a
// request that reuses an authorization code" — a single conditional
// prohibition. The model SPLIT it and, crucially, DROPPED the antecedent on
// the second half AND drifted the action ("accept request" prohibited vs.
// "deny request" required), so the two halves no longer talk about the same
// (actor, action) under the same condition:
//
//  1. prohibition: auth server must NOT "accept request" WHEN code_reused
//  2. mutual_exclusion: auth server on "deny request", When = nil (DROPPED)
//
// There is no shared (actor, action) and no shared antecedent left to make
// these jointly unsatisfiable: the prohibition gates "accept request" on
// code_reused; the mutex is unconditional and about a DIFFERENT action with no
// excludes overlap. The solver is SAT. The detector is silent. That is correct.
//
// REGRESSION GUARD: this MUST STAY a miss after EVERY recall improvement.
// The When=nil antecedent drop and the accept/deny action divergence are
// UNRECOVERABLE lift-fidelity loss — they are the model's fault, not ours. If
// any future synonym/antonym/action-fold change ever makes this assert a
// contradiction, that change has over-reached from detection into lift
// reconstruction and CI must fail HERE, loudly.
func TestStubLiftBoundary_OAuthMutantAsLifted(t *testing.T) {
	const file = "oauth-mutant-as-lifted.md"
	authServer := "the authorization server"

	b := &builder{file: file}
	pProhibition := b.add([]dsl.Constraint{{
		ID:     cid(file, 0, 0),
		Kind:   dsl.KindProhibition,
		Actor:  authServer,
		Action: "accept request",
		When:   codeReusedCond(),
	}})
	pMutex := b.add([]dsl.Constraint{{
		ID:     cid(file, 1, 0),
		Kind:   dsl.KindMutualExclusion,
		Actor:  authServer,
		Action: "deny request",
		When:   nil, // the dropped antecedent — this is the lift-fidelity loss
	}})
	_, _ = pProhibition, pMutex

	doc := b.document()

	got := countContradictions(t, doc)
	if got != 0 {
		t.Fatalf("oauth-mutant-as-lifted: detector found %d contradiction(s), MUST be 0.\n"+
			"This fixture is a REGRESSION GUARD: the real lift dropped the When antecedent on "+
			"the second half and drifted accept/deny — that is UNRECOVERABLE lift fidelity, "+
			"NOT a detection gap. A change that 'catches' this has over-reached into lift "+
			"reconstruction. Revert that change; this must stay a MISS.", got)
	}
}

// TestStubLiftBoundary_OAuthAntecedentPreserved is Fixture 2.
//
// The counterfactual: the SAME OAuth mutant, but where the model KEPT the
// code_reused antecedent on BOTH halves AND kept the SAME modality on both,
// using antonym actions:
//
//  1. obligation: auth server MUST "accept request" WHEN code_reused
//  2. obligation: auth server MUST "deny request"   WHEN code_reused
//
// This pair is obligation(accept) + obligation(deny) under one shared actor and
// one shared antecedent — a GENUINE same-modality antonym contradiction:
// must-accept ∧ must-deny. the antonym sign-fold has LANDED (dsl.ResolveAntonym + the
// actLiteral sign-fold in lower): it folds accept/deny onto one representative
// decision Bool D with OPPOSITE sign (obligation(accept) emits signed(D, !positive),
// obligation(deny) emits signed(D, positive)), so this pair lowers to ¬D ∧ D,
// which is UNSAT. The detector RECOVERS it: exactly one contradiction.
//
// This fixture is now CAUGHT — the recoverable boundary is precisely this
// SAME-modality antonym pair. (Contrast the cross-modality prohibition(accept)+
// obligation(deny) pair, which lowers to D ∧ D = SAT and is correctly a MISS;
// see TestStubLiftBoundary_OAuthAntonymConsistent, the 0-FP regression guard.)
func TestStubLiftBoundary_OAuthAntecedentPreserved(t *testing.T) {
	const file = "oauth-antecedent-preserved.md"
	authServer := "the authorization server"

	b := &builder{file: file}
	b.add([]dsl.Constraint{{
		ID:     cid(file, 0, 0),
		Kind:   dsl.KindObligation,
		Actor:  authServer,
		Action: "accept request",
		When:   codeReusedCond(),
	}})
	b.add([]dsl.Constraint{{
		ID:     cid(file, 1, 0),
		Kind:   dsl.KindObligation,
		Actor:  authServer,
		Action: "deny request",
		When:   codeReusedCond(), // antecedent PRESERVED on both halves
	}})

	doc := b.document()

	got := countContradictions(t, doc)
	if got != 1 {
		t.Fatalf("oauth-antecedent-preserved: detector found %d contradiction(s), MUST be 1.\n"+
			"This is obligation(accept)+obligation(deny) under one actor and one antecedent — a "+
			"GENUINE same-modality antonym contradiction (must-accept ∧ must-deny). the antonym sign-fold folds "+
			"accept/deny onto one decision Bool D with opposite sign, so this lowers to ¬D ∧ D = "+
			"UNSAT and MUST be recovered. If this misses, the antonym sign-fold's antonym sign-fold regressed: "+
			"check dsl.ResolveAntonym and lower.actLiteral/addConstraint.", got)
	}
}

// TestStubLiftBoundary_OAuthAntonymConsistent is the 0-FP regression guard.
//
// The cross-modality counterpart of Fixture 2, holding the SAME shared actor and
// antecedent but flipping the modality on the accept half:
//
//  1. prohibition: auth server must NOT "accept request" WHEN code_reused
//  2. obligation:  auth server MUST    "deny request"   WHEN code_reused
//
// must-not-accept ≡ must-deny: both halves demand the SAME deny decision. This
// pair is CONSISTENT, NOT a contradiction. the antonym sign-fold folds accept/deny onto one
// representative decision Bool D, and the sign rule makes both halves emit the
// SAME sense (prohibition(accept) emits signed(D, positive), obligation(deny)
// emits signed(D, positive)), so this lowers to D ∧ D = SAT.
//
// the antonym sign-fold must NEVER fire here — a contradiction on this pair would be a FALSE
// POSITIVE. This is a PERMANENT MISS by design: the detector correctly declines.
// If this ever asserts a contradiction, the antonym SIGN logic is inverted
// (prohibition is failing to flip obligation's sense); fix
// lower.actLiteral/addConstraint before shipping.
func TestStubLiftBoundary_OAuthAntonymConsistent(t *testing.T) {
	const file = "oauth-antonym-consistent.md"
	authServer := "the authorization server"

	b := &builder{file: file}
	b.add([]dsl.Constraint{{
		ID:     cid(file, 0, 0),
		Kind:   dsl.KindProhibition,
		Actor:  authServer,
		Action: "accept request",
		When:   codeReusedCond(),
	}})
	b.add([]dsl.Constraint{{
		ID:     cid(file, 1, 0),
		Kind:   dsl.KindObligation,
		Actor:  authServer,
		Action: "deny request",
		When:   codeReusedCond(), // antecedent PRESERVED on both halves
	}})

	doc := b.document()

	got := countContradictions(t, doc)
	if got != 0 {
		t.Fatalf("oauth-antonym-consistent: detector found %d contradiction(s), MUST be 0.\n"+
			"This is prohibition(accept)+obligation(deny) under one antecedent — a CONSISTENT "+
			"pair (must-not-accept ≡ must-deny; both demand the deny decision). the antonym sign-fold lowers it "+
			"to D ∧ D = SAT and must NEVER fire here — a contradiction would be a FALSE POSITIVE. "+
			"If this fires, the antonym SIGN logic is inverted: prohibition must flip obligation's "+
			"sense (emit the same signed sense on accept that obligation(deny) does). Fix "+
			"lower.actLiteral/addConstraint.", got)
	}
}
