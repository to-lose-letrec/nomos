// Package normative implements the actor-grounding contradiction gate: a
// pure, post-classification transform that suppresses a contradiction defect
// when one colliding constraint attributes an act to an actor that DOES NOT
// APPEAR in the prose it was lifted from, while the opposing side is a
// grounded normative twin.
//
// The motivating false positive. The imap
// fixture's lift HALLUCINATED prohibition(the_server, "send untagged data")
// out of a line (L5) whose subject is the CLIENT — the word "server" does not
// occur in L5 at all. That fabricated constraint collided with a genuine
// obligation (L3) whose actor "server" IS grounded in its prose, manufacturing
// a spurious contradiction. The GOLD contradiction (L1,L3) has the actor
// grounded on BOTH sides and must survive.
//
// The discriminator is GROUNDING, not modal force. An earlier design tried
// to classify the descriptive side's modal force, but nomos's own EARS lexicon
// treats periphrastic deontics ("is required to", "needs to") as normative, so
// a genuine requirement phrased that way would be silently dropped. The gate instead
// asks whether the actor is REAL: a genuinely-lifted constraint names an actor
// present in its source prose; a hallucinated one attributes an act to an
// actor absent from that prose. We never have to decide whether L5 is
// normative — we only ask whether "server" is in L5, and it is not.
//
// SUPPRESSION RULE. For a KindContradiction defect pairing constraints, the
// gate SUPPRESSES it iff there exists a side B and an opposing side A such that:
//
//	(1) B's actor is UNGROUNDED — B's lifted Actor token does not appear in
//	    B's source Paragraph.Text under recall-safe normalization
//	    (underscore<->space, leading-article strip, case-fold, plural
//	    morphology, word-boundary match), AND
//	(2) A is a GROUNDED NORMATIVE TWIN — A's actor IS grounded in A's source
//	    prose AND A's source paragraph carries a normative modal (RFC2119
//	    MUST/SHALL/REQUIRED/SHOULD +/-NOT, plus periphrastic "is/are required
//	    to", "obligated to", "needs to").
//
// Condition (1) is the load-bearing, recall-safe discriminator; condition (2)
// is corroborating. Bias is toward GROUNDED: a robust actorGrounded never
// false-negatives a genuinely-grounded actor, because doing so would mislabel
// it ungrounded and wrongly suppress a real contradiction (possibly the gold).
//
// INVARIANT (never-suppress-grounded). The gate NEVER suppresses a
// contradiction in which BOTH sides' actors are grounded. This holds BY
// CONSTRUCTION: suppression requires some side to satisfy (1) (ungrounded), so
// if every side is grounded no side satisfies (1) and the defect is kept. A
// genuine contradiction names its actor on both sides, so it can never be
// suppressed; only a one-sided actor-hallucination can be.
//
// Scope: this gate catches ACTOR-hallucination only.
// A same-actor descriptive mislift (actor grounded, action hallucinated) is
// out of scope — grounding cannot see it; that is the deferred action-grounding
// extension.
//
// This is a PURE, deterministic transform: no LLM, no I/O. It returns a new
// slice and never mutates the input defects or document. The raw lift and the
// lift cache are untouched (the gate runs AFTER Classify). Like
// internal/conflation it depends only on internal/dsl + internal/defect.
package normative

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// Suppression is the audit record for one suppressed contradiction. Suppression
// is NEVER silent: Gate accumulates one Suppression per dropped contradiction,
// retrievable via GateWithAudit, naming both constraint ids, the ungrounded
// actor, and the grounded normative twin. This mirrors conflation's "leave a
// human-readable reason on the finding" discipline; because Gate REMOVES the
// defect (rather than stamping a field on a kept defect, as conflation does),
// the record is surfaced alongside the returned slice instead of on it.
type Suppression struct {
	// ConstraintIDs are the suppressed defect's constraint ids (verbatim,
	// as carried on the defect), so the audit view can cross-reference the
	// withheld contradiction against the source document.
	ConstraintIDs []string
	// UngroundedActor is the lifted Actor token (side B) that does not appear
	// in its own source prose — the hallucination tell.
	UngroundedActor string
	// GroundedTwinActor is the opposing side's (A) actor, which IS grounded in
	// its normative source paragraph.
	GroundedTwinActor string
	// Reason is a short human-readable explanation, in conflation's style.
	Reason string
}

// Gate returns a copy of defects with each suspected actor-hallucination
// contradiction SUPPRESSED (removed). Non-contradiction defects, and
// contradictions that do not satisfy the suppression rule, pass through
// untouched and in their original relative order. The input slice and document
// are never mutated.
//
// Suppression is never silent; to inspect the audit trail use GateWithAudit.
func Gate(doc dsl.Document, defects []defect.Defect) []defect.Defect {
	out, _ := GateWithAudit(doc, defects)
	return out
}

// GateWithAudit is Gate plus the per-suppression audit records. The returned
// slice is the surviving defects; the Suppression slice records every
// contradiction the gate withheld (empty when nothing was suppressed).
func GateWithAudit(doc dsl.Document, defects []defect.Defect) ([]defect.Defect, []Suppression) {
	// Resolve each constraint ID to its (actor, source-prose). Built once,
	// exactly as conflation.Flag resolves constraint -> source paragraph.
	byID := make(map[string]constraintSrc, len(defects))
	for _, p := range doc.Paragraphs {
		for _, c := range p.Constraints {
			byID[c.ID] = constraintSrc{actor: c.Actor, text: p.Text}
		}
	}

	out := make([]defect.Defect, 0, len(defects))
	var audit []Suppression
	for _, d := range defects {
		if d.Kind != defect.KindContradiction {
			out = append(out, d)
			continue
		}
		if s, ok := suppress(d, byID); ok {
			audit = append(audit, s)
			continue // drop the contradiction; recorded in audit
		}
		out = append(out, d)
	}
	return out, audit
}

// constraintSrc is a constraint's lifted actor plus its source paragraph prose,
// resolved once in GateWithAudit.
type constraintSrc struct {
	actor string
	text  string
}

// suppress evaluates the suppression rule for one contradiction defect. It
// returns a Suppression and true iff some side B is ungrounded AND some other
// side A is a grounded normative twin. The first qualifying (B, A) pair, in the
// defect's constraint-id order, supplies the audit record.
//
// The double loop makes the never-suppress-grounded invariant structural: the
// outer loop only ever proposes an ungrounded side B as the suppression
// trigger, so if every side is grounded the function returns false before any
// suppression can occur.
func suppress(d defect.Defect, byID map[string]constraintSrc) (Suppression, bool) {
	for _, bID := range d.ConstraintIDs {
		b, ok := byID[bID]
		if !ok {
			continue
		}
		// Condition (1): side B's actor must be UNGROUNDED in its own prose.
		// An empty actor cannot be "absent from prose" in a meaningful,
		// hallucination-revealing way (there is no token to look for), so we
		// do not treat a blank actor as ungrounded — that bias-toward-grounded
		// keeps us from suppressing on missing-actor lifts (canon.NormalizeActors'
		// territory), which are a different class.
		if b.actor == "" || actorGrounded(b.actor, b.text) {
			continue
		}
		// Condition (2): some OTHER side A is a grounded normative twin.
		for _, aID := range d.ConstraintIDs {
			if aID == bID {
				continue
			}
			a, ok := byID[aID]
			if !ok {
				continue
			}
			if a.actor == "" || !actorGrounded(a.actor, a.text) {
				continue
			}
			if !isNormative(a.text) {
				continue
			}
			return Suppression{
				ConstraintIDs:     append([]string(nil), d.ConstraintIDs...),
				UngroundedActor:   b.actor,
				GroundedTwinActor: a.actor,
				Reason: fmt.Sprintf(
					"actor %q (constraint %s) is absent from its source prose; "+
						"opposing grounded normative twin actor %q (constraint %s)",
					b.actor, bID, a.actor, aID,
				),
			}, true
		}
	}
	return Suppression{}, false
}

// actorGrounded reports whether actor appears in proseText under recall-safe
// normalization. It is deliberately LENIENT — biased toward GROUNDED — because
// a false negative here mislabels a genuinely-grounded actor as ungrounded and
// wrongly suppresses a real contradiction (possibly the gold). Normalization:
//
//   - underscore <-> space: the lifted actor is "the_server" while the prose
//     says "the server", so we compare on space-joined word tokens;
//   - leading article ("the"/"a"/"an") stripped from the actor;
//   - case-folded;
//   - simple plural morphology: a trailing "s" on either the actor word or the
//     prose word is allowed to match (server ~ servers);
//   - WORD-BOUNDARY match: the actor's content words must occur as a contiguous
//     run of whole words in the prose, never as a substring of a larger word.
//
// An empty (or article-only) actor is treated as grounded (true): there is no
// token to fail on, and the caller's bias-toward-grounded contract demands we
// never report "ungrounded" without positive evidence of absence.
func actorGrounded(actor, proseText string) bool {
	actorWords := contentWords(actor)
	if len(actorWords) == 0 {
		return true // nothing to look for -> not evidence of hallucination
	}
	proseWords := contentWords(proseText)
	return containsWordRun(proseWords, actorWords)
}

// contentWords normalizes a phrase to its lower-cased word tokens: underscores
// become spaces, punctuation is stripped, the result is split on whitespace,
// and a single leading article is dropped. Plural morphology is handled at
// MATCH time (wordsEqual), not here, so the original singular/plural surface is
// preserved for any non-leading word.
func contentWords(s string) []string {
	s = strings.ReplaceAll(s, "_", " ")
	var words []string
	for _, raw := range strings.Fields(strings.ToLower(s)) {
		// Strip a trailing possessive clitic ("server's" / "servers'") BEFORE
		// the punctuation trim, so the interior apostrophe does not survive and
		// fossilize the word into a non-matching "server's" token. Possessive
		// marking is purely syntactic; "the server's response" grounds the actor
		// "server" exactly as "the server responds" does. Omitting this strip is
		// a recall-critical false-negative: a gold contradiction whose source
		// prose names the actor possessively would be judged ungrounded and the
		// contradiction wrongly suppressed. We strip possessive, never plural,
		// here (plural morphology is absorbed at match time in wordsEqual).
		raw = strings.TrimSuffix(raw, "'s")
		raw = strings.TrimSuffix(raw, "'") // "servers'" -> "servers"
		tok := strings.TrimFunc(raw, func(r rune) bool {
			return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9')
		})
		if tok == "" {
			continue
		}
		words = append(words, tok)
	}
	// Strip a single leading article so "the_server" and "server" align.
	if len(words) > 0 && articles[words[0]] {
		words = words[1:]
	}
	return words
}

// articles are the leading determiners stripped from an actor phrase before
// grounding comparison.
var articles = map[string]bool{"the": true, "a": true, "an": true}

// containsWordRun reports whether needle occurs as a contiguous run of whole
// words inside haystack, comparing word-by-word with wordsEqual (which absorbs
// simple plural morphology). The word-boundary guarantee comes from comparing
// tokenized words, never substrings.
func containsWordRun(haystack, needle []string) bool {
	if len(needle) == 0 {
		return true
	}
	if len(needle) > len(haystack) {
		return false
	}
	for start := 0; start+len(needle) <= len(haystack); start++ {
		match := true
		for j := range needle {
			if !wordsEqual(haystack[start+j], needle[j]) {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// wordsEqual compares two already-normalized word tokens allowing a single
// trailing-"s" plural difference in either direction (server ~ servers). Exact
// equality is tried first; the morphological allowance only widens matches, in
// keeping with the bias-toward-grounded contract.
func wordsEqual(a, b string) bool {
	if a == b {
		return true
	}
	return singularize(a) == singularize(b)
}

// singularize strips a single trailing "s" from a word of length >= 2 (so "s"
// itself and the empty string are untouched). It is intentionally crude: the
// goal is recall-safe morphological tolerance, not linguistic correctness, and
// over-collapsing two distinct words into one only ever ADMITS a grounding
// match, which is the safe direction.
func singularize(w string) string {
	if len(w) >= 2 && strings.HasSuffix(w, "s") {
		return w[:len(w)-1]
	}
	return w
}

// normativeModalRe matches the normative (deontic) modals that mark a paragraph
// as carrying a requirement. It is an EXPLICIT, self-contained lexicon:
// internal/ears does NOT currently contain
// "needs to", so reusing the EARS regex would CLAIM coverage it lacks. The
// uppercase-anchored RFC2119 keywords (MUST/SHALL/REQUIRED/SHOULD, with their
// NOT forms) match case-sensitively, as RFC2119 itself stipulates their
// significance only when uppercase; the periphrastic deontics ("is/are
// required to", "obligated to", "needs to") match case-insensitively because
// they carry their force in any case.
var normativeModalRe = regexp.MustCompile(
	`\bMUST NOT\b|\bMUST\b|\bSHALL NOT\b|\bSHALL\b|\bSHOULD NOT\b|\bSHOULD\b|\bREQUIRED\b|` +
		`(?i:\bis required to\b|\bare required to\b|\bis obligated to\b|\bare obligated to\b|` +
		`\bneeds to\b|\bneed to\b)`,
)

// isNormative reports whether proseText carries a normative modal per the
// explicit lexicon above. This is the CORROBORATING half of the suppression
// rule; the load-bearing discriminator is actorGrounded.
func isNormative(proseText string) bool {
	return normativeModalRe.MatchString(proseText)
}
