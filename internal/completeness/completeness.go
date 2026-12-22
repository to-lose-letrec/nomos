// Package completeness holds the read-only opt-in completeness prober.
// It is the FOURTH read-only question
// channel, a SIBLING to internal/interpret, internal/actionidentity, and
// internal/ambiguity: a separate question channel that NEVER writes defects or
// touches verdicts. It covers the open-world completeness
// class of requirements analysis — "a value the spec references but never governs is a coverage gap."
//
// THE PRECISION TRIGGER (spec-evidenced, LOAD-BEARING): the prober
// does NOT ask "is there another value?" on every >=2-case partition (that
// floods every partial spec). For each canonical guard variable X it computes
// MENTIONED(X) — every value the doc NAMES via a categorical == anywhere (guard
// atoms, KindValueDomain bounds, ValueMandates) — and COVERED(X) — every value
// some requirement actually GATES on. It fires one question per value in
// MENTIONED(X) \ COVERED(X): the spec itself supplied the evidence the value is
// in-domain, yet no behavior is owed for it. A value never named is never asked
// about (the method==GET/POST-without-PUT flood is defeated by construction).
//
// Binary/boolean variables are EXCLUDED: {true, false} partitions the space, so
// the complement of a single guarded pole is implicit — never a gap.
//
// THE DELIBERATE DIFFERENCE from the solver-gated siblings (interpret,
// actionidentity): this prober is NOT z3-gated. An open-world coverage gap is
// not a logical claim z3 can prove; it is a structural observation over the
// lift, exactly like ambiguity dispersion. So it surfaces questions even on a
// z3-absent run, and Probe takes no ctx and no solver.
//
// READ-ONLY invariant: Probe returns only Questions. It never constructs a
// defect.Defect and is never consulted by the classifier. defects[],
// paragraphs[] verdicts, and coverage are byte-identical with or without it.
package completeness

import (
	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// Side is one covered case OR the uncovered value, carrying enough provenance
// for the renderer to recover a span/line. For a covered case ParagraphHash and
// ConstraintID locate the governing requirement and Governed is true; for the
// single uncovered value they are empty and Governed is false. Value is the
// canonical value this side represents.
type Side struct {
	ParagraphHash string
	ConstraintID  string
	Value         string
	Governed      bool
}

// Question is one surfaced coverage gap: canonical variable X has named value v
// (UncoveredValue) that no requirement governs. VariableCanonical is the
// CanonicalizeAttribute(X) dedup/condition key. Sides lists the covered cases
// (Governed=true, document order) then the uncovered value (Governed=false).
type Question struct {
	VariableCanonical string
	UncoveredValue    string
	Sides             []Side
}

// booleanLiterals is the small canonical set used to detect binary/boolean
// variables: a variable whose entire MENTIONED set is drawn from
// these poles is exhaustive by construction and never fires. The values are
// already CanonicalizeValue-normalized (lowercase, separator-folded), so a
// membership test runs against the canonical value directly.
var booleanLiterals = map[string]bool{
	"true": true, "false": true,
	"yes": true, "no": true,
	"on": true, "off": true,
	"enabled": true, "disabled": true,
}

// mentionedValue records one named value of a variable with provenance enough
// to render it as the uncovered side: the canonical value and the paragraph it
// was first named in (document order), used only for span recovery when the
// value turns out to be ungoverned.
type mentionedValue struct {
	value     string // canonical
	firstHash string // paragraph hash of first mention (document order)
}

// coveredValue records one value a requirement governs, with the governing
// requirement's provenance so the covered sides can recover spans.
type coveredValue struct {
	hash         string
	constraintID string
}

// Probe returns the completeness questions for doc. It is pure, deterministic,
// and READ-ONLY: it never mutates doc and never produces a defect or verdict. It
// is NOT z3-gated (no ctx, no solver) — an open-world coverage gap is a
// structural observation over the lift, not a solver claim.
//
// It walks doc.Paragraphs in document order, building per canonical variable:
//
//	MENTIONED(X) = every canonical value X is named with via == across guard
//	              When/WhenAll atoms, KindValueDomain bounds, and ValueMandates.
//	COVERED(X)   = every canonical value some requirement GATES on (a == guard
//	              atom in its When or WhenAll).
//
// and emits one Question per value in MENTIONED(X) \ COVERED(X), EXCLUDING
// variables whose entire MENTIONED set is boolean literals. Variables and values
// are keyed through dsl.CanonicalizeAttribute / dsl.CanonicalizeValue (the
// separator/case-only canons — NO synonym fold), so surface variants of the
// same variable/value join while genuinely distinct codes stay distinct.
func Probe(doc dsl.Document) []Question {
	// Per canonical variable: ordered list of distinct mentioned values (first
	// appearance wins for provenance) plus a membership set for dedup, and the
	// covered-value set with provenance. mentionedOrder/coveredOrder preserve
	// document order for determinism.
	type varState struct {
		mentioned     []mentionedValue
		mentionedSeen map[string]bool
		covered       map[string]coveredValue
		coveredOrder  []string
	}
	// Variable encounter order, so questions emit in document order of the
	// variable's first mention.
	var varOrder []string
	states := map[string]*varState{}

	get := func(rawVar string) *varState {
		key := dsl.CanonicalizeAttribute(rawVar)
		st, ok := states[key]
		if !ok {
			st = &varState{
				mentionedSeen: map[string]bool{},
				covered:       map[string]coveredValue{},
			}
			states[key] = st
			varOrder = append(varOrder, key)
		}
		return st
	}

	addMentioned := func(rawVar, rawVal, hash string) {
		if rawVar == "" {
			return
		}
		v := dsl.CanonicalizeValue(rawVal)
		if v == "" {
			return
		}
		st := get(rawVar)
		if st.mentionedSeen[v] {
			return
		}
		st.mentionedSeen[v] = true
		st.mentioned = append(st.mentioned, mentionedValue{value: v, firstHash: hash})
	}

	addCovered := func(rawVar, rawVal, hash, constraintID string) {
		if rawVar == "" {
			return
		}
		v := dsl.CanonicalizeValue(rawVal)
		if v == "" {
			return
		}
		st := get(rawVar)
		// A == guard both NAMES the value (MENTIONED) and GOVERNS it (COVERED).
		addMentioned(rawVar, rawVal, hash)
		if _, ok := st.covered[v]; ok {
			return
		}
		st.covered[v] = coveredValue{hash: hash, constraintID: constraintID}
		st.coveredOrder = append(st.coveredOrder, v)
	}

	for _, p := range doc.Paragraphs {
		for _, c := range p.Constraints {
			// Surface 1: guard atoms (When + every WhenAll atom). An == guard
			// both names and governs the value.
			for _, cond := range guardAtoms(c) {
				if cond.Op == dsl.OpEq {
					addCovered(cond.Variable, cond.Value, p.Hash, c.ID)
				}
			}
			// Surface 2: domain bounds (a standalone == domain fact names the
			// value but governs no behavior on its own).
			if c.Kind == dsl.KindValueDomain && c.Bound != nil && c.Bound.Op == dsl.OpEq {
				addMentioned(c.Bound.Var, c.Bound.Value, p.Hash)
			}
			// Surface 3: mandates (a "must be V" obligation names V).
			if c.Kind == dsl.KindObligation && c.Mandate != nil {
				addMentioned(c.Mandate.Attribute, c.Mandate.Value, p.Hash)
			}
		}
	}

	var out []Question
	for _, key := range varOrder {
		st := states[key]
		if allBoolean(st.mentioned) {
			continue
		}
		// Covered sides are the governed values in document order (shared by every
		// question on this variable — the author sees what IS covered).
		coveredSides := make([]Side, 0, len(st.coveredOrder))
		for _, v := range st.coveredOrder {
			cv := st.covered[v]
			coveredSides = append(coveredSides, Side{
				ParagraphHash: cv.hash,
				ConstraintID:  cv.constraintID,
				Value:         v,
				Governed:      true,
			})
		}
		for _, mv := range st.mentioned {
			if _, governed := st.covered[mv.value]; governed {
				continue
			}
			sides := make([]Side, 0, len(coveredSides)+1)
			sides = append(sides, coveredSides...)
			sides = append(sides, Side{
				ParagraphHash: mv.firstHash,
				Value:         mv.value,
				Governed:      false,
			})
			out = append(out, Question{
				VariableCanonical: key,
				UncoveredValue:    mv.value,
				Sides:             sides,
			})
		}
	}
	return out
}

// guardAtoms returns every guard condition a constraint carries: its single
// When (if any) plus every WhenAll atom. After dsl normalization When and
// WhenAll are mutually exclusive, but reading both is robust and order-stable.
func guardAtoms(c dsl.Constraint) []dsl.Condition {
	atoms := make([]dsl.Condition, 0, 1+len(c.WhenAll))
	if c.When != nil {
		atoms = append(atoms, *c.When)
	}
	atoms = append(atoms, c.WhenAll...)
	return atoms
}

// allBoolean reports whether every mentioned value is a boolean literal — the
// binary/boolean exclusion. An empty set returns true so a
// variable that named nothing categorical never fires (it has no difference to
// emit anyway, but this keeps the guard explicit). The values are already
// canonical, so membership is a direct lookup.
func allBoolean(mentioned []mentionedValue) bool {
	for _, mv := range mentioned {
		if !booleanLiterals[mv.value] {
			return false
		}
	}
	return true
}
