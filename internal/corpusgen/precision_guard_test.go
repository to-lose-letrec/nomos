package corpusgen

// precision_guard_test.go is the STANDING-CONTRACT guard for the synonym fold AND
// the antonym sign-fold. The individual axes are exercised in detail
// elsewhere (generate_test.go for the band/clean shapes, boundary_test.go for
// the OAuth boundary fixtures, antonym_truthtable_test.go for the antonym
// truth table through solve, internal/dsl/action_test.go for the
// canonicaliser/sign-fold unit contracts, internal/lower/lower_test.go for the
// timing-lockstep script proof). This file pins the invariants that, together,
// define "the action folds landed correctly and must not silently regress".
//
// the synonym fold (action canonicalisation: stop-word + synonym fold):
//
//  1. Recall realized   — the obfuscated band (stop-word + synonym axes) scores
//     recall 1.000, BOTH axes as TP. The recall gain is locked, not incidental.
//  2. Precision floor    — the obfuscated-clean controls score 0 FP, asserted
//     across MULTIPLE seeds so it is not a single-seed fluke.
//  3. Boundary unchanged — oauth-mutant-as-lifted stays a MISS (the over-reach
//     tripwire). The detailed fixture lives in boundary_test.go; here we
//     cross-reference and re-assert the load-bearing zero-contradiction outcome
//     so a CI failure in THIS guard names the precision/recall contract that
//     broke.
//  4. Antonym non-fold   — dsl.CanonicalizeAction does NOT fold accept/deny,
//     allow/block, or grant/revoke. This is the precision-critical invariant
//     that keeps oauth-mutant-as-lifted UNRECOVERABLE under CANONICALISATION:
//     folding an antonym pair into the SAME collision key would manufacture a
//     false contradiction and flip invariant 3. (the antonym sign-fold recovers antonym
//     contradictions via an opposite-SIGN fold, NOT by collapsing the key — see
//     invariant 5.)
//
// the antonym sign-fold (antonym SIGN-fold: accept/deny, allow/block onto one Bool with
// opposite sign), landed alongside the fixture correction and the timing
// lockstep:
//
//  5. Antonym recall     — the antonym band (obl×obl accept/deny + pro×pro
//     allow/block) scores recall 1.000, BOTH variants as TP, FP=0. The recall
//     gain the antonym sign-fold delivers is locked.
//  6. Antonym precision  — ALL antonym-CONSISTENT controls score 0 FP across
//     >= 2 seeds: the cross-modality consistent pair prohibition(accept)+
//     obligation(deny), the cross-object guard, and the cross-actor guard. A
//     future non-binary / loose lexicon entry that started flipping polarity on
//     a consistent shape trips CI HERE.
//  7. Antonym boundary   — oauth-antonym-consistent stays a MISS (cross-modality
//     consistent), oauth-antecedent-preserved is now CAUGHT (same-modality
//     antonym), and oauth-mutant-as-lifted STILL stays a MISS (the antonym sign-fold does not
//     over-reach into the dropped-antecedent lift). Cross-referenced from
//     boundary_test.go and re-asserted here as a standing precision/recall pin.
//  8. Timing lockstep    — a timing-obfuscated pair (same actor, actions equal
//     up to a stop word, conflicting bounds) COLLIDES onto one time variable and
//     solves UNSAT, while a genuinely-distinct timing action stays SEPARATE and
//     SAT (0 FP). Cross-references the script-level proof in lower_test.go and
//     re-asserts the load-bearing solve-level outcome here.
//
// All solver-driven assertions are z3-gated and skip (not fail) when z3 is
// unavailable, mirroring the sibling tests in this package
// (solve.ErrZ3NotFound / solve.Available()). No LLM, no paid lift: every input
// is generated deterministically or hand-pinned and run through the identical
// lower -> solve -> classify chain score.go drives.

import (
	"context"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// TestPrecisionGuard_ObfuscatedBandRecallRealized locks invariant 1: with
// the synonym fold landed, the obfuscated band recovers EVERY plant on BOTH recoverable
// axes (stop-word and synonym), so contradiction recall is exactly 1.000 with
// no false positive. The detailed per-spec UNSAT proof lives in
// TestObfuscatedModalBandFullyRecovered; this guard pins the standing
// band-level recall=1.000 / FN=0 contract so a loosened canonicaliser that
// dropped either axis (e.g. removing the synonym fold) trips CI here.
func TestPrecisionGuard_ObfuscatedBandRecallRealized(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the recall measurement needs the live solver")
	}
	specs := Generate(2024, 16, obfuscatedOpts())
	rep := Score(specs, "")
	if rep.Specs == 0 || rep.Unscored != 0 {
		t.Fatalf("expected all specs scored, got %+v", rep)
	}

	// Confirm the seed draw actually exercises BOTH axes, so a recall=1.000
	// reading is not vacuously satisfied by a single-axis corpus.
	var stopwordSpecs, synonymSpecs int
	for _, s := range specs {
		switch {
		case specHasAction(s, "deny the request"):
			stopwordSpecs++
		case specHasAction(s, "reject the request"):
			synonymSpecs++
		default:
			t.Fatalf("spec %s: not classifiable to a known obfuscation axis", s.Doc.SourceFile)
		}
	}
	if stopwordSpecs == 0 || synonymSpecs == 0 {
		t.Fatalf("seed draw must exercise BOTH axes; got stopword=%d synonym=%d", stopwordSpecs, synonymSpecs)
	}

	c := rep.ByKind[KindContradiction]
	if c.FN != 0 {
		t.Errorf("recall not realized: %d plant(s) stayed a MISS (FN), want 0 (%+v)", c.FN, c)
	}
	if c.TP != stopwordSpecs+synonymSpecs {
		t.Errorf("recall not realized: TP=%d, want %d (every plant a TP) (%+v)", c.TP, stopwordSpecs+synonymSpecs, c)
	}
	if c.FP != 0 {
		t.Errorf("obfuscated band must stay 0 FP, got FP=%d (%+v)", c.FP, c)
	}
	if r := c.Recall(); r != 1.0 {
		t.Errorf("obfuscated-band recall MUST be 1.000 (both axes TP), got %.3f (%+v)", r, c)
	}
}

// TestPrecisionGuard_ObfuscatedCleanControlsZeroFPAcrossSeeds locks invariant 2:
// the obfuscated-clean controls (independent, non-contradictory stop-word and
// synonym surfaces) score ZERO false positives. Asserted across SEVERAL seeds so
// the precision floor is not a single-seed coincidence — a synonym/antonym entry
// that started firing on the folded surfaces would surface FP on at least one of
// these seeds and trip CI. Skips when z3 is absent.
func TestPrecisionGuard_ObfuscatedCleanControlsZeroFPAcrossSeeds(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the precision floor needs the live solver")
	}
	// Multiple independent seeds. Each must draw the clean tripwire surfaces and
	// score zero false positives.
	seeds := []int64{1, 7, 42, 2024, 99999}
	for _, seed := range seeds {
		specs := Generate(seed, 24, obfuscatedCleanOpts())
		rep := Score(specs, "")
		if rep.Specs == 0 || rep.Unscored != 0 {
			t.Fatalf("seed %d: expected all specs scored, got %+v", seed, rep)
		}
		// Guard against a vacuous pass: the controls must actually plant the
		// folded surfaces this seed, or the 0-FP reading proves nothing.
		sawTripwire := false
		for _, s := range specs {
			if specHasAction(s, "deny request") && specHasAction(s, "reject the request") {
				sawTripwire = true
				break
			}
		}
		if !sawTripwire {
			t.Fatalf("seed %d: obfuscated-clean controls planted no tripwire surfaces; precision assertion would be vacuous", seed)
		}
		if rep.Overall.FP != 0 {
			t.Errorf("seed %d: obfuscated-clean controls must score 0 FP, got FP=%d (%+v)", seed, rep.Overall.FP, rep.Overall)
		}
		if rep.Overall.TP != 0 || rep.Overall.FN != 0 {
			t.Errorf("seed %d: clean controls carry no gold: want TP=0 FN=0, got TP=%d FN=%d", seed, rep.Overall.TP, rep.Overall.FN)
		}
	}
}

// TestPrecisionGuard_OAuthMutantStaysMiss locks invariant 3: the
// oauth-mutant-as-lifted boundary fixture stays a MISS (zero contradictions)
// after the synonym fold. This is the OVER-REACH tripwire — the real lift dropped the When
// antecedent on the second half and drifted accept/deny across divergent
// actions, which is UNRECOVERABLE lift-fidelity loss (the model's fault), NOT a
// detection gap. A synonym/antonym fold that "caught" this would be hallucinating
// a constraint the lift no longer contains.
//
// The canonical fixture and its full prose live in boundary_test.go
// (TestStubLiftBoundary_OAuthMutantAsLifted). This guard reconstructs the SAME
// crafted lift and re-asserts the zero-contradiction outcome so that, if a future
// loose synonym entry over-reaches, CI fails HERE naming the precision contract —
// not only in boundary_test.go. Keep the two in sync: same actor, same actions,
// same dropped (When=nil) antecedent on the mutex half.
func TestPrecisionGuard_OAuthMutantStaysMiss(t *testing.T) {
	const file = "oauth-mutant-as-lifted-guard.md"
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
		Kind:   dsl.KindMutualExclusion,
		Actor:  authServer,
		Action: "deny request",
		When:   nil, // the dropped antecedent — UNRECOVERABLE lift-fidelity loss
	}})

	// countContradictions (boundary_test.go) skips on solve.ErrZ3NotFound.
	got := countContradictions(t, b.document())
	if got != 0 {
		t.Fatalf("over-reach tripwire: oauth-mutant-as-lifted found %d contradiction(s), MUST be 0.\n"+
			"An action fold has over-reached into LIFT reconstruction: the real lift dropped the When "+
			"antecedent and drifted accept/deny, so there is nothing left to detect. Revert the "+
			"offending synonym/antonym entry. See boundary_test.go:TestStubLiftBoundary_OAuthMutantAsLifted.", got)
	}
}

// TestPrecisionGuard_AntonymNonFold locks invariant 4: dsl.CanonicalizeAction
// must NEVER fold an ANTONYM pair onto one collision key. accept/deny,
// allow/block, and grant/revoke are OPPOSITE decisions; folding any of them would
// collapse prohibition(accept) and obligation(deny) onto one act under a shared
// antecedent, manufacturing a false contradiction — and would flip invariant 3
// (oauth-mutant-as-lifted) from MISS to a spurious hit.
//
// This is the precision-critical invariant that keeps oauth-mutant-as-lifted
// UNRECOVERABLE. It needs no solver: it is a pure string-keying contract.
// internal/dsl/action_test.go asserts the accept/deny pair directly; this guard
// additionally pins allow/block and grant/revoke so a future map entry on ANY of
// the three antonym pairs trips CI in the precision suite.
func TestPrecisionGuard_AntonymNonFold(t *testing.T) {
	antonyms := []struct {
		name string
		a, b string
	}{
		{"accept_vs_deny", "accept request", "deny request"},
		{"accept_vs_deny_articled", "accept the request", "deny the request"},
		{"allow_vs_block", "allow request", "block request"},
		{"allow_vs_block_articled", "allow the request", "block the request"},
		{"grant_vs_revoke", "grant access", "revoke access"},
		{"grant_vs_revoke_articled", "grant the access", "revoke the access"},
	}
	for _, tc := range antonyms {
		t.Run(tc.name, func(t *testing.T) {
			ca := dsl.CanonicalizeAction(tc.a)
			cb := dsl.CanonicalizeAction(tc.b)
			if ca == cb {
				t.Fatalf("antonym non-fold violated: CanonicalizeAction(%q)=%q must NOT equal "+
					"CanonicalizeAction(%q)=%q. Folding an antonym pair manufactures false "+
					"contradictions and flips the oauth-mutant boundary from MISS to a spurious hit. "+
					"Remove the offending entry from dsl.actionSynonyms.", tc.a, ca, tc.b, cb)
			}
		})
	}
}

// ============================================================================
// the antonym sign-fold (antonym SIGN-fold) standing contracts. The detailed mechanics live
// in generate_test.go (band recall, control shapes), boundary_test.go (the four
// OAuth fixtures), antonym_truthtable_test.go (the truth table through solve),
// internal/dsl/action_test.go (the ResolveAntonym sign unit), and
// internal/lower/lower_test.go (the timing-lockstep script proof). The guards
// below pin the load-bearing recall/precision/boundary/timing outcomes as
// standing CI contracts so a regression in ANY of them names the broken
// invariant from THIS precision suite, not only its detailed sibling.
// ============================================================================

// TestPrecisionGuard_AntonymBandRecallRealized locks invariant 5: with the antonym sign-fold
// landed, the antonym band recovers EVERY plant on BOTH same-modality variants
// (obl×obl accept/deny and pro×pro allow/block), so contradiction recall is
// exactly 1.000 with no false positive. Before the antonym sign-fold this band scored recall
// 0.000 (the antonym surfaces keyed onto DISTINCT, unrelated Bools, so every
// plant solved SAT / scored a MISS); the sign-fold collapses each true-binary
// pair onto one decision Bool with opposing signs, making the same-modality
// halves a proposition and its negation under the shared antecedent — UNSAT.
//
// The detailed per-spec UNSAT proof lives in TestAntonymBandRecoveredByAntonymFold
// (generate_test.go); this guard pins the standing band-level recall=1.000 /
// FN=0 / FP=0 contract, and asserts the seed draw actually exercises BOTH
// variants so a recall=1.000 reading is not vacuously satisfied by a
// single-variant corpus. A loosened sign-fold that dropped either variant
// trips CI here. Skips when z3 is absent.
func TestPrecisionGuard_AntonymBandRecallRealized(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the antonym recall measurement needs the live solver")
	}
	specs := Generate(2024, 16, antonymOpts())
	rep := Score(specs, "")
	if rep.Specs == 0 || rep.Unscored != 0 {
		t.Fatalf("expected all specs scored, got %+v", rep)
	}

	// Confirm the seed draw actually exercises BOTH antonym variants, so a
	// recall=1.000 reading is not vacuously satisfied by a single-variant corpus.
	// "accept request" discriminates the obl×obl plant; "allow request" the
	// pro×pro plant (see antonymVariants).
	var oblOblSpecs, proProSpecs int
	for _, s := range specs {
		switch {
		case specHasAction(s, antonymAccept):
			oblOblSpecs++
		case specHasAction(s, antonymAllow):
			proProSpecs++
		default:
			t.Fatalf("spec %s: not classifiable to a known antonym variant", s.Doc.SourceFile)
		}
	}
	if oblOblSpecs == 0 || proProSpecs == 0 {
		t.Fatalf("seed draw must exercise BOTH antonym variants; got obl_obl=%d pro_pro=%d", oblOblSpecs, proProSpecs)
	}

	c := rep.ByKind[KindContradiction]
	if c.FN != 0 {
		t.Errorf("antonym recall not realized: %d plant(s) stayed a MISS (FN), want 0 (%+v)", c.FN, c)
	}
	if c.TP != oblOblSpecs+proProSpecs {
		t.Errorf("antonym recall not realized: TP=%d, want %d (every plant a TP) (%+v)", c.TP, oblOblSpecs+proProSpecs, c)
	}
	if c.FP != 0 {
		t.Errorf("antonym band must stay 0 FP, got FP=%d (%+v)", c.FP, c)
	}
	if r := c.Recall(); r != 1.0 {
		t.Errorf("antonym-band recall MUST be 1.000 (both variants TP), got %.3f (%+v)", r, c)
	}
}

// TestPrecisionGuard_AntonymCleanControlsZeroFPAcrossSeeds locks invariant 6:
// the antonym-CONSISTENT controls (Options.AntonymCleanControls) score ZERO
// false positives. Asserted across SEVERAL seeds so the precision floor is not a
// single-seed coincidence — generate_test.go's TestAntonymCleanControlsScoreZeroFP
// pins the seed-2024 reading; THIS guard widens it to a multi-seed standing
// contract.
//
// Each seed must draw the three load-bearing consistent shapes
// — the cross-modality consistent pair prohibition(accept)+obligation(deny)
// [both demand DENY], the cross-OBJECT guard (deny payment, a distinct decision),
// and the cross-ACTOR guard (accept by one actor, deny by another) — and score
// 0 FP on every one. A future NON-BINARY or LOOSE lexicon entry that started
// flipping polarity on any consistent shape would fire a contradiction on at
// least one seed and trip CI HERE. Skips when z3 is absent.
func TestPrecisionGuard_AntonymCleanControlsZeroFPAcrossSeeds(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the antonym precision floor needs the live solver")
	}
	// Multiple independent seeds. Each must draw the consistent control shapes
	// and score zero false positives.
	seeds := []int64{1, 7, 42, 2024, 99999}
	for _, seed := range seeds {
		specs := Generate(seed, 24, antonymCleanOpts())
		rep := Score(specs, "")
		if rep.Specs == 0 || rep.Unscored != 0 {
			t.Fatalf("seed %d: expected all specs scored, got %+v", seed, rep)
		}
		// Guard against a vacuous pass: each seed must actually plant the three
		// load-bearing consistent shapes, or the 0-FP reading proves nothing.
		sawCrossModality := false // prohibition(accept) + obligation(deny)
		sawCrossObject := false   // antonym verb on a DISTINCT object ("deny payment")
		sawCrossActor := false    // obligation(deny) carried by antonymCrossActor2
		for _, s := range specs {
			acceptKinds := map[dsl.Kind]bool{}
			denyKinds := map[dsl.Kind]bool{}
			for _, p := range s.Doc.Paragraphs {
				for _, cn := range p.Constraints {
					switch cn.Action {
					case antonymAccept:
						acceptKinds[cn.Kind] = true
					case antonymDeny:
						denyKinds[cn.Kind] = true
						if cn.Actor == antonymCrossActor2 && cn.Kind == dsl.KindObligation {
							sawCrossActor = true
						}
					case antonymDenyCross:
						sawCrossObject = true
					}
				}
			}
			// The cross-modality consistent pair: accept as prohibition AND deny as
			// obligation both appear (prohibition(accept) ≡ obligation(deny)).
			if acceptKinds[dsl.KindProhibition] && denyKinds[dsl.KindObligation] {
				sawCrossModality = true
			}
		}
		if !sawCrossModality {
			t.Fatalf("seed %d: antonym-clean controls planted no cross-modality consistent pair "+
				"(prohibition(accept)+obligation(deny)); precision assertion would be vacuous", seed)
		}
		if !sawCrossObject {
			t.Fatalf("seed %d: antonym-clean controls planted no cross-OBJECT guard (%q); precision assertion would be vacuous", seed, antonymDenyCross)
		}
		if !sawCrossActor {
			t.Fatalf("seed %d: antonym-clean controls planted no cross-ACTOR guard (obligation %q by %q); precision assertion would be vacuous", seed, antonymDeny, antonymCrossActor2)
		}
		if rep.Overall.FP != 0 {
			t.Errorf("seed %d: antonym-clean controls must score 0 FP, got FP=%d (%+v).\n"+
				"A loose/non-binary antonym lexicon entry has begun flipping polarity on a CONSISTENT "+
				"shape (cross-modality, cross-object, or cross-actor). Revert it.", seed, rep.Overall.FP, rep.Overall)
		}
		if rep.Overall.TP != 0 || rep.Overall.FN != 0 {
			t.Errorf("seed %d: clean controls carry no gold: want TP=0 FN=0, got TP=%d FN=%d", seed, rep.Overall.TP, rep.Overall.FN)
		}
	}
}

// TestPrecisionGuard_AntonymBoundaryFixtures locks invariant 7: the three
// antonym-relevant OAuth boundary fixtures hold their outcomes under the antonym sign-fold.
// The canonical fixtures and their full prose live in boundary_test.go
// (TestStubLiftBoundary_OAuth*); this guard reconstructs the SAME crafted lifts
// and re-asserts the load-bearing contradiction counts so a CI failure in THIS
// precision suite names the recall/precision contract that broke. Keep in sync
// with boundary_test.go: same actor, same actions, same codeReusedCond
// antecedent.
//
//   - oauth-antecedent-preserved: obligation(accept)+obligation(deny) under ONE
//     shared antecedent — same-modality antonym, now CAUGHT (exactly one
//     contradiction). The recall win the antonym sign-fold delivers on the boundary.
//   - oauth-antonym-consistent: prohibition(accept)+obligation(deny) under ONE
//     antecedent — cross-modality CONSISTENT (both demand DENY), a PERMANENT
//     MISS. the antonym sign-fold must NEVER fire here — a hit is a FALSE POSITIVE.
//   - oauth-mutant-as-lifted: the dropped-antecedent real lift — STILL a MISS.
//     the antonym sign-fold's SIGN fold must not over-reach into lift reconstruction.
func TestPrecisionGuard_AntonymBoundaryFixtures(t *testing.T) {
	const authServer = "the authorization server"

	// oauth-antecedent-preserved: same-modality antonym, CAUGHT (1 contradiction).
	t.Run("antecedent_preserved_CAUGHT", func(t *testing.T) {
		const file = "oauth-antecedent-preserved-guard.md"
		b := &builder{file: file}
		b.add([]dsl.Constraint{{
			ID: cid(file, 0, 0), Kind: dsl.KindObligation,
			Actor: authServer, Action: "accept request", When: codeReusedCond(),
		}})
		b.add([]dsl.Constraint{{
			ID: cid(file, 1, 0), Kind: dsl.KindObligation,
			Actor: authServer, Action: "deny request", When: codeReusedCond(),
		}})
		// countContradictions (boundary_test.go) skips on solve.ErrZ3NotFound.
		if got := countContradictions(t, b.document()); got != 1 {
			t.Fatalf("oauth-antecedent-preserved: found %d contradiction(s), MUST be 1.\n"+
				"This is obligation(accept)+obligation(deny) under one antecedent — a same-modality "+
				"antonym the antonym sign-fold recovers (¬D ∧ D = UNSAT). If it misses, the antonym sign-fold "+
				"regressed: check dsl.ResolveAntonym and lower.actLiteral/addConstraint. "+
				"See boundary_test.go:TestStubLiftBoundary_OAuthAntecedentPreserved.", got)
		}
	})

	// oauth-antonym-consistent: cross-modality consistent, PERMANENT MISS (0 FP).
	t.Run("antonym_consistent_stays_MISS", func(t *testing.T) {
		const file = "oauth-antonym-consistent-guard.md"
		b := &builder{file: file}
		b.add([]dsl.Constraint{{
			ID: cid(file, 0, 0), Kind: dsl.KindProhibition,
			Actor: authServer, Action: "accept request", When: codeReusedCond(),
		}})
		b.add([]dsl.Constraint{{
			ID: cid(file, 1, 0), Kind: dsl.KindObligation,
			Actor: authServer, Action: "deny request", When: codeReusedCond(),
		}})
		if got := countContradictions(t, b.document()); got != 0 {
			t.Fatalf("oauth-antonym-consistent: found %d contradiction(s), MUST be 0.\n"+
				"prohibition(accept)+obligation(deny) is CONSISTENT (both demand DENY; D ∧ D = SAT). "+
				"A hit is a FALSE POSITIVE — the antonym SIGN logic is inverted (prohibition must "+
				"flip obligation's sense). Fix lower.actLiteral/addConstraint. "+
				"See boundary_test.go:TestStubLiftBoundary_OAuthAntonymConsistent.", got)
		}
	})

	// oauth-mutant-as-lifted: dropped antecedent, STILL a MISS (no over-reach).
	t.Run("mutant_as_lifted_stays_MISS", func(t *testing.T) {
		const file = "oauth-mutant-as-lifted-antonym-guard.md"
		b := &builder{file: file}
		b.add([]dsl.Constraint{{
			ID: cid(file, 0, 0), Kind: dsl.KindProhibition,
			Actor: authServer, Action: "accept request", When: codeReusedCond(),
		}})
		b.add([]dsl.Constraint{{
			ID: cid(file, 1, 0), Kind: dsl.KindMutualExclusion,
			Actor: authServer, Action: "deny request", When: nil, // dropped antecedent
		}})
		if got := countContradictions(t, b.document()); got != 0 {
			t.Fatalf("oauth-mutant-as-lifted: found %d contradiction(s), MUST be 0.\n"+
				"The real lift dropped the When antecedent and drifted accept/deny — UNRECOVERABLE "+
				"lift-fidelity loss. the antonym sign-fold's SIGN fold has over-reached into lift reconstruction; "+
				"revert the offending entry. See boundary_test.go:TestStubLiftBoundary_OAuthMutantAsLifted.", got)
		}
	})
}

// TestPrecisionGuard_TimingLockstepCollidesAndStaysSeparate locks invariant 8 at
// the SOLVE level: the timing-lockstep canonicalisation that keys the Int time
// variable on actor + CanonicalizeAction(action) must make a timing-obfuscated
// contradiction COLLIDE (UNSAT) while a genuinely-distinct timing action stays
// SEPARATE (SAT, 0 FP).
//
// The script-level proof (one shared Int var declaration / two distinct ones)
// lives in internal/lower/lower_test.go:
// TestLowerTimingActionCanonicalizationCollides. This guard COMPLEMENTS it by
// driving the SAME two shapes through the full lower -> solve chain and asserting
// the solve outcome, so a regression in the timing key surfaces as a recall (or
// precision) failure in THIS suite, not only as a script-shape mismatch.
//
//   - COLLISION: "respond within" (within <= 5s) + "respond the within" (after
//     >= 10s), same actor. The article "the" canonicalizes away, both bounds land
//     on ONE time var, and no integer is both <= 5 and >= 10 — UNSAT (recovered).
//   - 0-FP CONTROL: "respond within" + "respond to within" ("to" is content, not
//     a stop word) key to DISTINCT time vars; the bounds never meet — SAT.
func TestPrecisionGuard_TimingLockstepCollidesAndStaysSeparate(t *testing.T) {
	five, ten := 5, 10
	const actor = "system"

	// COLLISION half: actions equal up to the stop word "the", conflicting bounds.
	collide := &builder{file: "timing-collide-guard.md"}
	collide.add([]dsl.Constraint{{
		ID: cid("timing-collide-guard.md", 0, 0), Kind: dsl.KindTiming,
		Actor: actor, Action: "respond within",
		Timing: &dsl.Timing{Bound: dsl.BoundWithin, MaxSec: &five},
	}})
	collide.add([]dsl.Constraint{{
		ID: cid("timing-collide-guard.md", 1, 0), Kind: dsl.KindTiming,
		Actor: actor, Action: "respond the within",
		Timing: &dsl.Timing{Bound: dsl.BoundAfter, MinSec: &ten},
	}})
	if got := countContradictions(t, collide.document()); got != 1 {
		t.Fatalf("timing lockstep: obfuscated pair found %d contradiction(s), MUST be 1.\n"+
			"\"respond within\" (<=5) and \"respond the within\" (>=10) must canonicalize onto ONE "+
			"time var and go UNSAT. If it misses, the timing-key canonicalisation regressed: "+
			"ensureIntTime must key on actor + CanonicalizeAction(action). "+
			"See lower_test.go:TestLowerTimingActionCanonicalizationCollides.", got)
	}

	// 0-FP CONTROL half: "to" is content, so the actions stay distinct → SAT.
	distinct := &builder{file: "timing-distinct-guard.md"}
	distinct.add([]dsl.Constraint{{
		ID: cid("timing-distinct-guard.md", 0, 0), Kind: dsl.KindTiming,
		Actor: actor, Action: "respond within",
		Timing: &dsl.Timing{Bound: dsl.BoundWithin, MaxSec: &five},
	}})
	distinct.add([]dsl.Constraint{{
		ID: cid("timing-distinct-guard.md", 1, 0), Kind: dsl.KindTiming,
		Actor: actor, Action: "respond to within",
		Timing: &dsl.Timing{Bound: dsl.BoundAfter, MinSec: &ten},
	}})
	if got := countContradictions(t, distinct.document()); got != 0 {
		t.Fatalf("timing lockstep 0-FP: distinct timing actions found %d contradiction(s), MUST be 0.\n"+
			"\"respond within\" and \"respond to within\" denote DIFFERENT acts (\"to\" is content, not "+
			"a stop word) and must key to DISTINCT time vars — a collision here is a FALSE POSITIVE. "+
			"See lower_test.go:TestLowerTimingActionCanonicalizationCollides (0-FP control).", got)
	}
}

// ============================================================================
// actor defaulting (cross-paragraph actor-defaulting: canon.NormalizeActors, applied
// post-lift/pre-lower in the shipped pipeline AND in the scorer for parity,
// --normalize-actors default on) standing contracts. The detailed mechanics
// live in internal/canon/actors_test.go (the NormalizeActors unit contracts),
// internal/corpusgen/actor_drift_test.go (the plant/clean shapes,
// TestActorDriftBandRecoveredByActorDefaulting recall flip, and the single-seed
// TestActorDriftCleanControlsScoreZeroFP precision baseline). The guards below
// pin the load-bearing recall/precision outcomes as standing CI contracts so a
// regression in ANY of them names the broken invariant from THIS precision
// suite, not only its detailed sibling.
//
// The recovery is single-DOCUMENT actor defaulting: when a document names
// exactly ONE distinct actor, every blank-actor constraint is defaulted to it,
// so a dropped-actor half of a genuine contradiction collides with its named
// twin under the shared antecedent (UNSAT, recovered). The PRECISION STORY is
// the single-actor GATE: defaulting fires ONLY on the one-actor shape, never on
// a cross-actor, multi-actor-with-blank, or all-blank document. A future
// relaxation (defaulting inside a 2-actor doc, or overwriting a named actor)
// MUST trip CI here.
//
// All solver-driven guards are z3-gated and skip (not fail) on absent z3.
// ============================================================================

// TestPrecisionGuard_ActorDriftBandRecallRealized locks actor defaulting invariant 1:
// with actor defaulting landed, the actor-drift contradiction band recovers EVERY plant,
// so contradiction recall is exactly 1.000 with no false positive. Before
// actor defaulting this band scored recall 0.000 (the blank-actor half keyed on
// "|action" while the named half keyed on "A|action" — DISTINCT Bools, no
// collision, every plant SAT/MISS); single-document actor defaulting fills the
// blank half with the document's sole named actor A, so both opposed halves key
// on "A|action" under the shared antecedent — UNSAT.
//
// The detailed per-spec UNSAT proof lives in TestActorDriftBandRecoveredByActorDefaulting
// (actor_drift_test.go); this guard pins the standing band-level recall=1.000 /
// FN=0 / FP=0 contract AND adds a NON-VACUITY check the sibling lacks: every
// spec must actually plant the dropped-actor shape (exactly one blank + one
// named opposed half on a shared antecedent), so a recall=1.000 reading cannot
// be vacuously satisfied by a corpus that planted no defaultable blank. A
// loosened defaulter that dropped the collision trips CI here.
func TestPrecisionGuard_ActorDriftBandRecallRealized(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the actor-drift recall measurement needs the live solver")
	}
	specs := Generate(2024, 16, actorDriftOpts())
	rep := Score(specs, "")
	if rep.Specs == 0 || rep.Unscored != 0 {
		t.Fatalf("expected all specs scored, got %+v", rep)
	}

	// Non-vacuity: every spec must plant exactly one blank-actor half and one
	// named-actor half (opposed modalities, shared non-nil When, identical
	// action). Without a defaultable blank colliding onto a named twin, a
	// recall=1.000 reading proves nothing about actor defaulting.
	for _, s := range specs {
		halves := plantedConstraints(t, s)
		if len(halves) != 2 {
			t.Fatalf("spec %s: actor-drift plant must carry 2 halves, got %d", s.Doc.SourceFile, len(halves))
		}
		blanks, named := 0, 0
		for _, h := range halves {
			if h.Actor == actorDriftBlank {
				blanks++
			} else {
				named++
			}
		}
		if blanks != 1 || named != 1 {
			t.Fatalf("spec %s: defaulting needs exactly one blank + one named half "+
				"(blanks=%d named=%d); recall assertion would be vacuous", s.Doc.SourceFile, blanks, named)
		}
		if halves[0].Action != halves[1].Action || halves[0].When == nil ||
			!reflect.DeepEqual(halves[0].When, halves[1].When) {
			t.Fatalf("spec %s: actor-drift halves must share action + non-nil When", s.Doc.SourceFile)
		}
	}

	c := rep.ByKind[KindContradiction]
	if c.FN != 0 {
		t.Errorf("actor-drift recall not realized: %d plant(s) stayed a MISS (FN), want 0 (%+v)", c.FN, c)
	}
	if c.TP != len(specs) {
		t.Errorf("actor-drift recall not realized: TP=%d, want %d (every plant a TP) (%+v)", c.TP, len(specs), c)
	}
	if c.FP != 0 {
		t.Errorf("actor-drift band must stay 0 FP, got FP=%d (%+v)", c.FP, c)
	}
	if r := c.Recall(); r != 1.0 {
		t.Errorf("actor-drift-band recall MUST be 1.000 after actor defaulting, got %.3f (%+v).\n"+
			"The single-document actor-defaulting (canon.NormalizeActors) has stopped recovering the "+
			"dropped-actor collision. See actor_drift_test.go:TestActorDriftBandRecoveredByActorDefaulting.", r, c)
	}
}

// TestPrecisionGuard_ActorDriftCleanControlsZeroFPAcrossSeeds locks actor defaulting
// invariant 2: the three actor-drift CLEAN controls score ZERO false positives,
// asserted across SEVERAL seeds so the precision floor is not a single-seed
// coincidence. actor_drift_test.go's TestActorDriftCleanControlsScoreZeroFP
// pins the seed-2024 reading; THIS guard widens it to a multi-seed standing
// contract and adds a per-shape NON-VACUITY check so each seed is proven to have
// actually planted all three tripwires.
//
// The three shapes — and why single-document defaulting must NEVER fire on any
// of them (so a future relaxation trips CI HERE):
//
//   - CROSS-ACTOR: two genuinely-DISTINCT named actors on the same action/When.
//     There is no blank to default; defaulting must not overwrite a named actor.
//     A relaxation that overwrote a named actor would collide the two halves =>
//     spurious contradiction => FP.
//   - MULTI-ACTOR-with-blank: a blank obligation + a named prohibition, in a
//     document that ALSO names a SECOND distinct actor. >=2 distinct named actors
//     means the single-actor GATE is closed: NormalizeActors is a no-op, the
//     blank stays "|action" distinct from "A|action" => SAT. A relaxation that
//     defaulted the blank to one of the named actors anyway => FP.
//   - ALL-BLANK: every actor blank, opposed antecedents. ZERO distinct named
//     actors => no anchor to default to => no-op => SAT.
//
// A loosened gate (defaulting in a >=2-actor doc, or overwriting a named actor)
// fires a contradiction on at least one seed/shape and trips CI here. Skips when
// z3 is absent.
func TestPrecisionGuard_ActorDriftCleanControlsZeroFPAcrossSeeds(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the actor-drift precision floor needs the live solver")
	}
	// Multiple independent seeds. Each must draw all three control shapes and
	// score zero false positives.
	seeds := []int64{1, 7, 42, 2024, 99999}
	for _, seed := range seeds {
		specs := Generate(seed, 24, actorDriftCleanOpts())
		rep := Score(specs, "")
		if rep.Specs == 0 || rep.Unscored != 0 {
			t.Fatalf("seed %d: expected all specs scored, got %+v", seed, rep)
		}

		// Guard against a vacuous pass: each seed must actually plant all three
		// load-bearing control shapes, or the 0-FP reading proves nothing.
		sawCrossActor := false          // two DISTINCT named actors on actorDriftActionA
		sawMultiActorWithBlank := false // blank obl + named pro on actorDriftActionB, >=2 named actors
		sawAllBlank := false            // both halves blank on actorDriftActionC
		for _, s := range specs {
			var aOblActor, aProActor string
			sawBlankOblB, sawNamedProB := false, false
			sawBlankOblC, sawBlankProC := false, false
			namedActors := map[string]bool{}
			for _, p := range s.Doc.Paragraphs {
				for _, c := range p.Constraints {
					if c.Actor != actorDriftBlank {
						namedActors[c.Actor] = true
					}
					switch c.Action {
					case actorDriftActionA:
						if c.Kind == dsl.KindObligation {
							aOblActor = c.Actor
						}
						if c.Kind == dsl.KindProhibition {
							aProActor = c.Actor
						}
					case actorDriftActionB:
						if c.Kind == dsl.KindObligation && c.Actor == actorDriftBlank {
							sawBlankOblB = true
						}
						if c.Kind == dsl.KindProhibition && c.Actor == actorDriftActorA {
							sawNamedProB = true
						}
					case actorDriftActionC:
						if c.Kind == dsl.KindObligation && c.Actor == actorDriftBlank {
							sawBlankOblC = true
						}
						if c.Kind == dsl.KindProhibition && c.Actor == actorDriftBlank {
							sawBlankProC = true
						}
					}
				}
			}
			if aOblActor != "" && aProActor != "" && aOblActor != aProActor {
				sawCrossActor = true
			}
			if sawBlankOblB && sawNamedProB && len(namedActors) >= 2 {
				sawMultiActorWithBlank = true
			}
			if sawBlankOblC && sawBlankProC {
				sawAllBlank = true
			}
		}
		if !sawCrossActor {
			t.Fatalf("seed %d: actor-drift-clean controls planted no CROSS-ACTOR shape "+
				"(two distinct named actors on %q); precision assertion would be vacuous", seed, actorDriftActionA)
		}
		if !sawMultiActorWithBlank {
			t.Fatalf("seed %d: actor-drift-clean controls planted no MULTI-ACTOR-with-blank shape "+
				"(blank obl + named pro on %q with >=2 named actors); precision assertion would be vacuous", seed, actorDriftActionB)
		}
		if !sawAllBlank {
			t.Fatalf("seed %d: actor-drift-clean controls planted no ALL-BLANK shape "+
				"(blank obl + blank pro on %q); precision assertion would be vacuous", seed, actorDriftActionC)
		}

		if rep.Overall.FP != 0 {
			t.Errorf("seed %d: actor-drift-clean controls must score 0 FP, got FP=%d (%+v).\n"+
				"The single-actor GATE has relaxed: canon.NormalizeActors is defaulting inside a "+
				">=2-actor document, or overwriting a named actor, manufacturing a false contradiction on a "+
				"CROSS-ACTOR, MULTI-ACTOR-with-blank, or ALL-BLANK shape. Revert it. "+
				"See canon/actors_test.go and actor_drift_test.go:TestActorDriftCleanControlsScoreZeroFP.", seed, rep.Overall.FP, rep.Overall)
		}
		if rep.Overall.TP != 0 || rep.Overall.FN != 0 {
			t.Errorf("seed %d: clean controls carry no gold: want TP=0 FN=0, got TP=%d FN=%d", seed, rep.Overall.TP, rep.Overall.FN)
		}
	}
}

// TestPrecisionGuard_NormalizeActorsSingleActorGate locks the precision story of
// actor defaulting directly at the transform, with no solver: the single-document
// actor-defaulting GATE. This is the standing CI pin — a
// future relaxation (defaulting inside a 2-actor doc, or OVERWRITING a named
// actor) MUST trip CI here. The detailed unit contracts live in
// canon/actors_test.go; this guard re-asserts the two load-bearing precision
// gates (multi-actor no-op, named-actor never overwritten) so a relaxation
// surfaces in the precision suite, not only in the canon unit test.
func TestPrecisionGuard_NormalizeActorsSingleActorGate(t *testing.T) {
	cond := func() *dsl.Condition {
		return &dsl.Condition{Variable: "state", Op: dsl.OpEq, Value: "ready"}
	}
	doc := func(cs ...dsl.Constraint) dsl.Document {
		return dsl.Document{
			SchemaVersion: dsl.SchemaVersion,
			SourceFile:    "precision-guard-actor-gate.md",
			Paragraphs:    []dsl.Paragraph{{Hash: "h0", Constraints: cs}},
		}
	}
	actorsOf := func(d dsl.Document) []string {
		var out []string
		for _, p := range d.Paragraphs {
			for _, c := range p.Constraints {
				out = append(out, c.Actor)
			}
		}
		return out
	}

	// Gate (1): a TWO-actor document is a NO-OP. The blank stays blank — defaulting
	// must NOT guess which named actor the dropped half meant. A relaxation that
	// defaulted here would collide the blank+named halves => spurious contradiction.
	t.Run("two_actor_doc_is_noop", func(t *testing.T) {
		in := doc(
			dsl.Constraint{ID: "c0", Kind: dsl.KindObligation, Actor: "", Action: "grant token", When: cond()},
			dsl.Constraint{ID: "c1", Kind: dsl.KindProhibition, Actor: "server", Action: "grant token", When: cond()},
			dsl.Constraint{ID: "c2", Kind: dsl.KindObligation, Actor: "client", Action: "send request"},
		)
		out := canon.NormalizeActors(in)
		want := []string{"", "server", "client"}
		if got := actorsOf(out); !reflect.DeepEqual(got, want) {
			t.Fatalf("single-actor GATE relaxed: two-actor doc must be a no-op, got %v want %v.\n"+
				"NormalizeActors is defaulting inside a >=2-actor document — this manufactures false "+
				"positives on legitimately cross-actor specs. Restore the len(named)==1 gate.", got, want)
		}
	})

	// Gate (2): a NAMED actor is NEVER overwritten. This must be tested in a
	// MULTI-actor document — in a single-actor doc "fill blanks with the anchor"
	// and "overwrite everyone with the anchor" are OBSERVATIONALLY IDENTICAL
	// (the sole named actor IS the anchor), so a blanket-overwrite relaxation is
	// undetectable there. Here the two named actors DIFFER from each other, so a
	// relaxation that overwrote named actors (e.g. dropping the `Actor == ""`
	// fill condition) would rewrite at least one named actor to the other and the
	// DeepEqual trips. Because the doc names two actors, the single-actor gate
	// also leaves the blank untouched — so the expected output equals the input.
	t.Run("named_actor_never_overwritten", func(t *testing.T) {
		in := doc(
			dsl.Constraint{ID: "c0", Kind: dsl.KindObligation, Actor: "server", Action: "grant token", When: cond()},
			dsl.Constraint{ID: "c1", Kind: dsl.KindProhibition, Actor: "client", Action: "grant token", When: cond()},
			dsl.Constraint{ID: "c2", Kind: dsl.KindObligation, Actor: "", Action: "revoke token"},
		)
		out := canon.NormalizeActors(in)
		want := []string{"server", "client", ""}
		if got := actorsOf(out); !reflect.DeepEqual(got, want) {
			t.Fatalf("GATE relaxed: named actors must be preserved (transform never overwrites a "+
				"non-blank actor), got %v want %v. NormalizeActors is rewriting a NAMED actor — "+
				"restore the `Actor == \"\"` fill condition and the len(named)==1 gate.", got, want)
		}
	})

	// Sanity anchor: the GATE still RECOVERS the single-actor case (so the two
	// no-op gates above aren't passing because the transform became inert).
	t.Run("single_actor_still_defaults_blank", func(t *testing.T) {
		in := doc(
			dsl.Constraint{ID: "c0", Kind: dsl.KindObligation, Actor: "", Action: "grant token", When: cond()},
			dsl.Constraint{ID: "c1", Kind: dsl.KindProhibition, Actor: "server", Action: "grant token", When: cond()},
		)
		out := canon.NormalizeActors(in)
		want := []string{"server", "server"}
		if got := actorsOf(out); !reflect.DeepEqual(got, want) {
			t.Fatalf("single-actor recovery broke: blank must default to the sole named actor, got %v want %v", got, want)
		}
	})
}

// ============================================================================
// Multi-antecedent contradiction (via an A∧B joint-satisfiability
// PROBE) standing contracts. lower.Lower emits, per candidate conflicting pair
// (same actor + act, OPPOSITE modality, DIFFERENT antecedents A and B), a
// pair-probe block testing whether A∧B is jointly satisfiable over fresh
// probe-local literals; solve records each verdict out-of-band in
// Result.PairProbes (a probe never flips the overall Status); and
// defect.classifyPairContradictions reports a contradiction citing BOTH
// paragraphs ONLY when the probe is SAT — the conflicting world is reachable.
// A probe that is UNSAT means A and B are mutually exclusive (state == open vs
// state == closed); the rules never co-apply, so NOTHING is reported.
//
// The detailed mechanics live in generate_test.go (band recall + plant shape,
// TestMultiAntecedentScoresAsDetectedOnCurrentCode / TestMultiAntecedentPlantShape;
// the seed-2024 mutually-exclusive 0-FP baseline TestMutuallyExclusiveControlsScoreZeroFP),
// internal/lower/lower_test.go (pair-probe emission + non-candidate pruning),
// internal/defect/defect_test.go (the SAT-probe-yields / UNSAT-probe-suppresses
// classifier unit), and internal/solve/solve_test.go (the parse-level
// PairProbe out-of-band routing). The guards below pin the load-bearing
// recall/precision outcomes as STANDING CI contracts so a regression in any of
// them names the broken invariant from THIS precision suite, not only its
// detailed sibling.
//
// THE PRECISION GATE is the A∧B-satisfiability probe itself: drop it (always
// fire on a same-actor/same-act/opposite-modality pair regardless of antecedent
// reachability) and the mutually-exclusive control flips MISS -> spurious hit.
// TestPrecisionGuard_MultiAntecedentSatisfiabilityProbeStructural is the direct
// structural pin that trips CI on exactly that drop.
//
// All solver-driven guards are z3-gated and skip (not fail) on absent z3.
// ============================================================================

// TestPrecisionGuard_MultiAntecedentBandRecallRealized locks multi-antecedent invariant 1:
// with the A∧B-satisfiability probe landed, the multi_antecedent contradiction
// band recovers EVERY plant, so contradiction recall is exactly 1.000 with no
// false positive. Before the probe this band scored recall 0.000 (each antecedent's
// check-block solved in isolation stayed SAT, so the two-different-antecedent
// obligation/prohibition never collided — every plant scored a MISS); the joint
// A∧B probe forms the world where both antecedents hold and reports the
// genuine collision.
//
// The seed-2024 per-spec recall reading is pinned in generate_test.go's
// TestMultiAntecedentScoresAsDetectedOnCurrentCode; THIS guard pins the standing
// band-level recall=1.000 / FN=0 / FP=0 contract AND adds a NON-VACUITY check
// the sibling lacks: every spec must actually plant the two-DIFFERENT-variable
// jointly-satisfiable shape (so a recall=1.000 reading cannot be vacuously
// satisfied by a corpus that planted a single-variable / mutually-exclusive
// pair), and at least one SAT pair probe must be the surfacing mechanism (the
// overall solve stays SAT — the conflict lives only in the probe). A loosened
// detector that dropped the probe trips CI here.
func TestPrecisionGuard_MultiAntecedentBandRecallRealized(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the multi-antecedent recall measurement needs the live solver")
	}
	specs := Generate(2024, 16, multiAntecedentOpts())
	rep := Score(specs, "")
	if rep.Specs == 0 || rep.Unscored != 0 {
		t.Fatalf("expected all specs scored, got %+v", rep)
	}

	// Non-vacuity: every spec must plant exactly two opposed-modality halves on
	// ONE shared actor + act, gated on TWO DIFFERENT antecedent variables (so
	// A∧B is jointly satisfiable — distinct variables, NOT two values of one).
	// Without a jointly-satisfiable pair, a recall=1.000 reading proves nothing
	// about the A∧B probe.
	for _, s := range specs {
		halves := plantedConstraints(t, s)
		if len(halves) != 2 {
			t.Fatalf("spec %s: multi-antecedent plant must carry 2 halves, got %d", s.Doc.SourceFile, len(halves))
		}
		a, b := halves[0], halves[1]
		if !((a.Kind == dsl.KindObligation && b.Kind == dsl.KindProhibition) ||
			(a.Kind == dsl.KindProhibition && b.Kind == dsl.KindObligation)) {
			t.Fatalf("spec %s: halves must be opposed modalities, got %s / %s", s.Doc.SourceFile, a.Kind, b.Kind)
		}
		if a.Actor != b.Actor || a.Action != b.Action {
			t.Fatalf("spec %s: halves must share actor + act, got %q/%q and %q/%q",
				s.Doc.SourceFile, a.Actor, b.Actor, a.Action, b.Action)
		}
		if a.When == nil || b.When == nil {
			t.Fatalf("spec %s: both halves must carry an antecedent", s.Doc.SourceFile)
		}
		if a.When.Variable == b.When.Variable {
			t.Fatalf("spec %s: antecedents must gate on DIFFERENT variables (jointly satisfiable), both = %q; "+
				"recall assertion would be vacuous", s.Doc.SourceFile, a.When.Variable)
		}
	}

	c := rep.ByKind[KindContradiction]
	if c.FN != 0 {
		t.Errorf("multi-antecedent recall not realized: %d plant(s) stayed a MISS (FN), want 0 (%+v)", c.FN, c)
	}
	if c.TP != len(specs) {
		t.Errorf("multi-antecedent recall not realized: TP=%d, want %d (every plant a TP) (%+v)", c.TP, len(specs), c)
	}
	if c.FP != 0 {
		t.Errorf("multi-antecedent band must stay 0 FP, got FP=%d (%+v)", c.FP, c)
	}
	if r := c.Recall(); r != 1.0 {
		t.Errorf("multi_antecedent-band recall MUST be 1.000 (A∧B probe surfaces every plant), got %.3f (%+v).\n"+
			"The joint-satisfiability probe has stopped surfacing the two-different-antecedent collision. "+
			"See lower.emitAntecedentPairBlocks / defect.classifyPairContradictions and "+
			"generate_test.go:TestMultiAntecedentScoresAsDetectedOnCurrentCode.", r, c)
	}

	// The surfacing MECHANISM must be a SAT pair probe with the overall solve
	// staying SAT (the conflict lives in the probe, never in an unsat core). A
	// regression that flipped the band UNSAT — or that surfaced it through an
	// ordinary block — would still read recall=1.000 above but breaks the
	// load-bearing out-of-band-probe contract; pin it explicitly.
	for _, s := range specs {
		doc := canon.NormalizeActors(s.Doc)
		script := lower.Lower(doc.Paragraphs)
		res, err := solve.Check(context.Background(), script, solve.Options{})
		if err != nil {
			t.Fatalf("spec %s: solve error: %v", s.Doc.SourceFile, err)
		}
		if res.Status != solve.StatusSat {
			t.Errorf("spec %s: multi-antecedent plant overall status = %s, want sat "+
				"(the conflict must live ONLY in the A∧B probe, not an unsat core)", s.Doc.SourceFile, res.Status)
		}
		anySat := false
		for _, p := range res.PairProbes {
			if p.Sat {
				anySat = true
			}
		}
		if !anySat {
			t.Errorf("spec %s: no SAT pair probe — the jointly-satisfiable contradiction was not surfaced "+
				"by the A∧B probe", s.Doc.SourceFile)
		}
	}
}

// TestPrecisionGuard_MutuallyExclusiveControlsZeroFPAcrossSeeds locks multi-antecedent
// invariant 2 — THE precision gate. The MutuallyExclusiveAntecedentControls
// tripwire (an obligation and a prohibition on the SAME actor + SAME act, gated
// on ONE variable at TWO mutually-exclusive values: state == open vs state ==
// closed) must score ZERO false positives, asserted across SEVERAL seeds so the
// precision floor is not a single-seed coincidence. generate_test.go's
// TestMutuallyExclusiveControlsScoreZeroFP pins the seed-2024 reading; THIS
// guard widens it to a multi-seed standing contract and adds a NON-VACUITY check
// so each seed is proven to have actually planted the mutually-exclusive
// tripwire.
//
// state == open and state == closed can NEVER both hold, so the A∧B probe over
// the two antecedents is UNSAT and the obligation/prohibition NEVER co-apply —
// it is not a contradiction. A detector that dropped the A∧B-satisfiability
// probe (firing on any same-actor/same-act/opposite-modality pair regardless of
// antecedent reachability) would manufacture a false contradiction here on at
// least one seed and trip CI. Skips when z3 is absent.
func TestPrecisionGuard_MutuallyExclusiveControlsZeroFPAcrossSeeds(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the multi-antecedent precision floor needs the live solver")
	}
	// Multiple independent seeds. Each must draw the mutually-exclusive tripwire
	// and score zero false positives.
	seeds := []int64{1, 7, 42, 2024, 99999}
	for _, seed := range seeds {
		specs := Generate(seed, 24, multiExclusiveCleanOpts())
		rep := Score(specs, "")
		if rep.Specs == 0 || rep.Unscored != 0 {
			t.Fatalf("seed %d: expected all specs scored, got %+v", seed, rep)
		}

		// Guard against a vacuous pass: each seed must actually plant the
		// mutually-exclusive tripwire (obligation + prohibition on multiExclAction,
		// same actor, antecedents on multiExclVar at the two exclusive values), or
		// the 0-FP reading proves nothing.
		sawTripwire := false
		for _, s := range specs {
			var oblWhen, proWhen *dsl.Condition
			var oblActor, proActor string
			for _, p := range s.Doc.Paragraphs {
				for _, c := range p.Constraints {
					if c.Action != multiExclAction {
						continue
					}
					switch c.Kind {
					case dsl.KindObligation:
						oblWhen, oblActor = c.When, c.Actor
					case dsl.KindProhibition:
						proWhen, proActor = c.When, c.Actor
					}
				}
			}
			if oblWhen == nil || proWhen == nil {
				continue
			}
			if oblActor == proActor &&
				oblWhen.Variable == multiExclVar && proWhen.Variable == multiExclVar &&
				oblWhen.Value != proWhen.Value {
				sawTripwire = true
				break
			}
		}
		if !sawTripwire {
			t.Fatalf("seed %d: mutually-exclusive controls planted no tripwire "+
				"(obl+pro on %q, same actor, %q at two exclusive values); precision assertion would be vacuous",
				seed, multiExclAction, multiExclVar)
		}

		if rep.Overall.FP != 0 {
			t.Errorf("seed %d: mutually-exclusive controls must score 0 FP, got FP=%d (%+v).\n"+
				"The A∧B-satisfiability probe has been dropped: the detector is firing on a same-actor / "+
				"same-act / opposite-modality pair whose antecedents (state == open vs state == closed) are "+
				"MUTUALLY EXCLUSIVE and can never co-apply. Restore the probe-SAT gate in "+
				"defect.classifyPairContradictions. See generate_test.go:TestMutuallyExclusiveControlsScoreZeroFP.",
				seed, rep.Overall.FP, rep.Overall)
		}
		if rep.Overall.TP != 0 || rep.Overall.FN != 0 {
			t.Errorf("seed %d: clean controls carry no gold: want TP=0 FN=0, got TP=%d FN=%d", seed, rep.Overall.TP, rep.Overall.FN)
		}
	}
}

// TestPrecisionGuard_MultiAntecedentSatisfiabilityProbeStructural is the direct
// STRUCTURAL pin: a hand-built document with MUTUALLY
// EXCLUSIVE antecedents on a conflicting act yields NO contradiction, while a
// hand-built document with JOINTLY-SATISFIABLE antecedents on the SAME
// conflicting act DOES — so a future drop of the A∧B-satisfiability probe trips
// CI HERE. The two halves of each doc are identical in every respect that
// matters to the candidate-pair test (same actor, same act, opposite modality);
// the ONLY discriminator is whether the two antecedents can jointly hold. If the
// probe is removed and the detector fires on the structural pair alone, the
// mutually-exclusive half flips 0 -> 1 and this guard fails — naming exactly the
// dropped precision invariant.
//
// Both halves carry the SAME explicit actor, so countContradictions
// (lower.Lower -> solve.Check -> defect.Classify, no actor normalisation needed)
// exercises the full shipped detection chain. Skips on absent z3.
func TestPrecisionGuard_MultiAntecedentSatisfiabilityProbeStructural(t *testing.T) {
	const actor = "the controller"
	const act = "release the lock"

	// MUTUALLY EXCLUSIVE: ONE variable, TWO values — state == open ∧ state ==
	// closed is UNSAT, so the obligation and prohibition never co-apply. The
	// A∧B probe is UNSAT => NO contradiction.
	t.Run("mutually_exclusive_antecedents_NO_contradiction", func(t *testing.T) {
		const file = "multi-ant-mutex-structural-guard.md"
		b := &builder{file: file}
		b.add([]dsl.Constraint{{
			ID: cid(file, 0, 0), Kind: dsl.KindObligation,
			Actor: actor, Action: act,
			When: &dsl.Condition{Variable: multiExclVar, Op: dsl.OpEq, Value: multiExclValOpen},
		}})
		b.add([]dsl.Constraint{{
			ID: cid(file, 1, 0), Kind: dsl.KindProhibition,
			Actor: actor, Action: act,
			When: &dsl.Condition{Variable: multiExclVar, Op: dsl.OpEq, Value: multiExclValClosed},
		}})
		if got := countContradictions(t, b.document()); got != 0 {
			t.Fatalf("mutually-exclusive antecedents found %d contradiction(s), MUST be 0.\n"+
				"obligation(%s when %s==%s) + prohibition(%s when %s==%s) on the SAME actor+act have "+
				"antecedents that can NEVER both hold — the A∧B probe is UNSAT, so this is not a "+
				"contradiction. A hit means the A∧B-satisfiability probe was DROPPED (the detector is "+
				"firing on the structural pair alone). Restore the probe-SAT gate in "+
				"defect.classifyPairContradictions.",
				got, act, multiExclVar, multiExclValOpen, act, multiExclVar, multiExclValClosed)
		}
	})

	// JOINTLY SATISFIABLE: TWO DIFFERENT variables — role == admin ∧ mode ==
	// maintenance is SAT, so the conflicting world is reachable. The A∧B probe
	// is SAT => exactly ONE contradiction, citing both paragraphs.
	t.Run("jointly_satisfiable_antecedents_one_contradiction", func(t *testing.T) {
		const file = "multi-ant-joint-structural-guard.md"
		b := &builder{file: file}
		b.add([]dsl.Constraint{{
			ID: cid(file, 0, 0), Kind: dsl.KindObligation,
			Actor: actor, Action: act,
			When: &dsl.Condition{Variable: multiAntVarA, Op: dsl.OpEq, Value: multiAntValA},
		}})
		b.add([]dsl.Constraint{{
			ID: cid(file, 1, 0), Kind: dsl.KindProhibition,
			Actor: actor, Action: act,
			When: &dsl.Condition{Variable: multiAntVarB, Op: dsl.OpEq, Value: multiAntValB},
		}})
		if got := countContradictions(t, b.document()); got != 1 {
			t.Fatalf("jointly-satisfiable antecedents found %d contradiction(s), MUST be 1.\n"+
				"obligation(%s when %s==%s) + prohibition(%s when %s==%s) on the SAME actor+act have "+
				"antecedents over DIFFERENT variables — A∧B is SAT, the conflicting world is reachable, "+
				"so this IS a genuine contradiction. A miss means the A∧B probe stopped surfacing the "+
				"two-different-antecedent collision. See lower.emitAntecedentPairBlocks / "+
				"defect.classifyPairContradictions.",
				got, act, multiAntVarA, multiAntValA, act, multiAntVarB, multiAntValB)
		}
	})
}

// ============================================================================
// PERMISSION Kind (dsl.KindPermission, "<actor> may <act>") standing
// PRECISION contracts. The permission-collision contradiction class was REVERSED:
// a permission is a liberty that
// is never *violated* by a co-applicable prohibition or opposite-sense
// obligation. lower.Lower no longer emits any permission collision probe, and
// defect no longer classifies a permission contradiction. There is therefore NO
// permission recall to assert — the ONLY permission contract is PRECISION: NO
// permission∧opposite-modal shape may EVER yield a contradiction.
//
// The clean-controls guard below is the load-bearing standing tripwire. It covers
// the original controls (permission+obligation, cross-Kind antonym, lone
// permission, mutex antecedents) AND the reversal's headline controls: the
// GUARDED CO-SATISFIABLE shape (the live FP cause) and the
// DEAD-PERMISSION shape (G_p ⇒ G_q, the limiting case). All solver-driven
// guards are z3-gated and skip (not fail) on absent z3.
// ============================================================================

// TestPrecisionGuard_PermissionCleanControlsZeroFPAcrossSeeds is THE load-bearing
// reversal guard. The full permission clean-control batch
// (Options.PermissionCleanControls) scores ZERO false positives, asserted across
// FIVE seeds so the precision floor is not a single-seed coincidence. It includes
// the original controls AND — per the reversal — the GUARDED CO-SATISFIABLE shape
// (5) (permission(store when public) + prohibition(store when no_store), the exact
// FP cause) and the DEAD-PERMISSION shape (7)
// (permission(X) when public∧no_store + prohibition(X) when no_store; G_p ⇒ G_q),
// so both the live FP cause and the dead-permission limiting case are pinned
// by a single across-seeds 0-FP assertion. A regression that re-introduced any
// permission contradiction (e.g. a guard-implication misimplementation, or the
// deferred escalation-as-contradiction) trips CI HERE. Skips when z3 is absent.
func TestPrecisionGuard_PermissionCleanControlsZeroFPAcrossSeeds(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the permission precision floor needs the live solver")
	}
	seeds := []int64{1, 7, 42, 2024, 99999}
	for _, seed := range seeds {
		specs := Generate(seed, 24, permissionCleanOpts())
		rep := Score(specs, "")
		if rep.Specs == 0 || rep.Unscored != 0 {
			t.Fatalf("seed %d: expected all specs scored, got %+v", seed, rep)
		}

		// Guard against a vacuous pass: each seed must actually plant the
		// load-bearing control shapes, including the reversal's headline (5) guarded
		// co-satisfiable and (7) dead-permission shapes, or the 0-FP reading proves
		// nothing.
		sawPermObl := false      // (1) permission + obligation on permAct
		sawCrossAntonym := false // (2) permission(may-accept) + prohibition(deny)
		sawLonePerm := false     // (3) lone permission ("emit a warning")
		sawMutexPerm := false    // (4) permission + prohibition on "rotate the key"
		sawGuardedCosat := false // (5) permission + prohibition on "store the response"
		sawDeadPerm := false     // (7) dead permission on "cache the response" (WhenAll)
		for _, s := range specs {
			permActs := map[string]bool{}
			oblActs := map[string]bool{}
			proActs := map[string]bool{}
			deadGuardSubsumed := false
			for _, p := range s.Doc.Paragraphs {
				for _, c := range p.Constraints {
					switch c.Kind {
					case dsl.KindPermission:
						permActs[c.Action] = true
						if c.Action == "cache the response" {
							for _, g := range c.WhenAll {
								if g.Variable == "no_store" {
									deadGuardSubsumed = true
								}
							}
						}
					case dsl.KindObligation:
						oblActs[c.Action] = true
					case dsl.KindProhibition:
						proActs[c.Action] = true
					}
				}
			}
			if permActs[permAct] && oblActs[permAct] {
				sawPermObl = true
			}
			if permActs[permAntonymMay] && proActs[permAntonymPro] {
				sawCrossAntonym = true
			}
			if permActs["emit a warning"] {
				sawLonePerm = true
			}
			if permActs["rotate the key"] && proActs["rotate the key"] {
				sawMutexPerm = true
			}
			if permActs["store the response"] && proActs["store the response"] {
				sawGuardedCosat = true
			}
			if deadGuardSubsumed && proActs["cache the response"] {
				sawDeadPerm = true
			}
		}
		if !sawPermObl {
			t.Fatalf("seed %d: planted no PERMISSION+OBLIGATION shape on %q; precision assertion would be vacuous", seed, permAct)
		}
		if !sawCrossAntonym {
			t.Fatalf("seed %d: planted no CROSS-KIND ANTONYM shape (permission %q + prohibition %q); precision assertion would be vacuous", seed, permAntonymMay, permAntonymPro)
		}
		if !sawLonePerm {
			t.Fatalf("seed %d: planted no LONE-PERMISSION shape (%q); precision assertion would be vacuous", seed, "emit a warning")
		}
		if !sawMutexPerm {
			t.Fatalf("seed %d: planted no MUTUALLY-EXCLUSIVE permission/prohibition shape (%q); precision assertion would be vacuous", seed, "rotate the key")
		}
		if !sawGuardedCosat {
			t.Fatalf("seed %d: planted no GUARDED CO-SATISFIABLE control (5) on %q (the FP cause); reversal assertion would be vacuous", seed, "store the response")
		}
		if !sawDeadPerm {
			t.Fatalf("seed %d: planted no DEAD-PERMISSION control (7) on %q with a guard-subsumed conjunction (G_p ⇒ G_q); the dead-permission assertion would be vacuous", seed, "cache the response")
		}

		if rep.Overall.FP != 0 {
			t.Errorf("seed %d: permission-clean controls must score 0 FP, got FP=%d (%+v).\n"+
				"A permission∧opposite-modal shape (including the guarded co-satisfiable or "+
				"dead-permission case) began producing a contradiction. The permission-collision "+
				"class was REVERSED — it must certify clean.", seed, rep.Overall.FP, rep.Overall)
		}
		if rep.Overall.TP != 0 || rep.Overall.FN != 0 {
			t.Errorf("seed %d: clean controls carry no gold: want TP=0 FN=0, got TP=%d FN=%d", seed, rep.Overall.TP, rep.Overall.FN)
		}
	}
}

// TestPrecisionGuard_PermissionReversalStructural is the direct STRUCTURAL pin
// for the reversal: hand-built permission∧opposite-modal documents — including
// the GUARDED CO-SATISFIABLE shape and the DEAD-PERMISSION shape
// (G_p ⇒ G_q) — each yield ZERO contradictions through the full shipped
// lower -> solve -> classify chain. A regression that re-introduced a permission
// contradiction trips CI HERE naming the exact shape. Skips on absent z3.
func TestPrecisionGuard_PermissionReversalStructural(t *testing.T) {
	const actor = "the gateway"
	cond := func(variable, val string) *dsl.Condition {
		return &dsl.Condition{Variable: variable, Op: dsl.OpEq, Value: val}
	}

	// (unguarded) permission + prohibition on the SAME act + antecedent — clean.
	t.Run("unguarded_permission_vs_prohibition_clean", func(t *testing.T) {
		const file = "perm-unguarded-structural.md"
		b := &builder{file: file}
		b.add([]dsl.Constraint{{ID: cid(file, 0, 0), Kind: dsl.KindPermission,
			Actor: actor, Action: permAct, When: cond("state", "open")}})
		b.add([]dsl.Constraint{{ID: cid(file, 1, 0), Kind: dsl.KindProhibition,
			Actor: actor, Action: permAct, When: cond("state", "open")}})
		if got := countContradictions(t, b.document()); got != 0 {
			t.Fatalf("unguarded permission+prohibition found %d contradiction(s), MUST be 0 (reversed class)", got)
		}
	})

	// (guarded co-satisfiable) the FP cause — distinct, jointly
	// reachable guards over INDEPENDENT vars => clean.
	t.Run("guarded_cosatisfiable_clean", func(t *testing.T) {
		const file = "perm-guarded-cosat-structural.md"
		b := &builder{file: file}
		b.add([]dsl.Constraint{{ID: cid(file, 0, 0), Kind: dsl.KindPermission,
			Actor: actor, Action: permAct, When: cond("public", "true")}})
		b.add([]dsl.Constraint{{ID: cid(file, 1, 0), Kind: dsl.KindProhibition,
			Actor: actor, Action: permAct, When: cond("no_store", "true")}})
		if got := countContradictions(t, b.document()); got != 0 {
			t.Fatalf("guarded co-satisfiable permission+prohibition found %d contradiction(s), MUST be 0 (the FP cause is reversed)", got)
		}
	})

	// (dead permission) G_p ⇒ G_q: the permission's guard is a conjunction that
	// subsumes the prohibition's guard atom (no_store), so granted ⇒ forbidden in
	// every granted state. INTENTIONALLY clean.
	t.Run("dead_permission_clean", func(t *testing.T) {
		const file = "perm-dead-structural.md"
		b := &builder{file: file}
		b.add([]dsl.Constraint{{ID: cid(file, 0, 0), Kind: dsl.KindPermission,
			Actor: actor, Action: permAct, WhenAll: []dsl.Condition{
				{Variable: "public", Op: dsl.OpEq, Value: "true"},
				{Variable: "no_store", Op: dsl.OpEq, Value: "true"},
			}}})
		b.add([]dsl.Constraint{{ID: cid(file, 1, 0), Kind: dsl.KindProhibition,
			Actor: actor, Action: permAct, When: cond("no_store", "true")}})
		if got := countContradictions(t, b.document()); got != 0 {
			t.Fatalf("dead permission (G_p ⇒ G_q) found %d contradiction(s), MUST be 0 (intentionally clean)", got)
		}
	})

	// (opposite-sense obligation) permission(accept) + obligation(deny), distinct
	// guards => clean (prohibition(accept) ≡ obligation(deny)).
	t.Run("opposite_obligation_clean", func(t *testing.T) {
		const file = "perm-opp-obl-structural.md"
		b := &builder{file: file}
		b.add([]dsl.Constraint{{ID: cid(file, 0, 0), Kind: dsl.KindPermission,
			Actor: actor, Action: permAntonymMay, When: cond("role", "admin")}})
		b.add([]dsl.Constraint{{ID: cid(file, 1, 0), Kind: dsl.KindObligation,
			Actor: actor, Action: permAntonymPro, When: cond("mode", "maintenance")}})
		if got := countContradictions(t, b.document()); got != 0 {
			t.Fatalf("permission(accept)+obligation(deny) found %d contradiction(s), MUST be 0 (reversed class)", got)
		}
	})
}

// ============================================================================
// Value domain (numeric_range_clash: dsl.KindValueDomain value-domain bounds,
// recovered via TWO orthogonal mechanisms) standing contracts. The flavor
// (flavorNumericRangeClash, opt-in via Options.ContradictionFlavors; the clean
// tripwires via Options.NumericCleanControls) plants a value-domain
// contradiction of one of two variants:
//
//   - SINGLE-VAR: domain(q, >=, 1) and domain(q, <=, 0) on look-alike surfaces
//     of ONE canonicalized quantity ("serial number" / "serial" fold via
//     dsl.CanonicalizeQuantity). Caught by the UNCONDITIONAL unsat core —
//     the two bounds land in the core under both constraint names.
//   - RATIO: a ceiling domain(q, <=, "3/4·Max") and a violating assignment
//     domain(q, ==, "Max"). Caught by the DomainProbe: lower synthesises the
//     integer-CLEARED form (4·q ≤ 3·M ∧ q = M ∧ reachable range) → UNSAT,
//     recorded as a firing DomainProbe; defect reports it. Per the
//     fragment rule EVERY coefficient is a literal numeral — every emitted
//     product is `(* <numeral> <var>)`, never a fragment-escaping `var·var`
//     term Z3 would SILENTLY DROP (a MISS, never a fire).
//
// The detailed mechanics live in numeric_test.go (the opt-in gate, plant shape,
// prose rendering, the four control shapes, and the SINGLE-seed end-to-end
// TestNumericEndToEnd) and internal/lower/lower_test.go (the ratio-probe
// fire/SAT/boundary blocks and TestMulTermFragmentGuardPanics, the
// fragment guard at the emission seam). The guards below pin the load-bearing
// recall/precision outcomes as STANDING MULTI-SEED CI contracts so a regression
// in the value-domain detector names the broken invariant from THIS precision
// suite, not only its single-seed sibling.
//
// THE PRECISION GATE has two halves. (a) CanonicalizeQuantity must fold the
// look-alike surfaces yet keep genuinely-distinct quantities apart — an
// over-fold manufactures a clash on the different-quantity control. (b) The
// ratio probe must fire ONLY when the assignment provably violates the ceiling
// within the reachable range — a strict-inequality bug would fire on the
// boundary control, and a dropped reachable-range gate would fire on the
// ratio-SAT control. Four clean shapes (compatible domains, different-quantity
// look-alike, ratio-SAT, ratio-boundary) must NEVER be reported.
//
// All solver-driven guards are z3-gated and skip (not fail) on absent z3.
// ============================================================================

// TestPrecisionGuard_NumericRangeClashBandRecallRealized locks value-domain
// invariant 1: with the value-domain detector landed, the numeric_range_clash
// GENUINE plant band recovers EVERY planted value-domain contradiction, so
// contradiction recall is exactly 1.000 with no false positive — asserted across
// FIVE independent seeds so the recall gain is not a single-seed coincidence
// (numeric_test.go's TestNumericEndToEnd pins ONE plant of each variant; THIS
// guard widens it to the standing multi-seed band contract).
//
// A NON-VACUITY check proves BOTH variants are present, non-vacuously, before
// asserting FN=0/FP=0: every spec must plant exactly two KindValueDomain halves
// carrying a DomainBound on ONE canonicalized quantity, and across each seed's
// corpus BOTH the single-var look-alike pair (>= 1 / <= 0) and the ratio
// ceiling+assignment (<= ratio / == ratio) must appear. Without both variants a
// recall=1.000 reading would prove only one mechanism. A loosened detector that
// dropped either mechanism trips CI here. Skips when z3 is absent.
func TestPrecisionGuard_NumericRangeClashBandRecallRealized(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the numeric-range recall measurement needs the live solver")
	}
	seeds := []int64{1, 7, 42, 2024, 99999}
	for _, seed := range seeds {
		specs := Generate(seed, 16, numericOpts())
		rep := Score(specs, "")
		if rep.Specs == 0 || rep.Unscored != 0 {
			t.Fatalf("seed %d: expected all specs scored, got %+v", seed, rep)
		}

		// Non-vacuity: every spec carries two value-domain halves on ONE
		// canonicalized quantity, and BOTH variants are exercised this seed.
		sawSingleVar, sawRatio := false, false
		for _, s := range specs {
			halves := plantedConstraints(t, s)
			if len(halves) != 2 {
				t.Fatalf("seed %d spec %s: numeric plant must carry 2 halves, got %d", seed, s.Doc.SourceFile, len(halves))
			}
			a, b := halves[0], halves[1]
			if a.Kind != dsl.KindValueDomain || b.Kind != dsl.KindValueDomain {
				t.Fatalf("seed %d spec %s: both halves must be value-domain, got %s / %s", seed, s.Doc.SourceFile, a.Kind, b.Kind)
			}
			if a.Bound == nil || b.Bound == nil {
				t.Fatalf("seed %d spec %s: both halves must carry a DomainBound, got %+v / %+v", seed, s.Doc.SourceFile, a.Bound, b.Bound)
			}
			// The two bounds must name the SAME canonicalized quantity — the shared
			// quantity is what makes the cross-paragraph pair a genuine clash.
			if dsl.CanonicalizeQuantity(a.Bound.Var) != dsl.CanonicalizeQuantity(b.Bound.Var) {
				t.Fatalf("seed %d spec %s: halves bound distinct quantities %q / %q; clash would be vacuous",
					seed, s.Doc.SourceFile, a.Bound.Var, b.Bound.Var)
			}
			switch {
			case a.Bound.Op == dsl.OpGe && b.Bound.Op == dsl.OpLe && a.Bound.Value == "1" && b.Bound.Value == "0":
				sawSingleVar = true
			case a.Bound.Op == dsl.OpLe && b.Bound.Op == dsl.OpEq:
				sawRatio = true
			default:
				t.Fatalf("seed %d spec %s: unrecognised numeric plant shape %+v / %+v",
					seed, s.Doc.SourceFile, a.Bound, b.Bound)
			}
		}
		if !sawSingleVar {
			t.Fatalf("seed %d: corpus planted no SINGLE-VAR variant (>= 1 / <= 0 look-alike pair); recall assertion would be vacuous", seed)
		}
		if !sawRatio {
			t.Fatalf("seed %d: corpus planted no RATIO variant (ceiling <= 3/4·Max + assignment == Max); recall assertion would be vacuous", seed)
		}

		c := rep.ByKind[KindContradiction]
		if c.FN != 0 {
			t.Errorf("seed %d: numeric recall not realized: %d plant(s) stayed a MISS (FN), want 0 (%+v)", seed, c.FN, c)
		}
		if c.TP != len(specs) {
			t.Errorf("seed %d: numeric recall not realized: TP=%d, want %d (every plant a TP) (%+v)", seed, c.TP, len(specs), c)
		}
		if c.FP != 0 {
			t.Errorf("seed %d: numeric band must stay 0 FP, got FP=%d (%+v)", seed, c.FP, c)
		}
		if r := c.Recall(); r != 1.0 {
			t.Errorf("seed %d: numeric-range-clash recall MUST be 1.000 (both variants TP), got %.3f (%+v).\n"+
				"The value-domain detector has stopped recovering the single-var unsat core or the "+
				"ratio DomainProbe. See lower.emitDomainProbeBlocks / defect value-domain classify and "+
				"numeric_test.go:TestNumericEndToEnd.", seed, r, c)
		}
	}
}

// TestPrecisionGuard_NumericCleanControlsZeroFPAcrossSeeds locks value-domain
// invariant 2 — THE precision gate. ALL FOUR value-domain must-not-fire controls
// (Options.NumericCleanControls) score ZERO false positives, asserted across
// FIVE seeds so the precision floor is not a single-seed coincidence
// (numeric_test.go's TestNumericEndToEnd pins one seed; THIS guard widens it to a
// multi-seed standing contract and adds a per-shape NON-VACUITY check so each
// seed is proven to have planted all four tripwires).
//
// The four shapes — and why the value-domain detector must NEVER fire on any of
// them (so a future relaxation trips CI HERE):
//
//	(1) COMPATIBLE DOMAINS — domain(q, >=, 0) + domain(q, >=, 1) on ONE
//	    canonicalized quantity. Both lower bounds, jointly SAT (q >= 1). A
//	    detector that flagged two compatible bounds fires here.
//	(2) DIFFERENT-QUANTITY LOOK-ALIKE — domain(q1, >=, 1) + domain(q2, <=, 0) on
//	    two quantities that must NOT canonicalize together (numericQuantityAlt vs
//	    numericQuantityDistinct). An over-folding canonicaliser manufactures a
//	    false clash here.
//	(3) RATIO-SAT — ceiling default <= 3/4·Max + assignment default == Max/2.
//	    The assignment sits UNDER the ceiling => the probe is SAT. A dropped
//	    reachable-range gate would fire here.
//	(4) RATIO-BOUNDARY — ceiling default <= 3/4·Max + assignment default ==
//	    3/4·Max, exactly on the ceiling. <= includes the boundary => SAT. A
//	    strict-inequality bug in the probe would fire here.
//
// A value-domain detector that fired on any of these — by over-folding the
// quantity, flagging compatible bounds, or using a strict ceiling / dropping the
// reachable-range gate — would manufacture a false contradiction on at least one
// seed and trip CI here. Skips when z3 is absent.
func TestPrecisionGuard_NumericCleanControlsZeroFPAcrossSeeds(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the numeric precision floor needs the live solver")
	}
	seeds := []int64{1, 7, 42, 2024, 99999}
	for _, seed := range seeds {
		specs := Generate(seed, 24, numericCleanOpts())
		rep := Score(specs, "")
		if rep.Specs == 0 || rep.Unscored != 0 {
			t.Fatalf("seed %d: expected all specs scored, got %+v", seed, rep)
		}

		// Guard against a vacuous pass: each seed must actually plant all FOUR
		// load-bearing control shapes, or the 0-FP reading proves nothing. The
		// bounds are keyed by "<var>|<op>|<value>", matching how
		// plantNumericRangeCleanControls emits them.
		sawCompatible := false        // (1) compatible domains
		sawDifferentQuantity := false // (2) different-quantity look-alike
		sawRatioSAT := false          // (3) ratio-SAT (assignment under ceiling)
		sawRatioBoundary := false     // (4) ratio-boundary (assignment on ceiling)
		for _, s := range specs {
			bounds := map[string]bool{}
			for _, p := range s.Doc.Paragraphs {
				for _, cn := range p.Constraints {
					if cn.Kind == dsl.KindValueDomain && cn.Bound != nil {
						bounds[cn.Bound.Var+"|"+string(cn.Bound.Op)+"|"+cn.Bound.Value] = true
					}
				}
			}
			// (1) compatible: q >= 0 AND q (alt surface) >= 1 — both lower bounds.
			if bounds[numericQuantity+"|>=|0"] && bounds[numericQuantityAlt+"|>=|1"] {
				sawCompatible = true
			}
			// (2) different-quantity: alt >= 1 AND a DISTINCT quantity <= 0.
			if bounds[numericQuantityAlt+"|>=|1"] && bounds[numericQuantityDistinct+"|<=|0"] {
				sawDifferentQuantity = true
			}
			// (3) ratio-SAT: ceiling <= 3/4·Max AND assignment == Max/2.
			if bounds[numericRatioVar+"|<=|"+numericRatioCeil] && bounds[numericRatioVar+"|==|"+numericRatioOK] {
				sawRatioSAT = true
			}
			// (4) ratio-boundary: ceiling <= 3/4·Max AND assignment == 3/4·Max.
			if bounds[numericRatioVar+"|<=|"+numericRatioCeil] && bounds[numericRatioVar+"|==|"+numericRatioBoundary] {
				sawRatioBoundary = true
			}
		}
		if !sawCompatible {
			t.Fatalf("seed %d: numeric-clean controls planted no COMPATIBLE-DOMAINS shape (%q >= 0 + %q >= 1); precision assertion would be vacuous", seed, numericQuantity, numericQuantityAlt)
		}
		if !sawDifferentQuantity {
			t.Fatalf("seed %d: numeric-clean controls planted no DIFFERENT-QUANTITY look-alike shape (%q >= 1 + %q <= 0); precision assertion would be vacuous", seed, numericQuantityAlt, numericQuantityDistinct)
		}
		if !sawRatioSAT {
			t.Fatalf("seed %d: numeric-clean controls planted no RATIO-SAT shape (%q <= %q + == %q); precision assertion would be vacuous", seed, numericRatioVar, numericRatioCeil, numericRatioOK)
		}
		if !sawRatioBoundary {
			t.Fatalf("seed %d: numeric-clean controls planted no RATIO-BOUNDARY shape (%q <= %q + == %q); precision assertion would be vacuous", seed, numericRatioVar, numericRatioCeil, numericRatioBoundary)
		}

		if rep.Overall.FP != 0 {
			t.Errorf("seed %d: numeric-clean controls must score 0 FP, got FP=%d (%+v).\n"+
				"The value-domain detector has begun firing on a CONSISTENT shape (compatible bounds, a "+
				"different-quantity look-alike over-fold, a satisfiable ratio, or the ratio boundary). "+
				"Restore CanonicalizeQuantity's distinct-quantity separation and the ratio probe's "+
				"reachable-range / non-strict-ceiling gate. See numeric_test.go and "+
				"internal/lower/lower_test.go ratio-probe controls.", seed, rep.Overall.FP, rep.Overall)
		}
		if rep.Overall.TP != 0 || rep.Overall.FN != 0 {
			t.Errorf("seed %d: clean controls carry no gold: want TP=0 FN=0, got TP=%d FN=%d", seed, rep.Overall.TP, rep.Overall.FN)
		}
	}
}

// TestPrecisionGuard_NumericRangeClashStructural is the direct STRUCTURAL pin:
// hand-built documents fix each plant variant to exactly ONE contradiction and
// each control shape to ZERO, isolating the discriminator so a future drop or
// over-reach of the value-domain detector trips CI HERE naming exactly the
// recall or precision invariant that broke. Each half carries no actor (the
// value-domain bound is actor-free), and countContradictions exercises the full
// shipped lower -> solve -> classify chain. Skips on absent z3.
func TestPrecisionGuard_NumericRangeClashStructural(t *testing.T) {
	domainBound := func(file string, idx int, varName string, op dsl.Op, value string) *builder {
		b := &builder{file: file}
		b.add([]dsl.Constraint{{
			ID: cid(file, idx, 0), Kind: dsl.KindValueDomain,
			Bound: &dsl.DomainBound{Var: varName, Op: op, Value: value},
		}})
		return b
	}
	add := func(b *builder, idx int, varName string, op dsl.Op, value string) {
		b.add([]dsl.Constraint{{
			ID: cid(b.file, idx, 0), Kind: dsl.KindValueDomain,
			Bound: &dsl.DomainBound{Var: varName, Op: op, Value: value},
		}})
	}

	// PLANT (single-var): q >= 1 (look-alike surface "serial number") + q <= 0
	// (look-alike surface "serial") fold to ONE quantity — UNSAT core => 1.
	t.Run("single_var_lookalike_one_contradiction", func(t *testing.T) {
		const file = "numeric-singlevar-structural-guard.md"
		b := domainBound(file, 0, numericQuantity, dsl.OpGe, "1")
		add(b, 1, numericQuantityAlt, dsl.OpLe, "0")
		if got := countContradictions(t, b.document()); got != 1 {
			t.Fatalf("single-var look-alike clash found %d contradiction(s), MUST be 1.\n"+
				"domain(%q >= 1) + domain(%q <= 0) fold to ONE canonicalized quantity and cannot be "+
				"jointly satisfied — the unconditional unsat core must report exactly one "+
				"contradiction. A miss means CanonicalizeQuantity stopped folding the look-alike "+
				"surfaces, or the single-var core regressed. See numeric_test.go:TestNumericEndToEnd.",
				got, numericQuantity, numericQuantityAlt)
		}
	})

	// PLANT (ratio): ceiling default <= 3/4·Max + assignment default == Max. The
	// DomainProbe clears the fraction (4·q ≤ 3·M ∧ q = M ∧ reachable) => UNSAT
	// => exactly one contradiction.
	t.Run("ratio_ceiling_vs_assignment_one_contradiction", func(t *testing.T) {
		const file = "numeric-ratio-structural-guard.md"
		b := domainBound(file, 0, numericRatioVar, dsl.OpLe, numericRatioCeil)
		add(b, 1, numericRatioVar, dsl.OpEq, numericRatioViol)
		if got := countContradictions(t, b.document()); got != 1 {
			t.Fatalf("ratio ceiling/assignment clash found %d contradiction(s), MUST be 1.\n"+
				"ceiling(%q <= %q) + assignment(%q == %q) over one quantity: the ratio probe clears "+
				"the fraction (4·q ≤ 3·M ∧ q = M ∧ reachable range) to UNSAT — the assignment provably "+
				"violates the ceiling. A miss means the DomainProbe stopped firing. "+
				"See lower.emitDomainProbeBlocks / numeric_test.go:TestNumericEndToEnd.",
				got, numericRatioVar, numericRatioCeil, numericRatioVar, numericRatioViol)
		}
	})

	// CONTROL (1): compatible domains — q >= 0 + q >= 1, jointly SAT (q >= 1) => 0.
	t.Run("compatible_domains_NO_contradiction", func(t *testing.T) {
		const file = "numeric-compatible-structural-guard.md"
		b := domainBound(file, 0, numericQuantity, dsl.OpGe, "0")
		add(b, 1, numericQuantityAlt, dsl.OpGe, "1")
		if got := countContradictions(t, b.document()); got != 0 {
			t.Fatalf("compatible domains found %d contradiction(s), MUST be 0.\n"+
				"domain(%q >= 0) + domain(%q >= 1) are two LOWER bounds on one quantity — jointly SAT "+
				"(q >= 1). A hit means the detector flagged two compatible bounds.", got, numericQuantity, numericQuantityAlt)
		}
	})

	// CONTROL (2): different-quantity look-alike — q1 >= 1 + q2 <= 0 on quantities
	// that must NOT fold (numericQuantityAlt vs numericQuantityDistinct) => SAT => 0.
	t.Run("different_quantity_lookalike_NO_contradiction", func(t *testing.T) {
		const file = "numeric-distinct-structural-guard.md"
		b := domainBound(file, 0, numericQuantityAlt, dsl.OpGe, "1")
		add(b, 1, numericQuantityDistinct, dsl.OpLe, "0")
		if got := countContradictions(t, b.document()); got != 0 {
			t.Fatalf("different-quantity look-alike found %d contradiction(s), MUST be 0.\n"+
				"domain(%q >= 1) + domain(%q <= 0) bound DISTINCT quantities that must NOT canonicalize "+
				"together — independent Ints, jointly SAT. A hit means CanonicalizeQuantity over-folded "+
				"two genuinely-different quantities, manufacturing a false clash.", got, numericQuantityAlt, numericQuantityDistinct)
		}
	})

	// CONTROL (3): ratio-SAT — ceiling <= 3/4·Max + assignment == Max/2 (UNDER the
	// ceiling) => probe SAT => 0.
	t.Run("ratio_sat_NO_contradiction", func(t *testing.T) {
		const file = "numeric-ratiosat-structural-guard.md"
		b := domainBound(file, 0, numericRatioVar, dsl.OpLe, numericRatioCeil)
		add(b, 1, numericRatioVar, dsl.OpEq, numericRatioOK)
		if got := countContradictions(t, b.document()); got != 0 {
			t.Fatalf("ratio-SAT found %d contradiction(s), MUST be 0.\n"+
				"ceiling(%q <= %q) + assignment(%q == %q): the assignment sits UNDER the ceiling, the "+
				"ratio probe is SAT and must NOT be reported. A hit means the reachable-range gate was "+
				"dropped or the probe inverted its verdict.", got, numericRatioVar, numericRatioCeil, numericRatioVar, numericRatioOK)
		}
	})

	// CONTROL (4): ratio-boundary — ceiling <= 3/4·Max + assignment == 3/4·Max
	// (EXACTLY on the ceiling; <= includes it) => probe SAT => 0.
	t.Run("ratio_boundary_NO_contradiction", func(t *testing.T) {
		const file = "numeric-ratioboundary-structural-guard.md"
		b := domainBound(file, 0, numericRatioVar, dsl.OpLe, numericRatioCeil)
		add(b, 1, numericRatioVar, dsl.OpEq, numericRatioBoundary)
		if got := countContradictions(t, b.document()); got != 0 {
			t.Fatalf("ratio-boundary found %d contradiction(s), MUST be 0.\n"+
				"ceiling(%q <= %q) + assignment(%q == %q): the assignment sits EXACTLY on the ceiling and "+
				"<= includes the boundary, so the ratio probe is SAT. A hit means the probe used a STRICT "+
				"inequality, over-firing on the legal boundary value.", got, numericRatioVar, numericRatioCeil, numericRatioVar, numericRatioBoundary)
		}
	})
}

// TestPrecisionGuard_NumericRatioFragmentGuardAlive exercises the
// numeral-coefficient-only FRAGMENT GUARD on the CORPUSGEN-generated ratio path.
// internal/lower/lower_test.go:TestMulTermFragmentGuardPanics
// pins the guard at the mulTerm emission seam directly (a synthetic non-numeral
// coefficient must panic LOUDLY rather than emit a `var·var` term Z3 silently
// drops); THIS guard proves the guard holds END-TO-END on the value-domain
// contradiction the corpusgen flavor actually generates.
//
// It lowers a real corpusgen-generated ratio plant and asserts the emitted SMT
// contains ONLY linear `(* <numeral> <var>)` products — every multiplication
// term's FIRST operand is a literal numeral, NEVER a quantity Int (`q_…`) or any
// non-numeral identifier. A var·var product (e.g. `(* q_a q_b)`) would leave
// QF_UFLIA and be SILENTLY DROPPED by Z3 — a MISS the recall guard above could
// never surface, because the contradiction would simply vanish from the probe.
// Pinning the SMT shape on the generated path is the only way to catch a future
// lowering that re-introduced a non-numeral coefficient. No solver needed: this
// is a pure SMT-shape contract on the lowered source.
func TestPrecisionGuard_NumericRatioFragmentGuardAlive(t *testing.T) {
	// Hand-build the SAME ratio plant the corpusgen flavor emits (ceiling
	// <= 3/4·Max + assignment == Max over one quantity) so the assertion is on
	// the value-domain RATIO lowering, with no dependence on a particular seed
	// draw. This is exactly plantNumericRangeClash's "ratio" branch.
	const file = "numeric-ratio-fragment-guard.md"
	b := &builder{file: file}
	b.add([]dsl.Constraint{{
		ID: cid(file, 0, 0), Kind: dsl.KindValueDomain,
		Bound: &dsl.DomainBound{Var: numericRatioVar, Op: dsl.OpLe, Value: numericRatioCeil},
	}})
	b.add([]dsl.Constraint{{
		ID: cid(file, 1, 0), Kind: dsl.KindValueDomain,
		Bound: &dsl.DomainBound{Var: numericRatioVar, Op: dsl.OpEq, Value: numericRatioViol},
	}})

	src := lower.Lower(b.document().Paragraphs).Source

	// The ratio probe MUST emit at least one product — otherwise the cleared
	// fraction never reached the solver and the test is vacuous.
	product := regexp.MustCompile(`\(\* ([^()\s]+) ([^()\s]+)\)`)
	products := product.FindAllStringSubmatch(src, -1)
	if len(products) == 0 {
		t.Fatalf("ratio plant emitted NO `(* coef var)` product; the cleared-fraction lowering did not "+
			"fire — fragment-guard assertion would be vacuous. Source:\n%s", src)
	}

	// Every product's FIRST operand (the coefficient) must be a literal numeral.
	// A non-numeral coefficient (a quantity Int `q_…`, or any identifier) is the
	// `var·var` shape Z3 SILENTLY DROPS — the fragment violation.
	for _, m := range products {
		coef, varOperand := m[1], m[2]
		if _, err := strconv.Atoi(coef); err != nil {
			t.Fatalf("fragment guard VIOLATED on the corpusgen ratio path: product %q has a "+
				"non-numeral coefficient %q (var operand %q). Only `(* <numeral> <var>)` terms stay "+
				"inside QF_UFLIA; a `var·var` product leaves the fragment and is SILENTLY DROPPED by Z3 "+
				"(a MISS, never a fire). The recall guard cannot catch this because the contradiction "+
				"vanishes from the probe entirely. Route every ratio-probe product through "+
				"lower.mulTerm. See internal/lower/lower_test.go:TestMulTermFragmentGuardPanics.",
				m[0], coef, varOperand)
		}
	}

	// Belt-and-braces: there must be no quantity Int (`q_…`) sitting in the
	// coefficient position of ANY product — the canonical var·var shape.
	if regexp.MustCompile(`\(\* q_\w+ `).MatchString(src) {
		t.Fatalf("fragment guard VIOLATED: a product places a quantity Int in the coefficient "+
			"position (`(* q_… …)`), the var·var shape Z3 silently drops. Source:\n%s", src)
	}

	// Sanity anchor: the ratio plant really did synthesise the cleared
	// coefficients 4 and 3 (den_c=4 from 3/4, num_c=3), proving the products we
	// scanned are the ratio probe's and not some unrelated term.
	if !strings.Contains(src, "(* 4 ") || !strings.Contains(src, "(* 3 ") {
		t.Errorf("expected the cleared ratio coefficients `(* 4 …)` and `(* 3 …)` in the lowered "+
			"source (from the 3/4 ceiling); the products scanned may not be the ratio probe's. Source:\n%s", src)
	}
}

// ============================================================================
// modal_strength (flavorModalStrength, the GENUINE REQUIRED∧OPTIONAL
// modal-strength conflict, recovered through the EXISTING obligation/prohibition
// fold — NO probe, NO new Kind) standing contracts. The flavor plants
// obligation(actor, "set <attr>", When==MAY) [the MUST pole] +
// prohibition(actor, "set <attr>", When==MAY) [the MAY-to-omit pole, re-poled to
// forbid the mandate]: SAME actor, SAME act representative (IDENTICAL verb, so
// lower.ensureBoolAct keys ONE shared act Bool — no antonym fold), SAME
// antecedent, OPPOSED Kinds. The shared Bool is asserted D by the obligation and
// ¬D by the prohibition's sense-flip => D∧¬D => UNSAT through the existing fold.
//
// The detailed mechanics live in modal_strength_test.go (the opt-in gate, plant
// shape, may-prose rendering, the two control shapes, and the SINGLE-seed
// end-to-end TestModalStrengthEndToEnd). The guards below pin the load-bearing
// recall/precision outcomes as STANDING MULTI-SEED CI contracts so a regression
// in the modal-strength fold names the broken invariant from THIS precision
// suite, not only its single-seed sibling.
//
// THE PRECISION GATE is the PROHIBITION omit pole: the conflict must key on the
// re-poled prohibition, NOT on a strength gap (SHOULD+MUST) or on
// permission/obligation co-occurrence. The two ModalStrengthCleanControls shapes
// — (1) SHOULD+MUST [two obligations, same positive sense, SAT] and (2) the
// permission+obligation case permission(include)+obligation(set) [permission inert, SAT] —
// must NEVER fire; a detector that fired on either is a false positive.
//
// All solver-driven guards are z3-gated and skip (not fail) on absent z3.
// ============================================================================

// TestPrecisionGuard_ModalStrengthBandRecallRealized locks invariant 1: the
// flavorModalStrength GENUINE plant band recovers EVERY planted modal-strength
// contradiction, so contradiction recall is exactly 1.000 with no false positive
// — asserted across FIVE independent seeds so the recall gain is not a
// single-seed coincidence (modal_strength_test.go's TestModalStrengthEndToEnd
// pins ONE seed; THIS guard widens it to the standing multi-seed band contract).
//
// A per-seed, per-spec NON-VACUITY check proves the plant carries BOTH poles on
// the SAME actor/act before asserting FN=0/TP=len/FP=0: every spec must plant
// exactly two opposed halves — ONE obligation (the MUST pole) AND ONE
// prohibition (the re-poled omit pole) — on ONE shared actor + modalStrengthAttrAct,
// under an IDENTICAL non-nil When at the MAY mode. Without the prohibition pole on
// the same actor/act, a recall=1.000 reading would be a vacuous one-sided plant.
// A loosened fold that dropped the omit-pole sense-flip trips CI here. Skips when
// z3 is absent.
func TestPrecisionGuard_ModalStrengthBandRecallRealized(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the modal-strength recall measurement needs the live solver")
	}
	seeds := []int64{1, 7, 42, 2024, 99999}
	for _, seed := range seeds {
		specs := Generate(seed, 16, modalStrengthOpts())
		rep := Score(specs, "")
		if rep.Specs == 0 || rep.Unscored != 0 {
			t.Fatalf("seed %d: expected all specs scored, got %+v", seed, rep)
		}

		// Non-vacuity: every spec must plant exactly two opposed halves on ONE
		// shared actor + modalStrengthAttrAct, under an IDENTICAL non-nil When at
		// MAY — and CRUCIALLY both poles must be present: one obligation (the MUST
		// pole) AND one prohibition (the re-poled omit pole). A one-sided plant
		// (e.g. two obligations, or a missing omit pole) would make recall=1.000
		// vacuous because the D∧¬D collision never forms.
		for _, s := range specs {
			halves := plantedConstraints(t, s)
			if len(halves) != 2 {
				t.Fatalf("seed %d spec %s: modal-strength plant must carry 2 halves, got %d", seed, s.Doc.SourceFile, len(halves))
			}
			a, b := halves[0], halves[1]
			// BOTH poles present on the same actor/act: exactly one obligation half
			// and one prohibition half.
			var oblHalf, proHalf *dsl.Constraint
			for i := range halves {
				switch halves[i].Kind {
				case dsl.KindObligation:
					oblHalf = &halves[i]
				case dsl.KindProhibition:
					proHalf = &halves[i]
				}
			}
			if oblHalf == nil || proHalf == nil {
				t.Fatalf("seed %d spec %s: plant must carry BOTH the obligation (MUST) pole AND the "+
					"prohibition (omit) pole on the same actor/act; got %s / %s — a one-sided plant makes "+
					"the recall assertion vacuous", seed, s.Doc.SourceFile, a.Kind, b.Kind)
			}
			if oblHalf.Actor != proHalf.Actor {
				t.Fatalf("seed %d spec %s: obligation/prohibition poles must share ONE actor, got %q / %q",
					seed, s.Doc.SourceFile, oblHalf.Actor, proHalf.Actor)
			}
			if oblHalf.Action != modalStrengthAttrAct || proHalf.Action != modalStrengthAttrAct {
				t.Fatalf("seed %d spec %s: both poles must constrain the IDENTICAL mandated act %q "+
					"(one shared act Bool), got obl=%q pro=%q", seed, s.Doc.SourceFile,
					modalStrengthAttrAct, oblHalf.Action, proHalf.Action)
			}
			if oblHalf.When == nil || proHalf.When == nil || !reflect.DeepEqual(oblHalf.When, proHalf.When) {
				t.Fatalf("seed %d spec %s: both poles must share an IDENTICAL non-nil antecedent, got %+v / %+v",
					seed, s.Doc.SourceFile, oblHalf.When, proHalf.When)
			}
		}

		c := rep.ByKind[KindContradiction]
		if c.FN != 0 {
			t.Errorf("seed %d: modal-strength recall not realized: %d plant(s) stayed a MISS (FN), want 0 (%+v)", seed, c.FN, c)
		}
		if c.TP != len(specs) {
			t.Errorf("seed %d: modal-strength recall not realized: TP=%d, want %d (every plant a TP) (%+v)", seed, c.TP, len(specs), c)
		}
		if c.FP != 0 {
			t.Errorf("seed %d: modal-strength band must stay 0 FP, got FP=%d (%+v)", seed, c.FP, c)
		}
		if r := c.Recall(); r != 1.0 {
			t.Errorf("seed %d: modal-strength-band recall MUST be 1.000 (every planted modal-strength "+
				"contradiction a TP), got %.3f (%+v).\n"+
				"The obligation/prohibition fold has stopped recovering the MUST-pole / omit-pole "+
				"collision — the prohibition's sense-flip no longer forces D∧¬D on the shared act Bool. "+
				"See lower.ensureBoolAct/addConstraint and modal_strength_test.go:TestModalStrengthEndToEnd.",
				seed, r, c)
		}
	}
}

// TestPrecisionGuard_ModalStrengthCleanControlsZeroFPAcrossSeeds locks
// invariant 2 — THE precision gate. BOTH ModalStrengthCleanControls must-not-fire
// shapes score ZERO false positives, asserted across FIVE seeds so the precision
// floor is not a single-seed coincidence (modal_strength_test.go's
// TestModalStrengthEndToEnd pins one seed; THIS guard widens it to a multi-seed
// standing contract and adds a per-shape NON-VACUITY check so each seed is proven
// to have actually planted both tripwires).
//
// The two shapes — and why the modal-strength fold must NEVER fire on either (so
// a future relaxation trips CI HERE):
//
//	(1) SHOULD+MUST — two obligations on modalStrengthAttrAct, same positive
//	    sense of one Bool, jointly discharged true => SAT. A strength gap WITHOUT
//	    an omit pole must not fire — the boundary of the ladder.
//	(2) PERMISSION+OBLIGATION — permission("include the l attribute") +
//	    obligation(modalStrengthAttrAct): the permission sits behind an unactivated
//	    witness and asserts nothing, the obligation alone asserts the positive
//	    sense => SAT. This is the EXACT emitted-LDAP surface; keeping it silent
//	    proves the conflict keys on the PROHIBITION omit pole, not on
//	    permission/obligation co-occurrence.
//
// A modal-strength detector that fired on either — by treating a SHOULD+MUST
// strength gap or a permission/obligation co-occurrence as a conflict — would
// manufacture a false contradiction on at least one seed and trip CI here. Skips
// when z3 is absent.
func TestPrecisionGuard_ModalStrengthCleanControlsZeroFPAcrossSeeds(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the modal-strength precision floor needs the live solver")
	}
	const permIncludeAct = "include the l attribute"
	seeds := []int64{1, 7, 42, 2024, 99999}
	for _, seed := range seeds {
		specs := Generate(seed, 24, modalStrengthCleanOpts())
		rep := Score(specs, "")
		if rep.Specs == 0 || rep.Unscored != 0 {
			t.Fatalf("seed %d: expected all specs scored, got %+v", seed, rep)
		}

		// Guard against a vacuous pass: each seed must actually plant BOTH
		// load-bearing control shapes, or the 0-FP reading proves nothing. The
		// SHOULD+MUST pair and the permission-control obligation half together put >=3
		// obligations on modalStrengthAttrAct (mirrors TestModalStrengthControlsShape),
		// and the permission-control permission half puts a permission on permIncludeAct.
		sawShouldMust := false // (1) the SHOULD+MUST obligation pair on the mandated act
		sawTrackP := false     // (2) permission(include) + obligation(set) co-present
		for _, s := range specs {
			oblOnAttr := 0
			permInclude := false
			oblSet := false
			for _, p := range s.Doc.Paragraphs {
				for _, cn := range p.Constraints {
					if cn.Kind == dsl.KindObligation && cn.Action == modalStrengthAttrAct {
						oblOnAttr++
						oblSet = true
					}
					if cn.Kind == dsl.KindPermission && cn.Action == permIncludeAct {
						permInclude = true
					}
				}
			}
			// (1) SHOULD+MUST pair + (2) the permission-control obligation half => >=3
			// obligations on the mandated act this spec.
			if oblOnAttr >= 3 {
				sawShouldMust = true
			}
			// (2) permission(include) AND obligation(set) both present.
			if permInclude && oblSet {
				sawTrackP = true
			}
		}
		if !sawShouldMust {
			t.Fatalf("seed %d: modal-strength-clean controls planted no SHOULD+MUST shape "+
				"(>=3 obligations on %q: the SHOULD+MUST pair + the permission-control obligation half); "+
				"precision assertion would be vacuous", seed, modalStrengthAttrAct)
		}
		if !sawTrackP {
			t.Fatalf("seed %d: modal-strength-clean controls planted no permission+obligation shape "+
				"(permission %q + obligation %q); precision assertion would be vacuous",
				seed, permIncludeAct, modalStrengthAttrAct)
		}

		if rep.Overall.FP != 0 {
			t.Errorf("seed %d: modal-strength-clean controls must score 0 FP, got FP=%d (%+v).\n"+
				"The modal-strength fold has begun firing on a CONSISTENT shape — either a SHOULD+MUST "+
				"strength gap (two obligations, same positive sense) or the permission/obligation "+
				"co-occurrence. The conflict must key on the PROHIBITION omit pole only. "+
				"See modal_strength_test.go:TestModalStrengthControlsShape / TestModalStrengthEndToEnd.",
				seed, rep.Overall.FP, rep.Overall)
		}
		if rep.Overall.TP != 0 || rep.Overall.FN != 0 {
			t.Errorf("seed %d: clean controls carry no gold: want TP=0 FN=0, got TP=%d FN=%d", seed, rep.Overall.TP, rep.Overall.FN)
		}
	}
}

// TestPrecisionGuard_ModalStrengthStructural is the direct STRUCTURAL pin: a
// hand-built document with a GENUINE modal-strength collision (obligation +
// prohibition on the SAME actor + act + antecedent) yields exactly ONE
// contradiction, while each control shape — built directly here so the
// discriminator is isolated — yields NONE. A future drop or over-reach of the
// modal-strength fold trips CI HERE naming exactly the recall or precision
// invariant that broke. Every half carries the SAME explicit actor, so
// countContradictions exercises the full shipped lower -> solve -> classify chain
// with no actor normalisation needed. Skips on absent z3.
func TestPrecisionGuard_ModalStrengthStructural(t *testing.T) {
	const actor = "the directory server"
	const permIncludeAct = "include the l attribute"
	when := func() *dsl.Condition {
		return &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: modalStrengthMode}
	}

	// GENUINE: obligation(MUST set) + prohibition(omit pole, re-poled to forbid
	// set) on the SAME actor + act + antecedent. The shared act Bool is D ∧ ¬D
	// through the existing fold => exactly ONE contradiction.
	t.Run("genuine_obligation_vs_prohibition_one_contradiction", func(t *testing.T) {
		const file = "modal-strength-genuine-structural-guard.md"
		b := &builder{file: file}
		b.add([]dsl.Constraint{{
			ID: cid(file, 0, 0), Kind: dsl.KindObligation,
			Actor: actor, Action: modalStrengthAttrAct, When: when(),
		}})
		b.add([]dsl.Constraint{{
			ID: cid(file, 1, 0), Kind: dsl.KindProhibition,
			Actor: actor, Action: modalStrengthAttrAct, When: when(),
		}})
		if got := countContradictions(t, b.document()); got != 1 {
			t.Fatalf("genuine modal-strength obligation/prohibition found %d contradiction(s), MUST be 1.\n"+
				"obligation(%q) + prohibition(%q) on the SAME actor+act+antecedent assert D and ¬D on "+
				"ONE shared act Bool (no antonym fold; IDENTICAL verb) — UNSAT through the existing fold. "+
				"A miss means the omit-pole sense-flip stopped forcing D∧¬D. "+
				"See lower.ensureBoolAct/addConstraint and modal_strength_test.go:TestModalStrengthEndToEnd.",
				got, modalStrengthAttrAct, modalStrengthAttrAct)
		}
	})

	// CONTROL (1): SHOULD+MUST — two obligations on the SAME act, same positive
	// sense, jointly discharged true => SAT => 0.
	t.Run("should_plus_must_NO_contradiction", func(t *testing.T) {
		const file = "modal-strength-shouldmust-structural-guard.md"
		b := &builder{file: file}
		b.add([]dsl.Constraint{{
			ID: cid(file, 0, 0), Kind: dsl.KindObligation,
			Actor: actor, Action: modalStrengthAttrAct, When: when(),
		}})
		b.add([]dsl.Constraint{{
			ID: cid(file, 1, 0), Kind: dsl.KindObligation,
			Actor: actor, Action: modalStrengthAttrAct, When: when(),
		}})
		if got := countContradictions(t, b.document()); got != 0 {
			t.Fatalf("SHOULD+MUST found %d contradiction(s), MUST be 0.\n"+
				"Two obligations on the SAME act assert the SAME positive sense of one Bool — jointly "+
				"discharged true, SAT. A hit means a strength gap WITHOUT an omit pole began firing; the "+
				"conflict must key on the PROHIBITION omit pole only.", got)
		}
	})

	// CONTROL (2): permission(include) + obligation(set) on the SAME
	// actor. The permission sits behind an unactivated witness and asserts
	// nothing; the obligation alone asserts the positive sense => SAT => 0.
	t.Run("permission_plus_obligation_NO_contradiction", func(t *testing.T) {
		const file = "modal-strength-trackp-structural-guard.md"
		b := &builder{file: file}
		b.add([]dsl.Constraint{{
			ID: cid(file, 0, 0), Kind: dsl.KindPermission,
			Actor: actor, Action: permIncludeAct, When: when(),
		}})
		b.add([]dsl.Constraint{{
			ID: cid(file, 1, 0), Kind: dsl.KindObligation,
			Actor: actor, Action: modalStrengthAttrAct, When: when(),
		}})
		if got := countContradictions(t, b.document()); got != 0 {
			t.Fatalf("permission(%q)+obligation(%q) found %d contradiction(s), MUST be 0.\n"+
				"The permission asserts nothing in the body (unactivated witness); the obligation alone "+
				"asserts the positive sense — SAT. This is the EXACT emitted-LDAP surface. A hit means the "+
				"fold began firing on permission/obligation co-occurrence rather than the prohibition omit "+
				"pole.", permIncludeAct, modalStrengthAttrAct, got)
		}
	})
}

// ============================================================================
// Census (document-level signature census)
// standing contracts. The DETERMINISTIC one-seed proof lives in census_test.go
// (TestCensusAnchorRecoveredByCensus, TestCensusCleanStaysSAT,
// TestCensusCleanDistinguishDependency, TestCensusDeterminism,
// TestCensusStubIsACensusBuilder, TestCensusAnchorPlantIsGenuineContradiction).
// The guards below COMPLEMENT — they do not duplicate — that proof by widening
// the two load-bearing outcomes (the census_anchor 0->1 RECALL flip and the
// census_clean over-merge 0-FP floor) into MULTI-SEED standing CI contracts with
// per-seed non-vacuity, mirroring the multi-seed precision guards above.
//
// HONEST SCOPING of "across 5 seeds". The census plants (censusAnchorPlant /
// censusCleanPlant, generate.go) are DETERMINISTIC: they take only a filename,
// not a seed — the construction is identical for every name. So the seed loop
// is a per-INSTANCE loop: it instantiates the plant under five distinct
// provenance keys {1,7,42,2024,99999} and proves the contract holds for each.
// This guards against instance-fragility (a hash-keyed seam that worked for the
// one census_test.go filename but not another) and gives every instance its own
// non-vacuity check, exactly as the sibling multi-seed guards do for the genuinely
// seeded bands. It does NOT, and cannot, sample five different census SHAPES —
// the census shape is fixed by design. That limit is stated, not papered over.
//
// All gates are z3-gated and Skip (not fail) on absent z3, the file's idiom.
// ============================================================================

// censusSeeds are the five provenance keys the census guards instantiate the
// (deterministic) plant under — the same set the band/clean precision guards
// above use, so a CI failure reads in one vocabulary across the suite.
var censusSeeds = []int64{1, 7, 42, 2024, 99999}

// censusAnchorFile / censusCleanFile derive a per-seed plant filename so each
// instance carries a distinct provenance key (and distinct paragraph hashes).
func censusAnchorFile(seed int64) string {
	return "census-anchor-guard-" + strconv.FormatInt(seed, 10) + ".md"
}
func censusCleanFile(seed int64) string {
	return "census-clean-guard-" + strconv.FormatInt(seed, 10) + ".md"
}

// TestPrecisionGuard_CensusAnchorRecallAcrossSeeds locks the census_anchor
// invariant as a multi-seed standing contract: WITHOUT the census the bare lift
// MISSES the planted cross-paragraph contradiction (recall 0.000 — the
// LOAD-BEARING anti-tautology pin), and WITH the census it CATCHES it
// (recall 1.000, 0 FP), for EVERY one of the five provenance keys.
//
// The anti-tautology pin is the load-bearing half: the bare arm must GENUINELY
// miss every seed, through the real lift -> lower -> solve -> classify chain, or
// the 0->1 flip would prove nothing (a plant that already collided without the
// census is a tautology, and the census would not be what is measured). Per-seed
// non-vacuity proves the bare lift actually carries the genuine cross-paragraph
// contradiction SURFACE — two opposed-modality halves on one identical action,
// one half on the canonical actor and the OTHER on the drifted alias — so the
// 0->1 recovery is unambiguously the census anchoring the drifted actor, not an
// empty or pre-collided plant.
func TestPrecisionGuard_CensusAnchorRecallAcrossSeeds(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the census recall measurement needs the live solver")
	}
	for _, seed := range censusSeeds {
		plant := censusAnchorPlant(censusAnchorFile(seed))

		// Per-seed non-vacuity: the BARE lift must carry the genuine
		// cross-paragraph contradiction surface — opposed modalities, ONE shared
		// identical action, exactly one canonical-actor half and one drifted-alias
		// half. Without the drifted alias there is nothing for the census to
		// anchor and the 0->1 reading would prove nothing.
		bareSpec := liftPlant(t, plant, false)
		assertCensusAnchorBareSurface(t, seed, bareSpec)

		// Anti-tautology pin: WITHOUT the census the bare arm MISSES (recall 0).
		bare := Score([]Spec{bareSpec}, "")
		if bare.Unscored != 0 || bare.Specs != 1 {
			t.Fatalf("seed %d: bare arm expected 1 scored spec, got %+v", seed, bare)
		}
		if r := bare.ByKind[KindContradiction].Recall(); r != 0.0 {
			t.Fatalf("seed %d: census_anchor WITHOUT census MUST MISS (recall 0.000), got %.3f (%+v).\n"+
				"A non-zero bare recall means the drifted halves collided WITHOUT the census — the plant "+
				"is a tautology and the census is not load-bearing. The bare lift must genuinely miss for "+
				"the WITH-census catch to prove anything. See census_test.go:TestCensusAnchorRecoveredByCensus.",
				seed, r, bare.ByKind[KindContradiction])
		}

		// WITH the census the anchored arm CATCHES (recall 1.000, 0 FP).
		anchored := Score([]Spec{liftPlant(t, plant, true)}, "")
		if anchored.Unscored != 0 || anchored.Specs != 1 {
			t.Fatalf("seed %d: census arm expected 1 scored spec, got %+v", seed, anchored)
		}
		anchC := anchored.ByKind[KindContradiction]
		if r := anchC.Recall(); r != 1.0 {
			t.Fatalf("seed %d: census_anchor WITH census MUST CATCH (recall 1.000), got %.3f (%+v).\n"+
				"The census offers the canonical actor and the stub anchors the drifted half onto it; both "+
				"halves must then key on one act Bool and lower to UNSAT. A miss means the anchoring "+
				"(censusStub.LiftWithCensus / anchorConstraint) or the lift seam (lift.liftOnce -> "+
				"censusLifter) regressed. See census_test.go:TestCensusAnchorRecoveredByCensus.", seed, r, anchC)
		}
		if anchC.FP != 0 {
			t.Fatalf("seed %d: census_anchor WITH census drew %d false positive(s), want 0 (%+v)", seed, anchC.FP, anchC)
		}
	}
}

// assertCensusAnchorBareSurface is the per-seed non-vacuity check for
// census_anchor: it inspects the BARE-lifted document and proves it carries the
// genuine cross-paragraph contradiction surface the census is meant to recover —
// exactly two constraints, opposed modalities, ONE identical action, with
// exactly one half on the canonical actor and the other on the drifted alias. If
// this surface is absent the 0->1 recall flip would be vacuous.
func assertCensusAnchorBareSurface(t *testing.T, seed int64, s Spec) {
	t.Helper()
	var halves []dsl.Constraint
	for _, p := range s.Doc.Paragraphs {
		halves = append(halves, p.Constraints...)
	}
	if len(halves) != 2 {
		t.Fatalf("seed %d: bare census_anchor lift must carry exactly 2 constraints, got %d", seed, len(halves))
	}
	a, b := halves[0], halves[1]
	if !((a.Kind == dsl.KindObligation && b.Kind == dsl.KindProhibition) ||
		(a.Kind == dsl.KindProhibition && b.Kind == dsl.KindObligation)) {
		t.Fatalf("seed %d: bare halves must be opposed modalities (obl/pro), got %s / %s; "+
			"recall flip would be vacuous", seed, a.Kind, b.Kind)
	}
	if a.Action != b.Action {
		t.Fatalf("seed %d: bare halves must share ONE identical action, got %q / %q; "+
			"a differing action would never collide and the flip would be vacuous", seed, a.Action, b.Action)
	}
	canonicalHalves, driftHalves := 0, 0
	for _, h := range halves {
		switch h.Actor {
		case censusCanonicalActor:
			canonicalHalves++
		case censusDriftActor:
			driftHalves++
		default:
			t.Fatalf("seed %d: bare half carries an unexpected actor %q (want %q or %q)",
				seed, h.Actor, censusCanonicalActor, censusDriftActor)
		}
	}
	if canonicalHalves != 1 || driftHalves != 1 {
		t.Fatalf("seed %d: bare lift must carry exactly one canonical-actor half and one drifted-alias "+
			"half (canonical=%d drift=%d); without the drifted alias the census has nothing to anchor and "+
			"the recall flip is vacuous", seed, canonicalHalves, driftHalves)
	}
}

// TestPrecisionGuard_CensusCleanZeroFPAcrossSeeds locks the census_clean
// over-merge-trap regression as a multi-seed standing contract: with the census
// ACTIVE the two paragraphs — acting on genuinely DIFFERENT objects
// (Content-Length vs Content-Type) that share a head token — must score ZERO
// false positives for EVERY provenance key. The census must NEVER manufacture
// the different-objects-shared-head collision.
//
// HONEST SCOPING (census_clean is narrow). The stub
// folds the ACTOR only (anchorConstraint rewrites Actor, never Action). In this
// plant BOTH halves already carry the canonical actor, and their ACTIONS differ
// (Content-Length vs Content-Type). So what this multi-seed pin actually guards
// is: the actor-anchoring pass leaves the two DISTINCT-action halves keyed on
// distinct act Bools (SAT), and the Distinguish token (Content-Type) keeps the
// stub from ever rewriting the distinct half's actor in the first place. It does
// NOT exercise an action-folding census (there is none) — the distinctness
// that keeps this clean is carried by the ACTION surfaces, with the Distinguish
// token as the stub's safety margin. Per-shape non-vacuity below pins exactly
// that surface so the 0-FP reading is not vacuous. The narrow-but-honest scope
// is stated, not over-claimed (the deeper Distinguish-load-bearing argument is
// census_test.go:TestCensusCleanDistinguishDependency's job).
func TestPrecisionGuard_CensusCleanZeroFPAcrossSeeds(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the census-clean precision floor needs the live solver")
	}
	for _, seed := range censusSeeds {
		plant := censusCleanPlant(censusCleanFile(seed))

		// Per-shape non-vacuity: the ANCHORED lift must carry the two
		// same-actor / DIFFERENT-object halves (the over-merge shape), with the
		// Distinguish token present on the distinct half. Without this surface a
		// 0-FP reading proves nothing.
		anchoredSpec := liftPlant(t, plant, true)
		assertCensusCleanAnchoredSurface(t, seed, anchoredSpec)

		rep := Score([]Spec{anchoredSpec}, "")
		if rep.Unscored != 0 || rep.Specs != 1 {
			t.Fatalf("seed %d: census_clean expected 1 scored spec, got %+v", seed, rep)
		}
		if rep.Overall.FP != 0 {
			t.Fatalf("seed %d: census_clean WITH census active drew %d false positive(s), MUST be 0 (%+v).\n"+
				"The two halves act on DIFFERENT objects (Content-Length vs Content-Type); the census carries "+
				"Content-Type as a Distinguish token, so the actor-anchoring stub must DECLINE to rewrite the "+
				"distinct act AND the distinct ACTION surfaces must keep the act Bools apart. A contradiction "+
				"here means the census manufactured a collision — the over-merge false-positive machine. Check "+
				"censusStub.anchorConstraint/actionIsDistinct. See census_test.go:TestCensusCleanStaysSAT.",
				seed, rep.Overall.FP, rep)
		}
		if rep.Overall.TP != 0 || rep.Overall.FN != 0 {
			t.Fatalf("seed %d: census_clean carries no gold: want TP=0 FN=0, got TP=%d FN=%d",
				seed, rep.Overall.TP, rep.Overall.FN)
		}
	}
}

// assertCensusCleanAnchoredSurface is the per-shape non-vacuity check for
// census_clean: it inspects the ANCHORED-lifted document and proves it carries
// the over-merge surface — exactly two constraints on the canonical actor whose
// ACTIONS share a head token but DIFFER, with the Distinguish token
// (Content-Type) present on exactly one half. If this surface is absent the
// 0-FP reading would be vacuous.
func assertCensusCleanAnchoredSurface(t *testing.T, seed int64, s Spec) {
	t.Helper()
	var halves []dsl.Constraint
	for _, p := range s.Doc.Paragraphs {
		halves = append(halves, p.Constraints...)
	}
	if len(halves) != 2 {
		t.Fatalf("seed %d: anchored census_clean lift must carry exactly 2 constraints, got %d", seed, len(halves))
	}
	a, b := halves[0], halves[1]
	if a.Actor != censusCanonicalActor || b.Actor != censusCanonicalActor {
		t.Fatalf("seed %d: both census_clean halves must carry the canonical actor %q (the stub folds the "+
			"actor only — the distinctness must live in the ACTION), got %q / %q",
			seed, censusCanonicalActor, a.Actor, b.Actor)
	}
	if a.Action == b.Action {
		t.Fatalf("seed %d: census_clean halves must act on DIFFERENT objects, got identical action %q; "+
			"identical actions would be the census_anchor shape, not the over-merge clean shape", seed, a.Action)
	}
	distinctHalves := 0
	for _, h := range halves {
		if strings.Contains(h.Action, censusDistinguishToken) {
			distinctHalves++
		}
	}
	if distinctHalves != 1 {
		t.Fatalf("seed %d: exactly one census_clean half must carry the Distinguish token %q "+
			"(the over-merge distinct act), got %d; the 0-FP reading would be vacuous",
			seed, censusDistinguishToken, distinctHalves)
	}
}

// TestPrecisionGuard_CensusStructuralContradictionCounts is the direct
// structural pin: it asserts the EXACT predicted-contradiction
// COUNT for each census arm, with no recall arithmetic in between, so a
// regression that changed the count (rather than just a derived rate) trips CI
// naming the structural contract. The counts are read straight off the scored
// confusion matrix (predicted contradictions on a spec == TP + FP for that kind):
//
//   - census_anchor WITH census    => exactly 1 KindContradiction (TP=1, FP=0).
//   - census_anchor WITHOUT census => exactly 0 KindContradiction (the bare miss).
//   - census_clean WITH census     => exactly 0 KindContradiction (the over-merge floor).
func TestPrecisionGuard_CensusStructuralContradictionCounts(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the structural contradiction-count pin needs the live solver")
	}

	predictedContradictions := func(rep ScoreReport) int {
		c := rep.ByKind[KindContradiction]
		return c.TP + c.FP
	}

	anchor := censusAnchorPlant("census-structural-anchor-guard.md")

	withCensus := Score([]Spec{liftPlant(t, anchor, true)}, "")
	if got := predictedContradictions(withCensus); got != 1 {
		t.Fatalf("structural pin: census_anchor WITH census must predict exactly 1 KindContradiction, "+
			"got %d (%+v). The anchored pair must collide onto one Bool and surface ONE contradiction.",
			got, withCensus.ByKind[KindContradiction])
	}

	withoutCensus := Score([]Spec{liftPlant(t, anchor, false)}, "")
	if got := predictedContradictions(withoutCensus); got != 0 {
		t.Fatalf("structural pin: census_anchor WITHOUT census must predict exactly 0 KindContradiction, "+
			"got %d (%+v). The drifted halves must key on distinct Bools and surface NOTHING.",
			got, withoutCensus.ByKind[KindContradiction])
	}

	clean := censusCleanPlant("census-structural-clean-guard.md")
	cleanRep := Score([]Spec{liftPlant(t, clean, true)}, "")
	if got := predictedContradictions(cleanRep); got != 0 {
		t.Fatalf("structural pin: census_clean WITH census must predict exactly 0 KindContradiction, "+
			"got %d (%+v). The different-object halves must never collide — the over-merge floor.",
			got, cleanRep.ByKind[KindContradiction])
	}
}

// ============================================================================
// object_drift standing contracts. The flavor is
// the OBJECT-GRANULARITY recognition plant: two paragraphs carry DIFFERENT
// DRIFTED prose Text (the user-turn source) but the SAME ALIGNED canonical
// Constraint.Action (the lift target) on ONE shared actor with opposed
// modalities. Because both halves' Action is objectDriftCanonAct,
// dsl.CanonicalizeAction is identity and they key ONE act Bool, so the aligned
// form lowers ¬D ∧ D = UNSAT — a genuine contradiction. The distinctness clean
// control is the mime-FP guard: two genuinely-DIFFERENT objects sharing a head
// token ("set content-length to 0" vs "set content-type to json") that survive
// canonicalization to DISTINCT Bools and never collide => SAT.
//
// The detailed per-seed mechanics live in object_drift_test.go
// (TestObjectDriftInversion for the inversion at the gold level,
// TestObjectDriftEndToEnd for the seed-2024 lower->solve->classify proof). The
// guards below pin the load-bearing recall/precision/structural outcomes as
// STANDING MULTI-SEED CI contracts so a regression in any of them names the
// broken invariant from THIS precision suite, mirroring the obfuscated/antonym/
// actor-drift/multi-antecedent guards above:
//
//   - DETECTION recall: the aligned plant scores recall 1.000 (every plant a
//     TP, FN=0, FP=0) across {1,7,42,2024,99999}, with a PER-SEED non-vacuity
//     check proving each spec's two halves carry DIFFERENT drifted Text but the
//     SAME canonical action (the inversion present BEFORE the catch is asserted).
//   - PRECISION floor: the distinctness clean control scores 0 FP across the
//     same seeds, with a per-shape non-vacuity check proving each seed actually
//     planted the two-different-object tripwire (the mime-FP guard).
//   - STRUCTURAL pin: aligned plant => EXACTLY 1 KindContradiction per spec;
//     distinctness => 0. Read straight off the scored confusion matrix
//     (predicted contradictions == TP + FP) so a count regression trips CI here.
//
// All solver-driven guards are z3-gated and skip (not fail) on absent z3.
// ============================================================================

// TestPrecisionGuard_ObjectDriftBandRecallRealized locks the object_drift
// DETECTION recall as a standing multi-seed contract: the aligned plant recovers
// EVERY plant (recall 1.000, FN=0, FP=0) across several seeds. The PER-SEED,
// PER-SPEC non-vacuity check is load-bearing: it proves, BEFORE asserting the
// catch, that the two halves actually realize the recognition INVERSION — their
// paragraph Texts (the user-turn source) DIFFER while their Constraint.Actions
// canonicalize to ONE shared surface (objectDriftCanonAct). Without that
// inversion present a recall=1.000 reading would prove nothing about the
// object-granularity recognition the flavor exercises. A loosened generator
// that aligned the Texts (no drift) or diverged the canonical Actions (no
// collision) trips CI here. Skips when z3 is absent.
func TestPrecisionGuard_ObjectDriftBandRecallRealized(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the object_drift recall measurement needs the live solver")
	}
	seeds := []int64{1, 7, 42, 2024, 99999}
	for _, seed := range seeds {
		specs := Generate(seed, 16, objectDriftOpts())
		rep := Score(specs, "")
		if rep.Specs == 0 || rep.Unscored != 0 {
			t.Fatalf("seed %d: expected all specs scored, got %+v", seed, rep)
		}

		// Non-vacuity: every spec must realize the inversion — two halves on ONE
		// shared actor, opposed modalities, DIFFERENT drifted Texts, but the SAME
		// canonical action. This is the inversion PRESENT before the catch is asserted.
		for _, s := range specs {
			halves := plantedConstraints(t, s)
			if len(halves) != 2 {
				t.Fatalf("seed %d spec %s: object_drift plant must carry 2 halves, got %d", seed, s.Doc.SourceFile, len(halves))
			}
			a, b := halves[0], halves[1]
			if !((a.Kind == dsl.KindObligation && b.Kind == dsl.KindProhibition) ||
				(a.Kind == dsl.KindProhibition && b.Kind == dsl.KindObligation)) {
				t.Fatalf("seed %d spec %s: halves must be opposed modalities, got %s / %s", seed, s.Doc.SourceFile, a.Kind, b.Kind)
			}
			if a.Actor != b.Actor || a.Actor != objectDriftActor {
				t.Fatalf("seed %d spec %s: halves must share actor %q, got %q / %q", seed, s.Doc.SourceFile, objectDriftActor, a.Actor, b.Actor)
			}
			// THE ALIGNMENT: both Actions canonicalize onto ONE surface.
			ca, cb := dsl.CanonicalizeAction(a.Action), dsl.CanonicalizeAction(b.Action)
			if ca != cb || ca != dsl.CanonicalizeAction(objectDriftCanonAct) {
				t.Fatalf("seed %d spec %s: aligned constraints must canonicalize to %q, got %q / %q",
					seed, s.Doc.SourceFile, dsl.CanonicalizeAction(objectDriftCanonAct), ca, cb)
			}
			// THE DRIFT: the two paragraph Texts (user-turn source) DIFFER, and
			// neither equals its aligned Action — the inversion that the recall
			// assertion below proves the detector recovers DESPITE.
			lineToText := map[int]string{}
			for _, p := range s.Doc.Paragraphs {
				lineToText[p.StartLine] = p.Text
			}
			ta := lineToText[s.Expected[0].SourceSpans[0].StartLine]
			tb := lineToText[s.Expected[0].SourceSpans[1].StartLine]
			if ta == tb {
				t.Fatalf("seed %d spec %s: the two drifted Texts must DIFFER, both = %q; "+
					"recall assertion would be vacuous (no inversion)", seed, s.Doc.SourceFile, ta)
			}
			if ta == a.Action || tb == b.Action {
				t.Fatalf("seed %d spec %s: drifted Text must NOT equal its aligned Action; the inversion is broken", seed, s.Doc.SourceFile)
			}
		}

		c := rep.ByKind[KindContradiction]
		if c.FN != 0 {
			t.Errorf("seed %d: object_drift recall not realized: %d plant(s) stayed a MISS (FN), want 0 (%+v)", seed, c.FN, c)
		}
		if c.TP != len(specs) {
			t.Errorf("seed %d: object_drift recall not realized: TP=%d, want %d (every plant a TP) (%+v)", seed, c.TP, len(specs), c)
		}
		if c.FP != 0 {
			t.Errorf("seed %d: object_drift band must stay 0 FP, got FP=%d (%+v)", seed, c.FP, c)
		}
		if r := c.Recall(); r != 1.0 {
			t.Errorf("seed %d: object_drift-band recall MUST be 1.000 (aligned canonical action collides ¬D∧D), got %.3f (%+v).\n"+
				"The generator stopped aligning the two halves' Constraint.Action, or dsl.CanonicalizeAction "+
				"stopped folding them onto one key. See object_drift_test.go:TestObjectDriftInversion.", seed, r, c)
		}
	}
}

// TestPrecisionGuard_ObjectDriftCleanControlsZeroFPAcrossSeeds locks the
// object_drift PRECISION floor as a standing multi-seed contract: the
// distinctness clean control (two genuinely-DIFFERENT objects sharing a head
// token) scores ZERO false positives across several seeds — the mime-FP guard.
// Each seed must ACTUALLY plant the two-different-object tripwire ("set
// content-length to 0" AND "set content-type to json" on the shared actor), or
// the 0-FP reading proves nothing. A future over-canonicalizer that merged the
// two objects on the shared head verb "set" would collide their opposed
// modalities into a spurious contradiction and trip CI on at least one seed.
// Skips when z3 is absent.
func TestPrecisionGuard_ObjectDriftCleanControlsZeroFPAcrossSeeds(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the object_drift precision floor needs the live solver")
	}
	seeds := []int64{1, 7, 42, 2024, 99999}
	for _, seed := range seeds {
		specs := Generate(seed, 24, objectDriftCleanOpts())
		rep := Score(specs, "")
		if rep.Specs == 0 || rep.Unscored != 0 {
			t.Fatalf("seed %d: expected all specs scored, got %+v", seed, rep)
		}

		// Per-shape non-vacuity: the distinctness tripwire (BOTH content-length and
		// content-type surfaces, on the shared object-drift actor) must appear, or
		// the 0-FP reading is vacuous.
		sawTripwire := false
		for _, s := range specs {
			sawLen, sawType := false, false
			for _, p := range s.Doc.Paragraphs {
				for _, c := range p.Constraints {
					if c.Actor != objectDriftActor {
						continue
					}
					switch c.Action {
					case objectDriftCleanActLen:
						sawLen = true
					case objectDriftCleanActType:
						sawType = true
					}
				}
			}
			if sawLen && sawType {
				sawTripwire = true
				break
			}
		}
		if !sawTripwire {
			t.Fatalf("seed %d: object_drift-clean controls planted no distinctness tripwire "+
				"(both %q and %q on %q); precision assertion would be vacuous",
				seed, objectDriftCleanActLen, objectDriftCleanActType, objectDriftActor)
		}

		if rep.Overall.FP != 0 {
			t.Errorf("seed %d: object_drift-clean controls must score 0 FP, got FP=%d (%+v).\n"+
				"An over-canonicalizer has merged two genuinely-DIFFERENT objects on the shared head "+
				"verb \"set\", manufacturing a false contradiction (the mime-FP guard fired). Revert it. "+
				"See object_drift_test.go:TestObjectDriftControlsDistinct.", seed, rep.Overall.FP, rep.Overall)
		}
		if rep.Overall.TP != 0 || rep.Overall.FN != 0 {
			t.Errorf("seed %d: clean controls carry no gold: want TP=0 FN=0, got TP=%d FN=%d", seed, rep.Overall.TP, rep.Overall.FN)
		}
	}
}

// TestPrecisionGuard_ObjectDriftStructuralContradictionCounts is the direct
// STRUCTURAL pin: it asserts the EXACT
// predicted-contradiction COUNT for each shape, with no recall arithmetic in
// between, so a regression that changed the count (rather than a derived rate)
// trips CI naming the structural contract. The counts are read straight off the
// scored confusion matrix (predicted contradictions on a spec == TP + FP for the
// contradiction kind), across several seeds:
//
//   - aligned object_drift plant => EXACTLY 1 KindContradiction (TP=1, FP=0).
//   - distinctness clean control => EXACTLY 0 KindContradiction (the mime-FP floor).
//
// Skips when z3 is absent.
func TestPrecisionGuard_ObjectDriftStructuralContradictionCounts(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the object_drift structural contradiction-count pin needs the live solver")
	}

	predictedContradictions := func(rep ScoreReport) int {
		c := rep.ByKind[KindContradiction]
		return c.TP + c.FP
	}

	for _, seed := range []int64{1, 7, 42, 2024, 99999} {
		// One aligned plant per seed must surface EXACTLY one contradiction.
		plant := Generate(seed, 1, objectDriftOpts())
		if len(plant) != 1 {
			t.Fatalf("seed %d: object_drift plant must produce 1 spec, got %d", seed, len(plant))
		}
		plantRep := Score(plant, "")
		if got := predictedContradictions(plantRep); got != 1 {
			t.Fatalf("seed %d: structural pin — aligned object_drift plant must predict EXACTLY 1 KindContradiction, "+
				"got %d (%+v). The aligned canonical action must collide onto ONE Bool and surface ONE contradiction "+
				"(¬D ∧ D = UNSAT). See object_drift_test.go:TestObjectDriftEndToEnd.", seed, got, plantRep.ByKind[KindContradiction])
		}

		// One distinctness clean control per seed must surface EXACTLY zero.
		clean := Generate(seed, 1, objectDriftCleanOpts())
		if len(clean) != 1 {
			t.Fatalf("seed %d: object_drift clean control must produce 1 spec, got %d", seed, len(clean))
		}
		cleanRep := Score(clean, "")
		if got := predictedContradictions(cleanRep); got != 0 {
			t.Fatalf("seed %d: structural pin — distinctness clean control must predict EXACTLY 0 KindContradiction, "+
				"got %d (%+v). Genuinely-different objects must key DISTINCT Bools and never collide — the mime-FP floor. "+
				"See object_drift_test.go:TestObjectDriftControlsDistinct.", seed, got, cleanRep.ByKind[KindContradiction])
		}
	}
}
