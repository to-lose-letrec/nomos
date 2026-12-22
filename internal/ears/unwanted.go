package ears

import (
	"regexp"
	"strings"
)

// Unwanted: "If <condition>, [then] <subject> <modal> <response>."
// Highest priority so an "If ..." sentence wins over any otherwise-
// matching pattern.
//
// The antecedent-to-consequent connector accepts three surfaces, all
// expressing the same conditional structure:
//   1. ", then "  — Mavin's canonical form.
//   2. " then "   — no comma, "then" connector ("If X then Y").
//   3. ", "       — comma only, "then" omitted ("If X, Y"). Predominant
//                   in real specs; absence of "then" doesn't change
//                   the conditional semantics.
//
// Adding the bare-comma surface is class-justified: the antecedent-to-
// consequent boundary is unambiguous as long as EITHER a comma OR
// "then" (or both) is present. "If X Y" with neither is ambiguous and
// MUST still reject.
//
// Modality class and determiner prefix from ears.go.

type unwantedMatcher struct{}

func (unwantedMatcher) Name() string  { return "unwanted" }
func (unwantedMatcher) Priority() int { return 60 }

var unwantedStrictRe = regexp.MustCompile(`^If\s+(?P<antecedent>.+?)(?:,\s*then\s+|,\s*|\s+then\s+)` + subjectDeterminerPrefix + `(?P<subject>[A-Za-z][A-Za-z0-9_ \-]*?)\s+(?P<modality>` + strictModalityClass + `)\s+(?P<response>.+?)\.\s*$`)

var unwantedPermissiveRe = regexp.MustCompile(`^If\s+(?P<antecedent>.+?)(?:,\s*then\s+|,\s*|\s+then\s+)` + subjectDeterminerPrefix + `(?P<subject>[A-Za-z][A-Za-z0-9_ \-]*?)\s+(?P<modality>` + permissiveModalityClass + `)\s+(?P<response>.+?)\.\s*$`)

func (unwantedMatcher) Match(text string) (Slots, bool) {
	text = strings.TrimSpace(text)
	if m := unwantedStrictRe.FindStringSubmatch(text); m != nil {
		return Slots{
			Pattern:    PatternUnwanted,
			Antecedent: m[unwantedStrictRe.SubexpIndex("antecedent")],
			Subject:    m[unwantedStrictRe.SubexpIndex("subject")],
			Modality:   m[unwantedStrictRe.SubexpIndex("modality")],
			Response:   m[unwantedStrictRe.SubexpIndex("response")],
		}, true
	}
	if m := unwantedPermissiveRe.FindStringSubmatch(text); m != nil {
		response := m[unwantedPermissiveRe.SubexpIndex("response")]
		if responseStartsWithParticle(response) {
			return Slots{}, false
		}
		subject := m[unwantedPermissiveRe.SubexpIndex("subject")]
		// Bare-can precision guard: a
		// subject that has swallowed a bare "can" modal is the irreducible
		// capability/permission polysemy the permissive regex misreads as a
		// downstream plural-noun modality. Reject so the paragraph DROPS
		// rather than manufacturing a false `unwanted`.
		if subjectSwallowsBareCan(subject) {
			return Slots{}, false
		}
		return Slots{
			Pattern:    PatternUnwanted,
			Antecedent: m[unwantedPermissiveRe.SubexpIndex("antecedent")],
			Subject:    subject,
			Modality:   m[unwantedPermissiveRe.SubexpIndex("modality")],
			Response:   response,
		}, true
	}
	return Slots{}, false
}
