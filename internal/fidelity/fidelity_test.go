package fidelity

import (
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// para wraps one or more constraints into a single-paragraph map keyed by the
// given hash, the shape Score consumes. Helper so each test reads as
// arrange/act/assert rather than map-literal boilerplate.
func para(hash string, cs ...dsl.Constraint) map[string]dsl.Paragraph {
	return map[string]dsl.Paragraph{
		hash: {Hash: hash, Constraints: cs},
	}
}

// obligation is a minimal, fully-specified obligation constraint used as the
// baseline across tests. Fields not exercised by a given test are held equal
// between gold and pred so the test isolates one error mode.
func obligation(actor, action string) dsl.Constraint {
	return dsl.Constraint{
		Kind:   dsl.KindObligation,
		Actor:  actor,
		Action: action,
	}
}

// TestExactMatchScoresPerfectFidelity: when prediction equals gold constraint
// for constraint, the strict headline metrics are 100% with no FP/FN and every
// aligned per-field tally is fully matched.
func TestExactMatchScoresPerfectFidelity(t *testing.T) {
	g := obligation("controller", "open barrier")
	g.When = &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "manual"}

	gold := para("h1", g)
	pred := para("h1", g)

	r := Score(gold, pred)

	if r.StrictPrecision() != 1.0 {
		t.Errorf("strict precision = %v, want 1.0", r.StrictPrecision())
	}
	if r.StrictRecall() != 1.0 {
		t.Errorf("strict recall = %v, want 1.0", r.StrictRecall())
	}
	if r.ExactMatches != 1 || r.PredTotal != 1 || r.GoldTotal != 1 {
		t.Errorf("exact=%d pred=%d gold=%d, want 1/1/1", r.ExactMatches, r.PredTotal, r.GoldTotal)
	}
	if r.FP != 0 || r.FN != 0 {
		t.Errorf("FP=%d FN=%d, want 0/0", r.FP, r.FN)
	}
	for name, fc := range map[string]fieldCount{
		"Kind": r.Kind, "Actor": r.Actor, "Action": r.Action,
		"When": r.When, "Timing": r.Timing, "Excludes": r.Excludes,
	} {
		if fc.Total != 1 || fc.Match != 1 {
			t.Errorf("field %s = %+v, want {Match:1 Total:1}", name, fc)
		}
	}
	if r.ActionNearMiss != 0 || r.WhenValueNearMiss != 0 {
		t.Errorf("near-misses = action:%d when:%d, want 0/0", r.ActionNearMiss, r.WhenValueNearMiss)
	}
}

// TestActionDifferingByLeadingArticleIsNearMissNotMatch: an action that differs
// only by a normalize-stripped leading article is recorded as an action
// near-miss, is NOT credited as a clean Action match, and the pair is NOT a
// strict exact match. Same Kind+Actor keeps the pair alignable so the per-field
// signal is exercised.
func TestActionDifferingByLeadingArticleIsNearMissNotMatch(t *testing.T) {
	// normalize strips a single *leading* article only, so the article that
	// distinguishes the two actions must be at the head of the string for this
	// to register as a near-miss rather than a substantive difference.
	gold := para("h1", obligation("operator", "acknowledge alarm"))
	pred := para("h1", obligation("operator", "the acknowledge alarm"))

	r := Score(gold, pred)

	if r.ActionNearMiss != 1 {
		t.Errorf("ActionNearMiss = %d, want 1", r.ActionNearMiss)
	}
	if r.Action.Match != 0 {
		t.Errorf("Action.Match = %d, want 0 (near-miss must not count as clean match)", r.Action.Match)
	}
	if r.Action.Total != 1 {
		t.Errorf("Action.Total = %d, want 1 (pair was aligned)", r.Action.Total)
	}
	if r.ExactMatches != 0 {
		t.Errorf("ExactMatches = %d, want 0 (article difference is not a strict exact match)", r.ExactMatches)
	}
	// Kind+Actor still agree, so the constraints aligned: no unmatched FP/FN.
	if r.FP != 0 || r.FN != 0 {
		t.Errorf("FP=%d FN=%d, want 0/0 (aligned pair)", r.FP, r.FN)
	}
}

// TestWrongKindIsUnmatchableSoChargedFPAndFN: a kind difference falls below the
// Kind+Actor match floor, so the two constraints cannot be paired at all. The
// scorer therefore charges the gold side as FN and the predicted side as FP,
// records no aligned per-field tallies, and counts no strict exact match. This
// asserts the real implementation's floor behaviour (see accumulateAligned).
func TestWrongKindIsUnmatchableSoChargedFPAndFN(t *testing.T) {
	g := obligation("controller", "open barrier")
	p := obligation("controller", "open barrier")
	p.Kind = dsl.KindProhibition // same actor/action, wrong kind

	gold := para("h1", g)
	pred := para("h1", p)

	r := Score(gold, pred)

	if r.ExactMatches != 0 {
		t.Errorf("ExactMatches = %d, want 0 (kind differs, keys differ)", r.ExactMatches)
	}
	if r.FP != 1 {
		t.Errorf("FP = %d, want 1 (predicted constraint unmatchable under kind floor)", r.FP)
	}
	if r.FN != 1 {
		t.Errorf("FN = %d, want 1 (gold constraint unmatchable under kind floor)", r.FN)
	}
	// No pair aligned, so the Kind field tally never accumulated.
	if r.Kind.Total != 0 {
		t.Errorf("Kind.Total = %d, want 0 (no pair aligned across a kind difference)", r.Kind.Total)
	}
}

// TestGoldConstraintWithNoPredictionIncrementsFN: a gold constraint whose
// paragraph has no predicted counterpart constraint is charged as exactly one
// FN and no FP.
func TestGoldConstraintWithNoPredictionIncrementsFN(t *testing.T) {
	gold := para("h1", obligation("controller", "open barrier"))
	pred := para("h1") // same paragraph, zero predicted constraints

	r := Score(gold, pred)

	if r.FN != 1 {
		t.Errorf("FN = %d, want 1", r.FN)
	}
	if r.FP != 0 {
		t.Errorf("FP = %d, want 0", r.FP)
	}
	if r.ExactMatches != 0 {
		t.Errorf("ExactMatches = %d, want 0", r.ExactMatches)
	}
	if r.StrictRecall() != 0 {
		t.Errorf("StrictRecall = %v, want 0", r.StrictRecall())
	}
}

// TestExtraPredictionWithNoGoldIncrementsFP: an extra predicted constraint with
// no gold counterpart in its paragraph is charged as exactly one FP and no FN.
func TestExtraPredictionWithNoGoldIncrementsFP(t *testing.T) {
	gold := para("h1") // same paragraph, zero gold constraints
	pred := para("h1", obligation("controller", "open barrier"))

	r := Score(gold, pred)

	if r.FP != 1 {
		t.Errorf("FP = %d, want 1", r.FP)
	}
	if r.FN != 0 {
		t.Errorf("FN = %d, want 0", r.FN)
	}
	if r.ExactMatches != 0 {
		t.Errorf("ExactMatches = %d, want 0", r.ExactMatches)
	}
	if r.StrictPrecision() != 0 {
		t.Errorf("StrictPrecision = %v, want 0", r.StrictPrecision())
	}
}

// TestWhenOpDifferenceIsFieldMismatchNotNearMiss: when conditions share variable
// and value but differ in operator (== vs !=), the When field is a clean
// mismatch (not credited) and is explicitly NOT a When.Value near-miss, since
// near-miss is reserved for normalize-equal value text under the same operator.
func TestWhenOpDifferenceIsFieldMismatchNotNearMiss(t *testing.T) {
	g := obligation("controller", "open barrier")
	g.When = &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "manual"}
	p := obligation("controller", "open barrier")
	p.When = &dsl.Condition{Variable: "mode", Op: dsl.OpNe, Value: "manual"}

	gold := para("h1", g)
	pred := para("h1", p)

	r := Score(gold, pred)

	if r.When.Total != 1 {
		t.Errorf("When.Total = %d, want 1 (pair aligned on Kind+Actor)", r.When.Total)
	}
	if r.When.Match != 0 {
		t.Errorf("When.Match = %d, want 0 (operator differs)", r.When.Match)
	}
	if r.WhenValueNearMiss != 0 {
		t.Errorf("WhenValueNearMiss = %d, want 0 (op difference is not a value near-miss)", r.WhenValueNearMiss)
	}
	if r.ExactMatches != 0 {
		t.Errorf("ExactMatches = %d, want 0 (operators differ)", r.ExactMatches)
	}
}

// TestLoadDirRoundTripsToPerfectSelfScore: loading the dual-shape stub-lift
// testdata and scoring it against itself yields a perfect report — every
// constraint exact, no FP/FN, all aligned fields matched — proving the reader
// and harness round-trip without mangling any field.
func TestLoadDirRoundTripsToPerfectSelfScore(t *testing.T) {
	gold, err := LoadDir("../../testdata/ood-traffic-control.stub-lifts")
	if err != nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if len(gold) == 0 {
		t.Fatalf("LoadDir returned no paragraphs; expected stub lifts")
	}

	r := Score(gold, gold)

	if r.GoldTotal == 0 {
		t.Fatalf("GoldTotal = 0; self-score is vacuous")
	}
	if r.ExactMatches != r.GoldTotal {
		t.Errorf("ExactMatches = %d, want %d (every constraint should self-match)", r.ExactMatches, r.GoldTotal)
	}
	if r.StrictPrecision() != 1.0 || r.StrictRecall() != 1.0 {
		t.Errorf("strict P/R = %v/%v, want 1.0/1.0", r.StrictPrecision(), r.StrictRecall())
	}
	if r.FP != 0 || r.FN != 0 {
		t.Errorf("FP=%d FN=%d, want 0/0", r.FP, r.FN)
	}
	for name, fc := range map[string]fieldCount{
		"Kind": r.Kind, "Actor": r.Actor, "Action": r.Action,
		"When": r.When, "Timing": r.Timing, "Excludes": r.Excludes,
	} {
		if fc.Total == 0 {
			t.Errorf("field %s Total = 0; no pair aligned", name)
		}
		if fc.Match != fc.Total {
			t.Errorf("field %s = %+v, want all matched", name, fc)
		}
	}
	if r.ActionNearMiss != 0 || r.WhenValueNearMiss != 0 {
		t.Errorf("near-misses = action:%d when:%d, want 0/0", r.ActionNearMiss, r.WhenValueNearMiss)
	}
}
