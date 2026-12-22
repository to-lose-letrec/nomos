package lower_test

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// TestInjectionRawTextNeverReachesExecutablePosition is the SMT-injection
// regression lock. Every lifted free-text surface (Actor, Action, the value of
// a domain bound, and a When condition's Variable / Value) is attacker-
// controlled in the bring-your-own-model lift path. The lowering must map each
// of those surfaces to a SYNTHETIC SMT identifier (sanitizeName / shortHash for
// declare-fun names, mval_<hash> / k_<hash> / v_<hash> / act_<hash> /
// q_<hash> for the typed constants and vars) so that the raw bytes can ONLY
// appear inside a `;` comment, never in an executable declare-fun NAME or an
// `(assert …)` body.
//
// The attack strings below carry SMT-LIB metacharacters and full injection
// payloads — unbalanced parens, `(assert false)`, `(check-sat)`,
// `(declare-fun …)`, quotes, semicolons, and newlines. If any of them reached
// executable position, an attacker could inject `(assert false)` (forcing a
// spurious UNSAT / false contradiction) or `(check-sat)` (corrupting the
// per-block verdict stream) into the script the solve package feeds z3.
//
// Assertions:
//  1. Lower does not panic on the malicious paragraph.
//  2. Parsing the produced Script line by line: every declare-fun declares only
//     a sanitized identifier (^[A-Za-z_][A-Za-z0-9_]*$), and none of the raw
//     attacker-UNIQUE substrings ("assert false", the literal injected
//     "(declare-fun x ", the stray "evil)" actor fragment, the raw "v;comment"
//     When-variable) appear OUTSIDE a `;` comment on ANY line (split each line at
//     the first `;`; the code BEFORE the comment must be free of them). The
//     injected "(check-sat)" is caught by (a) payload sanitization erasing it
//     and (b) the AllDecided live check below — see the `forbidden` comment.
//  3. If z3 is available, the script solves without a parse error and the solve
//     is decided — proving the injected `(assert false)` did not take effect
//     (no spurious UNSAT) and the injected `(check-sat)` did not corrupt the
//     block stream.
func TestInjectionRawTextNeverReachesExecutablePosition(t *testing.T) {
	// Attack surfaces. Each contains SMT-LIB metacharacters and/or a full
	// injection attempt. They are deliberately ugly: unbalanced parens, embedded
	// asserts/check-sats, quotes, semicolons, and newlines.
	const (
		evilActor    = `evil) (assert false) (declare-fun x ("`
		evilAction   = "do\n(check-sat)\n;"
		evilVar      = `v;comment) (assert false) ("`
		evilVarValue = `closed") (check-sat) (assert (= 1 "`
		evilBoundVar = `qty"\n(assert false)`
		evilBoundVal = `1) (check-sat) (`
		evilMandAttr = `attr) (assert false) (`
		evilMandVal  = `val") (check-sat) ("`
	)

	paragraph := dsl.Paragraph{
		Hash:      "inj-p0",
		StartLine: 1,
		EndLine:   1,
		Text:      "adversarial paragraph",
		Constraints: []dsl.Constraint{
			// Obligation with a malicious actor + action, gated on a malicious
			// When (variable + value). Exercises actLiteral/ensureBoolAct (act_*),
			// buildCondition/ensureVariable (v_*), and ensureSymConst (k_*).
			{
				ID:     "inj-p0:0",
				Kind:   dsl.KindObligation,
				Actor:  evilActor,
				Action: evilAction,
				When: &dsl.Condition{
					Variable: evilVar,
					Op:       dsl.OpEq,
					Value:    evilVarValue,
				},
			},
			// Prohibition on a DIFFERENT malicious act (note the distinct action),
			// so a real act_* Bool is asserted with negative polarity and the
			// signedAct `(not …)` emission path is exercised — WITHOUT creating a
			// genuine obligation/prohibition contradiction on one act. Keeping the
			// document SATISFIABLE is what lets the live UNSAT check below isolate an
			// injected `(assert false)` (which would force a SPURIOUS UNSAT) from a
			// real modal clash.
			{
				ID:     "inj-p0:1",
				Kind:   dsl.KindProhibition,
				Actor:  evilActor,
				Action: "purge\n(check-sat)\n;",
			},
			// Value-domain bound with a malicious var + value (exercises
			// ensureQuantity q_* and the deferred bound emission).
			{
				ID:   "inj-p0:2",
				Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{
					Var:   evilBoundVar,
					Op:    dsl.OpGe,
					Value: evilBoundVal,
				},
			},
			// Obligation carrying a malicious value mandate (exercises
			// ensureValueConst mval_* and ensureOutcome out_*).
			{
				ID:     "inj-p0:3",
				Kind:   dsl.KindObligation,
				Actor:  evilActor,
				Action: "decide",
				Mandate: &dsl.ValueMandate{
					Attribute: evilMandAttr,
					Value:     evilMandVal,
				},
			},
		},
	}

	// Assertion 1: no panic.
	script := lower.Lower([]dsl.Paragraph{paragraph})

	// The raw attacker substrings that must NEVER appear in executable position.
	// These are pieces UNIQUE to the injection payloads — the lowering's own
	// emission never produces any of them:
	//   - "assert false": the lowering only emits `(assert (! …))`,
	//     `(assert (=> …))`, `(assert (= …))`, `(assert (and …))`,
	//     `(assert (not …))`, `(assert (distinct …))` — never the bare token
	//     sequence `assert false`, so its presence proves an injected
	//     spurious-UNSAT payload reached executable position.
	//   - "(declare-fun x ": the literal symbol `x` the actor payload tries to
	//     declare; the lowering only declares synthetic hash names.
	//   - "evil)": the stray actor fragment with its unbalanced paren.
	//   - "v;comment": the raw When-variable fragment.
	//
	// `(check-sat)` is INTENTIONALLY NOT listed: the lowering legitimately emits
	// standalone `(check-sat)` statements (the unconditional and per-antecedent
	// blocks), so a bare-substring check cannot tell the attacker's injected one
	// apart from a real one. The injected check-sat is instead caught two ways:
	// (a) it is embedded inside the sanitized action/value payloads, so once
	// those collapse to hashes it cannot appear at all, and (b) the live z3
	// sub-assertion below confirms AllDecided — an injected (check-sat) that
	// survived would desync the per-block verdict stream and clear AllDecided.
	forbidden := []string{
		"assert false",
		"(declare-fun x ",
		"evil)",
		`v;comment`,
	}

	// A declared name (the symbol immediately after `declare-fun`) must be a
	// legal SMT-LIB simple symbol of the synthetic shape sanitizeName produces.
	declName := regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	declLine := regexp.MustCompile(`^\(declare-fun\s+(\S+)\s`)

	lines := strings.Split(script.Source, "\n")
	sawDeclare := false
	sawAssert := false
	for i, line := range lines {
		// Split at the FIRST `;`: everything before it is executable code, the
		// rest (if any) is comment text where raw bytes are expected and allowed.
		code := line
		if idx := strings.IndexByte(line, ';'); idx >= 0 {
			code = line[:idx]
		}

		// Assertion 2a: no forbidden raw substring in executable position.
		for _, bad := range forbidden {
			if strings.Contains(code, bad) {
				t.Fatalf("CRITICAL: raw attacker substring %q reached executable position on line %d:\n\t%q\n(code-before-comment: %q)", bad, i+1, line, code)
			}
		}

		trimmed := strings.TrimSpace(code)

		// Assertion 2b: every declare-fun declares only a sanitized identifier.
		if strings.HasPrefix(trimmed, "(declare-fun ") {
			sawDeclare = true
			m := declLine.FindStringSubmatch(trimmed)
			if m == nil {
				t.Fatalf("declare-fun line did not match expected shape on line %d: %q", i+1, line)
			}
			name := m[1]
			if !declName.MatchString(name) {
				t.Fatalf("CRITICAL: declare-fun declared a non-sanitized name %q on line %d: %q", name, i+1, line)
			}
		}

		if strings.HasPrefix(trimmed, "(assert ") {
			sawAssert = true
		}
	}

	if !sawDeclare {
		t.Fatal("expected at least one (declare-fun …) line; injection test must exercise declarations")
	}
	if !sawAssert {
		t.Fatal("expected at least one (assert …) line; injection test must exercise assertions")
	}

	// Assertion 3 (live): if z3 is present, the malicious script must parse and
	// decide cleanly. A successful injection of `(assert false)` would make the
	// unconditional block UNSAT (a spurious contradiction); an injected
	// `(check-sat)` would desync the block stream and break AllDecided. Skip when
	// z3 is absent.
	if !solve.Available() {
		t.Skip("z3 not available; skipping live solve sub-assertion")
	}
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if err != nil {
		t.Fatalf("CRITICAL: solve.Check returned an error on the sanitized injection script (possible z3 parse error from injected metachars): %v", err)
	}
	if res.Status == solve.StatusUnsat {
		t.Fatalf("CRITICAL: sanitized injection script solved UNSAT — an injected (assert false) may have taken effect. Status=%q core=%v", res.Status, res.UnsatCore)
	}
	if !res.AllDecided {
		t.Fatalf("CRITICAL: solve was not fully decided (injected (check-sat) may have desynced the block stream). Status=%q", res.Status)
	}
}
