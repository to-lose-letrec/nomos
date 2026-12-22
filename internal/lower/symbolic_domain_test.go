package lower

// Tests for the sort-aware value-domain single-valuedness check:
// two KindValueDomain
// bounds on the SAME canonical quantity asserting `==` two DISTINCT symbolic
// values (e.g. parity == odd vs parity == even) must now be UNSAT. Pre-fix the
// quantity was unconditionally declared Int and the symbolic value emitted as a
// raw free token, so nothing forced odd != even and the conjunction was SAT —
// a clean miss. The lowering now classifies a categorical quantity as Sym, routes the
// `==` value through the global mval_<hash> value-distinct channel, and
// accumulates it so finalize's `(distinct …)` axiom makes the clash UNSAT.
//
// IMPORTANT CONVENTION: every two-bound clash test gives the
// two constraints DISTINCT ids (ca / cb). A SHARED id triggers a separate
// (already-fixed-at-check-layer) label-collision bug that would confound this
// test at the raw lower.Lower level, so the unit-level lowering tests must
// avoid it to isolate the behaviour under test.
//
// All solver assertions reuse the package-local runZ3Status /
// runZ3UnconditionalCore helpers, which t.Skip when z3 is absent — so these are
// real gates where the solver exists and clean skips where it does not.

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// symDomainPair builds two KindValueDomain bounds on the SAME quantity name,
// each asserting `op value`, with DISTINCT constraint ids ca / cb (the
// label-collision-safe convention). The two paragraphs share nothing but the
// quantity, so the canonical-quantity fold is what makes them collide.
func symDomainPair(quant string, opA dsl.Op, valA string, opB dsl.Op, valB string) []dsl.Paragraph {
	return []dsl.Paragraph{
		{Hash: "pa", StartLine: 1, Constraints: []dsl.Constraint{
			{ID: "ca", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: quant, Op: opA, Value: valA}}}},
		{Hash: "pb", StartLine: 3, Constraints: []dsl.Constraint{
			{ID: "cb", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: quant, Op: opB, Value: valB}}}},
	}
}

// TestSymbolicDomainDistinctValuesIsUnsat is THE HEADLINE recall-conversion
// case: two value-domain `==` bounds on the SAME canonical quantity asserting
// DISTINCT symbolic values (parity == odd vs parity == even) must be UNSAT.
//
// PRE-FIX: SAT (clean miss) — the quantity was declared Int and odd / even were
// emitted as raw free Int tokens with nothing forcing odd != even.
// POST-FIX: UNSAT — the quantity is classified Sym, odd / even become distinct
// global mval_ constants accumulated under the quantity, and finalize's
// `(distinct …)` axiom makes the conjunction UNSAT. The contradiction lands in
// the unconditional check and names BOTH constraints in its core.
func TestSymbolicDomainDistinctValuesIsUnsat(t *testing.T) {
	s := Lower(symDomainPair("parity", dsl.OpEq, "odd", dsl.OpEq, "even"))

	// The categorical quantity is declared Sym (not Int), so the `==` values are
	// well-typed uninterpreted constants rather than ill-typed free Int tokens.
	if !strings.Contains(s.Source, "() Sym) ; quantity parity") {
		t.Errorf("categorical quantity must be declared Sym, not Int, in:\n%s", s.Source)
	}
	// Both distinct symbolic values must be globally distinct (the load-bearing
	// single-valuedness axiom over the quantity Sym var).
	if !strings.Contains(s.Source, "(distinct ") {
		t.Errorf("two distinct symbolic == values must produce a (distinct …) axiom in:\n%s", s.Source)
	}

	core := runZ3UnconditionalCore(t, s.Source)
	if !core.unsat {
		t.Fatalf("parity == odd ∧ parity == even must be UNSAT (was SAT pre-fix); got core %v for:\n%s", core.names, s.Source)
	}
	if !core.names["C_ca"] || !core.names["C_cb"] {
		t.Errorf("unsat core must name BOTH constraints; got %v in:\n%s", core.names, s.Source)
	}
}

// TestNumericDomainDistinctValuesIsUnsat is the REGRESSION GUARD for the numeric
// path (case 2): two `==` bounds with distinct INTEGER values on one quantity
// (== 5 vs == 7) stay UNSAT, exactly as before. The Int path is
// byte-identical to the legacy emission; this proves the symbolic path did not
// disturb it.
func TestNumericDomainDistinctValuesIsUnsat(t *testing.T) {
	s := Lower(symDomainPair("retry_count", dsl.OpEq, "5", dsl.OpEq, "7"))

	// A numeric quantity stays Int (one bound carries a numeric signal ⇒ Int).
	if !strings.Contains(s.Source, "() Int) ; quantity retry_count") {
		t.Errorf("numeric quantity must stay Int, in:\n%s", s.Source)
	}
	core := runZ3UnconditionalCore(t, s.Source)
	if !core.unsat {
		t.Fatalf("retry_count == 5 ∧ == 7 must be UNSAT (unchanged); got core %v for:\n%s", core.names, s.Source)
	}
	if !core.names["C_ca"] || !core.names["C_cb"] {
		t.Errorf("numeric clash core must name BOTH constraints; got %v in:\n%s", core.names, s.Source)
	}
}

// TestSymbolicDomainSameValueIsSat is the PRECISION control (case 3a): the SAME
// symbolic value on both sides (parity == odd vs parity == odd) must stay SAT.
// CanonicalizeValue folds the two to ONE mval_ constant, so only one constant
// accumulates under the quantity and the distinct-axiom's len<2 guard skips it —
// no false clash.
func TestSymbolicDomainSameValueIsSat(t *testing.T) {
	s := Lower(symDomainPair("parity", dsl.OpEq, "odd", dsl.OpEq, "odd"))

	// One value ⇒ no (distinct …) axiom over the quantity (len<2 skip).
	if strings.Contains(s.Source, "(distinct ") {
		t.Errorf("a single repeated value must NOT emit a (distinct …) axiom in:\n%s", s.Source)
	}
	if status := runZ3Status(t, s.Source); status != "sat" {
		t.Errorf("parity == odd ∧ parity == odd must stay SAT (no FP); got %q for:\n%s", status, s.Source)
	}
}

// TestSymbolicDomainDifferentQuantitiesIsSat is the PRECISION control (case 3b /
// REQUIRED CONTROL): two DIFFERENT canonical quantities, each with a
// symbolic `==`, must stay SAT — parity == odd on one quantity, phase == even on
// another. The two quantities key DISTINCT Sym vars, so neither value-distinct
// axiom can make them collide. A future over-reaching synonym fold that merged
// "parity" and "phase" would fail THIS control and name the precision contract.
func TestSymbolicDomainDifferentQuantitiesIsSat(t *testing.T) {
	// Guard the assumption: the two quantities must NOT canonical-fold together,
	// or the control is vacuous.
	if dsl.CanonicalizeQuantity("parity") == dsl.CanonicalizeQuantity("phase") {
		t.Skip("parity and phase canonicalize together; quantity synonym lexicon changed")
	}
	paras := []dsl.Paragraph{
		{Hash: "pa", StartLine: 1, Constraints: []dsl.Constraint{
			{ID: "ca", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "parity", Op: dsl.OpEq, Value: "odd"}}}},
		{Hash: "pb", StartLine: 3, Constraints: []dsl.Constraint{
			{ID: "cb", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "phase", Op: dsl.OpEq, Value: "even"}}}},
	}
	s := Lower(paras)
	if got := strings.Count(s.Source, "declare-fun q_"); got != 2 {
		t.Errorf("different quantities must key to 2 distinct quantity vars; got %d in:\n%s", got, s.Source)
	}
	if status := runZ3Status(t, s.Source); status != "sat" {
		t.Errorf("symbolic == on DIFFERENT quantities must stay SAT (0-FP); got %q for:\n%s", status, s.Source)
	}
}

// TestRatioQuantityStaysIntNoSpuriousClash is the CLASSIFICATION boundary (case
// 4a): a ratio quantity that carries BOTH an explicit-arithmetic ceiling
// (default <= 3/4·Max) AND a bare assignment (default == Max) must stay Int (the
// ceiling is the numeric signal) and behave as before — no spurious clash from
// the symbolic path and no spurious miss. The bare `Max` rides along as a ratio
// denominator reference, not a categorical value.
func TestRatioQuantityStaysIntNoSpuriousClash(t *testing.T) {
	paras := []dsl.Paragraph{
		{Hash: "pa", StartLine: 1, Constraints: []dsl.Constraint{
			{ID: "ca", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "default", Op: dsl.OpLe, Value: "3/4·Max"}}}},
		{Hash: "pb", StartLine: 3, Constraints: []dsl.Constraint{
			{ID: "cb", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "default", Op: dsl.OpEq, Value: "Max"}}}},
	}
	s := Lower(paras)
	// The ratio quantity must be Int (the explicit n/d·Max ceiling is the
	// numeric signal); it must NOT be classified Sym by the bare "Max" token.
	if !strings.Contains(s.Source, "() Int) ; quantity default") {
		t.Errorf("ratio quantity must stay Int (ceiling is the numeric signal), in:\n%s", s.Source)
	}
	if strings.Contains(s.Source, "() Sym) ; quantity default") {
		t.Errorf("ratio quantity must NOT be mis-classified Sym, in:\n%s", s.Source)
	}
	// No spurious unconditional clash: default <= 3/4·Max ∧ default == Max are not
	// contradictory at the single-var level (the ratio probe is where that
	// question lives), so the unconditional check stays SAT.
	core := runZ3UnconditionalCore(t, s.Source)
	if core.unsat {
		t.Errorf("ratio quantity must not produce a spurious unconditional clash; got core %v in:\n%s", core.names, s.Source)
	}
}

// TestMixedNumericAndSymbolicQuantityIsWellTyped is the CLASSIFICATION boundary
// AND a STANDING GUARD for a CONFIRMED BUG.
//
// By design, a quantity carrying BOTH a numeric `==` (level == 5)
// and a symbolic `==` (level == odd) is classified Sym, the numeric bound
// SKIPPED with a diagnostic, and the symbolic value left live — so the emitted
// SMT cannot be ill-typed. The solve must
// return a status WITHOUT error (no ill-typed SMT).
//
// SHIPPED behavior (a hard gate): classifyDomainQuantity folds CONJUNCTIVELY —
// a quantity is Int iff EVERY bound is numeric-compatible (a bare integer, or a
// bare `Max` denominator riding alongside an explicit `n/d·Max` ratio), else Sym.
// So a genuinely-mixed numeric+categorical quantity (`level == 5` AND
// `level == odd`) classifies Sym: emitDomainBounds routes `odd` through an mval_
// value constant and SKIPS the numeric `5` with a diagnostic (the Int domainBound
// arm is additionally guarded by isIntArmEncodable). No bare `(= q_level odd)`
// against an Int sort is ever emitted — the well-typedness invariant holds, so
// the mixed quantity loses at most the numeric channel (recall), never errors.
func TestMixedNumericAndSymbolicQuantityIsWellTyped(t *testing.T) {
	paras := []dsl.Paragraph{
		{Hash: "pa", StartLine: 1, Constraints: []dsl.Constraint{
			{ID: "ca", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "level", Op: dsl.OpEq, Value: "5"}}}},
		{Hash: "pb", StartLine: 3, Constraints: []dsl.Constraint{
			{ID: "cb", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "level", Op: dsl.OpEq, Value: "odd"}}}},
	}
	s := Lower(paras)
	// The well-typedness invariant: NO ill-typed predicate that pins the Int
	// quantity directly to an uninterpreted token. Either the quantity is Sym (so
	// the value is an mval_ constant) or the symbolic bound is skipped — never a
	// bare `(= q_level odd)`. This is the assertion that will gate the fix.
	if !runZ3WellTyped(t, s.Source) {
		t.Errorf("mixed numeric+symbolic quantity must emit well-typed SMT (no z3 error); got an error for:\n%s", s.Source)
	}
}

// runZ3WellTyped reports whether z3 processed the script WITHOUT emitting an
// `(error …)` diagnostic OTHER than the benign post-sat "unsat core is not
// available" nit (which lower emits unconditionally on a SAT unconditional
// check). A genuine type error — e.g. `unknown constant odd` from `(= q_Int
// odd)` — makes this return false. Skips when z3 is absent.
func runZ3WellTyped(t *testing.T, source string) bool {
	t.Helper()
	path, err := exec.LookPath("z3")
	if err != nil {
		t.Skip("z3 not available")
	}
	cmd := exec.Command(path, "-smt2", "-in")
	cmd.Stdin = strings.NewReader(source + "\n(exit)\n")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	_ = cmd.Run()
	for _, raw := range strings.Split(out.String(), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "(error ") && !strings.Contains(line, "unsat core is not available") {
			return false
		}
	}
	return true
}

// TestSymbolicDomainOrderingOpIsSkipped is case 5: a non-`==` op on a symbolic
// value (parity < odd) must NOT error and must NOT spuriously go unsat. Ordering
// over an uninterpreted Sym sort is undefined, so the lowering SKIPS the bound with
// a diagnostic and emits a vacuous `true` body that never enters a core. To make
// the quantity categorical (so the Sym branch is exercised), the sibling bound
// is a symbolic `==`.
func TestSymbolicDomainOrderingOpIsSkipped(t *testing.T) {
	s := Lower(symDomainPair("parity", dsl.OpLt, "odd", dsl.OpEq, "even"))

	// The ordering bound must be skipped with a diagnostic — no `(< q_ mval_)`
	// emitted (which would be ill-typed over Sym).
	if !strings.Contains(s.Source, "skipping ordering bound on symbolic quantity") {
		t.Errorf("ordering op on a symbolic quantity must be skipped with a diagnostic, in:\n%s", s.Source)
	}
	// One side dropped to a vacuous `true`; only the `== even` bound is live, so
	// there is no second value to collide with — the script must be SAT, never a
	// spurious UNSAT from a junk ordering predicate.
	if status := runZ3Status(t, s.Source); status != "sat" {
		t.Errorf("ordering-on-Sym (skipped) must not produce a spurious UNSAT; got %q for:\n%s", status, s.Source)
	}
}

// TestDNSTTLSignedUnsignedSurfacesContradiction is the END-TO-END motivating
// case (case 7), reproduced at the lowering level to keep it DETERMINISTIC (a
// full check.Check would require a non-deterministic LLM lift).
//
// MOTIVATING REAL FIXTURE: testdata/real/dns-ttl-signed-unsigned-natural.md —
// RFC 1035 describes the DNS TTL field as BOTH "a 32 bit signed integer" and "a
// 32 bit unsigned integer". A faithful lift of that fixture yields two
// value-domain bounds on the SAME TTL quantity with `== signed` and
// `== unsigned` (distinct symbolic domain values). This mirrors that lift
// exactly (distinct ids ca / cb, shared "ttl" quantity) and confirms the
// natural-arm MISS now CONVERTS to a CATCH: the contradiction surfaces UNSAT
// with both constraints in the core. Pre-fix this was a clean miss (the two
// symbolic values were raw Int tokens with nothing forcing signed != unsigned).
func TestDNSTTLSignedUnsignedSurfacesContradiction(t *testing.T) {
	s := Lower(symDomainPair("ttl", dsl.OpEq, "signed", dsl.OpEq, "unsigned"))

	core := runZ3UnconditionalCore(t, s.Source)
	if !core.unsat {
		t.Fatalf("dns-ttl signed-vs-unsigned must now be UNSAT (was a natural-arm miss); got core %v for:\n%s", core.names, s.Source)
	}
	if !core.names["C_ca"] || !core.names["C_cb"] {
		t.Errorf("dns-ttl contradiction core must name BOTH constraints; got %v in:\n%s", core.names, s.Source)
	}
}
