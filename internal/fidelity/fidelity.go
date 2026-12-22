package fidelity

import (
	"sort"
	"strings"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// fieldCount is a match/total tally over the aligned constraint pairs for a
// single field. Total counts every aligned pair (a pair is one predicted
// constraint matched to one gold constraint); Match counts the pairs whose
// values for this field are equal under the field's equality rule.
type fieldCount struct {
	Match int
	Total int
}

// Report aggregates field-level attribution fidelity between a gold lift and a
// predicted lift. Two granularities are tracked:
//
//   - Constraint-level strict exact-match: a predicted constraint is "exact"
//     iff its dsl.CanonicalConstraintKey equals some gold constraint's key.
//     This is the unforgiving headline metric; Precision/Recall summarise it.
//   - Field-level over ALIGNED pairs: of the predicted/gold constraints that
//     were paired (see Score), how often each field agrees. This explains
//     *where* an inexact prediction went wrong (right actor, wrong timing,
//     etc.) rather than collapsing the whole constraint to a miss.
type Report struct {
	// Strict constraint-level exact-match counts.
	ExactMatches int // predicted constraints whose canonical key hit a gold key
	PredTotal    int // total predicted constraints across all paragraphs
	GoldTotal    int // total gold constraints across all paragraphs

	// FP / FN over the greedy alignment (see Score). FP is predicted
	// constraints left unpaired; FN is gold constraints left unpaired. These
	// count constraints that had no acceptable partner at all, which is a
	// coarser signal than the per-field tallies (those only range over the
	// pairs that *did* align).
	FP int
	FN int

	// Per-field match/total over aligned pairs. Excludes is compared as a set;
	// When and Timing are nil-aware pointer compares.
	Kind     fieldCount
	Actor    fieldCount
	Action   fieldCount
	When     fieldCount
	Timing   fieldCount
	Excludes fieldCount

	// Near-miss counts for the free-text fields. A near-miss is exact-unequal
	// but normalize-equal (see normalize). It is deliberately isolated from
	// both Match and the implicit error count: a near-miss means the model got
	// the substance right but tripped on casing/whitespace/a leading article,
	// which is a different failure mode from a genuinely wrong value and should
	// not be silently credited as a clean match nor penalised as a clean miss.
	// Only Action and When.Value are free-text enough to warrant this.
	ActionNearMiss    int
	WhenValueNearMiss int
}

// StrictPrecision is exact predicted constraints over all predicted
// constraints. Zero predictions yields 0 (vacuously no precision claim).
func (r Report) StrictPrecision() float64 {
	if r.PredTotal == 0 {
		return 0
	}
	return float64(r.ExactMatches) / float64(r.PredTotal)
}

// StrictRecall is exact predicted constraints over all gold constraints. Zero
// gold yields 0.
func (r Report) StrictRecall() float64 {
	if r.GoldTotal == 0 {
		return 0
	}
	return float64(r.ExactMatches) / float64(r.GoldTotal)
}

// Score aligns predicted constraints to gold constraints per paragraph hash and
// produces field-level attribution counts.
//
// Alignment is greedy best-match: within a paragraph, all candidate
// (predicted, gold) pairs are scored by field-distance (the number of fields on
// which they differ), and pairs are committed in ascending-distance order,
// each constraint consuming at most one partner. A pair is only a *candidate*
// at all if it shares Kind AND Actor — the minimum-similarity floor. Without a
// floor, greedy matching would happily pair an obligation for actor A with a
// timing constraint for actor B merely because every other field also differs
// equally; such a pairing carries no attribution signal and would pollute the
// per-field tallies. Kind+Actor is the cheapest pair of fields that establishes
// "these two constraints are plausibly the same requirement."
//
// Constraints left unpaired are charged as FP (unmatched predicted) or FN
// (unmatched gold). A paragraph hash present in only one map contributes all of
// that side's constraints as FP or FN accordingly.
//
// Strict exact-match (Precision/Recall) is computed independently of alignment:
// a predicted constraint is exact iff its canonical key is present in the
// gold-key multiset for the same paragraph.
func Score(gold, pred map[string]dsl.Paragraph) Report {
	var r Report

	// Stable iteration over the union of paragraph hashes keeps the greedy
	// alignment deterministic (map order is not).
	hashes := unionKeys(gold, pred)

	for _, h := range hashes {
		gp, hasGold := gold[h]
		pp, hasPred := pred[h]

		r.GoldTotal += len(gp.Constraints)
		r.PredTotal += len(pp.Constraints)

		// Strict exact-match: count predicted constraints whose canonical key
		// hits a gold key, consuming each gold key at most once so duplicate
		// predictions cannot all claim a single gold constraint.
		r.ExactMatches += countExact(gp.Constraints, pp.Constraints)

		switch {
		case hasGold && !hasPred:
			r.FN += len(gp.Constraints)
			continue
		case hasPred && !hasGold:
			r.FP += len(pp.Constraints)
			continue
		}

		r.accumulateAligned(gp.Constraints, pp.Constraints)
	}

	return r
}

// accumulateAligned greedily pairs pred→gold within one paragraph and folds the
// per-field and FP/FN counts into r.
func (r *Report) accumulateAligned(gold, pred []dsl.Constraint) {
	type candidate struct {
		pi, gi int
		dist   int
	}

	var cands []candidate
	for pi := range pred {
		for gi := range gold {
			// Minimum-similarity floor: only same Kind and same Actor are
			// matchable at all. See Score's doc comment.
			if pred[pi].Kind != gold[gi].Kind || pred[pi].Actor != gold[gi].Actor {
				continue
			}
			cands = append(cands, candidate{pi: pi, gi: gi, dist: fieldDistance(pred[pi], gold[gi])})
		}
	}

	// Commit in ascending field-distance order. Ties broken by index for
	// determinism. Each predicted and each gold constraint is consumed once.
	sort.SliceStable(cands, func(a, b int) bool {
		if cands[a].dist != cands[b].dist {
			return cands[a].dist < cands[b].dist
		}
		if cands[a].pi != cands[b].pi {
			return cands[a].pi < cands[b].pi
		}
		return cands[a].gi < cands[b].gi
	})

	predUsed := make([]bool, len(pred))
	goldUsed := make([]bool, len(gold))
	for _, c := range cands {
		if predUsed[c.pi] || goldUsed[c.gi] {
			continue
		}
		predUsed[c.pi] = true
		goldUsed[c.gi] = true
		r.scorePair(pred[c.pi], gold[c.gi])
	}

	for pi := range pred {
		if !predUsed[pi] {
			r.FP++
		}
	}
	for gi := range gold {
		if !goldUsed[gi] {
			r.FN++
		}
	}
}

// scorePair folds one aligned (predicted, gold) pair into the per-field tallies
// and the free-text near-miss buckets.
func (r *Report) scorePair(p, g dsl.Constraint) {
	r.Kind.Total++
	if p.Kind == g.Kind {
		r.Kind.Match++
	}

	r.Actor.Total++
	if p.Actor == g.Actor {
		r.Actor.Match++
	}

	r.Action.Total++
	switch {
	case p.Action == g.Action:
		r.Action.Match++
	case normalize(p.Action) == normalize(g.Action):
		// Exact-unequal but normalize-equal: a near-miss, neither match nor
		// clean error.
		r.ActionNearMiss++
	}

	r.When.Total++
	switch {
	case conditionsEqual(p.When, g.When):
		r.When.Match++
	case p.When != nil && g.When != nil &&
		p.When.Variable == g.When.Variable && p.When.Op == g.When.Op &&
		p.When.Value != g.When.Value &&
		normalize(p.When.Value) == normalize(g.When.Value):
		// The condition agrees on variable and operator and differs only in a
		// normalize-equal value: a When.Value near-miss. Restricting the
		// near-miss to same-variable/same-op keeps it a value-text artifact
		// rather than crediting a structurally different condition.
		r.WhenValueNearMiss++
	}

	r.Timing.Total++
	if timingsEqual(p.Timing, g.Timing) {
		r.Timing.Match++
	}

	r.Excludes.Total++
	if excludesEqual(p.Excludes, g.Excludes) {
		r.Excludes.Match++
	}
}

// fieldDistance is the number of fields on which two constraints differ, under
// each field's equality rule. Lower means more similar; it drives greedy
// pairing. Free-text near-misses count as differences here (they are not exact
// equality), so an exact pair always out-ranks a near-miss pair.
func fieldDistance(a, b dsl.Constraint) int {
	d := 0
	if a.Kind != b.Kind {
		d++
	}
	if a.Actor != b.Actor {
		d++
	}
	if a.Action != b.Action {
		d++
	}
	if !conditionsEqual(a.When, b.When) {
		d++
	}
	if !timingsEqual(a.Timing, b.Timing) {
		d++
	}
	if !excludesEqual(a.Excludes, b.Excludes) {
		d++
	}
	return d
}

// countExact counts predicted constraints whose canonical key matches a gold
// constraint's key, consuming each gold key at most once.
func countExact(gold, pred []dsl.Constraint) int {
	goldKeys := make(map[string]int, len(gold))
	for _, g := range gold {
		goldKeys[dsl.CanonicalConstraintKey(g)]++
	}
	n := 0
	for _, p := range pred {
		k := dsl.CanonicalConstraintKey(p)
		if goldKeys[k] > 0 {
			goldKeys[k]--
			n++
		}
	}
	return n
}

// conditionsEqual is a nil-aware compare of two *Condition: both nil is equal;
// one nil is unequal; otherwise every field must match.
func conditionsEqual(a, b *dsl.Condition) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Variable == b.Variable && a.Op == b.Op && a.Value == b.Value
}

// timingsEqual is a nil-aware compare of two *Timing, including the optional
// MinSec/MaxSec pointers.
func timingsEqual(a, b *dsl.Timing) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Bound == b.Bound &&
		intPtrEqual(a.MinSec, b.MinSec) &&
		intPtrEqual(a.MaxSec, b.MaxSec) &&
		a.Trigger == b.Trigger
}

func intPtrEqual(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// excludesEqual compares Excludes as a set: order- and duplicate-insensitive.
func excludesEqual(a, b []string) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	sa := make(map[string]struct{}, len(a))
	for _, s := range a {
		sa[s] = struct{}{}
	}
	sb := make(map[string]struct{}, len(b))
	for _, s := range b {
		sb[s] = struct{}{}
	}
	if len(sa) != len(sb) {
		return false
	}
	for s := range sa {
		if _, ok := sb[s]; !ok {
			return false
		}
	}
	return true
}

// normalize lowercases, collapses internal whitespace runs to single spaces,
// and strips a single leading article (a|an|the followed by a space). It is the
// equivalence used to classify free-text near-misses, isolating casing /
// spacing / leading-article differences from substantive ones.
func normalize(s string) string {
	s = strings.ToLower(s)
	s = strings.Join(strings.Fields(s), " ")
	for _, art := range []string{"a ", "an ", "the "} {
		if strings.HasPrefix(s, art) {
			s = s[len(art):]
			break // strip at most one leading article
		}
	}
	return s
}

// unionKeys returns the sorted union of the two maps' keys for deterministic
// iteration.
func unionKeys(a, b map[string]dsl.Paragraph) []string {
	seen := make(map[string]struct{}, len(a)+len(b))
	for k := range a {
		seen[k] = struct{}{}
	}
	for k := range b {
		seen[k] = struct{}{}
	}
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
