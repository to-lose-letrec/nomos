// Package actionidentity holds the plausibility filter for the action-identity
// question producer — the PRECISION knob that decides whether two DIFFERENT
// action surfaces are close enough to be worth surfacing to a user as a
// "did you mean the same act?" question.
//
// This is deliberately a RECALL-FAVORING heuristic. The producer's output is a
// QUESTION the user adjudicates inside the interactive escalation
// workflow, so a false "plausible" costs
// one dismissal, not a false defect. The only firing it MUST avoid is noise
// that would flood that channel: canonically-identical pairs (already a
// detector collision, not a near-miss) and pairs that share only a stop word.
//
// It carries NO synonym lexicon of its own: identity folding is dsl's job
// (CanonicalizeAction's stop-word + tiny synonym fold). This filter reuses that
// canonical form and then asks a single cheap question — do the two acts share
// a meaningful CONTENT token while their head verbs differ?
package actionidentity

import (
	"strings"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// PlausiblySameAct reports whether actionA and actionB are plausibly the SAME
// act and therefore worth surfacing to the user as an action-identity question.
//
// Contract:
//  1. Both surfaces are canonicalized via dsl.CanonicalizeAction (stop-word +
//     synonym fold). If the canonical forms are IDENTICAL, return false: the
//     two already collide and are handled by the detector, not as a near-miss.
//  2. Otherwise return true iff the two acts' OBJECT token sets (content tokens,
//     head verb excluded) SUBSTANTIALLY OVERLAP — Jaccard >= 1/4 — AND their head
//     verbs differ. A genuine "same act under two names" has near-identical
//     objects ("blink the amber phase" / "pulse the amber signal"; "register a
//     thermal event" / "record a thermal event"); a shared verb, a stop word, or
//     two DIFFERENT acts that merely share one incidental token are not.
//
// The OVERLAP test replaces a fixed generic-noun stop list. Measuring how much
// the objects coincide (not just "share >= 1 token") is list-free and size-robust:
// a recurring metadata noun — code, method, response, status, … — is a small
// fraction of a longer, differing object, so it falls below the threshold on its
// own, in any domain, with no per-domain curation. This kills the whole-doc
// question-channel noise (RFC 6750 "code"; RFC 7232 "method"/"response") that the
// list could only chase one token at a time.
//
// docGeneric is the document's structural-scaffolding token set (tokens that recur
// across many paragraphs — e.g. "header"/"field" in an HTTP spec; see
// DocGenericTokens). They are dropped from BOTH object sets BEFORE the overlap so
// that two acts which coincide only on scaffolding ("inspect the Content-Range
// header field" vs "generate the If-Range header field") do not fire on the
// generic phrase while their distinctive tokens (content-range vs if-range)
// differ — the residual co-occurring-generic case that pure Jaccard let through.
// Self-calibrating per document, so no list. A nil/empty docGeneric is the
// pair-local fallback (pure Jaccard).
func PlausiblySameAct(actionA, actionB string, docGeneric map[string]bool) bool {
	canonA := dsl.CanonicalizeAction(actionA)
	canonB := dsl.CanonicalizeAction(actionB)
	if canonA == canonB {
		return false
	}

	tokensA := strings.Fields(canonA)
	tokensB := strings.Fields(canonB)
	if len(tokensA) == 0 || len(tokensB) == 0 {
		return false
	}

	// Head verbs must DIFFER: identical heads are not the "same act under two
	// names" near-miss this producer targets.
	if tokensA[0] == tokensB[0] {
		return false
	}

	// Object overlap, head verb excluded on both sides (a shared verb is handled
	// above) and document-generic scaffolding tokens excluded (so overlap is
	// measured on DISTINCTIVE tokens only). Fire iff the distinctive objects share
	// >= 1 token AND their Jaccard is >= 1/3 — in integer form 3*inter >= union,
	// avoiding float. 1/3 admits the genuine renames (0.33, 1.0) and rejects the
	// incidental-token false near-misses (<= 0.25, including the post-exclusion case
	// where one object shrinks to a single token shared with a longer, different
	// act — "ignore the Range header field" vs "...a single range").
	setA := contentSet(tokensA[1:], docGeneric)
	setB := contentSet(tokensB[1:], docGeneric)
	inter, union := overlap(setA, setB)
	return inter >= 1 && 3*inter >= union
}

// contentSet is the set of act-identity-bearing tokens (grammatical glue dropped
// via isContentToken, document-generic scaffolding dropped via docGeneric).
// Callers pass the OBJECT tokens (head verb excluded).
func contentSet(toks []string, docGeneric map[string]bool) map[string]bool {
	s := make(map[string]bool, len(toks))
	for _, t := range toks {
		if isContentToken(t) && !docGeneric[t] {
			s[t] = true
		}
	}
	return s
}

// overlap returns the intersection and union sizes of two token sets — the inputs
// to the Jaccard object-overlap test.
func overlap(a, b map[string]bool) (inter, union int) {
	for t := range a {
		if b[t] {
			inter++
		}
	}
	union = len(a) + len(b) - inter
	return inter, union
}

// docGenericThreshold is the paragraph count at or above which a content token is
// treated as document-generic structural scaffolding (dropped from object-overlap).
// It is an ABSOLUTE floor, not a fraction: the 2-paragraph recall fixtures
// (pulse/blink) can never reach it, so their anchors stay distinctive, while a real
// spec's scaffolding nouns clear it easily ("header"/"field" appear in 13/10
// paragraphs of RFC 7233 §3-§4). Absolute keeps small documents from
// over-classifying — the co-occurring-generic problem only arises at scale.
// Excluding a token is precision-monotonic (it can only reduce firing, never add a
// question), so the floor safely errs toward quiet.
const docGenericThreshold = 4

// DocGenericTokens returns the document's structural-scaffolding token set: the
// canonical non-head content tokens that appear in the action of >=
// docGenericThreshold DISTINCT paragraphs. Pure and deterministic; pass it to
// PlausiblySameAct so object-overlap is measured on the DISTINCTIVE tokens only.
// actionsByParagraph maps a paragraph key to the action surfaces lifted from it.
func DocGenericTokens(actionsByParagraph map[string][]string) map[string]bool {
	count := map[string]int{}
	for _, actions := range actionsByParagraph {
		seen := map[string]bool{}
		for _, a := range actions {
			toks := strings.Fields(dsl.CanonicalizeAction(a))
			if len(toks) < 2 {
				continue // head verb only (or empty): no object token to count
			}
			for _, t := range toks[1:] {
				if isContentToken(t) {
					seen[t] = true
				}
			}
		}
		for t := range seen {
			count[t]++
		}
	}
	generic := map[string]bool{}
	for t, n := range count {
		if n >= docGenericThreshold {
			generic[t] = true
		}
	}
	return generic
}

// localStopWords is a small content-token stop list. dsl.CanonicalizeAction has
// already stripped dsl.actionStopWords (articles + filler determiners), but that
// set is unexported, so we keep a minimal local list to guard against a residual
// function word slipping through as a spurious "shared content token". It is NOT
// a synonym lexicon and must stay limited to grammatical glue.
var localStopWords = map[string]bool{
	"a": true, "an": true, "the": true,
	"any": true, "some": true,
	"this": true, "that": true, "these": true, "those": true,
	"to": true, "of": true, "for": true, "in": true, "on": true,
	"at": true, "by": true, "with": true, "and": true, "or": true,
}

// isContentToken reports whether a canonical token carries act identity (i.e. is
// not grammatical glue). Empty tokens and stop words are not content.
func isContentToken(tok string) bool {
	return tok != "" && !localStopWords[tok]
}
