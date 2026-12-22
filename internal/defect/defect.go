// Package defect classifies Nomos's defect kinds from a paired
// (dsl.Document, solve.Result, lower.Script) triple. The triple is what
// cmd/nomos produces by running the pipeline end-to-end; defect.Classify
// is purely interpretive and does not invoke the solver itself.
//
// **What it detects:**
//
//   - Contradictions come from the solver: when Status == unsat, the
//     unsat core names map back to dsl.Constraints via
//     lower.Script.ConstraintByName; we group those constraints by
//     shared antecedent (when one exists) and emit one Defect per group.
//
//   - Gaps come from a structural pass over the document: a condition
//     variable that appears as an antecedent on one branch but never on
//     its negation is flagged as a potential gap. The heuristic is
//     conservative — it flags candidates rather than confirming them —
//     because confirming "no implementation exists for the negative
//     branch" generally requires understanding domain defaults the spec
//     elides.
//
// **What it does NOT detect: vacuous requirements.**
//
// Vacuous detection ("may X and may also not-X under the same antecedent
// without further constraint") is not implemented; it is a scope decision,
// not a representation gap (the DSL has a permission kind). KindVacuous
// remains as a reserved identifier, but `Classify` never emits a Defect
// with that kind. See testdata/pending/README.md for the parked fixture.
package defect

import (
	"fmt"
	"sort"
	"strings"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// Tier is a defect's confidence band, derived from its kind (proven vs.
// heuristic) and the lift-agreement of its source paragraphs.
type Tier string

const (
	TierHigh   Tier = "high"
	TierMedium Tier = "medium"
	TierLow    Tier = "low"
)

// Conflation flags a defect whose finding may conflate two distinct issues
// (e.g. a confident-but-wrong lift presenting as a clean contradiction). It
// is SEPARATE from Confidence: a defect can be Confidence=high AND
// Conflation=suspected at once — the confident-wrong-lift case. The zero
// value "" means unflagged. The status type lives in this package (rather
// than internal/conflation) so internal/conflation can depend on defect
// without a cycle; defect.Classify does NOT set it — the internal/conflation
// package stamps it post-classification.
type Conflation string

const ConflationSuspected Conflation = "suspected"

// Kind enumerates the defect classes Nomos reports.
type Kind string

const (
	KindContradiction Kind = "contradiction"
	KindGap           Kind = "gap"
	// KindVacuous is reserved; Classify never emits a Defect with this
	// kind. See the package doc comment.
	KindVacuous Kind = "vacuous"
)

// Defect is one classified finding. ParagraphHashes and ConstraintIDs are
// parallel; the report renderer cross-references them against dsl.Document
// to recover the source-file:line spans.
type Defect struct {
	Kind            Kind
	ParagraphHashes []string
	ConstraintIDs   []string
	Explanation     string

	// Confidence is the defect's tier, set by tierFor from Kind and
	// AgreementRatio. AgreementRatio is the MIN lift-agreement ratio over
	// the defect's source paragraphs (ungraded paragraphs count as 1.0,
	// i.e. unanimous).
	Confidence     Tier
	AgreementRatio float64

	// Conflation flags a defect as possibly conflating two distinct issues.
	// It is SEPARATE from Confidence: a defect can be Confidence=high AND
	// Conflation=suspected at once (the confident-wrong-lift case).
	// Classify does NOT set it (it stays the zero value ""); the
	// internal/conflation package stamps it post-classification.
	// ConflationReason is a short human-readable reason when flagged.
	Conflation       Conflation
	ConflationReason string

	// gapCond is the (variable, op, value) condition a gap defect was
	// raised on. Package-internal; used to de-dupe gaps against
	// contradiction antecedents. Nil for non-gap defects.
	gapCond *dsl.Condition
}

// Classify produces the defect list for a single document. The order is
// stable: contradictions first (grouped), then gaps (by variable name).
func Classify(doc dsl.Document, result solve.Result, script lower.Script) []Defect {
	var defects []Defect
	contradictions := classifyContradictions(doc, result, script)
	contradictions = append(contradictions, classifyPairContradictions(doc, result, script)...)
	contradictions = append(contradictions, classifyDomainContradictions(doc, result, script)...)
	contradictions = append(contradictions, classifyValueDistinctness(doc, result, script)...)
	defects = append(defects, contradictions...)
	defects = append(defects, dedupeGapsAgainstContradictions(classifyGaps(doc), contradictions, doc)...)

	// Score confidence once the final defect set (and its ParagraphHashes)
	// is settled. Build the hash → agreement-ratio lookup once.
	ratioByHash := agreementRatioByHash(doc)
	for i := range defects {
		ratio := minAgreementRatio(defects[i].ParagraphHashes, ratioByHash)
		defects[i].AgreementRatio = ratio
		defects[i].Confidence = tierFor(defects[i].Kind, ratio)
	}
	return defects
}

// agreementRatioByHash builds a paragraph-hash → lift-agreement-ratio
// lookup from the document. A paragraph with nil Agreement is UNGRADED and
// maps to 1.0 (treated as unanimous). Built once per Classify call.
func agreementRatioByHash(doc dsl.Document) map[string]float64 {
	out := make(map[string]float64, len(doc.Paragraphs))
	for _, p := range doc.Paragraphs {
		ratio := 1.0
		if p.Agreement != nil {
			ratio = p.Agreement.Ratio
		}
		out[p.Hash] = ratio
	}
	return out
}

// minAgreementRatio returns the MIN agreement ratio over the given source
// paragraph hashes. A hash not present in the lookup (no such paragraph) is
// treated as ungraded → 1.0, as is a paragraph with nil Agreement. A defect
// with no source paragraphs is treated as unanimous (1.0).
func minAgreementRatio(hashes []string, ratioByHash map[string]float64) float64 {
	min := 1.0
	for _, h := range hashes {
		r, ok := ratioByHash[h]
		if !ok {
			r = 1.0
		}
		if r < min {
			min = r
		}
	}
	return min
}

// tierFor maps (kind, min-agreement-ratio) to a confidence tier.
// A proven contradiction outranks a heuristic gap; unanimous
// agreement (ratio == 1.0) outranks a split lift.
//
//	contradiction + ratio == 1.0 → high
//	contradiction + ratio <  1.0 → medium
//	gap           + ratio == 1.0 → medium
//	gap           + ratio <  1.0 → low
//
// Kinds other than contradiction are treated as heuristic (gap-like).
func tierFor(kind Kind, ratio float64) Tier {
	unanimous := ratio >= 1.0
	if kind == KindContradiction {
		if unanimous {
			return TierHigh
		}
		return TierMedium
	}
	if unanimous {
		return TierMedium
	}
	return TierLow
}

// TierForStability maps (kind, stability) to a confidence tier, where
// stability is the fraction of perturbation trials in which the defect
// survived (1.0 == survived every trial, 0.0 == survived none). Like
// tierFor, a proven contradiction outranks a heuristic gap, and full
// survival outranks partial survival — but the bins are stability-based
// rather than lift-agreement-based, with an explicit mid-band for
// contradictions:
//
//	contradiction + stability == 1.0          → high
//	contradiction + 0.5 <= stability < 1.0    → medium
//	contradiction + stability < 0.5           → low
//	gap           + stability == 1.0          → medium
//	gap           + stability < 1.0           → low
//
// Boundaries: stability == 1.0 is the top bin; stability == 0.5 is medium
// for a contradiction but low for a gap. Kinds other than contradiction
// are treated as heuristic (gap-like).
func TierForStability(kind Kind, stability float64) Tier {
	full := stability >= 1.0
	if kind == KindContradiction {
		if full {
			return TierHigh
		}
		if stability >= 0.5 {
			return TierMedium
		}
		return TierLow
	}
	if full {
		return TierMedium
	}
	return TierLow
}

// dedupeGapsAgainstContradictions drops any gap whose condition is the
// exact (variable, op, value) antecedent of a contradiction. When a
// condition already drives a contradiction, the missing-negative-branch
// observation on that same condition is a redundant restatement of a
// finding the operator is already looking at — not a second finding.
//
// Matching is on the condition signature, not the unsat-core constraint
// set: a contradiction's core may name only some of the constraints that
// share the antecedent (e.g. a third paragraph repeats the condition
// without entering the core), but the gap is still about that one
// condition. The gap explanation carries its own (op, value), so we
// suppress when those match a contradiction antecedent exactly. A gap on
// a different value of the same variable is preserved.
func dedupeGapsAgainstContradictions(gaps, contradictions []Defect, doc dsl.Document) []Defect {
	if len(contradictions) == 0 {
		return gaps
	}

	// Build the set of antecedent signatures that drive a contradiction,
	// by resolving each contradiction's constraint IDs back to their
	// When conditions.
	whenByID := map[string]*dsl.Condition{}
	for _, p := range doc.Paragraphs {
		for _, c := range p.Constraints {
			whenByID[c.ID] = c.When
		}
	}
	contradictionAntecedents := map[string]bool{}
	for _, c := range contradictions {
		for _, id := range c.ConstraintIDs {
			if w := whenByID[id]; w != nil {
				contradictionAntecedents[condSig(*w)] = true
			}
		}
	}
	if len(contradictionAntecedents) == 0 {
		return gaps
	}

	kept := gaps[:0]
	for _, g := range gaps {
		if g.gapCond != nil && contradictionAntecedents[condSig(*g.gapCond)] {
			continue // condition already surfaced as a contradiction antecedent
		}
		kept = append(kept, g)
	}
	return kept
}

// condSig renders a Condition as a stable "<var> <op> <value>" key.
func condSig(c dsl.Condition) string {
	return c.Variable + " " + string(c.Op) + " " + c.Value
}

// antecedentSig renders a constraint's antecedent for an explanation: the
// single `when` condition, the `when_all` atoms joined with " and ", or ""
// for an unconditional constraint.
func antecedentSig(c dsl.Constraint) string {
	if c.When != nil {
		return condSig(*c.When)
	}
	atoms := make([]string, len(c.WhenAll))
	for i, a := range c.WhenAll {
		atoms[i] = condSig(a)
	}
	return strings.Join(atoms, " and ")
}

// classifyContradictions walks the unsat core, maps each named assertion
// back to its dsl.Constraint, and groups by shared antecedent. The grouping
// is what keeps the output readable when several constraints participate
// in one logical contradiction.
func classifyContradictions(doc dsl.Document, result solve.Result, script lower.Script) []Defect {
	if result.Status != solve.StatusUnsat {
		return nil
	}

	hashIndex := paragraphIndexByConstraintID(doc)

	// Each check-sat block is an independent satisfiability question (the
	// unconditional check, or one antecedent's push/pop block). An UNSAT
	// block is therefore a distinct contradiction, so we emit one defect
	// per block — NOT one per flattened union (which merges independent
	// contradictions) and NOT one per antecedent signature (which splits a
	// single contradiction whose constraints carry mixed antecedents, e.g.
	// an unconditional mutex jointly unsatisfiable with conditional
	// obligations). solve.Result.CoreBlocks preserves the per-block cores;
	// fall back to a single synthetic block for callers/tests that only
	// populate the flattened UnsatCore.
	//
	// This mutex-scope overlap (mutual_exclusion with When=nil dominating
	// obligations under a shared antecedent) is already detected here — no
	// separate "the mutex-scope check" detector is needed. The corpusgen mutex_scope
	// flavor (TestMutexScopeMeasurement) is the regression guard;
	blocks := result.CoreBlocks
	if len(blocks) == 0 && len(result.UnsatCore) > 0 {
		blocks = []solve.CoreBlock{{Names: result.UnsatCore}}
	}

	var defects []Defect
	anyResolved := false
	seenBlock := map[string]bool{}
	for _, blk := range blocks {
		var entries []entry
		var resolvedIDs []string
		for _, name := range blk.Names {
			c, ok := script.ConstraintByName[name]
			entries = append(entries, entry{Name: name, Constraint: c, Resolved: ok})
			if ok {
				resolvedIDs = append(resolvedIDs, c.ID)
			}
		}
		if len(resolvedIDs) == 0 {
			continue
		}
		anyResolved = true
		// Dedupe blocks with an identical resolved-constraint set: an
		// unconditional contradiction resurfaces inside every antecedent
		// push block, but it is one finding.
		sorted := append([]string(nil), resolvedIDs...)
		sort.Strings(sorted)
		key := strings.Join(sorted, "\x00")
		if seenBlock[key] {
			continue
		}
		seenBlock[key] = true
		defects = append(defects, buildContradictionDefect(entries, hashIndex))
	}

	// If nothing resolved anywhere, still emit a single defect citing the
	// raw names so a lowering/defect drift surfaces rather than swallows
	// the contradiction. DEFENSE-IN-DEPTH: the backstop fires even when the
	// core is EMPTY — a decided Status==unsat that classifies to ZERO defects
	// would let the caller exit 0 on a contradictory spec (a false green).
	// The empty-core arm is unreachable with today's lowering (every
	// assertion is :named, so an UNSAT always carries core names), but the
	// soundness invariant must not depend on that staying true.
	if !anyResolved {
		explanation := "Solver reported UNSAT but returned no unsat core; the contradiction could not be attributed to specific constraints and involves the document as a whole."
		if len(result.UnsatCore) > 0 {
			explanation = "Solver reported UNSAT but the core names did not resolve to constraint IDs. Raw core: " + strings.Join(result.UnsatCore, ", ")
		}
		return []Defect{{
			Kind:            KindContradiction,
			ParagraphHashes: nil,
			ConstraintIDs:   append([]string(nil), result.UnsatCore...),
			Explanation:     explanation,
		}}
	}
	return defects
}

// classifyPairContradictions surfaces the multi-antecedent contradictions that
// the per-check-block unsat-core pass cannot: an obligation and a prohibition
// on the SAME actor + SAME act but gated on DIFFERENT antecedents A and B that
// are JOINTLY SATISFIABLE. Such a pair leaves every ordinary check block SAT
// (each antecedent is evaluated alone), so it never enters result.CoreBlocks.
// The lowering instead emits, per candidate conflicting pair, a joint-
// satisfiability PROBE of A∧B (see lower.emitAntecedentPairBlocks); solve
// records each probe's verdict in result.PairProbes.
//
// THE PRECISION GATE is the probe verdict itself. The conflict on the shared
// act was established structurally during lowering, so the only open question
// is reachability: a probe that is SAT means A∧B is reachable — the conflicting
// world exists — a genuine contradiction. A probe that is UNSAT means A and B
// are mutually exclusive (e.g. state == open ∧ state == closed); the rules
// never co-apply, so it is NOT reported. This is what keeps the mutually-
// exclusive-antecedent control at zero false positives.
//
// Each reported defect cites BOTH paragraphs and BOTH antecedent conditions
// (via the shared buildContradictionDefect, which renders the two-antecedent
// "when A ... when B" explanation). It is deduped against the unsat-core
// contradictions by resolved-constraint-ID set so a conflict can never be
// double-reported.
func classifyPairContradictions(doc dsl.Document, result solve.Result, script lower.Script) []Defect {
	if len(result.PairProbes) == 0 {
		return nil
	}
	hashIndex := paragraphIndexByConstraintID(doc)

	var defects []Defect
	seen := map[string]bool{}
	for _, probe := range result.PairProbes {
		if !probe.Sat {
			continue // antecedents mutually exclusive — not a contradiction
		}
		name1, name2, ok := lower.ParsePairLabel(probe.Label)
		if !ok {
			continue
		}
		c1, ok1 := script.ConstraintByName[name1]
		c2, ok2 := script.ConstraintByName[name2]
		if !ok1 || !ok2 {
			continue // names did not resolve; nothing to attribute
		}
		ids := []string{c1.ID, c2.ID}
		sort.Strings(ids)
		key := strings.Join(ids, "\x00")
		if seen[key] {
			continue
		}
		seen[key] = true
		entries := []entry{
			{Name: name1, Constraint: c1, Resolved: true},
			{Name: name2, Constraint: c2, Resolved: true},
		}
		defects = append(defects, buildContradictionDefect(entries, hashIndex))
	}
	return defects
}

// classifyDomainContradictions surfaces a value-domain RATIO collision: a
// ceiling bound (e.g. default ≤ 0.75·Max) and an assignment (default == Max) on
// the SAME quantity whose conjunction is unsatisfiable over the reachable
// integer range. Like a pair probe, the arithmetic clash was
// established structurally during lowering (lower.emitDomainProbeBlocks
// synthesises the cleared inequality over the shared quantity Ints); solve
// records each candidate pair as a single-check DomainProbe.
//
// THE PRECISION GATE is a definitively-observed UNSAT: a probe is reported iff
// Decided && !Sat. A probe whose verdict was OBSERVED as UNSAT means the
// assignment provably violates the ceiling somewhere in the reachable range — a
// genuine contradiction. A probe that is SAT means the assignment fits under
// the ceiling (e.g. the satisfiable control default == Max/2, or a boundary value exactly
// at the ceiling), so it is NOT reported — this is what keeps the ratio-SAT and
// boundary controls at zero false positives. An UNDECIDED probe (`unknown`, or
// a verdict that never arrived because z3 was killed/truncated mid-stream) is
// skipped entirely: a recall cost, never a false positive — without the Decided
// gate a missing verdict is indistinguishable from an observed UNSAT and would
// launder into a "proven" contradiction.
//
// The single-variable domain clash (q ≥ 1 ∧ q ≤ 0) needs no classifier here: it
// lands in the unconditional check-sat and surfaces through classifyContradictions'
// existing unsat-core path (no new code, verified by test).
//
// Each reported defect cites BOTH constraints VERBATIM (the ceiling and the
// assignment) via the shared buildContradictionDefect, and is deduped by
// resolved-constraint-ID set so a collision can never be double-reported.
func classifyDomainContradictions(doc dsl.Document, result solve.Result, script lower.Script) []Defect {
	if len(result.DomainProbes) == 0 {
		return nil
	}
	hashIndex := paragraphIndexByConstraintID(doc)

	var defects []Defect
	seen := map[string]bool{}
	for _, probe := range result.DomainProbes {
		if !probe.Decided || probe.Sat {
			continue // undecided verdict, or assignment fits under the ceiling — not a contradiction
		}
		c1, ok1 := script.ConstraintByName[probe.CeilingName]
		c2, ok2 := script.ConstraintByName[probe.AssignName]
		if !ok1 || !ok2 {
			continue // names did not resolve; nothing to attribute
		}
		ids := []string{c1.ID, c2.ID}
		sort.Strings(ids)
		key := strings.Join(ids, "\x00")
		if seen[key] {
			continue
		}
		seen[key] = true
		entries := []entry{
			{Name: probe.CeilingName, Constraint: c1, Resolved: true},
			{Name: probe.AssignName, Constraint: c2, Resolved: true},
		}
		defects = append(defects, buildContradictionDefect(entries, hashIndex))
	}
	return defects
}

// classifyValueDistinctness surfaces a value-distinctness contradiction: two
// obligation MANDATES on the SAME single-valued outcome (same canonical actor +
// attribute) carrying DIFFERENT categorical values whose triggers are jointly
// reachable. The single-valued outcome cannot equal two distinct
// values at once. Like the permission probe, the clash was established
// structurally during lowering (lower.emitMandateProbeBlocks pairs two mandates
// on one outcome var with different value constants); solve records each pair as
// a TWO-CHECK MandateProbe — Check1Sat is trigger reachability, Check2Sat is the
// value-clash.
//
// THE PRECISION GATE is Check1Decided && Check1Sat && Check2Decided &&
// !Check2Sat: both sub-verdicts must be DEFINITIVELY OBSERVED. Check1 observed
// SAT proves the two triggers are jointly reachable; Check2 observed UNSAT
// proves that, in that reachable world, the outcome is pinned to two values the
// global value-distinct axiom makes unequal — a genuine contradiction. The
// controls each fail exactly one half: same value -> equal value constant ->
// not paired (no probe); different attribute -> distinct outcome vars -> not
// paired; mutually-exclusive triggers -> Check1 UNSAT; a lone mandate -> no
// partner to pair. None is reported. An UNDECIDED sub-check (`unknown`, or a
// verdict that never arrived) skips the probe: a recall cost, never a false
// positive — z3 killed mid-stream after check-1's sat previously left Check2Sat
// at its false zero value and fabricated a "proven" contradiction.
//
// No new defect kind: it reports KindContradiction, citing BOTH constraints
// VERBATIM via the shared buildContradictionDefect, and is deduped by
// resolved-constraint-ID set so a clash can never be double-reported.
func classifyValueDistinctness(doc dsl.Document, result solve.Result, script lower.Script) []Defect {
	if len(result.MandateProbes) == 0 {
		return nil
	}
	hashIndex := paragraphIndexByConstraintID(doc)

	var defects []Defect
	seen := map[string]bool{}
	for _, probe := range result.MandateProbes {
		if !(probe.Check1Decided && probe.Check1Sat && probe.Check2Decided && !probe.Check2Sat) {
			continue // undecided verdict, or not a genuine value-distinctness contradiction
		}
		c1, ok1 := script.ConstraintByName[probe.Name1]
		c2, ok2 := script.ConstraintByName[probe.Name2]
		if !ok1 || !ok2 {
			continue // names did not resolve; nothing to attribute
		}
		ids := []string{c1.ID, c2.ID}
		sort.Strings(ids)
		key := strings.Join(ids, "\x00")
		if seen[key] {
			continue
		}
		seen[key] = true
		entries := []entry{
			{Name: probe.Name1, Constraint: c1, Resolved: true},
			{Name: probe.Name2, Constraint: c2, Resolved: true},
		}
		defects = append(defects, buildContradictionDefect(entries, hashIndex))
	}
	return defects
}

// buildContradictionDefect turns one check-block's resolved core entries
// into a single contradiction Defect. Resolved entries are grouped by
// antecedent only to structure the explanation; the defect cites all of
// them. Single-antecedent (or all-unconditional) blocks keep the original
// phrasing; mixed-antecedent blocks get a per-clause scoped explanation.
func buildContradictionDefect(entries []entry, hashIndex map[string]string) Defect {
	type group struct {
		antecedent string
		entries    []entry
	}
	groupMap := map[string]*group{}
	groupOrder := []string{}
	paraSet := map[string]bool{}
	var ids []string
	for _, e := range entries {
		if !e.Resolved {
			continue
		}
		ids = append(ids, e.Constraint.ID)
		if h := hashIndex[e.Constraint.ID]; h != "" {
			paraSet[h] = true
		}
		sig := antecedentSig(e.Constraint)
		g, ok := groupMap[sig]
		if !ok {
			g = &group{antecedent: sig}
			groupMap[sig] = g
			groupOrder = append(groupOrder, sig)
		}
		g.entries = append(g.entries, e)
	}

	var explanation string
	if len(groupOrder) == 1 {
		explanation = buildContradictionExplanation(groupMap[groupOrder[0]].entries, groupOrder[0])
	} else {
		var b strings.Builder
		b.WriteString("The following constraints are jointly unsatisfiable: ")
		first := true
		for _, sig := range groupOrder {
			for _, e := range groupMap[sig].entries {
				if !first {
					b.WriteString("; ")
				}
				first = false
				scope := "unconditionally"
				if sig != "" {
					scope = "when " + sig
				}
				fmt.Fprintf(&b, "%s (%s on %s::%s, %s)", e.Constraint.ID, e.Constraint.Kind, e.Constraint.Actor, e.Constraint.Action, scope)
			}
		}
		b.WriteString(".")
		explanation = b.String()
	}

	return Defect{
		Kind:            KindContradiction,
		ParagraphHashes: setToSorted(paraSet),
		ConstraintIDs:   ids,
		Explanation:     explanation,
	}
}

// isDefinitional reports whether a constraint merely restates its own
// antecedent inside its action — i.e. it defines a state term rather
// than imposing an obligation. Example: action "consider full when
// entries > 1024" with When {cache_entries > 1024}. Such constraints
// must not seed undefined-negative-branch gaps: the spec is not obliged
// to specify behaviour for the negation of a *definition*; the gap, if
// any, belongs to the paragraphs that consume the defined state.
//
// The test is deliberately narrow: the action must contain BOTH the
// condition's literal value AND a conditional-clause cue ("when"/"if").
// A real imperative action ("evict LRU entry", "notify owner") satisfies
// neither, so this cannot suppress a genuine obligation's gap.
func isDefinitional(c dsl.Constraint) bool {
	if c.When == nil || c.Action == "" || c.When.Value == "" {
		return false
	}
	action := strings.ToLower(c.Action)
	if !strings.Contains(action, strings.ToLower(c.When.Value)) {
		return false
	}
	return strings.Contains(action, "when") || strings.Contains(action, "if")
}

// classifyGaps scans the document for condition variables that appear with
// only a single (Op, Value) signature, treating that as a candidate
// missing-branch. The heuristic is intentionally narrow — it
// surfaces a defect only when the variable appears in at least one
// constraint and there is no constraint with a contradictory (Op, Value)
// for the same variable.
// gapBooleanLiterals are values whose single-branch guard is NOT a gap: a boolean
// pole's complement is implicit, so the negative branch is covered by construction.
// Mirrors completeness.booleanLiterals (the values are CanonicalizeValue-normalized
// lowercase forms a guard carries).
var gapBooleanLiterals = map[string]bool{
	"true": true, "false": true,
	"yes": true, "no": true,
	"on": true, "off": true,
	"enabled": true, "disabled": true,
}

func classifyGaps(doc dsl.Document) []Defect {
	// Collect, per variable, the set of (Op, Value) signatures used, and
	// the constraint IDs / paragraph hashes that introduced each.
	type sig struct {
		Op    dsl.Op
		Value string
	}
	type usage struct {
		Signature  sig
		Constraint dsl.Constraint
		Paragraph  dsl.Paragraph
	}
	// First, collect the word tokens that appear in definitional
	// constraint actions. These are the state terms the spec explicitly
	// defines (e.g. "full" in "consider full when entries > 1024"). A
	// lone-conditional gap is only meaningful for a DEFINED state — see
	// the gating in the emit loop below.
	definedTerms := map[string]bool{}
	for _, p := range doc.Paragraphs {
		for _, c := range p.Constraints {
			if c.When == nil || !isDefinitional(c) {
				continue
			}
			for _, tok := range strings.Fields(strings.ToLower(c.Action)) {
				definedTerms[tok] = true
			}
		}
	}

	byVar := map[string][]usage{}
	for _, p := range doc.Paragraphs {
		for _, c := range p.Constraints {
			if c.When == nil {
				continue
			}
			if isDefinitional(c) {
				// A constraint whose action restates its own condition is a
				// definition ("the cache is considered full when entries >
				// 1024"), not a real obligation. It should not seed a gap on
				// its own condition variable — the gap belongs to the
				// paragraph that *uses* the defined state, not the one that
				// defines it.
				continue
			}
			byVar[c.When.Variable] = append(byVar[c.When.Variable], usage{
				Signature:  sig{Op: c.When.Op, Value: c.When.Value},
				Constraint: c,
				Paragraph:  p,
			})
		}
	}

	// For each variable, count the unique (Op, Value) signatures.
	var defects []Defect
	vars := make([]string, 0, len(byVar))
	for v := range byVar {
		vars = append(vars, v)
	}
	sort.Strings(vars)
	for _, v := range vars {
		uses := byVar[v]
		unique := map[sig]bool{}
		for _, u := range uses {
			unique[u.Signature] = true
		}
		if len(unique) > 1 {
			continue // at least two branches covered; not a gap
		}
		// Single signature → candidate gap on the negative branch, but
		// only meaningful for a state the spec actually DEFINES. An inline
		// lone conditional with no definition ("notify when account
		// locked") is self-contained — the author is not obliged to
		// specify a "when not locked" branch. A gated obligation on a
		// defined state ("evict when cache full", where "full" is defined
		// as entries > 1024) has a genuine undefined negative branch. We
		// gate on whether the condition's value is a defined term; this is
		// what separates the true gap from the benign lone conditionals
		// that the structural heuristic would otherwise over-flag.
		one := uses[0].Signature
		// A boolean-valued guard never gaps: a single branch (e.g. var == false)
		// has an IMPLICIT complementary branch (var == true), so the negative side
		// is covered by construction, not undefined. Without this, a definitional
		// constraint that merely MENTIONS "false"/"true" makes that literal a
		// "defined term", and then EVERY single-branch boolean guard cry-wolfs a
		// gap — observed on RFC 7233 (content_range_valid==false, etc.). Mirrors
		// completeness.booleanLiterals; keeps the gap class to genuine
		// multi-valued defined states ("full", "degraded"), never boolean poles.
		if gapBooleanLiterals[strings.ToLower(one.Value)] {
			continue
		}
		if !definedTerms[strings.ToLower(one.Value)] {
			continue
		}
		// Collect the witnessing constraint IDs and paragraphs.
		paraSet := map[string]bool{}
		var ids []string
		for _, u := range uses {
			ids = append(ids, u.Constraint.ID)
			paraSet[u.Paragraph.Hash] = true
		}
		sort.Strings(ids)
		explanation := fmt.Sprintf(
			"Variable %q is constrained only when %s %s %q. No constraint covers the negative branch; behaviour on that branch is undefined.",
			v, v, one.Op, one.Value,
		)
		defects = append(defects, Defect{
			Kind:            KindGap,
			ParagraphHashes: setToSorted(paraSet),
			ConstraintIDs:   ids,
			Explanation:     explanation,
			gapCond:         &dsl.Condition{Variable: v, Op: one.Op, Value: one.Value},
		})
	}
	return defects
}

// paragraphIndexByConstraintID maps each constraint ID in the document to
// the hash of its owning paragraph. Used to thread defects back to source.
func paragraphIndexByConstraintID(doc dsl.Document) map[string]string {
	out := make(map[string]string)
	for _, p := range doc.Paragraphs {
		for _, c := range p.Constraints {
			out[c.ID] = p.Hash
		}
	}
	return out
}

// buildContradictionExplanation produces a one-paragraph rationale citing
// the constraint kinds and the shared antecedent (if any). The renderer
// can produce richer output by also quoting the lifted DSL; this string
// is the minimum-viable explanation for callers that want plain prose.
func buildContradictionExplanation(entries []entry, antecedent string) string {
	if len(entries) == 0 {
		return "Solver reported UNSAT with an empty resolved core."
	}
	var b strings.Builder
	if antecedent != "" {
		fmt.Fprintf(&b, "Under the antecedent %s, the following constraints are jointly unsatisfiable: ", antecedent)
	} else {
		b.WriteString("Unconditionally, the following constraints are jointly unsatisfiable: ")
	}
	for i, e := range entries {
		if i > 0 {
			b.WriteString("; ")
		}
		fmt.Fprintf(&b, "%s (%s on %s::%s)", e.Constraint.ID, e.Constraint.Kind, e.Constraint.Actor, e.Constraint.Action)
	}
	b.WriteString(".")
	return b.String()
}

type entry struct {
	Name       string
	Constraint dsl.Constraint
	Resolved   bool
}

// setToSorted converts a string-set map to a sorted slice.
func setToSorted(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
