package dsl

import "testing"

// TestPrettyWhenAllTwoAtoms renders a 2-atom conjunctive antecedent. The atoms
// join with " and " under a single leading "When …, " prefix, mirroring the
// single-When prefix placement.
func TestPrettyWhenAllTwoAtoms(t *testing.T) {
	c := Constraint{
		Kind:   KindObligation,
		Actor:  "the gateway",
		Action: "cache the object",
		WhenAll: []Condition{
			{Variable: "object_size", Op: OpLt, Value: "1048576"},
			{Variable: "cache_control", Op: OpNe, Value: "no_store"},
		},
	}
	got := Pretty(c)
	want := "When object_size < 1048576 and cache_control != no_store, the gateway shall cache the object."
	if got != want {
		t.Fatalf("Pretty(2-atom WhenAll):\n got: %q\nwant: %q", got, want)
	}
}

// TestPrettyWhenAllThreeAtoms renders a 3-atom conjunctive antecedent: every
// atom past the first is chained with " and ".
func TestPrettyWhenAllThreeAtoms(t *testing.T) {
	c := Constraint{
		Kind:   KindProhibition,
		Actor:  "the gateway",
		Action: "serve the object",
		WhenAll: []Condition{
			{Variable: "region", Op: OpEq, Value: "eu"},
			{Variable: "tier", Op: OpEq, Value: "free"},
			{Variable: "object_size", Op: OpGt, Value: "1048576"},
		},
	}
	got := Pretty(c)
	want := "When region == eu and tier == free and object_size > 1048576, the gateway shall not serve the object."
	if got != want {
		t.Fatalf("Pretty(3-atom WhenAll):\n got: %q\nwant: %q", got, want)
	}
}

// TestPrettyWhenAllSingleAtomFoldsToWhen confirms a 1-element WhenAll is
// byte-identical to the equivalent single-When constraint: NormalizeWhenAll
// folds it to When before rendering, so no single-condition output moves.
func TestPrettyWhenAllSingleAtomFoldsToWhen(t *testing.T) {
	cond := Condition{Variable: "object_size", Op: OpLt, Value: "1048576"}
	whenAll := Constraint{
		Kind:    KindObligation,
		Actor:   "the gateway",
		Action:  "cache the object",
		WhenAll: []Condition{cond},
	}
	single := Constraint{
		Kind:   KindObligation,
		Actor:  "the gateway",
		Action: "cache the object",
		When:   &cond,
	}
	if got, want := Pretty(whenAll), Pretty(single); got != want {
		t.Fatalf("1-element WhenAll should equal single When:\n got: %q\nwant: %q", got, want)
	}
}
