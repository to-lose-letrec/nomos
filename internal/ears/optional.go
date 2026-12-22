package ears

import (
	"regexp"
	"strings"
)

// Optional: "Where <feature>, <subject> <modal> <response>."
// Shared modality class and determiner prefix from ears.go.

type optionalMatcher struct{}

func (optionalMatcher) Name() string  { return "optional" }
func (optionalMatcher) Priority() int { return 50 }

var optionalStrictRe = regexp.MustCompile(`^Where\s+(?P<antecedent>.+?),\s*` + subjectDeterminerPrefix + `(?P<subject>[A-Za-z][A-Za-z0-9_ \-]*?)\s+(?P<modality>` + strictModalityClass + `)\s+(?P<response>.+?)\.\s*$`)

var optionalPermissiveRe = regexp.MustCompile(`^Where\s+(?P<antecedent>.+?),\s*` + subjectDeterminerPrefix + `(?P<subject>[A-Za-z][A-Za-z0-9_ \-]*?)\s+(?P<modality>` + permissiveModalityClass + `)\s+(?P<response>.+?)\.\s*$`)

func (optionalMatcher) Match(text string) (Slots, bool) {
	text = strings.TrimSpace(text)
	if m := optionalStrictRe.FindStringSubmatch(text); m != nil {
		return Slots{
			Pattern:    PatternOptional,
			Antecedent: m[optionalStrictRe.SubexpIndex("antecedent")],
			Subject:    m[optionalStrictRe.SubexpIndex("subject")],
			Modality:   m[optionalStrictRe.SubexpIndex("modality")],
			Response:   m[optionalStrictRe.SubexpIndex("response")],
		}, true
	}
	if m := optionalPermissiveRe.FindStringSubmatch(text); m != nil {
		response := m[optionalPermissiveRe.SubexpIndex("response")]
		if responseStartsWithParticle(response) {
			return Slots{}, false
		}
		return Slots{
			Pattern:    PatternOptional,
			Antecedent: m[optionalPermissiveRe.SubexpIndex("antecedent")],
			Subject:    m[optionalPermissiveRe.SubexpIndex("subject")],
			Modality:   m[optionalPermissiveRe.SubexpIndex("modality")],
			Response:   response,
		}, true
	}
	return Slots{}, false
}
