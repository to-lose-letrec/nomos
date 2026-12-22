package ears

import (
	"regexp"
	"strings"
)

// Event-driven: "When <trigger>, <subject> <modal> <response>."
// Modality class and subject-determiner prefix are shared with the
// other matchers; see constants in ears.go.

type eventDrivenMatcher struct{}

func (eventDrivenMatcher) Name() string  { return "event_driven" }
func (eventDrivenMatcher) Priority() int { return 50 }

var eventDrivenStrictRe = regexp.MustCompile(`^When\s+(?P<antecedent>.+?),\s*` + subjectDeterminerPrefix + `(?P<subject>[A-Za-z][A-Za-z0-9_ \-]*?)\s+(?P<modality>` + strictModalityClass + `)\s+(?P<response>.+?)\.\s*$`)

var eventDrivenPermissiveRe = regexp.MustCompile(`^When\s+(?P<antecedent>.+?),\s*` + subjectDeterminerPrefix + `(?P<subject>[A-Za-z][A-Za-z0-9_ \-]*?)\s+(?P<modality>` + permissiveModalityClass + `)\s+(?P<response>.+?)\.\s*$`)

func (eventDrivenMatcher) Match(text string) (Slots, bool) {
	text = strings.TrimSpace(text)
	if m := eventDrivenStrictRe.FindStringSubmatch(text); m != nil {
		return Slots{
			Pattern:    PatternEventDriven,
			Antecedent: m[eventDrivenStrictRe.SubexpIndex("antecedent")],
			Subject:    m[eventDrivenStrictRe.SubexpIndex("subject")],
			Modality:   m[eventDrivenStrictRe.SubexpIndex("modality")],
			Response:   m[eventDrivenStrictRe.SubexpIndex("response")],
		}, true
	}
	if m := eventDrivenPermissiveRe.FindStringSubmatch(text); m != nil {
		response := m[eventDrivenPermissiveRe.SubexpIndex("response")]
		if responseStartsWithParticle(response) {
			return Slots{}, false
		}
		return Slots{
			Pattern:    PatternEventDriven,
			Antecedent: m[eventDrivenPermissiveRe.SubexpIndex("antecedent")],
			Subject:    m[eventDrivenPermissiveRe.SubexpIndex("subject")],
			Modality:   m[eventDrivenPermissiveRe.SubexpIndex("modality")],
			Response:   response,
		}, true
	}
	return Slots{}, false
}
