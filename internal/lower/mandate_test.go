package lower

import (
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// mandate_test.go is the unit-level proof of the value-distinctness lowering:
// the two-check mandate collision probe,
// the GLOBAL outcome var + GLOBAL value constants + GLOBAL value-distinct axiom,
// the PROBE-LOCAL trigger-distinct axiom, and the must-not-fire controls. It
// drives Z3 directly (runZ3Blocks/runZ3Status) like the permission probe tests.

// mandateObl builds a one-constraint paragraph carrying a value mandate.
func mandateObl(id, actor, attr, val string, when *dsl.Condition) dsl.Paragraph {
	return dsl.Paragraph{Hash: id, StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{{
		ID: id, Kind: dsl.KindObligation, Actor: actor,
		Mandate: &dsl.ValueMandate{Attribute: attr, Value: val}, When: when,
	}}}
}

func cond(v, val string) *dsl.Condition {
	return &dsl.Condition{Variable: v, Op: dsl.OpEq, Value: val}
}

// mandateProbeFires reports whether the two sub-check blocks of the (p1,p2)
// mandate probe satisfy the report gate (Check1 SAT && Check2 UNSAT).
func mandateProbeFires(t *testing.T, blocks map[string]string, id1, id2 string) bool {
	t.Helper()
	c1 := MandateLabel(constraintName(id1), constraintName(id2), 1)
	c2 := MandateLabel(constraintName(id1), constraintName(id2), 2)
	v1, ok1 := blocks[c1]
	v2, ok2 := blocks[c2]
	if !ok1 || !ok2 {
		// A control that never PAIRS emits no probe; that is a non-firing outcome.
		return false
	}
	return v1 == "sat" && v2 == "unsat"
}

// TestLowerMandateDifferentValuesFire is the GENUINE-FIRE case: two mandates
// on the SAME outcome (actor "the server", attribute "alert") with DIFFERENT
// values over INDEPENDENT reachable triggers. Check1 (triggers jointly reachable)
// is SAT; Check2 (out==V1 ∧ out==V2 under the global value-distinct axiom) is
// UNSAT — the report gate. The main body stays SAT (the probe never asserts the
// clash globally).
func TestLowerMandateDifferentValuesFire(t *testing.T) {
	paras := []dsl.Paragraph{
		mandateObl("a", "the server", "alert", "illegal_parameter", cond("ext", "unsupported")),
		mandateObl("b", "the server", "alert", "unsupported_extension", cond("phase", "negotiation")),
	}
	s := Lower(paras)
	blocks := runZ3Blocks(t, s.Source)
	if !mandateProbeFires(t, blocks, "a", "b") {
		t.Errorf("different-value mandates must fire (Check1 SAT, Check2 UNSAT); blocks=%v\n%s", blocks, s.Source)
	}
	if blocks[CheckLabelUnconditional] != "sat" {
		t.Errorf("main body must stay SAT; unconditional=%q", blocks[CheckLabelUnconditional])
	}
}

// TestLowerMandateSameValueIsSat is a must-not-fire control: same (actor, attribute), SAME
// value. Equal value constant => the different-value filter excludes the pair =>
// no probe emitted => SAT.
func TestLowerMandateSameValueIsSat(t *testing.T) {
	paras := []dsl.Paragraph{
		mandateObl("a", "the server", "alert", "illegal_parameter", cond("ext", "unsupported")),
		mandateObl("b", "the server", "alert", "illegal_parameter", cond("phase", "negotiation")),
	}
	s := Lower(paras)
	// No mandate probe block at all (same value => not paired).
	if strings.Contains(s.Source, "<<CHECK:"+CheckLabelMandatePrefix+"|") {
		t.Errorf("same-value mandates must NOT emit a mandate probe; found one in:\n%s", s.Source)
	}
	if status := runZ3Status(t, s.Source); status != "sat" {
		t.Errorf("same-value mandates must stay SAT; got %q", status)
	}
}

// TestLowerMandateDifferentAttributeIsSat is a must-not-fire control: same value, DIFFERENT
// attribute that must NOT canonicalize together ("alert" vs "status"). Distinct
// outcome vars => not paired => SAT. The CanonicalizeAttribute precision guard.
func TestLowerMandateDifferentAttributeIsSat(t *testing.T) {
	if dsl.CanonicalizeAttribute("alert") == dsl.CanonicalizeAttribute("status") {
		t.Skip("alert and status canonicalize together; attribute canon changed")
	}
	paras := []dsl.Paragraph{
		mandateObl("a", "the server", "alert", "illegal_parameter", cond("ext", "unsupported")),
		mandateObl("b", "the server", "status", "unsupported_extension", cond("phase", "negotiation")),
	}
	s := Lower(paras)
	// Two distinct outcome vars (one per attribute), no probe.
	if got := strings.Count(s.Source, "(declare-fun out_"); got != 2 {
		t.Errorf("distinct attributes must key 2 outcome vars; got %d in:\n%s", got, s.Source)
	}
	if strings.Contains(s.Source, "<<CHECK:"+CheckLabelMandatePrefix+"|") {
		t.Errorf("different-attribute mandates must NOT emit a mandate probe; found one in:\n%s", s.Source)
	}
	if status := runZ3Status(t, s.Source); status != "sat" {
		t.Errorf("different-attribute mandates must stay SAT; got %q", status)
	}
}

// TestLowerMandateSeparatorOnlyVarianceCollides is the RECALL guard:
// two mandates whose attributes differ ONLY by separator/case ("alert_code" vs
// "alertCode") and whose VALUES are genuinely different ("illegal-parameter" vs
// "unsupported_extension") MUST still collide — the separator fold canonicalizes
// the attributes (and the value canon the hyphenated value) so the clash is found.
// A regression that stopped folding separators would key two outcome vars and miss.
func TestLowerMandateSeparatorOnlyVarianceCollides(t *testing.T) {
	if dsl.CanonicalizeAttribute("alert_code") != dsl.CanonicalizeAttribute("alertCode") {
		t.Skip("alert_code and alertCode do not canonicalize together; attribute canon changed")
	}
	paras := []dsl.Paragraph{
		mandateObl("a", "the server", "alert_code", "illegal-parameter", cond("ext", "unsupported")),
		mandateObl("b", "the server", "alertCode", "unsupported_extension", cond("phase", "negotiation")),
	}
	s := Lower(paras)
	if got := strings.Count(s.Source, "(declare-fun out_"); got != 1 {
		t.Errorf("separator-variant attributes must fold to ONE outcome var; got %d in:\n%s", got, s.Source)
	}
	blocks := runZ3Blocks(t, s.Source)
	if !mandateProbeFires(t, blocks, "a", "b") {
		t.Errorf("separator-only attribute variance with different values must still fire; blocks=%v\n%s", blocks, s.Source)
	}
}

// TestLowerMandateSeparatorVariantSameValueIsSat is the complement: the same
// separator-folded attribute but a value that is the SAME after the value canon
// ("illegal_parameter" vs "illegal-parameter") must stay SAT — the recall fold
// must not, by itself, manufacture a clash.
func TestLowerMandateSeparatorVariantSameValueIsSat(t *testing.T) {
	if dsl.CanonicalizeValue("illegal_parameter") != dsl.CanonicalizeValue("illegal-parameter") {
		t.Skip("hyphen/underscore value surfaces do not fold; value canon changed")
	}
	paras := []dsl.Paragraph{
		mandateObl("a", "the server", "alert_code", "illegal_parameter", cond("ext", "unsupported")),
		mandateObl("b", "the server", "alertCode", "illegal-parameter", cond("phase", "negotiation")),
	}
	s := Lower(paras)
	// Same value after canon => one value constant => not paired (no probe).
	if got := strings.Count(s.Source, "(declare-fun mval_"); got != 1 {
		t.Errorf("separator-variant SAME value must fold to ONE value constant; got %d in:\n%s", got, s.Source)
	}
	if status := runZ3Status(t, s.Source); status != "sat" {
		t.Errorf("separator-variant SAME-value mandates must stay SAT; got %q", status)
	}
}

// TestLowerMandateMutexTriggerIsSat is a must-not-fire control: same outcome, different
// values, but triggers MUTUALLY EXCLUSIVE (state==open vs state==closed). The
// pair forms (different values), but Check1 (open ∧ closed over distinct Sym
// literals) is UNSAT, so the probe does not report. The PROBE-LOCAL
// trigger-distinct axiom is what makes open≠closed.
func TestLowerMandateMutexTriggerIsSat(t *testing.T) {
	paras := []dsl.Paragraph{
		mandateObl("a", "the server", "alert", "illegal_parameter", cond("state", "open")),
		mandateObl("b", "the server", "alert", "unsupported_extension", cond("state", "closed")),
	}
	s := Lower(paras)
	blocks := runZ3Blocks(t, s.Source)
	c1 := MandateLabel(constraintName("a"), constraintName("b"), 1)
	if blocks[c1] != "unsat" {
		t.Errorf("Check1 must be UNSAT for mutually-exclusive triggers; got %q\n%s", blocks[c1], s.Source)
	}
	if mandateProbeFires(t, blocks, "a", "b") {
		t.Errorf("mutex-trigger mandates must NOT fire; blocks=%v", blocks)
	}
}

// TestLowerMandateLoneIsSat is a must-not-fire control: a single value mandate has no partner
// => no pair => no probe => SAT (the self-pair tripwire).
func TestLowerMandateLoneIsSat(t *testing.T) {
	paras := []dsl.Paragraph{
		mandateObl("a", "the server", "alert", "illegal_parameter", cond("ext", "unsupported")),
	}
	s := Lower(paras)
	if strings.Contains(s.Source, "<<CHECK:"+CheckLabelMandatePrefix+"|") {
		t.Errorf("a lone mandate must NOT emit a mandate probe; found one in:\n%s", s.Source)
	}
	// A single mandated value emits no global value-distinct axiom (needs >=2).
	if strings.Contains(s.Source, "value-distinct over") {
		t.Errorf("a lone mandate must NOT emit a value-distinct axiom; found one in:\n%s", s.Source)
	}
	if status := runZ3Status(t, s.Source); status != "sat" {
		t.Errorf("a lone mandate must stay SAT; got %q", status)
	}
}

// TestLowerMandateUnconditionalDifferentValuesFire confirms resolution
// 4: two UNCONDITIONAL mandates (When==nil) on one outcome with different values
// ARE a contradiction. Check1 has no antecedents (SAT-by-construction) and Check2
// (out==V1 ∧ out==V2) is UNSAT.
func TestLowerMandateUnconditionalDifferentValuesFire(t *testing.T) {
	paras := []dsl.Paragraph{
		mandateObl("a", "the server", "alert", "illegal_parameter", nil),
		mandateObl("b", "the server", "alert", "unsupported_extension", nil),
	}
	s := Lower(paras)
	blocks := runZ3Blocks(t, s.Source)
	if !mandateProbeFires(t, blocks, "a", "b") {
		t.Errorf("two unconditional different-value mandates must fire; blocks=%v\n%s", blocks, s.Source)
	}
}

// TestLowerMandateGlobalScopeAxiom is the GLOBAL-vs-probe-local scope mutation
// guard. It pins the soundness-critical structure that a
// fresh-rebuild regression would break:
//
//   - The GLOBAL value-distinct axiom is emitted EXACTLY ONCE and at BODY scope
//     (BEFORE the first <<CHECK delimiter, never inside a probe push).
//   - Each distinct value constant (mval_) is declared EXACTLY ONCE — never
//     rebuilt fresh per probe.
//   - The GLOBAL outcome var (out_) is declared EXACTLY ONCE.
//
// MUTATION SEMANTICS: if writeMandateProbe rebuilt mval_/out_ fresh per probe (a
// tempting mistake), the global (distinct …) axiom would range over the
// WRONG constants — Check2 would go SAT and the clash would be MISSED. This test
// fails on that mutation because the per-probe rebuild would (a) duplicate the
// mval_/out_ declarations and (b) move/duplicate the distinct axiom into a push.
func TestLowerMandateGlobalScopeAxiom(t *testing.T) {
	paras := []dsl.Paragraph{
		mandateObl("a", "the server", "alert", "illegal_parameter", cond("ext", "unsupported")),
		mandateObl("b", "the server", "alert", "unsupported_extension", cond("phase", "negotiation")),
	}
	s := Lower(paras)
	src := s.Source

	// Exactly one global value-distinct axiom.
	if got := strings.Count(src, "value-distinct over"); got != 1 {
		t.Fatalf("expected exactly 1 global value-distinct axiom, got %d in:\n%s", got, src)
	}
	// It must precede every probe push — i.e. appear before the first <<CHECK.
	axiomAt := strings.Index(src, "(assert (distinct mval_")
	firstCheckAt := strings.Index(src, "<<CHECK:")
	if axiomAt < 0 {
		t.Fatalf("global value-distinct axiom over mval_ constants not found in:\n%s", src)
	}
	if firstCheckAt < 0 || axiomAt > firstCheckAt {
		t.Errorf("global value-distinct axiom must be at body scope (before the first <<CHECK); axiomAt=%d firstCheckAt=%d\n%s", axiomAt, firstCheckAt, src)
	}
	// The axiom (over mval_ constants) must NOT appear inside any probe push: no
	// (distinct mval_ ...) may follow a (push after the body. Concretely, every
	// occurrence of "(distinct mval_" must be before firstCheckAt.
	for off := 0; ; {
		i := strings.Index(src[off:], "(distinct mval_")
		if i < 0 {
			break
		}
		abs := off + i
		if abs > firstCheckAt {
			t.Errorf("a value-constant distinct axiom leaked into probe scope at %d (after first <<CHECK at %d) — mval_ must NEVER be rebuilt probe-local:\n%s", abs, firstCheckAt, src)
		}
		off = abs + 1
	}
	// Outcome var and value constants declared exactly once each (GLOBAL, not
	// rebuilt). One outcome (alert), two distinct values.
	if got := strings.Count(src, "(declare-fun out_"); got != 1 {
		t.Errorf("the GLOBAL outcome var must be declared exactly once; got %d", got)
	}
	if got := strings.Count(src, "(declare-fun mval_"); got != 2 {
		t.Errorf("each distinct value constant must be declared exactly once (2 values); got %d", got)
	}
}
