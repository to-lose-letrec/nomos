package corpusgen

// messy_render.go is the deterministic prose NATURALIZER: it re-surfaces a
// Spec's paragraphs as messy-but-FAITHFUL natural language (via the lexicon.go
// synonym/modal layer) instead of the canonical dsl.Pretty rendering emit.go
// writes. It is the lift STRESSOR for the corpus — same line layout and gold
// spans as renderMarkdown, but each act/guard/modal is varied, and the two
// poles of a shared-action contradiction are deliberately given DIVERGENT
// action surfaces so a lifter must canonicalize them or miss the clash.
//
// SOUNDNESS BACKSTOP: a paragraph is naturalized ONLY when every constraint it
// carries maps cleanly onto the lexicon (a single-When ==-guard or unconditional
// obligation/prohibition, or a mutual_exclusion). Anything the lexicon cannot
// faithfully surface falls back to the paragraph's canonical Text VERBATIM, so
// the prose never misrepresents the constraints. Determinism: every variant
// index derives from seed plus stable positional/occurrence counters only — no
// rand, no time, no map-iteration-order dependence.

import (
	"strings"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// RenderMessy assembles a Spec's messy Markdown body under the SAME line-layout
// contract as renderMarkdown (heading on line 1, blank on line 2, then one
// blank-separated single-line paragraph per dsl.Paragraph at line 3+2*i), so the
// gold line spans still hold. Each paragraph is naturalized from its CONSTRAINTS
// when faithfully renderable, else its canonical Text is emitted verbatim. Output
// is byte-identical for the same (spec, seed).
func RenderMessy(spec Spec, seed int64) string {
	actIdx := assignActionIndices(spec, seed)

	var b strings.Builder
	b.WriteString("# ")
	b.WriteString(title(spec.Doc.SourceFile))
	b.WriteString("\n")

	for pi, p := range spec.Doc.Paragraphs {
		b.WriteString("\n") // blank separator before every paragraph
		b.WriteString(messyParagraph(p, pi, int(seed), actIdx))
		b.WriteString("\n")
	}
	return b.String()
}

// occKey is the stable positional identity of one constraint: its paragraph
// index and its position within that paragraph. Used to key the divergent-pole
// action-phrase index so a (spec, seed) pins each occurrence's surface.
type occKey struct{ pi, ci int }

// assignActionIndices implements the DIVERGENT POLES rule: it scans every
// constraint across the document in stable (paragraph, constraint) order and,
// for any Action appearing on >=2 constraints, gives the k-th occurrence the
// action-phrase index seed+k so the two pole surfaces DIVERGE. Singleton actions
// get index seed (a stable variant, no divergence pressure).
func assignActionIndices(spec Spec, seed int64) map[occKey]int {
	counts := map[string]int{}
	for _, p := range spec.Doc.Paragraphs {
		for _, c := range p.Constraints {
			if c.Action != "" {
				counts[c.Action]++
			}
		}
	}
	idx := map[occKey]int{}
	seen := map[string]int{}
	for pi, p := range spec.Doc.Paragraphs {
		for ci, c := range p.Constraints {
			if c.Action == "" {
				continue
			}
			if counts[c.Action] >= 2 {
				idx[occKey{pi, ci}] = int(seed) + seen[c.Action]
			} else {
				idx[occKey{pi, ci}] = int(seed)
			}
			seen[c.Action]++
		}
	}
	return idx
}

// messyParagraph naturalizes one paragraph from its constraints, or returns its
// canonical Text verbatim when any constraint is not faithfully renderable.
func messyParagraph(p dsl.Paragraph, pi, seed int, actIdx map[occKey]int) string {
	sentences := make([]string, 0, len(p.Constraints))
	for ci, c := range p.Constraints {
		ai := actIdx[occKey{pi, ci}]
		s, ok := messyConstraint(c, seed, ai)
		if !ok {
			return p.Text // soundness backstop: never misrepresent the constraints
		}
		sentences = append(sentences, s)
	}
	if len(sentences) == 0 {
		return p.Text
	}
	return strings.Join(sentences, " ")
}

// messyConstraint renders one constraint as a faithful natural sentence, or
// (_, false) when the lexicon cannot surface it — the caller then falls back to
// the canonical Text for the whole paragraph. seed feeds the modal/actor/guard
// variant indices; ai is the (possibly divergent) action-phrase index.
func messyConstraint(c dsl.Constraint, seed, ai int) (string, bool) {
	switch c.Kind {
	case dsl.KindObligation, dsl.KindProhibition:
		// Reject anything richer than a plain conditional/unconditional act: a
		// conjunctive guard, an only-if, a mandate, or a timing body cannot be
		// faithfully surfaced by the single-clause lexicon.
		if len(c.WhenAll) > 0 || c.OnlyIf || c.Mandate != nil || c.Timing != nil {
			return "", false
		}
		guard, ok := guardClause(c.When, seed)
		if !ok {
			return "", false
		}
		action := actionPhrase(c.Action, ai)
		actor := actorPhrase(c.Actor, seed)
		modal := obligationModal(seed)
		if c.Kind == dsl.KindProhibition {
			modal = prohibitionModal(seed)
		}
		body := actor + " " + modal + " " + action + "."
		if guard != "" {
			return guard + ", " + body, true
		}
		return capitalize(body), true
	case dsl.KindMutualExclusion:
		if len(c.WhenAll) > 0 || len(c.Excludes) != 1 {
			return "", false
		}
		guard, ok := guardClause(c.When, seed)
		if !ok {
			return "", false
		}
		a := actionPhrase(c.Action, seed)
		x := actionPhrase(c.Excludes[0], seed+1)
		body := actorPhrase(c.Actor, seed) + " must never " + a + " and " + x + " at the same time."
		if guard != "" {
			return guard + ", " + body, true
		}
		return capitalize(body), true
	default:
		return "", false
	}
}

// guardClause naturalizes an optional ==-When into a leading guard clause. It
// returns ("", true) for an absent guard (unconditional), the phrase for a
// lexicon-covered "var==val" guard, and ("", false) when the guard is present
// but its Op != "==" or the (var,val) pair is unmapped — signalling fallback.
func guardClause(when *dsl.Condition, seed int) (string, bool) {
	if when == nil {
		return "", true
	}
	if when.Op != dsl.OpEq {
		return "", false
	}
	g := guardPhrase(when.Variable, when.Value, seed)
	if g == "" {
		return "", false
	}
	return capitalize(g), true
}
