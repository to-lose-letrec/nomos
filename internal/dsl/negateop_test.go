package dsl

import "testing"

// TestNegateOpTable pins the negation truth table: each enum op flips to the
// operator whose predicate is its logical negation over a single (var, value)
// pair. This is the table the only_if contrapositive (lower) and the
// scope_antecedent repair both depend on; a silent change here would corrupt
// both.
func TestNegateOpTable(t *testing.T) {
	cases := []struct{ in, want Op }{
		{OpEq, OpNe},
		{OpNe, OpEq},
		{OpLt, OpGe},
		{OpLe, OpGt},
		{OpGt, OpLe},
		{OpGe, OpLt},
	}
	for _, c := range cases {
		if got := NegateOp(c.in); got != c.want {
			t.Errorf("NegateOp(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestNegateOpInvolution proves NegateOp is an involution on the six enum
// operators: negating twice returns the original. The scope_antecedent repair
// relies on this (¬¬C == C) and rejects any op for which NegateOp(op) == op as a
// vacuous no-op.
func TestNegateOpInvolution(t *testing.T) {
	for _, op := range []Op{OpEq, OpNe, OpLt, OpLe, OpGt, OpGe} {
		if got := NegateOp(NegateOp(op)); got != op {
			t.Errorf("NegateOp is not an involution at %q: NegateOp(NegateOp(%q)) = %q", op, op, got)
		}
		// No enum op is its own negation — the scope repair's "non-enum op"
		// rejection must never fire on a real op.
		if NegateOp(op) == op {
			t.Errorf("enum op %q is its own negation; the scope repair would reject it as a no-op", op)
		}
	}
}

// TestNegateOpNonEnumUnchanged confirms an operator OUTSIDE the enum is returned
// unchanged (¬C == C). The scope_antecedent repair detects exactly this (a
// non-enum op) and declines to offer a vacuous scope.
func TestNegateOpNonEnumUnchanged(t *testing.T) {
	bogus := Op("≈")
	if got := NegateOp(bogus); got != bogus {
		t.Errorf("NegateOp(non-enum %q) = %q, want it unchanged", bogus, got)
	}
}
