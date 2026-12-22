// Package lower compiles a set of dsl.Paragraphs into an SMT-LIB v2 script
// targeting Z3's QF_UFLIA fragment (quantifier-free linear integer arithmetic
// with uninterpreted functions, extended with Booleans).
//
// Encoding choices:
//
//   - Each Constraint becomes one named assertion `(! body :named C_<id>)`,
//     wrapped in an implication when the constraint has an antecedent.
//   - Each unique antecedent **Variable** is declared as `Int` (when its
//     values parse as integers) or as a fresh uninterpreted sort `Sym`
//     (when the values are symbolic strings). Each Condition lowers to a
//     real SMT predicate over that variable — `(= v lit)`, `(< v lit)`,
//     `(>= v lit)`, etc. — rather than to an opaque Bool sentinel. This
//     is what makes the solver reason about mutual exclusion: `x > 30`
//     and `x ≤ 30` are recognised as incompatible automatically.
//   - The script ends with one unconditional `(check-sat)` followed by one
//     `(push) (assert <antecedent>) (check-sat) (get-unsat-core) (pop)`
//     block per unique antecedent expression. Each block is preceded by
//     a `(echo "<<CHECK:label>>")` so the solve package can split the
//     stdout stream into per-check results. The unconditional check
//     catches contradictions between unconditional constraints; the
//     per-antecedent checks catch conditional contradictions reachable
//     under that antecedent.
//   - Multi-antecedent contradictions — a conflict reachable only when two
//     DIFFERENT antecedents A and B both hold (`if A → must X` plus
//     `if B → must not X`, contradictory only under A∧B) — are caught by
//     `emitAntecedentPairBlocks`. The unconditional and single-antecedent
//     checks miss these because each evaluates one antecedent in isolation.
//     Rather than a full antecedent cross-product, candidate pairs are pruned
//     to conditional obligation/prohibition constraints that already share an
//     act Bool, force OPPOSITE truth-values on it, and gate on DIFFERENT
//     antecedents (A != B); the conflict is then established structurally and
//     only the reachability of A∧B remains open. Each candidate emits one
//     `(push) … (check-sat) (pop)` PROBE block that asserts A and B rebuilt
//     over FRESH, probe-local variables (plus a Sym distinctness axiom). The
//     probe reports a contradiction when it is SAT (A∧B is reachable) and
//     NOTHING when it is UNSAT (the antecedents are mutually exclusive, e.g.
//     state == open ∧ state == closed, so the rules never co-apply). The
//     probe-SAT gate is what keeps mutually-exclusive antecedents from
//     false-positiving. See emitAntecedentPairBlocks / writePairProbe.
//
// The script declares each (actor, action) pair as a Bool exactly once,
// and each timed-action variable as an Int exactly once. Timing-bound
// assertions are emitted as separate named assertions named
// "<constraintID>:timing" so contradictory deadlines surface in the unsat
// core under the originating constraint.
//
// The lower package does not call Z3; it returns the script as a string.
// The solve package drives Z3 with it.
package lower

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// Script bundles the SMT-LIB v2 source with the name-to-constraint mapping
// needed to interpret an unsat core.
type Script struct {
	Source string
	// ConstraintByName maps SMT-LIB named-assertion identifiers back to the
	// dsl.Constraint they encode. Used by defect.classifyContradictions.
	ConstraintByName map[string]dsl.Constraint
	// Antecedents is the ordered list of unique antecedent expressions
	// (in SMT-LIB form) that the script emits per-antecedent push/pop
	// blocks for. Each entry is matched to a CheckLabel in the solve
	// output by the same string.
	Antecedents []AntecedentRef
	// ExpectedDecisions is the manifest: the EXACT number of (check-sat)
	// blocks this script emits, equal by construction to the number of
	// labeled (echo "<<CHECK:...>>") sentinels. It counts the unconditional
	// check, each per-antecedent push/pop block, each multi-antecedent pair
	// probe, and each value-domain ratio probe.
	//
	// It exists ONLY for the repair engine's solve-soundness reconciliation:
	// solve.Result.AllDecided is set by comparing this expected count against
	// the verdicts actually observed in z3's output (plus a clean exit and
	// definitive verdicts). Detection ignores this field entirely — it does
	// NOT influence the emitted SMT, the Status fold, the probe folding, or
	// CoreBlocks.
	ExpectedDecisions int
}

// AntecedentRef pairs the original dsl.Condition with the SMT-LIB
// predicate expression the lowering emitted for it. The solve package
// uses .Label to correlate per-check outputs back to specific antecedents
// when needed; defect uses the Condition for grouping and explanation.
type AntecedentRef struct {
	Label      string
	Expression string
	Condition  dsl.Condition
}

// CheckLabelUnconditional is the label emitted before the unconditional
// check-sat block. solve.Check looks for it to demarcate the unconditional
// segment from per-antecedent segments.
const CheckLabelUnconditional = "unconditional"

// CheckLabelPairPrefix tags a multi-antecedent pair PROBE block. The full
// label is `pair|<C:id1>|<C:id2>`: the prefix followed by the two CONFLICTING
// constraint-assertion names (as produced by constraintName), pipe-delimited.
//
// Unlike every other check block, a pair-probe block reports a contradiction
// when it is SAT, not UNSAT (see emitAntecedentPairBlocks). The block tests
// only whether the two antecedents A and B can hold AT THE SAME TIME; the fact
// that the two named constraints conflict on their shared act is already
// established structurally before the block is emitted. SAT ⇒ the conflicting
// world is reachable ⇒ a genuine contradiction; UNSAT ⇒ A and B are mutually
// exclusive (e.g. state == open ∧ state == closed) ⇒ NOT a contradiction.
// defect.classifyContradictions parses the label to recover the two
// constraint IDs it must cite — see PairLabel / ParsePairLabel.
const CheckLabelPairPrefix = "pair"

// pairLabelSep separates the prefix and the two constraint names inside a pair
// block's label. Pipe is not produced by constraintName (which emits only
// [A-Za-z0-9_]), so it is an unambiguous delimiter.
const pairLabelSep = "|"

// CheckLabelDomainPrefix tags a value-domain RATIO collision probe block.
// The full label is `domain|<C:ceiling>|<C:assign>`: the ceiling
// constraint expresses "this quantity must be ≤ a fraction of another quantity"
// and the assignment constraint pins the two quantities equal. The probe asserts
// the integer-cleared ratio, the assignment, and the reachable-range guard over
// the shared quantity Ints, then check-sat — UNSAT means the assignment provably
// violates the ceiling somewhere in the reachable range (a contradiction). Its
// verdict is recorded out-of-band (solve.DomainProbes) and never alters the
// overall Status; defect reports iff the probe is UNSAT.
const CheckLabelDomainPrefix = "domain"

// DomainLabel builds the <<CHECK>> label for a value-domain ratio probe from the
// ceiling and assignment constraint-assertion names.
func DomainLabel(ceilingName, assignName string) string {
	return CheckLabelDomainPrefix + pairLabelSep + ceilingName + pairLabelSep + assignName
}

// ParseDomainLabel splits a value-domain ratio-probe label back into the ceiling
// and assignment constraint names. ok is false when the label is not a domain
// label or is malformed.
func ParseDomainLabel(label string) (ceilingName, assignName string, ok bool) {
	parts := strings.Split(label, pairLabelSep)
	if len(parts) != 3 || parts[0] != CheckLabelDomainPrefix {
		return "", "", false
	}
	if parts[1] == "" || parts[2] == "" {
		return "", "", false
	}
	return parts[1], parts[2], true
}

// CheckLabelMandatePrefix tags a value-distinctness mandate collision PROBE
// block. The full label is `mandate|<C:m1>|<C:m2>|<n>` where n is
// "1" or "2": a two-check shape (like the pair probe). Check 1 (n==1)
// tests A∧B reachability (the two triggers jointly satisfiable, rebuilt over
// fresh probe-local vars plus a PROBE-LOCAL trigger-distinct axiom); Check 2
// (n==2) pins the GLOBAL outcome var to BOTH value constants (out==V1 ∧ out==V2)
// — expect UNSAT under the GLOBAL value-distinct axiom when V1 and V2 are
// distinct categorical values for one single-valued outcome.
//
// Reporting is: contradiction iff Check 1 SAT AND Check 2 UNSAT.
// Check 1 UNSAT means the triggers are mutually exclusive (the clash is
// unreachable) — NOT a contradiction. solve pairs the two sub-checks by their
// shared <C:m1>|<C:m2> key into one solve.MandateProbe.
//
// The prefix `mandate` shares no strings.HasPrefix ambiguity with `pair`,
// `perm`, or `domain` (the other CheckLabel* prefixes) — none is a prefix of
// another.
const CheckLabelMandatePrefix = "mandate"

// MandateLabel builds the <<CHECK>> label for one sub-check of a value-
// distinctness mandate collision probe: check is 1 (reachability) or 2
// (value-clash). The two constraint names are ordered by the caller.
func MandateLabel(name1, name2 string, check int) string {
	return CheckLabelMandatePrefix + pairLabelSep + name1 + pairLabelSep + name2 + pairLabelSep + strconv.Itoa(check)
}

// ParseMandateLabel splits a mandate-probe sub-check label back into the two
// mandate constraint names and the sub-check number (1 or 2). ok is false when
// the label is not a mandate label or is malformed.
func ParseMandateLabel(label string) (name1, name2 string, check int, ok bool) {
	parts := strings.Split(label, pairLabelSep)
	if len(parts) != 4 || parts[0] != CheckLabelMandatePrefix {
		return "", "", 0, false
	}
	if parts[1] == "" || parts[2] == "" {
		return "", "", 0, false
	}
	n, err := strconv.Atoi(parts[3])
	if err != nil || (n != 1 && n != 2) {
		return "", "", 0, false
	}
	return parts[1], parts[2], n, true
}

// PairLabel builds the <<CHECK>> label for a multi-antecedent pair block from
// the two conflicting constraint-assertion names.
func PairLabel(name1, name2 string) string {
	return CheckLabelPairPrefix + pairLabelSep + name1 + pairLabelSep + name2
}

// ParsePairLabel splits a pair-block label back into its two constraint
// names. ok is false when the label is not a pair label or is malformed.
func ParsePairLabel(label string) (name1, name2 string, ok bool) {
	parts := strings.Split(label, pairLabelSep)
	if len(parts) != 3 || parts[0] != CheckLabelPairPrefix {
		return "", "", false
	}
	if parts[1] == "" || parts[2] == "" {
		return "", "", false
	}
	return parts[1], parts[2], true
}

// Lower compiles paragraphs into an SMT-LIB v2 script.
func Lower(paragraphs []dsl.Paragraph) Script {
	state := newLoweringState()
	for _, p := range paragraphs {
		for _, c := range p.Constraints {
			state.addConstraint(c)
		}
	}
	return state.finalize()
}

// SatProbeLabel is the single check-block label SatProbe emits. solve.Check
// observes exactly one labeled block, so the probe script is AllDecided iff z3
// exits cleanly with one definitive sat/unsat verdict.
const SatProbeLabel = "sat_probe"

// SatProbe builds a Script that asks ONE question: is the flat condition `cond`
// SATISFIABLE within the full document `paragraphs`? It lowers every paragraph's
// constraints exactly as Lower does (so every co-resident hard assertion and
// guarded implication is present), then appends a single unconditional
// `(assert <cond>)` and ONE labeled `(check-sat)`. The condition is rendered by
// the SAME buildCondition the When path uses, over the SAME `v_<var>` namespace,
// so it interacts with the document's conditional rules — a `cond` that is
// globally satisfiable in isolation can still be UNSAT here when a co-resident
// constraint forces its negation (e.g. a domain/equality fact pins the variable).
//
// It exists for the scope_antecedent repair's POSITIVE SATISFIABILITY GATE:
// before offering to scope an
// unconditional rule to `¬C`, the repair must prove `¬C` is locally satisfiable
// in the candidate document, or the scoped rule is DEAD (vacuously true, never
// fires) — a neuter the verify gate (D-gone/no-new) cannot detect. The probe is
// the only block, so its single verdict is the answer; solve.Check reports it as
// Status with AllDecided set, exactly like any other script.
func SatProbe(paragraphs []dsl.Paragraph, cond dsl.Condition) Script {
	state := newLoweringState()
	for _, p := range paragraphs {
		for _, c := range p.Constraints {
			state.addConstraint(c)
		}
	}

	// Render the probed condition over the shared variable namespace. This may
	// declare the variable/Sym constant if no co-resident constraint referenced
	// it; that is harmless (an unconstrained var is trivially assignable).
	condExpr := state.buildCondition(cond)

	var tail strings.Builder
	fmt.Fprintf(&tail, "(echo \"<<CHECK:%s>>\")\n", smtEscapeLabel(SatProbeLabel))
	fmt.Fprintf(&tail, "(assert %s)\n", condExpr)
	tail.WriteString("(check-sat)\n")
	state.expectedDecisions++

	return Script{
		Source:            state.header.String() + state.body.String() + tail.String(),
		ConstraintByName:  state.constraintByName,
		ExpectedDecisions: state.expectedDecisions,
	}
}

type loweringState struct {
	header strings.Builder
	body   strings.Builder

	// Declaration tracking — emit each declaration exactly once.
	declaredVar      map[string]string // variable display name → SMT name
	declaredVarSort  map[string]string // variable display name → "Int" or "Sym"
	declaredSymSort  bool              // whether the Sym sort has been declared
	declaredSymConst map[string]string // symbolic literal → SMT constant name
	declaredBoolAct  map[string]bool
	declaredIntTime  map[string]bool
	declaredQuantity map[string]bool   // canonicalized-quantity vars, declared once each
	domainQtySort    map[string]string // canonical quantity → "Int" or "Sym" (whole-slice verdict, memoized)
	declaredProbeVar map[string]bool   // fresh probe-local vars declared within the current pair probe

	// permSeq numbers the free permission-witness Bools (perm_<seq>) declared one
	// per KindPermission constraint, so each permission gets its own witness.
	permSeq int

	constraintByName map[string]dsl.Constraint

	// Unique antecedent tracking for the per-antecedent push/pop blocks.
	antecedentsBySig map[string]int // signature → index into antecedents
	antecedents      []AntecedentRef

	// Signed-act tracking for the multi-antecedent pair blocks. One entry
	// per CONDITIONAL obligation/prohibition constraint (those that lower to
	// a signed act literal). emitAntecedentPairBlocks pairs entries that
	// share an act Bool with OPPOSITE asserted sense and DIFFERENT
	// antecedents into combined push/pop blocks.
	signedActs []signedActRef

	// Value-domain constraints, in encounter order, recorded so
	// emitDomainProbeBlocks can find ratio-shaped pairs that share a
	// canonicalized quantity (the cleared-ratio probe). The
	// single-var clash is already caught by the unconditional check; this
	// slice serves the two-variable ratio probe only.
	domainConstraints []dsl.Constraint

	// Value-distinctness mandate tracking. One entry per obligation
	// carrying a Mandate, recorded so emitMandateProbeBlocks can pair two
	// mandates on the SAME outcome var with DIFFERENT value constants.
	mandateRefs []mandateRef

	// declaredOutcome maps a canonical (actor|attribute) outcome key to its
	// GLOBAL Sym outcome var `out_<hash>`, declared once. The outcome var is
	// shared across BOTH sub-checks of a pair and NEVER rebuilt probe-local.
	declaredOutcome map[string]string

	// declaredValueConst maps a canonical value surface to its GLOBAL Sym value
	// constant `mval_<hash>`, declared once. Value constants are NEVER rebuilt
	// probe-local.
	declaredValueConst map[string]string

	// valueConstsByOutcome accumulates, per outcome var, the SET of GLOBAL value
	// constants mandated on it (insertion-ordered, deduped). finalize emits one
	// GLOBAL `(distinct …)` axiom per outcome with >=2 distinct value constants
	// — the load-bearing value-distinct axiom. This is
	// SEPARATE from the probe-local trigger-distinct axiom; the two are never
	// combined.
	valueConstsByOutcome map[string][]string
	valueConstsSeen      map[string]bool // dedupe key "<outcomeVar>\x00<valueConst>"
	valueOutcomeOrder    []string        // outcome vars in first-seen order, for deterministic axiom emission

	// expectedDecisions counts the (check-sat) blocks emitted into the tail,
	// incremented once per labeled block at the exact emission site so it stays
	// equal to the number of (echo "<<CHECK:...>>") sentinels by construction.
	// Copied into Script.ExpectedDecisions by finalize. ADDITIVE — it does not
	// affect the emitted SMT.
	expectedDecisions int
}

// signedActRef records one conditional obligation/prohibition constraint's
// contribution to the act-literal layer, for multi-antecedent pairing.
//
//   - actName is the canonicalized act Bool (the antonym/synonym-folded
//     representative; obligation("accept") and prohibition("deny") share it).
//   - assertedTrue is the truth-value the constraint forces on that bare Bool:
//     obligation forces `positive`, prohibition forces `!positive`. Two
//     constraints CONFLICT on the act iff their assertedTrue values differ.
//   - condExpr / condSig describe the antecedent the constraint is gated on.
//   - id is the owning constraint ID; constraintName(id) is the named
//     assertion already emitted into the body, which the pair block reuses
//     (it does not re-emit the constraint body).
//   - permitted marks a KindPermission entry. A permission asserts NOTHING in
//     the main body (its act lives behind the free witness Bool witnessName, see
//     ensurePermWitness). It is recorded here for ONE reason: so the
//     obligation×prohibition pair probe can EXCLUDE it (emitAntecedentPairBlocks
//     skips permitted entries — a permission has no main-body act-clash to probe).
//     The permission-vs-prohibition collision class was REVERSED (certified
//     clean: a permission is a liberty never violated by a co-applicable
//     prohibition), so there
//     is no longer any probe that PAIRS a permission with a partner.
//   - witnessName / isProhibition / isObligation are retained on the struct (set
//     by the track* methods) but are no longer read by any probe, since the
//     permission collision probe that consumed them was removed in the reversal.
type signedActRef struct {
	actName      string
	assertedTrue bool
	condSig      string
	cond         dsl.Condition
	// conds carries the per-atom conditions of a CONJUNCTIVE antecedent
	// (dsl.Constraint.WhenAll). It is empty for every single-When ref (the
	// single condition lives in cond). When non-empty, the probe layer rebuilds
	// the guard as the conjunction (and atom1 atom2 …) over fresh probe-local
	// vars — each atom through buildProbeCondition, so every atom's variable is
	// a first-class shared probe var that collides with a sibling constraint's
	// condition on the same variable. condSig is then whenAllSig
	// (order-independent), and cond is left zero (probeGuard reads conds when it
	// is non-empty and ignores cond). The forward-only contract holds: a WhenAll
	// constraint never registers a contrapositive ref (NormalizeOnlyIf drops
	// only_if on len(WhenAll)>1), so no derived ref ever carries
	// conds.
	conds         []dsl.Condition
	id            string
	permitted     bool
	isProhibition bool
	isObligation  bool
	witnessName   string
}

// mandateRef records one obligation's value-distinctness mandate contribution
// for the pairing pass. Two refs on the SAME outcomeVar with
// DIFFERENT valueConst, under jointly-reachable triggers, contradict.
//
//   - outcomeVar is the GLOBAL Sym var `out_<hash>` keyed on the canonical
//     (actor|attribute) outcome — shared by every mandate on that outcome.
//   - valueConst is the GLOBAL Sym constant `mval_<hash>` for the mandated value
//     (keyed on the canonical value surface, so separator-variant codes share
//     one constant and distinct codes get distinct constants).
//   - when/conds/condSig describe the optional trigger the mandate is gated on:
//     when for a single-condition antecedent, conds for a conjunctive one
//     (when_all, every atom must hold). At most one of the two is set. With
//     neither set the mandate is UNCONDITIONAL: its Check1 has no
//     antecedent and is SAT-by-construction — two
//     unconditional different-value mandates on one outcome ARE a contradiction.
//   - id is the owning constraint ID; constraintName(id) is the named assertion
//     for the dummy obligation body, reused by the probe (it does not re-emit a
//     body).
type mandateRef struct {
	outcomeVar string
	valueConst string
	when       *dsl.Condition
	conds      []dsl.Condition
	condSig    string
	id         string
}

func newLoweringState() *loweringState {
	s := &loweringState{
		declaredVar:      make(map[string]string),
		declaredVarSort:  make(map[string]string),
		declaredSymConst: make(map[string]string),
		declaredBoolAct:  make(map[string]bool),
		declaredIntTime:  make(map[string]bool),
		declaredQuantity: make(map[string]bool),
		domainQtySort:    make(map[string]string),
		declaredProbeVar: make(map[string]bool),
		constraintByName: make(map[string]dsl.Constraint),
		antecedentsBySig: make(map[string]int),

		declaredOutcome:      make(map[string]string),
		declaredValueConst:   make(map[string]string),
		valueConstsByOutcome: make(map[string][]string),
		valueConstsSeen:      make(map[string]bool),
	}
	s.header.WriteString("(set-option :produce-unsat-cores true)\n")
	s.header.WriteString("(set-logic QF_UFLIA)\n")
	return s
}

// addConstraint appends a single Constraint to the script. It also emits
// any declarations that constraint requires (action sorts, variable sorts,
// time sorts) if they have not been emitted already.
func (s *loweringState) addConstraint(c dsl.Constraint) {
	// Drop a stray only_if tag the lift may have placed on a non-conditional or
	// non-{obligation,prohibition} constraint BEFORE any contrapositive can be
	// derived from it (design resolution 4). The contrapositive registration
	// below reads c.OnlyIf, so this normalization is the load-bearing guard.
	c = c.NormalizeOnlyIf()

	// Drop a stray mandate the lift may have placed on a non-obligation BEFORE
	// trackMandate (below) can register a value-distinctness ref from it.
	// A value mandate is meaningful ONLY on an obligation; this
	// normalization is the load-bearing guard so a mandate mis-tagged onto a
	// permission/prohibition/timing/mutex/domain cannot manufacture a false clash.
	c = c.NormalizeMandate()

	// Fold WhenAll to its canonical form BEFORE OnlyIf is consumed below: a
	// 1-element WhenAll collapses back into When (so the single-condition path
	// and goldens stay byte-identical) and only a genuine multi-atom conjunction
	// (len(WhenAll) > 1) survives. NormalizeOnlyIf (above) has already dropped
	// only_if on such a conjunction, so the contrapositive
	// registration below never fires for a WhenAll constraint. Running
	// NormalizeWhenAll here (not relying on the caller) keeps addConstraint
	// self-normalizing, matching NormalizeOnlyIf/NormalizeMandate above.
	c = c.NormalizeWhenAll()

	condExpr := ""
	switch {
	case c.When != nil:
		condExpr = s.buildCondition(*c.When)
		s.trackAntecedent(*c.When, condExpr)
	case len(c.WhenAll) > 0:
		// Conjunctive antecedent: lower to the conjunction of the per-atom
		// condition expressions, reusing buildCondition/ensureVariable per atom
		// so EACH atom's variable is a first-class SHARED SMT variable
		// — e.g. an atom `object_cache_control != no_store` is the SAME
		// v_<hash> a sibling prohibition's `object_cache_control == no_store`
		// uses, so z3 sees them as mutually exclusive. The conjunction is NEVER
		// lowered as one fresh opaque Bool (that would hide the atoms from the solver). Each atom is
		// tracked as an antecedent so it participates in the free-witness model
		// exactly as a single condition does.
		atomExprs := make([]string, len(c.WhenAll))
		for i, atom := range c.WhenAll {
			expr := s.buildCondition(atom)
			atomExprs[i] = expr
			s.trackAntecedent(atom, expr)
		}
		condExpr = "(and " + strings.Join(atomExprs, " ") + ")"
		// Register the conjunction ITSELF as a per-antecedent check block (keyed
		// by the order-independent whenAllSig). The per-atom blocks above probe
		// each atom alone — that does NOT catch a SAME-conjunction clash, e.g.
		// `obligation act | (A ∧ B)` vs `prohibition ¬act | (A ∧ B)`: under A
		// alone the obligation's `(and A B)` guard does not fire, so neither atom
		// block goes UNSAT, and the multi-antecedent pair pass skips the pair
		// (identical whenAllSig). Asserting the full conjunction here makes the
		// genuinely-contradictory conjunctive pair go UNSAT under its own block —
		// the single-When analogue is the per-When push block.
		s.trackConjunctionAntecedent(c.WhenAll, condExpr)
	}

	// ANTONYM SIGN-FOLD BOUNDARY: only obligation and prohibition fold the
	// antonym sign (via actLiteral + signedAct). mutual_exclusion and timing are
	// keyed through ensureBoolAct (so their Bool still COLLIDES with an antonym
	// pole's representative) but are emitted exactly as before — the disjunction
	// body of a mutex and the temporal bounds of a timing have no obligation/
	// prohibition "sense" to flip, and folding a sign into them is deferred.
	switch c.Kind {
	case dsl.KindObligation:
		actName, positive := s.actLiteral(c.Actor, c.Action)
		// obligation asserts the Bool TRUE iff the action is the positive pole.
		s.emitNamedAssert(c.ID, wrapWithCondition(condExpr, signedAct(actName, positive)))
		s.constraintByName[constraintName(c.ID)] = c
		s.trackSignedAct(actName, positive, condExpr, c)
		// only-if: an obligation "X only if C" is NECESSITY (C ⟹ X is necessary),
		// so it ALSO carries the contrapositive ¬C ⟹ ¬X. Register a second signed
		// act on the SAME Bool with the op-flipped antecedent and the INVERTED
		// sense (design resolutions 1-3). No extra body is emitted — the
		// contrapositive is a pure pair-probe registration.
		s.trackContrapositiveAct(actName, positive, c)
		if c.Timing != nil {
			s.applyTiming(c.ID, c.Actor, c.Action, *c.Timing, condExpr, c)
		}
		// Value-distinctness: an obligation carrying a Mandate also registers a
		// mandate ref. NormalizeMandate (above) guarantees a Mandate
		// reaches here only on an obligation. The mandate is a SEPARATE assertion
		// layer from the act literal: the act (if any) is the verb; the (actor,
		// attribute) outcome + value is what collides.
		if c.Mandate != nil {
			s.trackMandate(c)
		}
	case dsl.KindProhibition:
		actName, positive := s.actLiteral(c.Actor, c.Action)
		// prohibition flips obligation's sense: it asserts the Bool TRUE iff the
		// action is the NEGATIVE pole (so prohibition(accept) ≡ obligation(deny)).
		s.emitNamedAssert(c.ID, wrapWithCondition(condExpr, signedAct(actName, !positive)))
		s.constraintByName[constraintName(c.ID)] = c
		s.trackSignedAct(actName, !positive, condExpr, c)
		// only-if is now OBLIGATION-ONLY: NormalizeOnlyIf (run in addConstraint)
		// drops only_if on a prohibition, so c.OnlyIf is always false here and this
		// call is INERT (trackContrapositiveAct no-ops on !OnlyIf). It is retained
		// as a defensive no-op. The prohibition contrapositive was removed because
		// "MUST NOT X only if C" has no sound forcing reading (¬C licenses at most
		// MAY-X, a permission that yields, never MUST-X); the forcing form
		// manufactured false positives on real prose (RFC 7232 §3 whole-doc).
		s.trackContrapositiveAct(actName, !positive, c)
	case dsl.KindPermission:
		// A permission constrains NOTHING on its own: the actor
		// MAY perform Action but is not required to. So the main body asserts no
		// act literal. Instead the act is gated behind a fresh, free witness Bool
		// perm_<seq>: `(=> perm (signed D positive))`. perm is never asserted true
		// in the main body, so the implication is trivially satisfiable (perm =
		// false) and the witness can never enter an unsat core — permission alone
		// stays SAT. The antonym sign folds into the recorded sense exactly as for
		// obligation/prohibition (actLiteral applies ResolveAntonym); it does NOT
		// flip the emission. The collision with prohibition is proven later in the
		// probe layer, which activates this witness; here we only declare it,
		// emit the guarded implication, and record the act with the permission flag
		// so the permission pair probe can pair it.
		actName, positive := s.actLiteral(c.Actor, c.Action)
		witness := s.ensurePermWitness()
		s.emitNamedAssert(c.ID, wrapWithCondition("", fmt.Sprintf("(=> %s %s)", witness, signedAct(actName, positive))))
		s.constraintByName[constraintName(c.ID)] = c
		s.trackPermissionAct(actName, positive, witness, condExpr, c)
	case dsl.KindTiming:
		actName := s.ensureBoolAct(c.Actor, c.Action)
		s.emitNamedAssert(c.ID, wrapWithCondition(condExpr, actName))
		s.constraintByName[constraintName(c.ID)] = c
		if c.Timing != nil {
			s.applyTiming(c.ID, c.Actor, c.Action, *c.Timing, condExpr, c)
		}
	case dsl.KindMutualExclusion:
		actName := s.ensureBoolAct(c.Actor, c.Action)
		var disjuncts []string
		for _, ex := range c.Excludes {
			disjuncts = append(disjuncts, s.ensureBoolAct(c.Actor, ex))
		}
		body := fmt.Sprintf("(not (and %s (or %s)))", actName, strings.Join(disjuncts, " "))
		s.emitNamedAssert(c.ID, wrapWithCondition(condExpr, body))
		s.constraintByName[constraintName(c.ID)] = c
	case dsl.KindValueDomain:
		// A value-domain constraint asserts a bound on a named numeric quantity.
		// Its body lives in c.Bound (NOT c.When): a domain claim is a global fact
		// about the quantity's legal range, not an antecedent-gated rule. The
		// bound is therefore the assertion ITSELF and is emitted UNCONDITIONALLY —
		// there is no wrapWithCondition on this path (the dedicated-field
		// separation makes "never accidentally conditional-wrapped" structural).
		//
		// Two bounds that canonicalize to the SAME quantity Int and are jointly
		// unsatisfiable over Int (e.g. q >= 1 ∧ q <= 0) land in the existing
		// unconditional (check-sat) and surface in its unsat core under both
		// originating constraint names — no new probe (the ratio probe is separate).
		if c.Bound == nil {
			fmt.Fprintf(&s.body, "; skipping constraint %s: KindValueDomain with nil Bound\n", c.ID)
			break
		}
		// The named bound assertion is NOT emitted here. Its sort verdict depends on
		// ALL bounds on the same canonical quantity (a later bound may be symbolic
		// while this one is numeric, or vice versa), so the whole encounter slice
		// must be complete before classification. Emission is therefore DEFERRED to
		// emitDomainBounds (run from finalize), mirroring how the mandate channel
		// defers its colliding assertion to the global distinct axiom in finalize.
		// We KEEP the constraintByName registration (so :named round-trip / unsat-core
		// defect attribution is unchanged) and the domainConstraints append (which the
		// classification pre-pass AND the ratio probe both read).
		s.constraintByName[constraintName(c.ID)] = c
		s.domainConstraints = append(s.domainConstraints, c)
	default:
		fmt.Fprintf(&s.body, "; skipping constraint %s: unknown kind %q\n", c.ID, c.Kind)
	}
}

// applyTiming adds bound assertions for a (actor, action) pair. Named
// after the owning constraint so contradictory deadlines appear in the
// unsat core under the originating constraint.
func (s *loweringState) applyTiming(constraintID, actor, action string, t dsl.Timing, condExpr string, c dsl.Constraint) {
	timeName := s.ensureIntTime(actor, action)
	var bounds []string
	if t.MinSec != nil {
		bounds = append(bounds, fmt.Sprintf("(>= %s %d)", timeName, *t.MinSec))
	}
	if t.MaxSec != nil {
		bounds = append(bounds, fmt.Sprintf("(<= %s %d)", timeName, *t.MaxSec))
	}
	if len(bounds) == 0 {
		return
	}
	var body string
	if len(bounds) == 1 {
		body = bounds[0]
	} else {
		body = "(and " + strings.Join(bounds, " ") + ")"
	}
	timingName := constraintID + ":timing"
	s.emitNamedAssert(timingName, wrapWithCondition(condExpr, body))
	s.constraintByName[constraintName(timingName)] = c
}

// buildCondition returns the SMT-LIB predicate expression for a single
// Condition. Side effects: declares the variable (and Sym sort if
// needed) the first time it is encountered. The expression is suitable
// to drop into an implication antecedent without further wrapping.
func (s *loweringState) buildCondition(cond dsl.Condition) string {
	varSMT, sort := s.ensureVariable(cond.Variable, cond.Value)

	var lit string
	switch sort {
	case "Int":
		if _, err := strconv.Atoi(cond.Value); err != nil {
			// Type mismatch (variable was first seen with a numeric
			// value, but a later condition supplies a non-numeric).
			// Emit a comment and a constant `false` predicate so the
			// implication degrades to a vacuously-true assertion.
			fmt.Fprintf(&s.body, "; type-mismatch on %s: %q is not Int\n", cond.Variable, cond.Value)
			return "false"
		}
		lit = cond.Value
	case "Sym":
		lit = s.ensureSymConst(cond.Value)
	}

	switch cond.Op {
	case dsl.OpEq:
		return fmt.Sprintf("(= %s %s)", varSMT, lit)
	case dsl.OpNe:
		return fmt.Sprintf("(not (= %s %s))", varSMT, lit)
	case dsl.OpLt:
		return fmt.Sprintf("(< %s %s)", varSMT, lit)
	case dsl.OpLe:
		return fmt.Sprintf("(<= %s %s)", varSMT, lit)
	case dsl.OpGt:
		return fmt.Sprintf("(> %s %s)", varSMT, lit)
	case dsl.OpGe:
		return fmt.Sprintf("(>= %s %s)", varSMT, lit)
	default:
		fmt.Fprintf(&s.body, "; unknown op %q for condition on %s\n", cond.Op, cond.Variable)
		return "false"
	}
}

// negateOp returns the comparison operator whose predicate is the logical
// NEGATION of op's over a single (var, value) pair: ==↔!=, <↔>=, <=↔>, >↔<=,
// >=↔<. It is the load-bearing primitive of the only-if contrapositive
// (design resolution 1): the probe rebuilds its antecedent from the structured
// ref.cond via buildProbeCondition, so the contrapositive's guard must be an
// OP-FLIPPED dsl.Condition, NOT a "(not condExpr)" string. The variable and
// value are unchanged by the flip — so the Int/Sym sort decision is identical
// on the forward and contrapositive refs — and `(not (= v k))` over a Sym var
// is exactly what OpNe already emits, so the flip stays within the well-formed
// probe fragment and never depends on the Sym distinctness axiom for soundness
// of the negation itself. An unrecognised op is returned unchanged; the caller
// (the contrapositive registration) only ever passes a Condition whose Op came
// through the dsl Op enum.
//
// The truth table now lives in dsl.NegateOp (shared with the scope_antecedent
// repair, which negates the conditional side's When); this wrapper delegates so
// the two can never diverge. A lower-side test asserts negateOp == dsl.NegateOp
// across every Op.
func negateOp(op dsl.Op) dsl.Op {
	return dsl.NegateOp(op)
}

// ensureVariable declares (once) a variable of the appropriate sort
// (`Int` for numeric, `Sym` for symbolic) and returns its SMT name and
// the sort string. The sort is inferred from the first value seen for
// the variable; subsequent values that disagree are caught in
// buildCondition.
func (s *loweringState) ensureVariable(varName, sample string) (string, string) {
	if existing, ok := s.declaredVar[varName]; ok {
		return existing, s.declaredVarSort[varName]
	}
	smtName := "v_" + shortHash(varName)
	sort := "Sym"
	if _, err := strconv.Atoi(sample); err == nil {
		sort = "Int"
	}
	if sort == "Sym" && !s.declaredSymSort {
		s.header.WriteString("(declare-sort Sym 0)\n")
		s.declaredSymSort = true
	}
	fmt.Fprintf(&s.header, "(declare-fun %s () %s) ; %s\n", smtName, sort, sanitizeComment(varName))
	s.declaredVar[varName] = smtName
	s.declaredVarSort[varName] = sort
	return smtName, sort
}

// ensureSymConst declares (once) a constant of sort Sym for each unique
// symbolic literal encountered in conditions. Returns the SMT name.
func (s *loweringState) ensureSymConst(literal string) string {
	if existing, ok := s.declaredSymConst[literal]; ok {
		return existing
	}
	if !s.declaredSymSort {
		s.header.WriteString("(declare-sort Sym 0)\n")
		s.declaredSymSort = true
	}
	smtName := "k_" + shortHash(literal)
	fmt.Fprintf(&s.header, "(declare-fun %s () Sym) ; literal %q\n", smtName, literal)
	s.declaredSymConst[literal] = smtName
	return smtName
}

// trackAntecedent records the (signature, expression) pair if new,
// preserving insertion order via the antecedents slice.
func (s *loweringState) trackAntecedent(cond dsl.Condition, expr string) {
	sig := conditionSig(cond)
	if _, ok := s.antecedentsBySig[sig]; ok {
		return
	}
	idx := len(s.antecedents)
	s.antecedents = append(s.antecedents, AntecedentRef{
		Label:      sig,
		Expression: expr,
		Condition:  cond,
	})
	s.antecedentsBySig[sig] = idx
}

// trackConjunctionAntecedent records a CONJUNCTIVE antecedent (WhenAll) as a
// single per-antecedent check block whose Expression is the full `(and …)`
// guard, keyed by the order-independent whenAllSig so [A,B] and [B,A] dedupe to
// one block. The AntecedentRef.Condition is left ZERO: a
// conjunction has no single (Variable, Op, Value) representation, and the
// contradiction classifier reads the block's unsat core names — not the
// Condition — so the zero value is inert. The per-atom trackAntecedent calls
// remain the variable-sharing channel; this block is the same-conjunction-clash
// channel (the single-When per-push block analogue). No-op on an empty slice.
func (s *loweringState) trackConjunctionAntecedent(conds []dsl.Condition, expr string) {
	sig := whenAllSig(conds)
	if sig == "" {
		return
	}
	if _, ok := s.antecedentsBySig[sig]; ok {
		return
	}
	idx := len(s.antecedents)
	s.antecedents = append(s.antecedents, AntecedentRef{
		Label:      sig,
		Expression: expr,
	})
	s.antecedentsBySig[sig] = idx
}

// trackSignedAct records a conditional obligation/prohibition's act-literal
// contribution for the multi-antecedent pairing pass. Unconditional
// constraints (condExpr == "") are skipped: their collision is already caught
// by the unconditional check, and the multi-antecedent block exists only to
// form the conjunction of two DIFFERENT antecedents.
func (s *loweringState) trackSignedAct(actName string, assertedTrue bool, condExpr string, c dsl.Constraint) {
	// A conditional constraint carries EITHER a single When OR a multi-atom
	// WhenAll (NormalizeWhenAll, run in addConstraint, makes them mutually
	// exclusive and folds a 1-element WhenAll into When). An unconditional
	// constraint (neither set, condExpr == "") is skipped exactly as before:
	// its collision is caught by the unconditional check, and the
	// multi-antecedent block only forms conjunctions of DIFFERENT antecedents.
	if condExpr == "" || (c.When == nil && len(c.WhenAll) == 0) {
		return
	}
	// WhenAll path: the ref is guarded by the full conjoined condExpr (already
	// built by the caller) and keyed by the order-independent whenAllSig, with
	// the per-atom conditions carried in conds so the probe layer rebuilds the
	// AND over fresh shared probe vars. cond is left zero — probeGuard reads
	// conds when non-empty.
	if c.When == nil {
		s.signedActs = append(s.signedActs, signedActRef{
			actName:       actName,
			assertedTrue:  assertedTrue,
			condSig:       whenAllSig(c.WhenAll),
			conds:         append([]dsl.Condition(nil), c.WhenAll...),
			id:            c.ID,
			isProhibition: c.Kind == dsl.KindProhibition,
			isObligation:  c.Kind == dsl.KindObligation,
		})
		return
	}
	s.signedActs = append(s.signedActs, signedActRef{
		actName:      actName,
		assertedTrue: assertedTrue,
		condSig:      conditionSig(*c.When),
		cond:         *c.When,
		id:           c.ID,
		// Kind discriminators retained on the ref but no longer read by any probe
		// (the permission collision probe that consumed them was removed in the
		// reversal).
		isProhibition: c.Kind == dsl.KindProhibition,
		isObligation:  c.Kind == dsl.KindObligation,
	})
}

// trackContrapositiveAct registers the DERIVED contrapositive signed-act ref for
// an only-if obligation/prohibition: given the constraint's FORWARD sense on the
// shared Bool (forwardAsserted, the truth-value the forward ref forces under C),
// it records a SECOND ref that forces the INVERTED sense (¬act) under the
// OP-FLIPPED antecedent ¬C. emitAntecedentPairBlocks then pairs this ref with an
// OPPOSING constraint on the same Bool under a DIFFERENT antecedent and probes
// the clash — no new probe machinery, no new defect kind.
//
// It is a no-op unless c is a normalized only-if conditional (NormalizeOnlyIf
// has already run in addConstraint, so OnlyIf here implies When!=nil and
// Kind ∈ {obligation, prohibition}); the explicit guard keeps the method safe
// to call unconditionally from both modal branches.
//
// Three resolutions are load-bearing here:
//   - The condition is the OP-FLIPPED dsl.Condition (negateOp), NOT a
//     "(not condExpr)" string: buildProbeCondition rebuilds the probe antecedent
//     from cond, so the flip is the only correct negation (resolution 1).
//   - assertedTrue is INVERTED relative to the forward ref (resolution 1).
//   - isProhibition is FALSE *and* isObligation is FALSE on the contrapositive
//     ref (resolution 3). These Kind discriminators are retained on the struct
//     but no longer read by any probe (the permission collision probe that
//     consumed them was removed in the reversal).
func (s *loweringState) trackContrapositiveAct(actName string, forwardAsserted bool, c dsl.Constraint) {
	if !c.OnlyIf || c.When == nil {
		return
	}
	negCond := dsl.Condition{
		Variable: c.When.Variable,
		Op:       negateOp(c.When.Op),
		Value:    c.When.Value,
	}
	s.signedActs = append(s.signedActs, signedActRef{
		actName:      actName,
		assertedTrue: !forwardAsserted,
		condSig:      conditionSig(negCond),
		cond:         negCond,
		id:           c.ID,
		// NOT a literal prohibition OR obligation — see resolution 3. Both Kind
		// discriminators stay false on the derived contrapositive ref; they are no
		// longer read by any probe (the permission collision probe was removed).
		isProhibition: false,
		isObligation:  false,
	})
}

// trackPermissionAct records a KindPermission constraint's act-literal
// contribution with the permitted flag set. Its sole live consumer is now
// emitAntecedentPairBlocks, which EXCLUDES permitted entries from the
// obligation×prohibition pair probe (a permission asserts nothing in the main
// body, so it has no act-clash to probe). The permission-vs-prohibition
// collision probe that used to PAIR these entries was removed in the reversal
// (a permission is a liberty never violated by a co-applicable prohibition); assertedTrue and witnessName
// are retained on the ref but no longer read.
//
// Unlike trackSignedAct, an UNCONDITIONAL permission is still recorded here so
// the pair-probe exclusion applies to it too. condExpr == "" records a
// nil-antecedent entry rather than being skipped.
func (s *loweringState) trackPermissionAct(actName string, assertedTrue bool, witness, condExpr string, c dsl.Constraint) {
	ref := signedActRef{
		actName:      actName,
		assertedTrue: assertedTrue,
		id:           c.ID,
		permitted:    true,
		witnessName:  witness,
	}
	if condExpr != "" && c.When != nil {
		ref.condSig = conditionSig(*c.When)
		ref.cond = *c.When
	}
	s.signedActs = append(s.signedActs, ref)
}

// ensureBoolAct declares (once) a Bool representing whether (actor, action)
// occurs, and returns its SMT name.
//
// BOTH components of the `actor|action` collision key are canonicalized, all
// stages PURE and model-free:
//
//  0. dsl.CanonicalizeActor folds the ACTOR's SEPARATOR/CASE surface style
//     (snake_case '_', camelCase boundaries -> spaces; lowercased; whitespace
//     collapsed), so two constraints differing ONLY by actor surface
//     ("the_server" vs "the server") key the SAME Bool. It applies NO
//     stop-word/synonym/antonym fold — those are verb-specific and unsound for
//     an actor name (see CanonicalizeActor).
//  1. dsl.CanonicalizeAction folds stop-word/article and synonym variants of
//     the same act ("deny the request" vs "deny request", "reject request" vs
//     "deny request") onto one surface (the synonym fold).
//  2. dsl.ResolveAntonym folds a TRUE-BINARY antonym pair onto its
//     representative surface (the antonym sign-fold), so "accept request" and "deny request"
//     — opposite outcomes of one binary decision over the same object — key the
//     SAME Bool. The SIGN ResolveAntonym returns is consumed by actLiteral, not
//     here; this method only needs the shared name.
//
// Only the collision key is canonicalized — the declared-Bool comment, the
// stored Constraint, and all human-facing output still cite the verbatim actor
// and action prose (the action-fold contract: the unsat-core cites verbatim).
func (s *loweringState) ensureBoolAct(actor, action string) string {
	rep, _ := dsl.ResolveAntonym(dsl.CanonicalizeAction(action))
	key := dsl.CanonicalizeActor(actor) + "|" + rep
	name := "act_" + shortHash(key)
	if !s.declaredBoolAct[name] {
		fmt.Fprintf(&s.header, "(declare-fun %s () Bool) ; %s::%s\n", name, sanitizeComment(actor), sanitizeComment(action))
		s.declaredBoolAct[name] = true
	}
	return name
}

// ensurePermWitness declares a fresh, free witness Bool perm_<seq> (one per
// KindPermission constraint) and returns its SMT name. The witness gates a
// permission's act literal via `(=> perm D)`; it is declared but NEVER asserted
// true in the main body, so the act stays inert (permission alone constrains
// nothing). A later collision probe activates the witness to prove a
// permission-vs-prohibition clash. Each permission gets its OWN witness so two
// permissions never share a gate.
func (s *loweringState) ensurePermWitness() string {
	name := fmt.Sprintf("perm_%d", s.permSeq)
	s.permSeq++
	fmt.Fprintf(&s.header, "(declare-fun %s () Bool) ; permission witness\n", name)
	return name
}

// actLiteral returns the SMT Bool name for (actor, action) together with the
// SIGN of the action under the antonym fold: positive == true means the action
// is the positive pole (or a verb with no antonym), positive == false means it
// is the negative pole that folds onto the representative's NEGATION.
//
// Callers fold the sign into emission via the XOR rule (see addConstraint):
//
//	signed(name, want) = name        if want
//	                   = "(not name)" otherwise
//
//	obligation  emits signed(name,  positive)
//	prohibition emits signed(name, !positive)   // prohibition flips the sense
//
// This is what makes obligation("accept request")+obligation("deny request")
// lower to ¬D ∧ D (UNSAT) while prohibition("accept request")+
// obligation("deny request") lowers to D ∧ D (SAT, both demand the deny
// decision). The name and sign are derived from the SAME two-stage canonical
// surface ensureBoolAct keys on, so they stay in lockstep.
func (s *loweringState) actLiteral(actor, action string) (smtName string, positive bool) {
	_, positive = dsl.ResolveAntonym(dsl.CanonicalizeAction(action))
	return s.ensureBoolAct(actor, action), positive
}

// signedAct renders an act Bool with the requested polarity: the bare name when
// want is true, its negation otherwise.
func signedAct(name string, want bool) string {
	if want {
		return name
	}
	return "(not " + name + ")"
}

// ensureIntTime declares (once) an Int representing the time (in seconds)
// at which (actor, action) occurs, and returns its SMT name.
//
// The collision key applies dsl.CanonicalizeAction in LOCKSTEP with
// ensureBoolAct's first canonicalization stage: stop-word/article and
// spec-synonym variants of the same timed act ("respond within" vs
// "respond to the within") fold onto one Int var, so a timing-flavor
// contradiction with action-surface variance now COLLIDES instead of
// keying to distinct Int vars (which silently dropped the contradiction).
//
// It DELIBERATELY does NOT apply dsl.ResolveAntonym (the antonym
// sign-fold). Antonym resolution exists to manufacture a proposition and
// its negation from opposite poles of a binary decision (accept ≡ ¬deny);
// a timing BOUND has no obligation/prohibition polarity to flip — its
// content is a numeric deadline (>= / <=), not a signed Bool — so there is
// nothing for a sign to act on. Folding antonym poles onto one Int here
// would conflate the deadlines of two genuinely different acts. The
// antonym fold is therefore out of scope for timing by design.
//
// AUDIT INVARIANT: only the collision key is canonicalized — the
// declared-var comment below, the stored dsl.Constraint, and all
// human-facing output still cite the verbatim action prose.
func (s *loweringState) ensureIntTime(actor, action string) string {
	key := actor + "|" + dsl.CanonicalizeAction(action)
	name := "t_" + shortHash(key)
	if !s.declaredIntTime[name] {
		fmt.Fprintf(&s.header, "(declare-fun %s () Int) ; time of %s::%s\n", name, sanitizeComment(actor), sanitizeComment(action))
		s.declaredIntTime[name] = true
	}
	return name
}

// The collision key applies dsl.CanonicalizeQuantity — the value-domain analogue
// of the action fold ensureBoolAct/ensureIntTime apply (the synonym fold on the QUANTITY
// axis): stop-word/article strip plus a tiny hand-audited synonym fold, so
// "serialNumber", "serial number", and "serial" name ONE Int. This is the
// load-bearing cross-paragraph join: two domain claims about the same quantity
// usually live in different paragraphs and collide only if their Var
// canonicalizes to one Int.
//
// It DELIBERATELY does NOT apply dsl.ResolveAntonym (the antonym sign-fold).
// A quantity has no obligation/prohibition polarity — its content is a numeric
// bound (>= / <=) or a categorical value, not a signed Bool — so there is nothing
// for a sign to act on (mirrors ensureIntTime's documented exclusion). Folding
// antonym poles here would conflate two genuinely different quantities.
//
// AUDIT INVARIANT: only the collision key is canonicalized — the declared-var
// comment below, the stored dsl.Constraint, and all human-facing output still
// cite the verbatim quantity prose.
//
// ensureQuantity declares (once) the quantity var `q_<hash>` keyed on the
// canonical quantity and returns its SMT name. The sort is now an explicit
// caller decision: "Int" for numeric quantities (every domain bound parses as an
// integer; this is the byte-identical legacy path and the ratio probe's only
// path) or "Sym" for categorical quantities whose `==` values are uninterpreted
// constants. declaredQuantity dedupes the declaration, so the FIRST sort wins; a
// quantity is only ever requested with one sort because the domain path threads a
// single whole-slice verdict (classifyDomainQuantity) and the ratio probe is
// Int-only by construction.
func (s *loweringState) ensureQuantity(quantity, sort string) string {
	name := "q_" + shortHash(dsl.CanonicalizeQuantity(quantity))
	if !s.declaredQuantity[name] {
		if sort == "Sym" {
			s.ensureSymSort()
		}
		fmt.Fprintf(&s.header, "(declare-fun %s () %s) ; quantity %s\n", name, sort, sanitizeComment(quantity))
		s.declaredQuantity[name] = true
	}
	return name
}

// classifyDomainQuantity returns the sort verdict ("Int" or "Sym") for a
// canonical domain quantity, folded over EVERY bound recorded on it in
// s.domainConstraints. The verdict is "Int" iff EVERY bound on the quantity is
// numeric-compatible (see below); otherwise "Sym". The verdict is memoized in
// domainQtySort. Pure over the recorded slice.
//
// CONJUNCTIVE fold: a quantity is Int only when ALL of its
// bounds can be soundly encoded over the Int sort. A single non-numeric bound
// forces Sym. This is the fix for the genuinely-MIXED case (`level == 5` AND
// `level == odd`): under the prior disjunctive fold (Int as soon as ANY bound
// carried a numeric signal) the quantity classified Int, and domainBound's Int
// arm emitted the symbolic value VERBATIM — `(= q_level odd)` against an Int sort,
// which z3 rejects as `unknown constant odd` (ILL-TYPED). The mixed
// case is committed to Sym (numeric bound skipped with a diagnostic), so it can never be
// ill-typed and at most loses the numeric channel (recall), never errors.
//
// Numeric-compatible per bound:
//   - a bare integer literal (`5`) — always numeric.
//   - an EXPLICIT arithmetic ratio (`3/4·Max`, `1·Max`; a value carrying `·`/`*`/`/`
//     that parseRatioValue accepts) — hasNumericDomainSignal true.
//   - a BARE ratio-reference token (`Max`: no operator, not an integer, accepted by
//     parseRatioValue as a 1/1·var reference) — numeric ONLY when the quantity ALSO
//     carries an explicit-arithmetic ratio bound. This is the ratio-rider: a genuine
//     ratio quantity (`default ≤ 3/4·Max` AND `default == Max`) keeps the bare `Max`
//     denominator on the Int sort so writeDomainProbe's integer arithmetic stays
//     well-typed. A bare token is syntactically indistinguishable from a categorical
//     token (`odd`), so it counts as numeric ONLY in the presence of that explicit
//     arithmetic — otherwise a purely-categorical quantity (`parity == odd`/`== even`)
//     would be mis-sorted Int and re-open the ill-typed `(= q odd)` gap.
//
// So the mixed quantity (`5` + `odd`): `5` is numeric, `odd` is a bare token with
// NO explicit-arithmetic rider on the quantity ⇒ not numeric ⇒ NOT every ⇒ Sym.
// The ratio quantity (`3/4·Max` + `Max`): both numeric (the bare `Max` rides the
// explicit `3/4·Max`) ⇒ every ⇒ Int. Pure numeric (`5` + `7`) ⇒ Int. Pure
// categorical (`odd` + `even`) ⇒ Sym.
func (s *loweringState) classifyDomainQuantity(canonQ string) string {
	if v, ok := s.domainQtySort[canonQ]; ok {
		return v
	}
	// First pass: does the quantity carry any EXPLICIT-arithmetic ratio bound? That
	// signal is what licenses a bare ratio-reference token (`Max`) to count as
	// numeric (the ratio-rider); without it, a bare token is treated as categorical.
	hasExplicitRatio := false
	for _, c := range s.domainConstraints {
		if c.Bound == nil || dsl.CanonicalizeQuantity(c.Bound.Var) != canonQ {
			continue
		}
		if strings.ContainsAny(c.Bound.Value, "·*/") {
			if _, ok := parseRatioValue(c.Bound.Value); ok {
				hasExplicitRatio = true
				break
			}
		}
	}
	// Second pass: Int iff EVERY bound on the quantity is numeric-compatible.
	verdict := "Int"
	for _, c := range s.domainConstraints {
		if c.Bound == nil || dsl.CanonicalizeQuantity(c.Bound.Var) != canonQ {
			continue
		}
		if !isNumericCompatibleBound(c.Bound.Value, hasExplicitRatio) {
			verdict = "Sym"
			break
		}
	}
	s.domainQtySort[canonQ] = verdict
	return verdict
}

// isNumericCompatibleBound reports whether a single domain-bound value can be
// soundly encoded on the Int sort. A bare integer or an explicit-arithmetic ratio
// always can. A bare ratio-reference token (`Max`) can only when the SAME quantity
// also carries an explicit-arithmetic ratio bound (hasExplicitRatio) — the rider
// rule that keeps a ratio denominator Int without mis-sorting a categorical token
// (`odd`) on a quantity that has no arithmetic at all. See classifyDomainQuantity.
func isNumericCompatibleBound(value string, hasExplicitRatio bool) bool {
	if hasNumericDomainSignal(value) {
		return true // bare integer or explicit-arithmetic ratio
	}
	// A bare token (no `·*/`, not an integer) is numeric-compatible only as a
	// ratio-reference riding alongside an explicit-arithmetic ratio on the quantity.
	if !hasExplicitRatio {
		return false
	}
	_, ok := parseRatioValue(value)
	return ok
}

// hasNumericDomainSignal reports whether a domain-bound value is a POSITIVE
// numeric signal for sort classification: a bare integer literal, or an EXPLICIT
// arithmetic ratio of another quantity (one carrying `·`, `*`, or `/` that
// parseRatioValue accepts — e.g. `3/4·Max`, `1·Max`). A bare token with no
// arithmetic operator (`Max`, `odd`) is NOT a numeric signal: parseRatioValue
// accepts it as a 1/1·var reference, but on its own it cannot distinguish a ratio
// denominator from a categorical value, so it must not force an Int verdict. (A
// bare denominator like `Max` still rides along as Int because the SAME quantity
// also carries the explicit `n/d·Max` ceiling — that ceiling is the signal.)
func hasNumericDomainSignal(value string) bool {
	if _, err := strconv.Atoi(value); err == nil {
		return true
	}
	if !strings.ContainsAny(value, "·*/") {
		return false // a bare token is not, by itself, a numeric signal
	}
	_, ok := parseRatioValue(value)
	return ok
}

// ensureOutcome declares (once) the GLOBAL Sym var `out_<hash>` representing a
// single-valued outcome attribute, keyed on the canonical (actor|attribute)
// pair, and returns its SMT name. The outcome var is shared by every
// mandate on that outcome and is NEVER rebuilt probe-local: it exists only to be pinned `==V1`/`==V2` in a probe's Check2,
// and a single global var is what makes `out==V1 ∧ out==V2 ∧ distinct` UNSAT
// for-the-right-reason.
//
// The key applies dsl.CanonicalizeActor to the actor and dsl.CanonicalizeAttribute
// to the attribute — BOTH the separator/case-only CanonicalizeActor contract (NO
// synonym/stop-word fold; resolutions 2-3) — so two paragraphs about
// "the alert" of one actor collide on ONE outcome var while two genuinely
// different attributes key DISTINCT vars (the precision guard). The actor is
// keyed verbatim as passed; callers default a blank actor upstream
// (canon.NormalizeActors) exactly as ensureBoolAct relies on.
func (s *loweringState) ensureOutcome(actor, attribute string) string {
	key := dsl.CanonicalizeActor(actor) + "|" + dsl.CanonicalizeAttribute(attribute)
	if existing, ok := s.declaredOutcome[key]; ok {
		return existing
	}
	s.ensureSymSort()
	name := "out_" + shortHash(key)
	fmt.Fprintf(&s.header, "(declare-fun %s () Sym) ; outcome %s::%s\n", name, sanitizeComment(actor), sanitizeComment(attribute))
	s.declaredOutcome[key] = name
	return name
}

// ensureValueConst declares (once) the GLOBAL Sym constant `mval_<hash>` for a
// mandated categorical value, keyed on the canonical value surface
// (dsl.CanonicalizeValue — the separator/case-only contract), and returns its
// SMT name. Value constants are NEVER rebuilt probe-local: they are referenced ONLY inside mandate Check2 blocks, so a
// single global constant per distinct value is sound. The `mval_` prefix is
// distinct from `out_` so the two never collide.
//
// Keying through CanonicalizeValue means separator-variant codes
// ("illegal_parameter" ≡ "illegal-parameter") share ONE constant while distinct
// codes ("illegal_parameter" ≠ "unsupported_extension") get distinct constants —
// and the "different value" filter in emitMandateProbeBlocks runs the SAME
// canon, so filter and keying always agree.
func (s *loweringState) ensureValueConst(value string) string {
	canon := dsl.CanonicalizeValue(value)
	if existing, ok := s.declaredValueConst[canon]; ok {
		return existing
	}
	s.ensureSymSort()
	name := "mval_" + shortHash(canon)
	fmt.Fprintf(&s.header, "(declare-fun %s () Sym) ; value %s\n", name, sanitizeComment(value))
	s.declaredValueConst[canon] = name
	return name
}

// trackMandate registers an obligation's value-distinctness mandate.
// It declares the GLOBAL outcome var and GLOBAL value constant (once each),
// records the (outcomeVar, valueConst) pair under the outcome for finalize's
// GLOBAL value-distinct axiom, and appends a mandateRef for the pairing pass.
// NormalizeMandate guarantees c is an obligation with a non-nil Mandate.
func (s *loweringState) trackMandate(c dsl.Constraint) {
	outcomeVar := s.ensureOutcome(c.Actor, c.Mandate.Attribute)
	valueConst := s.ensureValueConst(c.Mandate.Value)

	// Accumulate the value constant under its outcome (deduped) so finalize can
	// emit ONE global (distinct …) axiom per outcome with >=2 distinct values.
	seenKey := outcomeVar + "\x00" + valueConst
	if !s.valueConstsSeen[seenKey] {
		s.valueConstsSeen[seenKey] = true
		if _, ok := s.valueConstsByOutcome[outcomeVar]; !ok {
			s.valueOutcomeOrder = append(s.valueOutcomeOrder, outcomeVar)
		}
		s.valueConstsByOutcome[outcomeVar] = append(s.valueConstsByOutcome[outcomeVar], valueConst)
	}

	ref := mandateRef{
		outcomeVar: outcomeVar,
		valueConst: valueConst,
		id:         c.ID,
	}
	// The mandate is gated on the SAME antecedent as its obligation: a single
	// `when`, or the full `when_all` conjunction. Dropping the conjunction here
	// would treat a guarded mandate as unconditional and report two mandates
	// with disjoint guards as a clash.
	switch {
	case c.When != nil:
		ref.when = c.When
		ref.condSig = conditionSig(*c.When)
	case len(c.WhenAll) > 0:
		ref.conds = append([]dsl.Condition(nil), c.WhenAll...)
		ref.condSig = whenAllSig(c.WhenAll)
	}
	s.mandateRefs = append(s.mandateRefs, ref)
}

// emitDomainBounds renders the deferred value-domain bound assertions into the
// body, run ONCE from finalize BEFORE the global value-distinct axiom loop (so a
// symbolic `==`'s accumulated value constants are in place when that loop emits
// the `(distinct …)`). It iterates s.domainConstraints in encounter order, and by
// this point the slice is COMPLETE, so classifyDomainQuantity's whole-slice
// verdict per quantity is correct. The numeric path is byte-identical to the
// legacy in-addConstraint emission, only relocated.
func (s *loweringState) emitDomainBounds() {
	for _, c := range s.domainConstraints {
		if c.Bound == nil {
			continue
		}
		canonQ := dsl.CanonicalizeQuantity(c.Bound.Var)
		sort := s.classifyDomainQuantity(canonQ)
		// MIXED-quantity guard: a Sym-classified quantity is categorical,
		// so a numeric-valued bound on it CANNOT be soundly encoded (`(= q_Sym 5)` is
		// ill-typed — `5` would be a free Sym symbol — and the Int channel is gone).
		// Skip the numeric bound with a diagnostic. This only ever LOSES recall (the
		// numeric channel on a genuinely-mixed quantity, overwhelmingly a lift error);
		// it never invents a clash and never emits ill-typed SMT. The categorical
		// channel (the symbolic `==` values) stays live.
		if sort == "Sym" && hasNumericDomainSignal(c.Bound.Value) {
			fmt.Fprintf(&s.body, "; skipping numeric bound on Sym-classified quantity %s (value %s): mixed numeric+symbolic quantity, numeric channel abstained, constraint %s\n",
				s.ensureQuantity(c.Bound.Var, sort), sanitizeComment(c.Bound.Value), c.ID)
			s.emitNamedAssert(c.ID, "true")
			continue
		}
		q := s.ensureQuantity(c.Bound.Var, sort)
		body := s.domainBound(q, c.Bound.Op, c.Bound.Value, sort, c.ID)
		s.emitNamedAssert(c.ID, body)
	}
}

// domainBound renders a value-domain bound assertion body for the quantity.
//
//   - sort == "Int" — UNCHANGED legacy behaviour: `(<op> q lit)` with the literal
//     verbatim (a numeric bound is an Int literal). An unrecognised op degrades to
//     a vacuously-true `true` body, matching buildCondition.
//   - sort == "Sym" — the quantity is categorical. An `==`/`!=` value is routed
//     through ensureValueConst (the SAME global mval_<hash> channel the mandate
//     path uses); an `==` value is additionally accumulated under the quantity Sym
//     var so finalize's global `(distinct …)` axiom makes two distinct `==` values
//     on one quantity UNSAT — the single-valuedness enforcement. ORDERING ops
//     (`<`,`<=`,`>`,`>=`) are undefined over an uninterpreted Sym sort, so they are
//     SKIPPED with a diagnostic and return a vacuous `true` (never emit `(< sym
//     sym)`). All Sym degradations only ever LOSE recall, never invent a clash.
func (s *loweringState) domainBound(quantity string, op dsl.Op, value, sort, id string) string {
	if sort == "Sym" {
		switch op {
		case dsl.OpEq:
			vconst := s.ensureValueConst(value)
			s.accumulateDomainValue(quantity, vconst)
			return fmt.Sprintf("(= %s %s)", quantity, vconst)
		case dsl.OpNe:
			// A `!=` asserts a non-identity, not a single value, so it is NOT
			// accumulated under the quantity (only `==` feeds the distinct axiom);
			// the constant is still declared so the body is well-typed.
			vconst := s.ensureValueConst(value)
			return fmt.Sprintf("(not (= %s %s))", quantity, vconst)
		default:
			// Ordering over an uninterpreted Sym sort is meaningless. Skip with a
			// diagnostic and return a vacuous, inert `true` (an `(assert (! true …))`
			// is a no-op and never enters an unsat core). Soundness-preserving.
			fmt.Fprintf(&s.body, "; skipping ordering bound on symbolic quantity %s (%s): ordering undefined over Sym, constraint %s\n", quantity, op, id)
			return "true"
		}
	}

	// sort == "Int": legacy numeric path, byte-identical for genuine numeric values.
	//
	// DEFENSIVE guard: with the corrected
	// conjunctive classifyDomainQuantity fold a non-numeric categorical token (`odd`)
	// can NEVER reach the Int arm — such a quantity is classified Sym and its symbolic
	// bound routes through the value-distinct channel (or, for a mixed quantity, its
	// numeric bound is skipped upstream in emitDomainBounds). This guard is therefore
	// UNREACHABLE for categorical tokens; it exists only to guarantee the invariant
	// "NO ill-typed SMT for any mix" holds even if a future caller mis-routes a value.
	// A value that is neither a bare integer nor a parseable ratio-reference (`Max`,
	// `3/4·Max` — the legitimate Int ratio riders, preserved byte-for-byte) is skipped
	// with a diagnostic rather than emitted as a free Sym token against the Int sort.
	if !isIntArmEncodable(value) {
		fmt.Fprintf(&s.body, "; skipping non-numeric == value %s on Int-classified quantity %s (defensive: corrected fold makes this unreachable), constraint %s\n",
			sanitizeComment(value), quantity, id)
		return "true"
	}

	switch op {
	case dsl.OpEq:
		return fmt.Sprintf("(= %s %s)", quantity, value)
	case dsl.OpNe:
		return fmt.Sprintf("(not (= %s %s))", quantity, value)
	case dsl.OpLt:
		return fmt.Sprintf("(< %s %s)", quantity, value)
	case dsl.OpLe:
		return fmt.Sprintf("(<= %s %s)", quantity, value)
	case dsl.OpGt:
		return fmt.Sprintf("(> %s %s)", quantity, value)
	case dsl.OpGe:
		return fmt.Sprintf("(>= %s %s)", quantity, value)
	default:
		return "true"
	}
}

// isIntArmEncodable reports whether a value may be emitted VERBATIM on the Int
// domainBound arm. A bare integer (`5`) and a ratio value parseRatioValue accepts
// (`Max`, `3/4·Max` — the legitimate Int ratio riders, byte-identical to legacy)
// are encodable; anything parseRatioValue rejects (empty, malformed) is not and is
// skipped with a diagnostic. With the corrected conjunctive fold a categorical
// token never reaches the Int arm, so this is a defensive backstop, not a live
// filter on the production paths.
func isIntArmEncodable(value string) bool {
	if _, err := strconv.Atoi(value); err == nil {
		return true
	}
	_, ok := parseRatioValue(value)
	return ok
}

// accumulateDomainValue records (deduped) a symbolic `==` value constant under a
// domain quantity's Sym var, reusing the EXACT fields the mandate channel uses
// (valueConstsByOutcome / valueConstsSeen / valueOutcomeOrder) so finalize's
// existing global value-distinct axiom loop emits one `(distinct …)` per quantity
// carrying >=2 distinct `==` constants — UNCHANGED loop. The key namespace is
// shared with mandate outcome vars, but the `q_` prefix can never collide with an
// `out_` outcome var. This is the same inline dedup+accumulate trackMandate does.
func (s *loweringState) accumulateDomainValue(qSMT, vconst string) {
	seenKey := qSMT + "\x00" + vconst
	if !s.valueConstsSeen[seenKey] {
		s.valueConstsSeen[seenKey] = true
		if _, ok := s.valueConstsByOutcome[qSMT]; !ok {
			s.valueOutcomeOrder = append(s.valueOutcomeOrder, qSMT)
		}
		s.valueConstsByOutcome[qSMT] = append(s.valueConstsByOutcome[qSMT], vconst)
	}
}

// emitNamedAssert writes `(assert (! <body> :named C:<id>))`.
func (s *loweringState) emitNamedAssert(id, body string) {
	fmt.Fprintf(&s.body, "(assert (! %s :named %s))\n", body, constraintName(id))
}

// finalize produces the multi-check tail and returns the assembled Script.
//
// The tail starts with an unconditional check (`<<CHECK:unconditional>>`)
// that catches contradictions among unconditional constraints, followed
// by one push/check/pop block per tracked antecedent labeled with the
// antecedent's signature.
func (s *loweringState) finalize() Script {
	// Emit the DEFERRED value-domain bound assertions. This must run
	// BEFORE the value-distinct axiom loop below, because a symbolic `==` bound
	// accumulates its value constant under the quantity Sym var here, and that loop
	// emits the `(distinct …)` over those accumulated constants. domainConstraints
	// is complete by now, so each quantity's sort verdict folds over all its bounds.
	s.emitDomainBounds()

	// GLOBAL value-distinct axiom. Emit, at global
	// scope (the body, never inside a probe push), ONE `(distinct …)` per outcome
	// that carries >=2 distinct mandated value constants. This is the load-bearing
	// axiom: without it `out==V1 ∧ out==V2` is SAT for V1==V2, and the categorical
	// clash would be MISSED. It is SEPARATE from the per-probe trigger-distinct
	// axiom (which is probe-local, popped) and is NEVER rebuilt: the mval_*
	// constants are referenced only inside mandate Check2 blocks, so a single
	// global axiom ranges over exactly the right constants. Emitted in
	// deterministic outcome order with sorted constants so the script is stable.
	for _, outcomeVar := range s.valueOutcomeOrder {
		consts := s.valueConstsByOutcome[outcomeVar]
		if len(consts) < 2 {
			continue
		}
		sorted := append([]string(nil), consts...)
		sort.Strings(sorted)
		fmt.Fprintf(&s.body, "(assert (distinct %s)) ; value-distinct over %s\n", strings.Join(sorted, " "), outcomeVar)
	}

	var tail strings.Builder

	// Unconditional check.
	fmt.Fprintf(&tail, "(echo \"<<CHECK:%s>>\")\n", CheckLabelUnconditional)
	tail.WriteString("(check-sat)\n")
	tail.WriteString("(get-unsat-core)\n")
	s.expectedDecisions++

	// Per-antecedent checks.
	for _, ant := range s.antecedents {
		tail.WriteString("(push 1)\n")
		fmt.Fprintf(&tail, "(echo \"<<CHECK:%s>>\")\n", smtEscapeLabel(ant.Label))
		fmt.Fprintf(&tail, "(assert %s)\n", ant.Expression)
		tail.WriteString("(check-sat)\n")
		tail.WriteString("(get-unsat-core)\n")
		tail.WriteString("(pop 1)\n")
		s.expectedDecisions++
	}

	// Multi-antecedent pair checks (catch contradictions reachable only when
	// two DIFFERENT antecedents both hold).
	s.emitAntecedentPairBlocks(&tail)

	// Value-domain ratio collision checks (the cleared-ratio probe).
	s.emitDomainProbeBlocks(&tail)

	// Value-distinctness mandate collision checks (the two-check probe).
	s.emitMandateProbeBlocks(&tail)

	return Script{
		Source:            s.header.String() + s.body.String() + tail.String(),
		ConstraintByName:  s.constraintByName,
		Antecedents:       s.antecedents,
		ExpectedDecisions: s.expectedDecisions,
	}
}

// emitAntecedentPairBlocks appends one PROBE block per CANDIDATE conflicting
// pair of conditional constraints: two obligation/prohibition constraints that
// share an act Bool, force OPPOSITE truth-values on it, and gate on DIFFERENT
// antecedents (A != B). Such a pair encodes a contradiction reachable only in
// the world where A and B both hold (e.g. obligation(release the lock) when
// role == admin vs prohibition(release the lock) when mode == maintenance) —
// which the unconditional and single-antecedent checks miss because each
// evaluates one antecedent in isolation.
//
// THE PRECISION GATE. The conflict on the shared act is already established
// structurally here (opposite asserted sense on the same Bool), so the only
// open question is whether the two antecedents can hold AT THE SAME TIME. The
// probe answers exactly that and NOTHING else: it asserts only A and B —
// rebuilt over FRESH, probe-local variables so the global act implications
// (`(=> A act)`, `(=> B ¬act)`, which reference the real variables) do NOT fire
// and conflate the probe with the conflict — and runs check-sat.
//
//   - SAT  ⇒ A∧B is reachable ⇒ the conflicting world exists ⇒ contradiction.
//   - UNSAT ⇒ A and B are mutually exclusive (e.g. state == open ∧ state ==
//     closed) ⇒ the rules never co-apply ⇒ NOT a contradiction.
//
// Rebuilding over fresh variables preserves joint satisfiability exactly: it
// depends only on the (variable-identity, op, literal) structure of the two
// conditions, which the rebuild carries over verbatim (same Sym literal
// constants, same Int literals, fresh vars keyed by ORIGINAL variable name so
// two conditions on the same original variable still share one probe var). The
// label is PairLabel(name1, name2); defect reports a contradiction iff the
// probe block is SAT, citing both constraints.
//
// Pruning: candidates are formed only between entries that already share an act
// Bool (grouped by actName) and force opposite senses, so this stays near-linear
// in practice rather than a full antecedent cross-product. Probes are emitted
// in a deterministic order so the script is stable.
func (s *loweringState) emitAntecedentPairBlocks(tail *strings.Builder) {
	// Group conditional signed-act entries by the act Bool they constrain.
	byAct := map[string][]int{}
	var actOrder []string
	for i, ref := range s.signedActs {
		// Permission entries are recorded for the permission-vs-prohibition
		// collision probe, NOT for the obligation×prohibition A∧B pair
		// probe built here. Excluding them keeps this probe from firing any new
		// check (precision-first): a permission asserts nothing in the main body,
		// so it has no obligation/prohibition A∧B conflict to probe.
		if ref.permitted {
			continue
		}
		if _, seen := byAct[ref.actName]; !seen {
			actOrder = append(actOrder, ref.actName)
		}
		byAct[ref.actName] = append(byAct[ref.actName], i)
	}

	// Dedupe emitted probes by their unordered constraint-name key so the same
	// logical conflict is not probed twice.
	emitted := map[string]bool{}
	// probeSeq makes each probe's fresh-variable names unique across the script.
	probeSeq := 0

	for _, act := range actOrder {
		idxs := byAct[act]
		for a := 0; a < len(idxs); a++ {
			for b := a + 1; b < len(idxs); b++ {
				ra, rb := s.signedActs[idxs[a]], s.signedActs[idxs[b]]
				// SELF-PAIRING guard (design resolution 2): an only-if constraint
				// registers BOTH a forward ref {act,+,sig(C)} and a contrapositive
				// ref {act,−,sig(¬C)} under its OWN id. Those two satisfy the
				// opposite-sense + different-antecedent predicate below and would
				// otherwise pair WITH EACH OTHER, emitting a self-probe C∧¬C. With
				// the op-flip that probe is genuinely UNSAT (suppressed by the
				// solver), but the encoding must not rest on that: skip same-id
				// pairs STRUCTURALLY. Control (c) (a lone only-if obligation) is the
				// named tripwire — its only possible probe is this self-pair, so if
				// the guard ever regresses it goes red.
				if ra.id == rb.id {
					continue
				}
				// Conflict requires OPPOSITE asserted sense on the shared Bool.
				if ra.assertedTrue == rb.assertedTrue {
					continue
				}
				// And DIFFERENT antecedents — a same-antecedent conflict is
				// already caught by that antecedent's single-antecedent block.
				if ra.condSig == rb.condSig {
					continue
				}
				name1 := constraintName(ra.id)
				name2 := constraintName(rb.id)
				key := pairKey(name1, name2)
				if emitted[key] {
					continue
				}
				emitted[key] = true
				s.writePairProbe(tail, ra, rb, name1, name2, probeSeq)
				probeSeq++
			}
		}
	}
}

// writePairProbe emits a single A∧B joint-satisfiability probe for a candidate
// conflicting pair. It declares fresh probe-local variables (so the global act
// implications cannot fire) and asserts the two antecedents rebuilt over them.
// The block reports a contradiction to defect by solving SAT.
func (s *loweringState) writePairProbe(tail *strings.Builder, ra, rb signedActRef, name1, name2 string, seq int) {
	prefix := fmt.Sprintf("pp%d_", seq)
	tail.WriteString("(push 1)\n")
	fmt.Fprintf(tail, "(echo \"<<CHECK:%s>>\")\n", smtEscapeLabel(PairLabel(name1, name2)))
	symLits := map[string]bool{}
	exprA := s.buildProbeGuard(tail, ra, prefix, symLits)
	exprB := s.buildProbeGuard(tail, rb, prefix, symLits)
	// Sym is an UNINTERPRETED sort, so without an axiom Z3 may collapse two
	// distinct symbolic literals to one value — making state == open ∧ state ==
	// closed spuriously SAT and the mutually-exclusive control a false positive.
	// Assert pairwise distinctness of the symbolic literals this probe uses so
	// equality-to-different-literal is recognised as UNSAT. Scoped to the probe
	// (popped after the check), so the ordinary checks are untouched.
	if len(symLits) >= 2 {
		fmt.Fprintf(tail, "(assert (distinct %s))\n", strings.Join(sortedKeys(symLits), " "))
	}
	fmt.Fprintf(tail, "(assert %s)\n", exprA)
	fmt.Fprintf(tail, "(assert %s)\n", exprB)
	tail.WriteString("(check-sat)\n")
	tail.WriteString("(pop 1)\n")
	s.expectedDecisions++
}

// ratioTerm is a value-domain bound whose Value expresses a fraction of ANOTHER
// quantity — "this quantity (op) (num/den)·otherVar". It is the two-variable
// shape a flat DomainBound cannot hold directly, recovered from the
// bound's Value string by parseRatioValue. num/den is the literal fraction; a
// bare other-quantity Value ("Max") parses as 1/1·otherVar.
type ratioTerm struct {
	num     int    // fraction numerator (literal numeral)
	den     int    // fraction denominator (literal numeral, > 0)
	otherID string // the other quantity's verbatim name (the numerator's variable)
}

// parseRatioValue parses a value-domain Value of the form "<num>/<den>·<var>" or
// "<num>/<den>*<var>" (the multiplication sign or an ASCII star), or a bare
// "<var>" (≡ 1/1·var). It returns ok=false for anything that is not a
// fraction-of-a-quantity (e.g. a plain integer literal "1", which is the
// single-var path, not a ratio). The fraction parts must be literal numerals;
// the denominator must be non-zero.
func parseRatioValue(value string) (ratioTerm, bool) {
	// Normalise the middle-dot multiplication mark to an ASCII star so the rest
	// of the parse is byte-simple.
	v := strings.TrimSpace(strings.ReplaceAll(value, "·", "*"))
	if v == "" {
		return ratioTerm{}, false
	}
	star := strings.IndexByte(v, '*')
	if star < 0 {
		// No multiplication mark: a bare variable name is 1/1·var. A bare
		// integer literal is NOT a ratio (it is the single-var path).
		if _, err := strconv.Atoi(v); err == nil {
			return ratioTerm{}, false
		}
		return ratioTerm{num: 1, den: 1, otherID: v}, true
	}
	coef := strings.TrimSpace(v[:star])
	varPart := strings.TrimSpace(v[star+1:])
	if varPart == "" {
		return ratioTerm{}, false
	}
	num, den := 0, 1
	if j := strings.IndexByte(coef, '/'); j >= 0 {
		n, errN := strconv.Atoi(strings.TrimSpace(coef[:j]))
		d, errD := strconv.Atoi(strings.TrimSpace(coef[j+1:]))
		if errN != nil || errD != nil || d == 0 {
			return ratioTerm{}, false
		}
		num, den = n, d
	} else {
		n, err := strconv.Atoi(coef)
		if err != nil {
			return ratioTerm{}, false
		}
		num = n
	}
	if den < 0 { // normalise sign onto the numerator so cleared coefficients stay positive
		num, den = -num, -den
	}
	return ratioTerm{num: num, den: den, otherID: varPart}, true
}

// mulTerm renders the SMT product `(* <coef> <var>)` — the ONLY shape the ratio
// probe is permitted to emit (the FRAGMENT GUARD). coef MUST be a literal
// numeral: `(* <numeral> <var>)` is linear (multiplication by a constant) and
// stays inside QF_UFLIA, whereas `(* <var> <var>)` leaves the fragment and is
// SILENTLY DROPPED by Z3 — a MISS, never a fire. The coefficient is
// always synthesised internally from a cleared literal fraction, so a
// non-numeral coef is a LOWERING BUG, not data: this panics LOUDLY rather than
// emit a fragment-escaping term Z3 would silently drop. A coef of "1" collapses
// to the bare variable (still numeral, still in-fragment) for a tidier script.
func mulTerm(coef, varName string) string {
	if _, err := strconv.Atoi(strings.TrimSpace(coef)); err != nil {
		panic(fmt.Sprintf("lower: ratio-probe coefficient %q is not a literal numeral; "+
			"only (* <numeral> <var>) terms may be emitted under QF_UFLIA (fragment guard)", coef))
	}
	if coef == "1" {
		return varName
	}
	return fmt.Sprintf("(* %s %s)", coef, varName)
}

// emitDomainProbeBlocks appends one value-domain RATIO collision probe per
// candidate pair: a ceiling bound (Op <=, Value a fraction of
// another quantity) and an assignment bound (Op ==, Value a fraction of the SAME
// other quantity) whose own quantities CANONICALIZE TOGETHER and whose referenced
// other quantities ALSO canonicalize together. The single-var clash needs no
// probe — it is already caught by the unconditional check; this adds
// ONLY the two-variable ratio question the flat DomainBound cannot express.
//
// Pairing is candidate-only: ceilings and assignments are bucketed by the
// canonicalized quantity they bound, then matched within a bucket. The probe's
// verdict is recorded out-of-band (solve.DomainProbes) and never alters Status;
// defect reports iff the probe is UNSAT.
func (s *loweringState) emitDomainProbeBlocks(tail *strings.Builder) {
	// Bucket ceiling and assignment ratio-bounds by the canonicalized quantity
	// they bound (the Bound.Var axis — the same key ensureQuantity uses).
	type domainRatio struct {
		c       dsl.Constraint
		r       ratioTerm
		quantID string // canonicalized bound quantity
	}
	var ceilings, assigns []domainRatio
	for _, c := range s.domainConstraints {
		if c.Bound == nil {
			continue
		}
		r, ok := parseRatioValue(c.Bound.Value)
		if !ok {
			continue // a plain-literal bound is the single-var path, not a ratio
		}
		dr := domainRatio{c: c, r: r, quantID: dsl.CanonicalizeQuantity(c.Bound.Var)}
		switch c.Bound.Op {
		case dsl.OpLe:
			ceilings = append(ceilings, dr)
		case dsl.OpEq:
			assigns = append(assigns, dr)
		}
	}

	emitted := map[string]bool{}
	for _, ceil := range ceilings {
		for _, asn := range assigns {
			// Same bounded quantity AND same referenced other quantity — both via
			// the canonical fold, so the cross-paragraph join holds across surface
			// variation.
			if ceil.quantID != asn.quantID {
				continue
			}
			if dsl.CanonicalizeQuantity(ceil.r.otherID) != dsl.CanonicalizeQuantity(asn.r.otherID) {
				continue
			}
			ceilName := constraintName(ceil.c.ID)
			assignName := constraintName(asn.c.ID)
			key := pairKey(ceilName, assignName)
			if emitted[key] {
				continue
			}
			emitted[key] = true
			s.writeDomainProbe(tail, ceil.c, ceil.r, asn.r, ceilName, assignName)
		}
	}
}

// writeDomainProbe emits the cleared-ratio collision block for one ceiling /
// assignment pair. It synthesises the integer-cleared inequality
// and equality from the two parsed fractions over the SHARED quantity Ints, adds
// the reachable-range guard, and check-sats. UNSAT ⇒ the assignment provably
// violates the ceiling within the reachable range ⇒ a contradiction.
//
//	ceiling   q ≤ (num_c/den_c)·M  ⇒  den_c·q ≤ num_c·M
//	assign    q = (num_a/den_a)·M  ⇒  den_a·q = num_a·M
//
// Every coefficient (den_c, num_c, den_a, num_a) is a literal numeral cleared
// from the parsed fraction, so every emitted product is `(* <numeral> <var>)` —
// each routed through mulTerm, the fragment guard, which panics rather than
// emit a non-numeral `var·var` term Z3 would silently drop (a MISS).
func (s *loweringState) writeDomainProbe(tail *strings.Builder, ceil dsl.Constraint, rc, ra ratioTerm, ceilName, assignName string) {
	// The ratio probe is INHERENTLY numeric (it clears integer fractions and emits
	// `(* numeral var)` arithmetic), so both quantities are Int by construction.
	q := s.ensureQuantity(ceil.Bound.Var, "Int")
	m := s.ensureQuantity(rc.otherID, "Int")

	tail.WriteString("(push 1)\n")
	fmt.Fprintf(tail, "(echo \"<<CHECK:%s>>\")\n", smtEscapeLabel(DomainLabel(ceilName, assignName)))
	// den_c·q ≤ num_c·M
	fmt.Fprintf(tail, "(assert (<= %s %s))\n", mulTerm(strconv.Itoa(rc.den), q), mulTerm(strconv.Itoa(rc.num), m))
	// den_a·q = num_a·M
	fmt.Fprintf(tail, "(assert (= %s %s))\n", mulTerm(strconv.Itoa(ra.den), q), mulTerm(strconv.Itoa(ra.num), m))
	// Reachable-range guard: M positive and within a finite reachable
	// window, so the violation is proven on a reachable assignment rather than
	// satisfied vacuously by M = 0.
	fmt.Fprintf(tail, "(assert (and (>= %s 4) (< %s 9)))\n", m, m)
	tail.WriteString("(check-sat)\n")
	tail.WriteString("(pop 1)\n")
	s.expectedDecisions++
}

// emitMandateProbeBlocks appends the value-distinctness mandate collision probe
// for each CANDIDATE pair: two mandate refs on the SAME GLOBAL
// outcome var with DIFFERENT value constants. Such a pair encodes a categorical
// clash reachable only where both triggers hold: the single-valued outcome
// cannot equal two distinct values at once.
//
// Pairing is candidate-only (mirrors emitAntecedentPairBlocks): refs are
// grouped by outcomeVar and paired within a group, only across DIFFERENT value
// constants. The SELF-PAIR guard ra.id == rb.id
// structurally excludes a mandate from clashing with itself; the different-value
// filter already excludes same-value refs (equal valueConst), but the id guard
// is kept structurally. Probes emit in deterministic order so the script is
// stable.
func (s *loweringState) emitMandateProbeBlocks(tail *strings.Builder) {
	byOutcome := map[string][]int{}
	var outcomeOrder []string
	for i, ref := range s.mandateRefs {
		if _, seen := byOutcome[ref.outcomeVar]; !seen {
			outcomeOrder = append(outcomeOrder, ref.outcomeVar)
		}
		byOutcome[ref.outcomeVar] = append(byOutcome[ref.outcomeVar], i)
	}

	emitted := map[string]bool{}
	probeSeq := 0
	for _, outcome := range outcomeOrder {
		idxs := byOutcome[outcome]
		for a := 0; a < len(idxs); a++ {
			for b := a + 1; b < len(idxs); b++ {
				ra, rb := s.mandateRefs[idxs[a]], s.mandateRefs[idxs[b]]
				// SELF-PAIR guard: a mandate cannot clash
				// with itself.
				if ra.id == rb.id {
					continue
				}
				// Pair only DIFFERENT values on the same outcome. Same value -> equal valueConst -> not a clash.
				if ra.valueConst == rb.valueConst {
					continue
				}
				name1 := constraintName(ra.id)
				name2 := constraintName(rb.id)
				key := pairKey(name1, name2)
				if emitted[key] {
					continue
				}
				emitted[key] = true
				s.writeMandateProbe(tail, ra, rb, name1, name2, probeSeq)
				probeSeq++
			}
		}
	}
}

// writeMandateProbe emits the two-check value-distinctness collision block for
// one candidate mandate pair. The GLOBAL outcome var (ra.outcomeVar
// == rb.outcomeVar) and the GLOBAL value constants (ra.valueConst, rb.valueConst)
// are NEVER rebuilt. Only the TRIGGER Whens are rebuilt
// PROBE-LOCAL over fresh vars (the writePairProbe rule), declared at tail scope
// so BOTH sub-checks reference them; the TRIGGER-distinct axiom is emitted
// PROBE-LOCAL inside each push (popped), SEPARATE from the global value-distinct
// axiom.
//
//	Check 1: both triggers (reachability). SAT required.
//	Check 2: both triggers + (= out V1) + (= out V2). UNSAT required (the global
//	         value-distinct axiom makes V1 != V2, so the single-valued outcome
//	         cannot equal both).
//
// An unconditional mandate (no when and no when_all) contributes no trigger and is omitted,
// leaving that side trivially reachable — so two unconditional different-value
// mandates have an empty Check1 (SAT-by-construction) and a Check2 of just
// out==V1 ∧ out==V2 (UNSAT), which IS a contradiction.
//
// defect reports iff Check 1 SAT AND Check 2 UNSAT. The two verdicts
// are carried out through solve.Result.MandateProbes.
func (s *loweringState) writeMandateProbe(tail *strings.Builder, ra, rb mandateRef, name1, name2 string, seq int) {
	prefix := fmt.Sprintf("mp%d_", seq)

	// Rebuild both triggers over fresh probe-local vars, declared at tail scope
	// (before either push) so BOTH sub-checks share them — exactly the
	// writePairProbe discipline. symLits collects the GLOBAL Sym literal
	// constants the triggers reference, for the probe-local trigger-distinct
	// axiom.
	symLits := map[string]bool{}
	// A conjunctive (when_all) trigger rebuilds every atom under the SAME prefix
	// and conjoins them, so an atom on variable X shares its fresh var with the
	// other side's condition on X — the buildProbeGuard rule.
	guard := func(r mandateRef) string {
		switch {
		case r.when != nil:
			return s.buildProbeCondition(tail, *r.when, prefix, symLits)
		case len(r.conds) > 0:
			atoms := make([]string, len(r.conds))
			for i, atom := range r.conds {
				atoms[i] = s.buildProbeCondition(tail, atom, prefix, symLits)
			}
			if len(atoms) == 1 {
				return atoms[0]
			}
			return "(and " + strings.Join(atoms, " ") + ")"
		}
		return ""
	}
	exprA, exprB := guard(ra), guard(rb)

	// triggerDistinct emits the PROBE-LOCAL trigger-literal distinctness axiom.
	// It is over the GLOBAL Sym literal constants the
	// two triggers reference, asserted INSIDE each push so it is scoped to that
	// sub-check and popped — never combined with the global value-distinct axiom.
	// Without it, state==open ∧ state==closed could be spuriously SAT (Sym is
	// uninterpreted), false-positiving the mutex-trigger control.
	triggerDistinct := func() {
		if len(symLits) >= 2 {
			fmt.Fprintf(tail, "(assert (distinct %s))\n", strings.Join(sortedKeys(symLits), " "))
		}
	}
	assertTriggers := func() {
		if exprA != "" {
			fmt.Fprintf(tail, "(assert %s)\n", exprA)
		}
		if exprB != "" {
			fmt.Fprintf(tail, "(assert %s)\n", exprB)
		}
	}

	// Check 1: trigger reachability. SAT => the clashing world is reachable.
	tail.WriteString("(push 1)\n")
	fmt.Fprintf(tail, "(echo \"<<CHECK:%s>>\")\n", smtEscapeLabel(MandateLabel(name1, name2, 1)))
	triggerDistinct()
	assertTriggers()
	tail.WriteString("(check-sat)\n")
	tail.WriteString("(pop 1)\n")
	s.expectedDecisions++

	// Check 2: value clash. Same triggers, plus pin the GLOBAL outcome var to
	// BOTH GLOBAL value constants. UNSAT (under the global value-distinct axiom)
	// => the single-valued outcome cannot equal two distinct values => a genuine
	// contradiction. The outcome var and value constants are GLOBAL and NEVER
	// rebuilt.
	tail.WriteString("(push 1)\n")
	fmt.Fprintf(tail, "(echo \"<<CHECK:%s>>\")\n", smtEscapeLabel(MandateLabel(name1, name2, 2)))
	triggerDistinct()
	assertTriggers()
	fmt.Fprintf(tail, "(assert (= %s %s))\n", ra.outcomeVar, ra.valueConst)
	fmt.Fprintf(tail, "(assert (= %s %s))\n", rb.outcomeVar, rb.valueConst)
	tail.WriteString("(check-sat)\n")
	tail.WriteString("(pop 1)\n")
	s.expectedDecisions++
}

// sortedKeys returns the map keys in sorted order (for deterministic output).
func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// buildProbeCondition renders a Condition as an SMT predicate over a FRESH,
// probe-local variable, declared inside the current push. The fresh variable is
// keyed by (prefix + original variable name), so two conditions on the SAME
// original variable within one probe share the SAME fresh variable (preserving
// mutual exclusion like state == open vs state == closed), while different
// original variables get different fresh variables (preserving joint
// satisfiability like role == admin vs mode == maintenance). Symbolic literals
// reuse the script-level Sym constants so equal literals stay equal and
// distinct literals stay distinct.
// buildProbeGuard rebuilds a signed-act ref's antecedent over fresh
// probe-local vars for a joint-satisfiability probe. For a single-When ref it
// delegates to buildProbeCondition over ref.cond, byte-identical to the prior
// direct call. For a CONJUNCTIVE ref (ref.conds non-empty, a WhenAll
// constraint) it rebuilds EACH atom via buildProbeCondition under the SAME
// prefix and joins them in an (and …): because every atom shares the
// (prefix+Variable) fresh-var hash, an atom on variable X collides with a
// sibling ref's single condition on X in the same probe — which is exactly how
// `obligation act | (A ∧ B)` vs `prohibition ¬act | A` is found jointly
// (un)satisfiable. A 1-atom conds
// slice cannot occur (NormalizeWhenAll folds it to When), so the single-atom
// "(and X)" degenerate form is never emitted; the defensive len==1 branch
// returns the bare atom anyway.
func (s *loweringState) buildProbeGuard(tail *strings.Builder, ref signedActRef, prefix string, symLits map[string]bool) string {
	if len(ref.conds) == 0 {
		return s.buildProbeCondition(tail, ref.cond, prefix, symLits)
	}
	atomExprs := make([]string, len(ref.conds))
	for i, atom := range ref.conds {
		atomExprs[i] = s.buildProbeCondition(tail, atom, prefix, symLits)
	}
	if len(atomExprs) == 1 {
		return atomExprs[0]
	}
	return "(and " + strings.Join(atomExprs, " ") + ")"
}

func (s *loweringState) buildProbeCondition(tail *strings.Builder, cond dsl.Condition, prefix string, symLits map[string]bool) string {
	sort := "Sym"
	if _, err := strconv.Atoi(cond.Value); err == nil {
		sort = "Int"
	}
	freshVar := "v_" + shortHash(prefix+cond.Variable)
	if sort == "Sym" {
		s.ensureSymSort()
	}
	// Declare the fresh probe var inside the push (popped with the block). A
	// duplicate declaration for a repeated original variable in the same probe
	// is avoided by the (prefix+variable) hash: identical names collapse, so we
	// guard against re-declaring within this probe.
	if !s.probeVarDeclared(freshVar) {
		fmt.Fprintf(tail, "(declare-fun %s () %s) ; probe %s\n", freshVar, sort, sanitizeComment(cond.Variable))
		s.markProbeVarDeclared(freshVar)
	}

	var lit string
	switch sort {
	case "Int":
		lit = cond.Value
	case "Sym":
		lit = s.ensureSymConst(cond.Value)
		symLits[lit] = true
	}
	switch cond.Op {
	case dsl.OpEq:
		return fmt.Sprintf("(= %s %s)", freshVar, lit)
	case dsl.OpNe:
		return fmt.Sprintf("(not (= %s %s))", freshVar, lit)
	case dsl.OpLt:
		return fmt.Sprintf("(< %s %s)", freshVar, lit)
	case dsl.OpLe:
		return fmt.Sprintf("(<= %s %s)", freshVar, lit)
	case dsl.OpGt:
		return fmt.Sprintf("(> %s %s)", freshVar, lit)
	case dsl.OpGe:
		return fmt.Sprintf("(>= %s %s)", freshVar, lit)
	default:
		return "true"
	}
}

// ensureSymSort declares the Sym sort once (shared with ensureVariable /
// ensureSymConst). Sym constants emitted by a probe live at script scope and
// are reused across probes, so the sort declaration must be at header scope.
func (s *loweringState) ensureSymSort() {
	if s.declaredSymSort {
		return
	}
	s.header.WriteString("(declare-sort Sym 0)\n")
	s.declaredSymSort = true
}

func (s *loweringState) probeVarDeclared(name string) bool {
	return s.declaredProbeVar[name]
}

func (s *loweringState) markProbeVarDeclared(name string) {
	s.declaredProbeVar[name] = true
}

// pairKey is the order-insensitive dedupe key for a conflicting pair of
// constraint-assertion names.
func pairKey(name1, name2 string) string {
	if name1 <= name2 {
		return name1 + "\x00" + name2
	}
	return name2 + "\x00" + name1
}

// wrapWithCondition wraps body in `(=> cond body)` when cond is
// non-empty; otherwise returns body unchanged.
func wrapWithCondition(condExpr, body string) string {
	if condExpr == "" {
		return body
	}
	return fmt.Sprintf("(=> %s %s)", condExpr, body)
}

// constraintName mangles a constraint ID into a valid SMT-LIB symbol with
// a stable prefix.
func constraintName(id string) string {
	return sanitizeName("C:" + id)
}

// conditionSig produces a stable key for a Condition, used to dedupe
// antecedents and to label per-check output blocks.
func conditionSig(c dsl.Condition) string {
	return c.Variable + " " + string(c.Op) + " " + c.Value
}

// whenAllSig produces an order-INDEPENDENT canonical key for a conjunctive
// antecedent (dsl.Constraint.WhenAll), keying conjunction identity for the
// trackAntecedent map and the interpret/gauntlet question probers the same way
// conditionSig keys a single condition. Atoms are sorted by (Variable, Op,
// Value) and joined with " AND ", so [A,B] and [B,A] yield the IDENTICAL
// signature — two logically-identical conjunctions are one antecedent and the
// probers never double-count them.
//
// Single-element contract: whenAllSig over a 1-element slice returns exactly
// conditionSig(atom) — the " AND " join has no separator with one element, so
// the per-atom signature stands alone. This is intentional and load-bearing:
// the dsl boundary (NormalizeWhenAll) collapses a 1-element WhenAll back into a
// single When, so a 1-atom conjunction and the equivalent single When MUST
// occupy the same antecedent-identity slot; keying both via conditionSig (which
// whenAllSig matches for one element) guarantees that. The empty slice returns
// "" (no conjunction); callers gate WhenAll lowering on len >= 1.
func whenAllSig(conds []dsl.Condition) string {
	if len(conds) == 0 {
		return ""
	}
	sigs := make([]string, len(conds))
	for i, c := range conds {
		sigs[i] = conditionSig(c)
	}
	sort.Strings(sigs)
	return strings.Join(sigs, " AND ")
}

// shortHash returns the first 12 hex chars of sha256(s). Used to fold
// arbitrary actor/action/variable strings into legal, collision-resistant
// SMT-LIB symbols.
func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:12]
}

// sanitizeName produces a legal SMT-LIB simple symbol. SMT-LIB v2 simple
// symbols allow letters, digits, and a specific set of punctuation. We
// conservatively allow [A-Za-z0-9_], replace everything else with `_`,
// and prefix a letter if the result starts with a digit.
func sanitizeName(s string) string {
	var b strings.Builder
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
			b.WriteRune(r)
		case r >= '0' && r <= '9':
			if i == 0 {
				b.WriteByte('n')
			}
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "x"
	}
	return b.String()
}

// sanitizeComment escapes a string so it is safe to embed inside an
// SMT-LIB `;`-style comment. We strip newlines and carriage returns;
// other characters are fine.
func sanitizeComment(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\n", " "), "\r", " ")
}

// smtEscapeLabel escapes a label so it can appear inside an
// `(echo "...")` string without breaking the SMT-LIB parser. We replace
// double quotes and newlines; everything else is fine.
func smtEscapeLabel(s string) string {
	s = strings.ReplaceAll(s, `"`, `''`)
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return s
}
