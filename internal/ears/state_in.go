package ears

import (
	"regexp"
	"strings"
)

// State-driven (nominal prefix): "In <state>, the <subject> <modal> <response>."
//
// Grammatical-class justification: the existing state_driven matcher
// accepts "While <state>, ..." — a clausal antecedent describing an
// ongoing condition. "In <state>, ..." is the nominal expression of
// the same class (both express "during this state"). Not a new class —
// a different surface for the same temporal/aspectual structure.
//
// Slots emitted carry PatternStateDriven so downstream consumers
// (canon, lift) treat the two surfaces uniformly.

type stateInMatcher struct{}

func (stateInMatcher) Name() string  { return "state_in" }
func (stateInMatcher) Priority() int { return 50 }

var stateInStrictRe = regexp.MustCompile(`^In\s+(?P<antecedent>.+?),\s*` + subjectDeterminerPrefix + `(?P<subject>[A-Za-z][A-Za-z0-9_ \-]*?)\s+(?P<modality>` + strictModalityClass + `)\s+(?P<response>.+?)\.\s*$`)

var stateInPermissiveRe = regexp.MustCompile(`^In\s+(?P<antecedent>.+?),\s*` + subjectDeterminerPrefix + `(?P<subject>[A-Za-z][A-Za-z0-9_ \-]*?)\s+(?P<modality>` + permissiveModalityClass + `)\s+(?P<response>.+?)\.\s*$`)

func (stateInMatcher) Match(text string) (Slots, bool) {
	text = strings.TrimSpace(text)
	if m := stateInStrictRe.FindStringSubmatch(text); m != nil {
		return Slots{
			Pattern:    PatternStateDriven,
			Antecedent: m[stateInStrictRe.SubexpIndex("antecedent")],
			Subject:    m[stateInStrictRe.SubexpIndex("subject")],
			Modality:   m[stateInStrictRe.SubexpIndex("modality")],
			Response:   m[stateInStrictRe.SubexpIndex("response")],
		}, true
	}
	if m := stateInPermissiveRe.FindStringSubmatch(text); m != nil {
		response := m[stateInPermissiveRe.SubexpIndex("response")]
		if responseStartsWithParticle(response) {
			return Slots{}, false
		}
		return Slots{
			Pattern:    PatternStateDriven,
			Antecedent: m[stateInPermissiveRe.SubexpIndex("antecedent")],
			Subject:    m[stateInPermissiveRe.SubexpIndex("subject")],
			Modality:   m[stateInPermissiveRe.SubexpIndex("modality")],
			Response:   response,
		}, true
	}
	return Slots{}, false
}
