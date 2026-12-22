// Package dsl defines the constraint DSL that the LLM lift step emits and that
// the rest of the pipeline consumes. The DSL is data-shaped (Go structs +
// JSON), not text-shaped: the LLM emits JSON conforming to the schema, and a
// pretty-printer renders the structs back into FRETish-style English for human
// audit. There is no parser.
//
// Design boundaries (v0):
//
//   - Targets the quantifier-free linear-integer-arithmetic fragment with
//     uninterpreted functions (QF_UFLIA). No arrays, no quantifiers, no
//     unbounded temporal operators.
//   - Constraint vocabulary covers four kinds: obligation, prohibition,
//     mutual exclusion, and timing. Each carries an optional condition.
//   - Conditions are flat: a single variable-op-value comparison. Compound
//     conditions are deferred; the LLM is expected to split compound prose
//     into multiple constraints sharing an antecedent.
//
// The schema is versioned. A schema bump invalidates the lift cache wholesale.
package dsl

// SchemaVersion is stamped into every lift cache entry. Cache entries with a
// different version are discarded on read and re-lifted.
const SchemaVersion = "v0"

// Document is the unit of analysis: one spec file lifted into a set of
// paragraph-level constraint bundles.
type Document struct {
	SchemaVersion string      `json:"schema_version"`
	SourceFile    string      `json:"source_file"`
	Paragraphs    []Paragraph `json:"paragraphs"`
}

// Paragraph collects the constraints lifted from a single source
// paragraph, keyed by the content hash so the lift can be cached
// without drift. SourceFile carries per-paragraph file attribution so
// reports can cite cross-file defects without document-level
// aggregation tricks.
type Paragraph struct {
	Hash        string       `json:"hash"`
	SourceFile  string       `json:"source_file,omitempty"`
	StartLine   int          `json:"start_line"`
	EndLine     int          `json:"end_line"`
	Text        string       `json:"text"`
	Constraints []Constraint `json:"constraints"`
	// LiftNotes is free-form text the LLM may emit to explain interpretation
	// choices. Surfaced in the audit view alongside the source prose.
	LiftNotes string `json:"lift_notes,omitempty"`
	// Agreement records how the N lift samples voted on this paragraph's
	// constraint set. nil means ungraded (single-sample or pre-grading lift).
	Agreement *LiftAgreement `json:"agreement,omitempty"`
}

// LiftAgreement records how the N lift samples voted on a paragraph's
// constraint set. Ratio is plurality/successful; nil on the struct
// pointer means ungraded (single-sample or pre-grading lift).
type LiftAgreement struct {
	Ratio   float64 `json:"ratio"`
	Agreed  int     `json:"agreed"`
	Samples int     `json:"samples"`
}

// Kind discriminates the constraint variants.
type Kind string

const (
	KindObligation      Kind = "obligation"
	KindProhibition     Kind = "prohibition"
	KindMutualExclusion Kind = "mutual_exclusion"
	KindTiming          Kind = "timing"
	// KindPermission is RFC 2119 permission (MAY / OPTIONAL): the actor is
	// allowed but not required to perform Action. It carries the same Actor,
	// Action, and optional When as obligation/prohibition and adds no fields.
	// It is inert outside this package until lowering grows a permission-vs-
	// prohibition collision probe; here it is pure vocabulary.
	KindPermission Kind = "permission"
	// KindValueDomain is a value-domain constraint: an asserted bound on a named
	// numeric quantity (e.g. "serialNumber >= 1"). Its body lives in the
	// Bound *DomainBound field, NOT in When (a domain claim is unconditional by
	// construction). Inert outside this package until lowering grows the quantity
	// Int-bound emission; here it is pure vocabulary.
	KindValueDomain Kind = "domain"
)

// Constraint is the tagged-union body of the DSL. Only the fields relevant to
// Kind are populated; unused fields are zero-valued and omitted in JSON.
//
// All constraints share Actor, Action, and an optional When (the antecedent).
// The Timing and Excludes fields are kind-specific.
type Constraint struct {
	ID     string `json:"id"`
	Kind   Kind   `json:"kind"`
	Actor  string `json:"actor,omitempty"`
	Action string `json:"action,omitempty"`

	// When, if non-nil, is the antecedent that must hold for the constraint to
	// apply. Absence means the constraint applies unconditionally.
	When *Condition `json:"when,omitempty"`

	// WhenAll, if non-empty, is a CONJUNCTIVE sufficient antecedent: the
	// constraint applies only when EVERY atom (A ∧ B ∧ …) holds. It is the
	// multi-condition counterpart to When; absence means use When (or, if When
	// is also absent, the constraint is unconditional). When and WhenAll are
	// mutually exclusive after normalization: a single-element WhenAll folds
	// back to When so existing single-condition paths and golden output stay
	// byte-identical, and a WhenAll is meaningful only on a conditional
	// obligation/prohibition (same domain as When). NormalizeWhenAll enforces
	// these invariants at the dsl boundary, mirroring NormalizeOnlyIf /
	// NormalizeMandate; it is purely additive and inert until the lift emits
	// ≥2 conditions.
	WhenAll []Condition `json:"when_all,omitempty"`

	// OnlyIf marks the antecedent as a NECESSARY condition, not merely a
	// sufficient one: "X only if C" means C ⟹ X is necessary, i.e. ¬C ⟹ ¬X.
	// Set it on a conditional obligation/prohibition to make the lowering derive
	// the contrapositive signed-act ref (¬When → ¬act) in addition to the normal
	// forward ref. A plain conditional (OnlyIf=false, the default) asserts
	// nothing about ¬When.
	//
	// OnlyIf is meaningful ONLY on a conditional OBLIGATION. It is treated as FALSE
	// for any other Kind and whenever When==nil; NormalizeOnlyIf enforces that at
	// the dsl boundary so a stray only_if:true on a prohibition, permission, timing,
	// mutex, domain, or unconditional constraint is dropped before it can
	// manufacture a contrapositive. (Prohibition is excluded because "MUST NOT X
	// only if C" has no sound forcing contrapositive — ¬C licenses at most MAY-X, a
	// permission, never MUST-X; allowing it manufactured false positives.)
	OnlyIf bool `json:"only_if,omitempty"`

	// Timing is set for Kind == KindTiming and adds a temporal bound to an
	// obligation. For other kinds it is nil.
	Timing *Timing `json:"timing,omitempty"`

	// Excludes is set for Kind == KindMutualExclusion: the actor cannot
	// perform Action together with any action in Excludes when When holds.
	Excludes []string `json:"excludes,omitempty"`

	// Bound is set for Kind == KindValueDomain: the asserted bound on a named
	// numeric quantity. For other kinds it is nil.
	Bound *DomainBound `json:"bound,omitempty"`

	// Mandate is set for Kind == KindObligation: a MANDATE that a named
	// single-valued outcome attribute must equal a categorical value (e.g.
	// "the alert MUST be illegal_parameter"). Two obligations that mandate the
	// SAME outcome (same canonical actor+attribute) to DIFFERENT values under
	// jointly-reachable Whens contradict — the outcome cannot equal two distinct
	// values at once (the value-distinctness capability).
	//
	// Mandate is meaningful ONLY on an obligation (a "must be V"). It is dropped
	// for any other Kind at the dsl boundary by NormalizeMandate (called in
	// lower.addConstraint), so a stray mandate the lift mis-tags onto a
	// permission/prohibition/timing/mutex/domain can never reach the lowering.
	// A prohibition of a value ("MUST NOT be V") is deferred. When, if present,
	// retains its normal antecedent meaning (the mandate applies when the
	// trigger holds); the Action, if present, is the verb and is NOT what
	// collides — the (actor, attribute) outcome key + the value is.
	Mandate *ValueMandate `json:"mandate,omitempty"`
}

// ValueMandate is a mandate that a named single-valued outcome Attribute must
// equal a categorical Value. It is the body of a value-distinctness obligation
// (set only for Kind == KindObligation; nil for every other kind). Both
// Attribute and Value are OPAQUE identifier-like surfaces: the lowering keys the
// outcome on dsl.CanonicalizeAttribute(attribute) and the value constant on
// dsl.CanonicalizeValue(value), both separator/case-only canons (NO synonym or
// stop-word fold) so distinct attributes and distinct codes never collapse.
type ValueMandate struct {
	Attribute string `json:"attribute"`
	Value     string `json:"value"`
}

// NormalizeMandate enforces the Mandate precondition at the dsl boundary:
// a Mandate is meaningful ONLY on an obligation (a
// "must be V"). It returns a copy of c with Mandate forced to nil whenever
// Kind != KindObligation, so a stray mandate the lift mis-tags onto a
// permission/prohibition/timing/mutex/domain can never reach the lowering and
// manufacture a false value-distinctness clash. It is pure and idempotent, and
// mirrors NormalizeOnlyIf's boundary-normalization contract.
func (c Constraint) NormalizeMandate() Constraint {
	if c.Mandate == nil {
		return c
	}
	if c.Kind != KindObligation {
		c.Mandate = nil
	}
	return c
}

// DomainBound is an asserted bound on a named numeric quantity. Unlike When
// (an antecedent that GUARDS a constraint), a DomainBound is the constraint's
// own asserted body: "this quantity must satisfy Var Op Value". Set only for
// Kind == KindValueDomain; nil for every other kind.
//
// The type is named DomainBound rather than Bound because the timing Bound enum
// (see below) already owns that type name; the Constraint field is named Bound
// (Go field and type namespaces are distinct).
type DomainBound struct {
	Var   string `json:"var"`
	Op    Op     `json:"op"` // reuses the existing Op enum (==,!=,<,<=,>,>=)
	Value string `json:"value"`
}

// NormalizeOnlyIf enforces the OnlyIf precondition at the dsl boundary: OnlyIf is
// meaningful ONLY on a conditional (When != nil) OBLIGATION. It returns a copy of
// c with OnlyIf forced to false whenever Kind != obligation or When == nil, so a
// stray only_if:true that the lift mis-tags onto a prohibition/permission/timing/
// mutex/domain or an unconditional constraint can never reach the lowering and
// manufacture a false contrapositive. It is pure and idempotent. (Prohibition was
// previously allowed but produced an unsound forcing contrapositive — see the
// obligation-only note in the body.)
//
// CONJUNCTION RESTRICTION: only_if over a multi-atom
// conjunctive antecedent is DROPPED. The contrapositive of "act only if A ∧ B"
// is ¬(A ∧ B) → ¬act ≡ (¬A ∨ ¬B) → ¬act — a DISJUNCTIVE negative guard the
// single-condition signed-act-ref machinery (trackContrapositiveAct, one
// op-flipped Condition per ref) cannot express. Silently lowering a wrong
// contrapositive is a soundness hazard (it could narrow the negated form and
// MISS a real contradiction), so a necessary conjunctive antecedent is demoted
// to a plain (sufficient) conjunction here; the disjunctive contrapositive is
// deferred. This mirrors how the rule already drops
// OnlyIf on non-conditional / non-{obligation,prohibition} kinds: a silent,
// fail-closed boundary drop. A 1-element WhenAll is NOT dropped — it folds back
// to a single When (NormalizeWhenAll) whose contrapositive is well-formed — so
// only a genuine conjunction (len > 1) trips this.
func (c Constraint) NormalizeOnlyIf() Constraint {
	if !c.OnlyIf {
		return c
	}
	// Not a conditional OBLIGATION → only_if is meaningless. The constraint is
	// conditional iff it carries a single When OR any WhenAll atom(s) (a 1-element
	// WhenAll folds to When; a multi-atom WhenAll is a conjunction).
	//
	// OBLIGATION-ONLY (soundness): only_if is dropped on a PROHIBITION.
	// "do X only if C" (obligation) has a sound contrapositive ¬C → ¬X (a derived
	// prohibition). But "MUST NOT X only if C" (prohibition) has NO sound forcing
	// reading — ¬C → X is wrong; the most it licenses is ¬C → MAY-X, a permission,
	// which yields and can never create a contradiction. The engine's prohibition
	// contrapositive instead derived ¬C → MUST-X, manufacturing false positives on
	// the ubiquitous "MUST NOT X unless C" pattern (found on RFC 7232 §3 whole-doc:
	// two such prohibitions of one act, divergent guard vars, collided into a false
	// contradiction). Dropping only_if here is precision-monotonic and recall-safe:
	// the validated only_if recall flavor is obligation+only_if, and a prohibition's
	// only_if carries no sound contradiction to lose.
	if (c.When == nil && len(c.WhenAll) == 0) || c.Kind != KindObligation {
		c.OnlyIf = false
		return c
	}
	// Conjunction restriction: a genuine multi-atom conjunctive antecedent
	// has a disjunctive contrapositive the single-ref machinery cannot express,
	// so drop only_if. A 1-element WhenAll is exempt — it folds to a single When
	// whose contrapositive is well-formed.
	if len(c.WhenAll) > 1 {
		c.OnlyIf = false
	}
	return c
}

// NormalizeWhenAll enforces the WhenAll invariants at the dsl boundary,
// mirroring NormalizeOnlyIf / NormalizeMandate's
// drop-and-proceed boundary-normalization contract (it NEVER errors). It
// returns a copy of c and is pure and idempotent. The rules, in order:
//
//  1. When + WhenAll mutual exclusion (fold-into-WhenAll). If BOTH When and
//     WhenAll are set the constraint is malformed; rather than DROP one side
//     (dropping WhenAll loses the conjunction; dropping When loses the single
//     atom) we FOLD When into WhenAll as a leading atom and clear When. This is
//     drop-and-proceed in spirit — no rejection/error — and is information-
//     preserving, so it is the choice over reject-at-boundary. Subsequent
//     rules then apply to the merged WhenAll (a When+single-atom-WhenAll merge
//     can collapse straight back to a single When via rule 4 below).
//  2. Kind gating. WhenAll is meaningful ONLY on a conditional
//     obligation/prohibition (same domain as When). For any other Kind
//     (permission, timing, mutex, domain, mandate-bearing obligation included
//     under the obligation/prohibition gate only) it is dropped to nil, exactly
//     as NormalizeOnlyIf drops OnlyIf and NormalizeMandate drops Mandate off
//     their non-applicable kinds.
//  3. Dedup. Identical atoms (same Variable/Op/Value) within WhenAll are
//     collapsed to a single occurrence, order-preserved by first appearance.
//  4. Collapse. A 1-element WhenAll moves its sole atom to When and clears
//     WhenAll, so every single-condition path and all goldens stay
//     byte-identical. A 0-element WhenAll becomes nil.
func (c Constraint) NormalizeWhenAll() Constraint {
	// Rule 1: fold a stray When into WhenAll when both are set.
	if c.When != nil && len(c.WhenAll) > 0 {
		c.WhenAll = append([]Condition{*c.When}, c.WhenAll...)
		c.When = nil
	}

	if len(c.WhenAll) == 0 {
		c.WhenAll = nil
		return c
	}

	// Rule 2: WhenAll is meaningful only on a conditional obligation/prohibition.
	if c.Kind != KindObligation && c.Kind != KindProhibition {
		c.WhenAll = nil
		return c
	}

	// Rule 3: dedup identical atoms, preserving first-appearance order.
	seen := make(map[Condition]struct{}, len(c.WhenAll))
	deduped := make([]Condition, 0, len(c.WhenAll))
	for _, atom := range c.WhenAll {
		if _, dup := seen[atom]; dup {
			continue
		}
		seen[atom] = struct{}{}
		deduped = append(deduped, atom)
	}
	c.WhenAll = deduped

	// Rule 4: a 1-element WhenAll collapses back to a single When (byte-identity
	// with existing single-condition paths); 0 elements (unreachable here, but
	// defensive) becomes nil.
	switch len(c.WhenAll) {
	case 0:
		c.WhenAll = nil
	case 1:
		atom := c.WhenAll[0]
		c.When = &atom
		c.WhenAll = nil
	}
	return c
}

// Op enumerates the comparison operators a Condition may use. Restricted to
// equality and ordering on scalar values; compound conditions are split into
// multiple constraints by the LLM.
type Op string

const (
	OpEq Op = "=="
	OpNe Op = "!="
	OpLt Op = "<"
	OpLe Op = "<="
	OpGt Op = ">"
	OpGe Op = ">="
)

// NegateOp returns the comparison operator whose predicate is the logical
// NEGATION of op over a single (variable, value) pair: ==↔!=, <↔>=, <=↔>, >↔<=,
// >=↔<. The variable and value are unchanged by the flip, so a flat condition
// `v op k` negates to the flat condition `v NegateOp(op) k` — the single-flipped
// comparison the only_if contrapositive (lower) and the scope_antecedent repair
// both rely on. It is an INVOLUTION on the six enum operators
// (NegateOp(NegateOp(op)) == op).
//
// An operator OUTSIDE the enum is returned UNCHANGED — for such an input ¬C == C,
// which is a no-op, so the scope_antecedent repair rejects a non-enum Op up front
// (it must never offer a vacuous scope) rather than relying on this fallthrough.
// lower's unexported negateOp delegates here so the two never diverge; a
// lower-side test asserts the delegation across every Op.
func NegateOp(op Op) Op {
	switch op {
	case OpEq:
		return OpNe
	case OpNe:
		return OpEq
	case OpLt:
		return OpGe
	case OpLe:
		return OpGt
	case OpGt:
		return OpLe
	case OpGe:
		return OpLt
	default:
		return op
	}
}

// Condition is a single comparison: <Variable> <Op> <Value>. Value is carried
// as a string; the lowering pass interprets it as numeric or symbolic based on
// the variable's inferred sort.
type Condition struct {
	Variable string `json:"variable"`
	Op       Op     `json:"op"`
	Value    string `json:"value"`
}

// Bound enumerates the kinds of temporal bound a Timing may express.
type Bound string

const (
	BoundWithin  Bound = "within"  // 0 <= t <= Max
	BoundAfter   Bound = "after"   // t >= Min
	BoundBefore  Bound = "before"  // t <= Max (no lower bound)
	BoundBetween Bound = "between" // Min <= t <= Max
)

// Timing carries a temporal bound, canonicalised to seconds. The LLM emits
// (value, unit) pairs which the lift step normalises before persisting; the
// rest of the pipeline reads MinSec and MaxSec only.
type Timing struct {
	Bound   Bound  `json:"bound"`
	MinSec  *int   `json:"min_sec,omitempty"`
	MaxSec  *int   `json:"max_sec,omitempty"`
	Trigger string `json:"trigger,omitempty"`
}

// NormalizeUnit converts a (value, unit) pair to seconds. Units accepted:
// ms, s, m/min, h, d/day. Returns (0, false) on unknown units; callers should
// drop such timings rather than guess.
func NormalizeUnit(value int, unit string) (int, bool) {
	switch unit {
	case "ms":
		return value / 1000, true
	case "s", "sec", "second", "seconds":
		return value, true
	case "m", "min", "minute", "minutes":
		return value * 60, true
	case "h", "hr", "hour", "hours":
		return value * 3600, true
	case "d", "day", "days":
		return value * 86400, true
	}
	return 0, false
}
