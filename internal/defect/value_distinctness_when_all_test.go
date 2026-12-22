package defect

import (
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// These tests pin that a value mandate guarded by a conjunctive antecedent
// (when_all) is checked under that conjunction, exactly as a mandate guarded
// by a single `when` is. Before the fix the mandate check ignored when_all and
// treated the mandate as unconditional, so requirements that partition one
// situation into cases were reported as contradicting each other.

// mandateWhenAll builds a one-constraint paragraph: an obligation with a value
// mandate, guarded by the conjunction of conds.
func mandateWhenAll(id, actor, action, attr, val string, conds ...dsl.Condition) dsl.Paragraph {
	return dsl.Paragraph{
		Hash: id, StartLine: 1, EndLine: 1,
		Constraints: []dsl.Constraint{{
			ID:      id,
			Kind:    dsl.KindObligation,
			Actor:   actor,
			Action:  action,
			Mandate: &dsl.ValueMandate{Attribute: attr, Value: val},
			WhenAll: conds,
		}},
	}
}

func eq(v, val string) dsl.Condition {
	return dsl.Condition{Variable: v, Op: dsl.OpEq, Value: val}
}

// TestValueDistinctnessWhenAllDisjointGuardsNoClash is the false-alarm
// regression: three obligations on one actor and action mandate three different
// values for the same attribute, under guards that partition the situation.
// The first is guarded by a plain `when`, the other two by `when_all`. No two
// guards can hold together, so nothing contradicts.
func TestValueDistinctnessWhenAllDisjointGuardsNoClash(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	const actor, action, attr = "chalinos", "present the object", "presentation type used"
	paras := []dsl.Paragraph{
		mandateConstraint("p1:0", actor, action, attr, "most_specific_symbolon_type",
			mandateCond("symbolon_type_applies", "true")),
		mandateWhenAll("p2:0", actor, action, attr, "class_presentation_type",
			eq("symbolon_type_applies", "false"), eq("object_has_naming_class", "true")),
		mandateWhenAll("p3:0", actor, action, attr, "symbolon_lisp_object_type",
			eq("symbolon_type_applies", "false"), eq("object_has_naming_class", "false")),
	}
	if contras := countContradictions(t, paras); len(contras) != 0 {
		t.Fatalf("mandates under disjoint when_all guards must not clash; got %d: %+v", len(contras), contras)
	}
}

// TestValueDistinctnessWhenAllOverlappingGuardsClash is the positive control:
// two when_all-guarded mandates with different values whose guards CAN hold
// together (they share one atom and differ on independent variables) are a
// genuine contradiction, and the explanation names the conjunctive guards
// rather than calling the constraints unconditional.
func TestValueDistinctnessWhenAllOverlappingGuardsClash(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	const actor, action, attr = "chalinos", "present the object", "presentation type used"
	paras := []dsl.Paragraph{
		mandateWhenAll("a:0", actor, action, attr, "class_presentation_type",
			eq("symbolon_type_applies", "false"), eq("object_has_naming_class", "true")),
		mandateWhenAll("b:0", actor, action, attr, "symbolon_lisp_object_type",
			eq("symbolon_type_applies", "false"), eq("object_is_frozen", "true")),
	}
	contras := countContradictions(t, paras)
	if len(contras) != 1 {
		t.Fatalf("mandates under co-satisfiable when_all guards must clash exactly once; got %d: %+v", len(contras), contras)
	}
	exp := contras[0].Explanation
	if strings.Contains(strings.ToLower(exp), "unconditionally") {
		t.Errorf("explanation must not call a when_all-guarded constraint unconditional: %s", exp)
	}
	if !strings.Contains(exp, "object_has_naming_class == true") || !strings.Contains(exp, "object_is_frozen == true") {
		t.Errorf("explanation should name both conjunctive guards: %s", exp)
	}
}

// TestValueDistinctnessWhenVsWhenAllOverlapClash covers the mixed case: a
// single-`when` mandate and a when_all mandate that includes the same atom can
// hold together, so different values clash.
func TestValueDistinctnessWhenVsWhenAllOverlapClash(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	const actor, action, attr = "server", "respond", "status"
	paras := []dsl.Paragraph{
		mandateConstraint("a:0", actor, action, attr, "200", mandateCond("outcome", "success")),
		mandateWhenAll("b:0", actor, action, attr, "204",
			eq("outcome", "success"), eq("body_empty", "true")),
	}
	if contras := countContradictions(t, paras); len(contras) != 1 {
		t.Fatalf("a when mandate and an overlapping when_all mandate must clash exactly once; got %d: %+v", len(contras), contras)
	}
}
