package ears

import (
	"regexp"
	"strings"
)

// Ubiquitous: "<subject> <modal> <response>."
// Lowest priority because every other pattern's tail is a Ubiquitous.
//
// Modality class (one-word deontic, periphrastic deontic, present-tense
// indicative) and subject-determiner prefix (The/A/An/Every/All or no
// determiner at all for bare plurals) are defined as shared constants
// in ears.go so the same extensions apply uniformly across all five
// matchers.

type ubiquitousMatcher struct{}

func (ubiquitousMatcher) Name() string  { return "ubiquitous" }
func (ubiquitousMatcher) Priority() int { return 10 }

var ubiquitousStrictRe = regexp.MustCompile(`^` + subjectDeterminerPrefix + `(?P<subject>[A-Za-z][A-Za-z0-9_ \-]*?)\s+(?P<modality>` + strictModalityClass + `)\s+(?P<response>.+?)\.\s*$`)

var ubiquitousPermissiveRe = regexp.MustCompile(`^` + subjectDeterminerPrefix + `(?P<subject>[A-Za-z][A-Za-z0-9_ \-]*?)\s+(?P<modality>` + permissiveModalityClass + `)\s+(?P<response>.+?)\.\s*$`)

func (ubiquitousMatcher) Match(text string) (Slots, bool) {
	text = strings.TrimSpace(text)
	// Strict first — explicit deontic modal wins over permissive
	// indicative when both could fire (avoids parsing
	// "the cleanup workers are obligated to ..." as
	// subject="cleanup", modality="workers").
	if m := ubiquitousStrictRe.FindStringSubmatch(text); m != nil {
		return Slots{
			Pattern:  PatternUbiquitous,
			Subject:  m[ubiquitousStrictRe.SubexpIndex("subject")],
			Modality: m[ubiquitousStrictRe.SubexpIndex("modality")],
			Response: m[ubiquitousStrictRe.SubexpIndex("response")],
		}, true
	}
	if m := ubiquitousPermissiveRe.FindStringSubmatch(text); m != nil {
		response := m[ubiquitousPermissiveRe.SubexpIndex("response")]
		if responseStartsWithParticle(response) {
			// Class B overshoot guard — narrative state-change
			// description, not deontic.
			return Slots{}, false
		}
		if !hasRecognizedDeterminer(text) {
			// Bare-no-determiner + permissive-indicative is too weak
			// a requirement signal for ubiquitous (no antecedent to
			// gate it). "Three nodes failed last night." — "Three"
			// not in determiner list, "nodes" matches [a-z]{3,}s\b
			// as plural noun, not verb. Reject. Conditional matchers
			// don't need this guard because their antecedent prefix
			// (When/While/If/Where + clause) already frames the
			// sentence as a requirement.
			return Slots{}, false
		}
		return Slots{
			Pattern:  PatternUbiquitous,
			Subject:  m[ubiquitousPermissiveRe.SubexpIndex("subject")],
			Modality: m[ubiquitousPermissiveRe.SubexpIndex("modality")],
			Response: response,
		}, true
	}
	return Slots{}, false
}
