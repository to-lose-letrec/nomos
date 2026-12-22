package ears

import (
	"regexp"
	"strings"
)

// State-driven: "While <state>, <subject> <modal> <response>."
// Shared modality class and determiner prefix from ears.go.

type stateDrivenMatcher struct{}

func (stateDrivenMatcher) Name() string  { return "state_driven" }
func (stateDrivenMatcher) Priority() int { return 50 }

var stateDrivenStrictRe = regexp.MustCompile(`^While\s+(?P<antecedent>.+?),\s*` + subjectDeterminerPrefix + `(?P<subject>[A-Za-z][A-Za-z0-9_ \-]*?)\s+(?P<modality>` + strictModalityClass + `)\s+(?P<response>.+?)\.\s*$`)

var stateDrivenPermissiveRe = regexp.MustCompile(`^While\s+(?P<antecedent>.+?),\s*` + subjectDeterminerPrefix + `(?P<subject>[A-Za-z][A-Za-z0-9_ \-]*?)\s+(?P<modality>` + permissiveModalityClass + `)\s+(?P<response>.+?)\.\s*$`)

func (stateDrivenMatcher) Match(text string) (Slots, bool) {
	text = strings.TrimSpace(text)
	if m := stateDrivenStrictRe.FindStringSubmatch(text); m != nil {
		return Slots{
			Pattern:    PatternStateDriven,
			Antecedent: m[stateDrivenStrictRe.SubexpIndex("antecedent")],
			Subject:    m[stateDrivenStrictRe.SubexpIndex("subject")],
			Modality:   m[stateDrivenStrictRe.SubexpIndex("modality")],
			Response:   m[stateDrivenStrictRe.SubexpIndex("response")],
		}, true
	}
	if m := stateDrivenPermissiveRe.FindStringSubmatch(text); m != nil {
		response := m[stateDrivenPermissiveRe.SubexpIndex("response")]
		if responseStartsWithParticle(response) {
			return Slots{}, false
		}
		return Slots{
			Pattern:    PatternStateDriven,
			Antecedent: m[stateDrivenPermissiveRe.SubexpIndex("antecedent")],
			Subject:    m[stateDrivenPermissiveRe.SubexpIndex("subject")],
			Modality:   m[stateDrivenPermissiveRe.SubexpIndex("modality")],
			Response:   response,
		}, true
	}
	return Slots{}, false
}
