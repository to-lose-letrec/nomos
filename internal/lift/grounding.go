package lift

import (
	"fmt"
	"strings"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// A model's reading of a paragraph is accepted only if it is plausibly a
// reading of THAT paragraph. groundingError rejects the readings that are
// not: ones that carry fields no constraint of their kind has, tokens that
// are debris from a broken response, or conditions that name nothing the
// paragraph says. The usual source is a model that copies the worked example
// from the prompt into its answer.
//
// A rejected reading is treated exactly like a failed sample. The two
// alternatives are both unsound:
//
//   - Keeping the reading, or keeping the constraint with the suspect
//     condition removed, lets the solver prove a contradiction the prose does
//     not contain. Removing a condition widens the constraint.
//   - Dropping the constraint quietly leaves a sentence unread while the
//     report counts it as checked.
//
// Rejecting the sample does neither: the other samples still vote, and if
// too few are left the paragraph is reported as unreadable.
//
// The checks are deliberately conservative. Each one fires only on positive
// evidence, and a condition with no distinctive word to look for is accepted.
func groundingError(p dsl.Paragraph, text string) error {
	prose := groundingWords(text)
	for _, c := range p.Constraints {
		if err := constraintGroundingError(c, prose); err != nil {
			return err
		}
	}
	return nil
}

func constraintGroundingError(c dsl.Constraint, prose map[string]bool) error {
	label := c.ID
	if label == "" {
		label = "(no id)"
	}

	// Shape: fields that belong to another kind of constraint. A reading
	// that fills every optional field has not read the sentence.
	if c.When != nil && len(c.WhenAll) > 0 {
		return fmt.Errorf("constraint %s has both \"when\" and \"when_all\"; use \"when\" for one condition and \"when_all\" for several", label)
	}
	if c.Bound != nil && c.Kind != dsl.KindValueDomain {
		return fmt.Errorf("constraint %s is a %s but carries a \"bound\"; only a domain constraint has one", label, c.Kind)
	}

	atoms := append([]dsl.Condition(nil), c.WhenAll...)
	if c.When != nil {
		atoms = append(atoms, *c.When)
	}
	for _, a := range atoms {
		for _, s := range []string{a.Variable, a.Value} {
			if hasResponseDebris(s) {
				return fmt.Errorf("constraint %s has a condition containing stray punctuation (%q); a variable or value is a plain word or number", label, s)
			}
		}
		if !conditionGrounded(a, prose) {
			return fmt.Errorf("constraint %s has the condition \"%s %s %s\", which names nothing in the paragraph; name a condition with the paragraph's own words, and copy nothing from the example", label, a.Variable, a.Op, a.Value)
		}
	}
	if c.Timing != nil && c.Timing.Trigger != "" {
		if hasResponseDebris(c.Timing.Trigger) {
			return fmt.Errorf("constraint %s has a timing trigger containing stray punctuation (%q)", label, c.Timing.Trigger)
		}
		if !phraseGrounded(c.Timing.Trigger, prose) {
			return fmt.Errorf("constraint %s has the timing trigger %q, which names nothing in the paragraph; copy nothing from the example", label, c.Timing.Trigger)
		}
	}
	if c.Mandate != nil {
		for _, s := range []string{c.Mandate.Attribute, c.Mandate.Value} {
			if hasResponseDebris(s) {
				return fmt.Errorf("constraint %s has a mandate containing stray punctuation (%q)", label, s)
			}
		}
		if !phraseGrounded(c.Mandate.Attribute+" "+c.Mandate.Value, prose) {
			return fmt.Errorf("constraint %s mandates \"%s = %s\", which names nothing in the paragraph; add a mandate only when the paragraph names the value", label, c.Mandate.Attribute, c.Mandate.Value)
		}
	}
	if c.Bound != nil {
		for _, s := range []string{c.Bound.Var, c.Bound.Value} {
			if hasResponseDebris(s) {
				return fmt.Errorf("constraint %s has a bound containing stray punctuation (%q)", label, s)
			}
		}
	}
	return nil
}

// hasResponseDebris reports whether s contains quote, brace or bracket
// characters. No variable or value is written with them; they appear when a
// fragment of the response's own JSON syntax has leaked into a field.
func hasResponseDebris(s string) bool {
	return strings.ContainsAny(s, "'\"`{}[]")
}

// conditionGrounded reports whether at least one distinctive word of the
// condition's variable or value occurs in the paragraph. A condition made
// only of short or generic words ("mode == on") has nothing to look for and
// is accepted.
func conditionGrounded(a dsl.Condition, prose map[string]bool) bool {
	return phraseGrounded(a.Variable+" "+a.Value, prose)
}

// phraseGrounded reports whether at least one distinctive word of phrase
// occurs in the paragraph, or phrase has no distinctive word at all.
func phraseGrounded(phrase string, prose map[string]bool) bool {
	distinctive := 0
	for _, w := range splitGroundingWords(phrase) {
		if len(w) < 3 || genericConditionWords[w] {
			continue
		}
		distinctive++
		if prose[groundingStem(w)] {
			return true
		}
	}
	return distinctive == 0
}

// genericConditionWords are the words models use to build a variable name
// around the paragraph's own word ("link_state", "error_class"). They carry
// no evidence either way.
var genericConditionWords = map[string]bool{
	"state": true, "mode": true, "true": true, "false": true, "class": true,
	"type": true, "status": true, "kind": true, "value": true, "flag": true,
	"has": true, "not": true, "the": true, "and": true, "for": true,
	"set": true, "yes": true,
}

func groundingWords(text string) map[string]bool {
	words := map[string]bool{}
	for _, w := range splitGroundingWords(text) {
		words[groundingStem(w)] = true
	}
	return words
}

// splitGroundingWords lower-cases s and splits it on everything that is not
// a letter or digit, so "sign-in", "sign_in" and "Sign in" yield the same
// words.
func splitGroundingWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9')
	})
}

// groundingStem keeps the first four characters of a longer word, which is
// enough to match "private" with "privacy" and "enabled" with "enables"
// without a morphology table.
func groundingStem(w string) string {
	if len(w) > 4 {
		return w[:4]
	}
	return w
}
