package repair

import (
	"reflect"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// apply_test.go proves the repair.Apply primitive: each
// Kind dispatches to the correct transform, the guards (nil ScopedWhen / unknown
// Kind) return an error WITHOUT a nil-deref and WITHOUT aliasing the input, and the
// input document is never mutated.

// applyTestDoc builds a small two-paragraph document with a conditional obligation
// and a prohibition that Apply can transform. It is independent of the solver — Apply
// is a pure transform, so these tests need no z3.
func applyTestDoc() dsl.Document {
	when := &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "normal"}
	return dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		SourceFile:    "apply.md",
		Paragraphs: []dsl.Paragraph{
			{
				Hash: "h0", StartLine: 1, EndLine: 1, Text: "p0",
				Constraints: []dsl.Constraint{{
					ID: "c0", Kind: dsl.KindObligation, Actor: "svc", Action: "do x", When: cloneCond(when),
				}},
			},
			{
				Hash: "h1", StartLine: 2, EndLine: 2, Text: "p1",
				Constraints: []dsl.Constraint{{
					ID: "c1", Kind: dsl.KindProhibition, Actor: "svc", Action: "do x", When: cloneCond(when),
				}},
			},
		},
	}
}

func cloneCond(c *dsl.Condition) *dsl.Condition {
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}

// constraintByID resolves a constraint in doc, or reports absence.
func constraintByID(doc dsl.Document, id string) (dsl.Constraint, bool) {
	for _, p := range doc.Paragraphs {
		for _, c := range p.Constraints {
			if c.ID == id {
				return c, true
			}
		}
	}
	return dsl.Constraint{}, false
}

func TestApplyRetractRemovesConstraint(t *testing.T) {
	doc := applyTestDoc()
	out, err := Apply(doc, Repair{Kind: KindRetract, TargetConstraintID: "c0"})
	if err != nil {
		t.Fatalf("retract returned error: %v", err)
	}
	if _, ok := constraintByID(out, "c0"); ok {
		t.Error("retract did not remove c0 from the output")
	}
	if _, ok := constraintByID(out, "c1"); !ok {
		t.Error("retract removed an unrelated constraint c1")
	}
	// The input is untouched (deep-copy discipline).
	if _, ok := constraintByID(doc, "c0"); !ok {
		t.Error("retract MUTATED the input document (c0 missing from doc)")
	}
}

func TestApplyWeakenModalChangesKind(t *testing.T) {
	doc := applyTestDoc()
	out, err := Apply(doc, Repair{Kind: KindWeakenModal, TargetConstraintID: "c1"})
	if err != nil {
		t.Fatalf("weaken_modal returned error: %v", err)
	}
	c, ok := constraintByID(out, "c1")
	if !ok {
		t.Fatal("weaken_modal dropped c1")
	}
	if c.Kind != dsl.KindPermission {
		t.Errorf("weaken_modal did not weaken c1 to permission, got %q", c.Kind)
	}
	// Input untouched.
	in, _ := constraintByID(doc, "c1")
	if in.Kind != dsl.KindProhibition {
		t.Errorf("weaken_modal MUTATED the input's c1 kind to %q", in.Kind)
	}
}

func TestApplyScopeAntecedentSetsWhen(t *testing.T) {
	doc := applyTestDoc()
	// Retract c1's When first so c0 is the unconditional side; here we just verify
	// scopeAntecedent sets the fresh When on c0 to the supplied ¬C.
	negC := dsl.Condition{Variable: "mode", Op: dsl.OpNe, Value: "normal"}
	out, err := Apply(doc, Repair{Kind: KindScopeAntecedent, TargetConstraintID: "c0", ScopedWhen: &negC})
	if err != nil {
		t.Fatalf("scope_antecedent returned error: %v", err)
	}
	c, ok := constraintByID(out, "c0")
	if !ok {
		t.Fatal("scope_antecedent dropped c0")
	}
	if c.When == nil {
		t.Fatal("scope_antecedent did not set a When on c0")
	}
	if c.When.Variable != "mode" || c.When.Op != dsl.OpNe || c.When.Value != "normal" {
		t.Errorf("scope_antecedent set the wrong When: %+v", *c.When)
	}
	// The fresh When must be a COPY, never the caller's pointer.
	if c.When == &negC {
		t.Error("scope_antecedent aliased the caller's ScopedWhen pointer")
	}
}

func TestApplyScopeAntecedentNilScopedWhenIsError(t *testing.T) {
	doc := applyTestDoc()
	out, err := Apply(doc, Repair{Kind: KindScopeAntecedent, TargetConstraintID: "c0", ScopedWhen: nil})
	if err == nil {
		t.Fatal("scope_antecedent with nil ScopedWhen must return an error (no nil-deref panic)")
	}
	// The returned doc is an unchanged DEEP COPY — equal in value, not aliased.
	if !reflect.DeepEqual(out, doc) {
		t.Error("nil-ScopedWhen error path did not return an unchanged copy of the input")
	}
	assertNotAliased(t, doc, out)
}

func TestApplyUnknownKindIsErrorAndDeepCopy(t *testing.T) {
	doc := applyTestDoc()
	out, err := Apply(doc, Repair{Kind: Kind("bogus"), TargetConstraintID: "c0"})
	if err == nil {
		t.Fatal("unknown Kind must return an error, never silently apply a default")
	}
	if !reflect.DeepEqual(out, doc) {
		t.Error("unknown-Kind error path did not return an unchanged copy of the input")
	}
	assertNotAliased(t, doc, out)
}

func TestApplyZeroKindIsError(t *testing.T) {
	doc := applyTestDoc()
	_, err := Apply(doc, Repair{TargetConstraintID: "c0"}) // zero Kind ""
	if err == nil {
		t.Fatal("zero Kind must return an error")
	}
}

// assertNotAliased confirms the output's Paragraphs slice (and its Constraints
// slices) are freshly allocated, not the input's backing arrays — the deep-copy
// contract on the no-op/error paths.
func assertNotAliased(t *testing.T, in, out dsl.Document) {
	t.Helper()
	if len(in.Paragraphs) == 0 {
		return
	}
	if &in.Paragraphs[0] == &out.Paragraphs[0] {
		t.Error("output Paragraphs slice aliases the input's backing array")
	}
	if len(in.Paragraphs[0].Constraints) > 0 && len(out.Paragraphs[0].Constraints) > 0 {
		if &in.Paragraphs[0].Constraints[0] == &out.Paragraphs[0].Constraints[0] {
			t.Error("output Constraints slice aliases the input's backing array")
		}
	}
}
