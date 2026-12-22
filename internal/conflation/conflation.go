// Package conflation stamps a post-classification heuristic onto
// contradiction defects: did the lift COLLAPSE two distinct prose
// requirements onto one (action, antecedent), manufacturing a spurious
// contradiction?
//
// The tell. A genuine contradiction and a conflation BOTH present as two
// constraints sharing the same (action, when) signature with opposing
// deontics ("X" vs "not X"). They are indistinguishable at the constraint
// level — that is exactly why the solver reports UNSAT for both. The signal
// that separates them lives upstream, in the PROSE: a genuine contradiction
// arises from paragraphs that say nearly the same thing ("...shall hold all
// signals red." / "...shall not hold all signals red."), whereas a
// conflation arises from paragraphs that say DIFFERENT things ("...token is
// valid, forward the request." / "...token is expired, reject the request.")
// which the lift wrongly flattened to one signature. So we flag a
// contradiction as a suspected conflation iff BOTH hold:
//
//	(1) STRUCTURAL COLLAPSE: >=2 of its constraints come from DISTINCT
//	    source paragraphs yet share an IDENTICAL (action, when) signature.
//	(2) PROSE DIVERGENCE: the Jaccard overlap of those distinct paragraphs'
//	    normalized content tokens is BELOW jaccardThreshold.
//
// Why a "groundedness" framing was rejected. An earlier design tried to flag
// contradictions whose lifted action was not "grounded" in the source prose.
// That was rejected: groundedness is unmeasurable without a
// gold alignment, and every lift is by construction a lossy paraphrase, so
// the check fired on everything. This reframe measures a RELATIVE quantity
// (do the two collapsed paragraphs resemble each other?) which needs no
// gold, and only ever fires when a collapse actually occurred.
//
// Conflation is SEPARATE from Confidence: a confident-but-wrong lift can be
// Confidence=high AND Conflation=suspected at once. This package only stamps
// defect.Conflation / defect.ConflationReason; it never changes Confidence.
package conflation

import (
	"fmt"
	"sort"
	"strings"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// jaccardThreshold is the prose-overlap ceiling below which two collapsed
// paragraphs count as DIVERGENT (condition 2). Empirically calibrated against
// the two canonical cases (see conflation_test.go, which asserts the actual
// values cleanly straddle this constant):
//
//	conflation  (divergent prose, "forward"/"reject")      Jaccard ~0.43
//	genuine     (near-identical prose, "...red"/"not ...red") Jaccard ~0.89
//
// 0.5 sits in the wide gap between them. The choice of Jaccard (over, say,
// cosine or edit distance) is for its zero-tuning, set-based interpretability:
// "what fraction of the combined vocabulary do the two paragraphs share?" — no
// term weighting or vectorisation to justify on this small a corpus.
const jaccardThreshold = 0.5

// Flag returns defects with each KindContradiction defect's Conflation /
// ConflationReason stamped per the two-condition heuristic in the package
// doc. Non-contradiction defects pass through untouched, as do contradictions
// that fail either condition (they keep the zero-value Conflation "").
func Flag(doc dsl.Document, defects []defect.Defect) []defect.Defect {
	// constraint ID -> its (action, when) signature and source paragraph.
	byID := map[string]constraintSrc{}
	for _, p := range doc.Paragraphs {
		for _, c := range p.Constraints {
			byID[c.ID] = constraintSrc{sig: actionWhenSig(c), hash: p.Hash, text: p.Text}
		}
	}

	out := make([]defect.Defect, len(defects))
	copy(out, defects)
	for i := range out {
		if out[i].Kind != defect.KindContradiction {
			continue
		}
		if reason, ok := suspect(out[i], byID); ok {
			out[i].Conflation = defect.ConflationSuspected
			out[i].ConflationReason = reason
		}
	}
	return out
}

// constraintSrc is a constraint's (action, when) signature plus its source
// paragraph's hash and prose, resolved once in Flag.
type constraintSrc struct {
	sig  string
	hash string
	text string
}

// paragraph carries a collapsed source paragraph: its hash and its prose.
type paragraph struct {
	hash string
	text string
}

// suspect evaluates the two conditions for one contradiction defect and, when
// both hold, returns the ConflationReason. The map argument resolves the
// defect's constraint IDs to (signature, paragraph).
func suspect(d defect.Defect, byID map[string]constraintSrc) (string, bool) {
	// Condition (1): group the defect's constraints by (action, when)
	// signature, recording the DISTINCT source paragraphs per signature. A
	// collapse is a signature carrying >=2 distinct paragraph hashes.
	type bucket struct {
		seen  map[string]bool
		paras []paragraph
	}
	bySig := map[string]*bucket{}
	for _, id := range d.ConstraintIDs {
		s, ok := byID[id]
		if !ok {
			continue
		}
		b := bySig[s.sig]
		if b == nil {
			b = &bucket{seen: map[string]bool{}}
			bySig[s.sig] = b
		}
		if !b.seen[s.hash] {
			b.seen[s.hash] = true
			b.paras = append(b.paras, paragraph{hash: s.hash, text: s.text})
		}
	}

	// Deterministic signature order so the chosen reason is stable.
	sigs := make([]string, 0, len(bySig))
	for sig := range bySig {
		sigs = append(sigs, sig)
	}
	sort.Strings(sigs)

	for _, sig := range sigs {
		b := bySig[sig]
		if len(b.paras) < 2 { // no collapse on this signature
			continue
		}
		// Condition (2): prose divergence among the collapsed paragraphs.
		// Use the MIN pairwise Jaccard — the most divergent pair is what
		// betrays the collapse; one outlier paragraph is enough.
		overlap := minPairwiseJaccard(b.paras)
		if overlap >= jaccardThreshold {
			continue // prose too similar: looks like a genuine contradiction
		}
		hashes := make([]string, len(b.paras))
		for i, p := range b.paras {
			hashes[i] = p.hash
		}
		sort.Strings(hashes)
		return fmt.Sprintf(
			"distinct paragraphs %s collapsed onto action %q; prose overlap %.2f",
			strings.Join(hashes, ", "), sig, overlap,
		), true
	}
	return "", false
}

// minPairwiseJaccard returns the smallest token-Jaccard over all pairs of the
// given paragraphs. With exactly two paragraphs this is just their overlap.
func minPairwiseJaccard(paras []paragraph) float64 {
	min := 1.0
	for i := 0; i < len(paras); i++ {
		for k := i + 1; k < len(paras); k++ {
			ov := jaccard(tokenize(paras[i].text), tokenize(paras[k].text))
			if ov < min {
				min = ov
			}
		}
	}
	return min
}

// actionWhenSig is the (action, when) signature whose collision across
// distinct paragraphs constitutes a structural collapse. Action is normalized
// so trivial casing/spacing differences do not defeat the match; the
// antecedent is rendered with its operator and value.
func actionWhenSig(c dsl.Constraint) string {
	sig := normalize(c.Action)
	if c.When != nil {
		sig += " @ " + c.When.Variable + string(c.When.Op) + c.When.Value
	}
	return sig
}

// --- local copies of the normalize/jaccard primitives -----------------------
//
// These are deliberately copied rather than imported from internal/fidelity or
// internal/solve: this package's imports are kept to dsl + defect +
// stdlib, and the helpers are a few lines. The stopword set is slightly wider
// than fidelity.normalize's (which only strips a leading article) because here
// we are comparing whole sentences for content overlap, so closed-class filler
// (shall/when/is/to/of/...) must not inflate the intersection.

// stopwords are articles and short closed-class fillers dropped before token
// comparison. They carry no requirement-distinguishing content, so leaving
// them in would inflate the Jaccard overlap of any two English sentences.
var stopwords = map[string]bool{
	"a": true, "an": true, "the": true,
	"to": true, "of": true, "is": true, "are": true,
	"shall": true, "must": true, "will": true, "when": true,
}

// tokenize lowercases, strips punctuation, splits on whitespace, and drops
// stopwords, yielding the content-token SET of a paragraph.
func tokenize(s string) map[string]bool {
	out := map[string]bool{}
	for _, raw := range strings.Fields(strings.ToLower(s)) {
		tok := strings.TrimFunc(raw, func(r rune) bool {
			return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9')
		})
		if tok == "" || stopwords[tok] {
			continue
		}
		out[tok] = true
	}
	return out
}

// normalize lowercases, strips punctuation, drops stopwords, and rejoins the
// surviving content tokens in order. Used for the action signature so two
// prose-equivalent actions collide.
func normalize(s string) string {
	var keep []string
	for _, raw := range strings.Fields(strings.ToLower(s)) {
		tok := strings.TrimFunc(raw, func(r rune) bool {
			return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9')
		})
		if tok == "" || stopwords[tok] {
			continue
		}
		keep = append(keep, tok)
	}
	return strings.Join(keep, " ")
}

// jaccard is |A ∩ B| / |A ∪ B| over two token sets. Two empty sets are defined
// as fully overlapping (1.0): there is no divergence to report.
func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 && len(b) == 0 {
		return 1.0
	}
	inter := 0
	for t := range a {
		if b[t] {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 1.0
	}
	return float64(inter) / float64(union)
}
