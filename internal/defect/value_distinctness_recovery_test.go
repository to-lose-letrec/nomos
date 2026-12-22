package defect

import (
	"context"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// value_distinctness_recovery_test.go locks the single-valued-outcome mandate
// lift's STANDING TARGET at the integration (lower -> solve.Check -> Classify)
// level: the exact tls13 alert-code shape the --lift-mandate-outcome /
// lift guidance exists to recover. The lift's job is to PRODUCE this dsl shape; these tests pin
// that once the shape exists the DETECTOR catches it (the recovery win) and that
// the shape does NOT manufacture false positives on clean structure (the
// harm gate). The detector is unchanged by it — this is the contract the
// lift guidance aims at, locked so it can never silently regress.
//
// All cases drive Z3 end-to-end via solve.Check and read the folded
// MandateProbes through Classify, so they exercise the real lower+solve+defect
// pipeline, not a synthesized solve.Result. solve.Available-gated.

// mandateConstraint builds a one-constraint paragraph carrying a value mandate on
// an obligation. id is BOTH the paragraph hash and the constraint ID, so each
// side gets a distinct constraint id.
func mandateConstraint(id, actor, action, attr, val string, when *dsl.Condition) dsl.Paragraph {
	return dsl.Paragraph{
		Hash: id, StartLine: 1, EndLine: 1,
		Constraints: []dsl.Constraint{{
			ID:      id,
			Kind:    dsl.KindObligation,
			Actor:   actor,
			Action:  action,
			Mandate: &dsl.ValueMandate{Attribute: attr, Value: val},
			When:    when,
		}},
	}
}

func mandateCond(v, val string) *dsl.Condition {
	return &dsl.Condition{Variable: v, Op: dsl.OpEq, Value: val}
}

// countContradictions runs the full lower -> solve -> Classify pipeline and
// returns the contradiction defects.
func countContradictions(t *testing.T, paras []dsl.Paragraph) []Defect {
	t.Helper()
	doc := dsl.Document{Paragraphs: paras}
	script := lower.Lower(paras)
	result, err := solve.Check(context.Background(), script, solve.Options{})
	if err != nil {
		t.Fatalf("solve error: %v", err)
	}
	var contras []Defect
	for _, d := range Classify(doc, result, script) {
		if d.Kind == KindContradiction {
			contras = append(contras, d)
		}
	}
	return contras
}

// TestValueDistinctnessRecoversTLS13AlertClash is THE WIN (recovery target).
//
// The tls13 shape: two
// obligations, same actor "endpoint", same act "abort the handshake", same
// triggering event, but §4.2 mandates the alert be illegal_parameter and §6.2
// mandates unsupported_extension. When the lift peels the alert code into a
// `mandate{attribute:"alert", value:...}` (instead of baking it into the action
// surface), both halves expose the SAME (actor, attribute) outcome key with
// DISTINCT values and co-satisfiable guards — so the single-valued outcome cannot
// equal both codes at once and the detector proves EXACTLY ONE contradiction.
//
// This is the standing target the lift guidance aims at: detection already works
// on this shape; this test locks it so a regression in lower/solve/defect that
// stopped catching the canonical tls13 clash is a hard failure.
func TestValueDistinctnessRecoversTLS13AlertClash(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the tls13 recovery target needs the live solver")
	}
	// Same actor, same act, same triggering event (the extension is misplaced),
	// distinct mandated alert codes — the tls13 §4.2 vs §6.2 clash, lifted RIGHT.
	guard := mandateCond("extension_misplaced", "true")
	paras := []dsl.Paragraph{
		mandateConstraint("tls-illegal:0", "endpoint", "abort the handshake", "alert", "illegal_parameter", guard),
		mandateConstraint("tls-unsupported:0", "endpoint", "abort the handshake", "alert", "unsupported_extension", guard),
	}
	contras := countContradictions(t, paras)
	if len(contras) != 1 {
		t.Fatalf("tls13 alert-code clash must yield EXACTLY 1 contradiction (the recovery win); got %d: %+v", len(contras), contras)
	}
	// The single contradiction must cite BOTH sides' constraint ids.
	d := contras[0]
	ids := map[string]bool{}
	for _, id := range d.ConstraintIDs {
		ids[id] = true
	}
	if !ids["tls-illegal:0"] || !ids["tls-unsupported:0"] {
		t.Errorf("contradiction must cite both mandate sides; got ConstraintIDs=%v", d.ConstraintIDs)
	}
}

// TestValueDistinctnessSameValueNoClash is harm-gate (a): same actor, same act,
// same attribute, SAME value. Both halves mandate the identical alert code — there
// is no disagreement, so the single-valued outcome can satisfy both. The detector
// must NOT manufacture a contradiction. (Equal value constant => the different-
// value filter excludes the pair => no probe.) Proves the mandate shape does not
// flag agreement as conflict.
func TestValueDistinctnessSameValueNoClash(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the harm-gate same-value control needs the live solver")
	}
	paras := []dsl.Paragraph{
		mandateConstraint("a:0", "endpoint", "abort the handshake", "alert", "illegal_parameter", mandateCond("extension_misplaced", "true")),
		mandateConstraint("b:0", "endpoint", "abort the handshake", "alert", "illegal_parameter", mandateCond("phase", "negotiation")),
	}
	if contras := countContradictions(t, paras); len(contras) != 0 {
		t.Fatalf("same-value mandates must NOT clash (agreement is not contradiction); got %d: %+v", len(contras), contras)
	}
}

// TestValueDistinctnessMutexGuardsNoClash is harm-gate (b): two DIFFERENT
// single-valued values, but under MUTUALLY-EXCLUSIVE guards (status 200 when the
// request succeeds, status 500 when it errors). The guards can never both hold,
// so the single-valued outcome is never pinned to two values in one reachable
// world — the guards PROTECT it. The detector must stay clean. (Check1 — the two
// guards jointly reachable — is UNSAT, so the probe never reports.) Proves the
// co-satisfiability requirement is enforced: distinct values alone are not a
// contradiction.
func TestValueDistinctnessMutexGuardsNoClash(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the harm-gate mutex-guard control needs the live solver")
	}
	paras := []dsl.Paragraph{
		mandateConstraint("ok:0", "server", "respond", "status", "200", mandateCond("outcome", "success")),
		mandateConstraint("err:0", "server", "respond", "status", "500", mandateCond("outcome", "error")),
	}
	if contras := countContradictions(t, paras); len(contras) != 0 {
		t.Fatalf("different values under mutually-exclusive guards must NOT clash (guards protect it); got %d: %+v", len(contras), contras)
	}
}

// TestValueDistinctnessLoneMandateNoClash is harm-gate (c): a SINGLE single-valued
// mandate with no partner. A lone mandate has nothing to disagree with, so it can
// never be a value-distinctness contradiction (the self-pair tripwire). Proves an
// over-eager lifter that peels one qualifier into a lone mandate on a clean spec
// adds a harmless, non-clashing mandate — the safety argument's base case.
func TestValueDistinctnessLoneMandateNoClash(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the harm-gate lone-mandate control needs the live solver")
	}
	paras := []dsl.Paragraph{
		mandateConstraint("solo:0", "endpoint", "abort the handshake", "alert", "illegal_parameter", mandateCond("extension_misplaced", "true")),
	}
	if contras := countContradictions(t, paras); len(contras) != 0 {
		t.Fatalf("a lone mandate must NOT clash (no partner to disagree with); got %d: %+v", len(contras), contras)
	}
}
