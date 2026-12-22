package dsl

import (
	"fmt"
	"strings"
)

// Pretty renders a constraint back into FRETish-shaped English. The output is
// for human audit: it lets a spec author read the LLM's interpretation of
// their prose without inspecting JSON. The rendering is deterministic — given
// the same Constraint, it produces the same string.
//
// Pretty is lossy in the direction that does not matter: it omits the
// constraint ID and the original paragraph text (callers already have those
// from Paragraph). It does not omit any semantic field.
func Pretty(c Constraint) string {
	// NormalizeWhenAll first so a 1-element WhenAll folds back into When (keeping
	// every single-condition path byte-identical) and a stray When+WhenAll pair
	// is merged before NormalizeOnlyIf gates OnlyIf on the result.
	c = c.NormalizeWhenAll()
	c = c.NormalizeOnlyIf()
	var b strings.Builder
	// A leading "When C, …" prefix renders a SUFFICIENT antecedent. An OnlyIf
	// obligation/prohibition expresses NECESSITY ("X only if C"), so its
	// antecedent is rendered as a trailing "… only if C" clause instead — see
	// the onlyIf branches below. Every other conditional uses the prefix.
	//
	// A WhenAll antecedent is a CONJUNCTION (A ∧ B ∧ …) of sufficient atoms; it
	// renders with the same leading-prefix placement as a single When, joining
	// each atom's prettyCondition with " and ". Per only_if is
	// restricted to single-condition antecedents, so a multi-atom
	// WhenAll never carries OnlyIf and needs no trailing "only if" variant.
	if len(c.WhenAll) > 0 {
		atoms := make([]string, len(c.WhenAll))
		for i, atom := range c.WhenAll {
			atoms[i] = prettyCondition(atom)
		}
		b.WriteString("When ")
		b.WriteString(strings.Join(atoms, " and "))
		b.WriteString(", ")
	} else if c.When != nil && !c.OnlyIf {
		b.WriteString("When ")
		b.WriteString(prettyCondition(*c.When))
		b.WriteString(", ")
	}
	actor := c.Actor
	if actor == "" {
		actor = "the system"
	}
	switch c.Kind {
	case KindObligation:
		// A value-distinctness mandate renders as "<actor> must set <attribute>
		// to <value> [when <when>]". The mandate is the constraint's
		// body, so its prose replaces the action verb; a trailing "when <when>"
		// clause carries the optional antecedent (the mandate applies when the
		// trigger holds). Only obligations carry a mandate (NormalizeMandate drops
		// it on any other kind), so this branch is the only place it renders.
		if c.Mandate != nil && !c.OnlyIf {
			fmt.Fprintf(&b, "%s must set %s to %s", actor, c.Mandate.Attribute, c.Mandate.Value)
			if c.When != nil {
				// Undo the leading "When C, " prefix the top-of-function emitted
				// for a plain sufficient antecedent: a mandate renders its trigger
				// as a TRAILING "when <when>" clause instead. Rebuild from scratch
				// so the prefix never appears.
				b.Reset()
				fmt.Fprintf(&b, "%s must set %s to %s when %s",
					actor, c.Mandate.Attribute, c.Mandate.Value, prettyCondition(*c.When))
			}
			b.WriteString(".")
			return b.String()
		}
		fmt.Fprintf(&b, "%s shall %s", actor, c.Action)
		if c.Timing != nil {
			b.WriteString(" ")
			b.WriteString(prettyTiming(*c.Timing))
		}
		if c.OnlyIf && c.When != nil {
			fmt.Fprintf(&b, " only if %s", prettyCondition(*c.When))
		}
		b.WriteString(".")
	case KindProhibition:
		fmt.Fprintf(&b, "%s shall not %s", actor, c.Action)
		if c.Timing != nil {
			b.WriteString(" ")
			b.WriteString(prettyTiming(*c.Timing))
		}
		if c.OnlyIf && c.When != nil {
			fmt.Fprintf(&b, " only if %s", prettyCondition(*c.When))
		}
		b.WriteString(".")
	case KindPermission:
		fmt.Fprintf(&b, "%s may %s", actor, c.Action)
		if c.Timing != nil {
			b.WriteString(" ")
			b.WriteString(prettyTiming(*c.Timing))
		}
		b.WriteString(".")
	case KindValueDomain:
		if c.Bound != nil {
			fmt.Fprintf(&b, "%s must be %s %s.", c.Bound.Var, c.Bound.Op, c.Bound.Value)
		} else {
			b.WriteString("<malformed domain constraint: nil bound>")
		}
	case KindMutualExclusion:
		fmt.Fprintf(&b, "%s shall not perform %s together with any of: %s.",
			actor, c.Action, strings.Join(c.Excludes, ", "))
	case KindTiming:
		fmt.Fprintf(&b, "%s shall %s", actor, c.Action)
		if c.Timing != nil {
			b.WriteString(" ")
			b.WriteString(prettyTiming(*c.Timing))
		}
		b.WriteString(".")
	default:
		fmt.Fprintf(&b, "<unknown constraint kind %q>", c.Kind)
	}
	return b.String()
}

func prettyCondition(cond Condition) string {
	return fmt.Sprintf("%s %s %s", cond.Variable, cond.Op, cond.Value)
}

func prettyTiming(t Timing) string {
	switch t.Bound {
	case BoundWithin:
		if t.MaxSec != nil {
			return fmt.Sprintf("within %s%s", prettyDuration(*t.MaxSec), prettyTrigger(t.Trigger))
		}
	case BoundAfter:
		if t.MinSec != nil {
			return fmt.Sprintf("no sooner than %s%s", prettyDuration(*t.MinSec), prettyTrigger(t.Trigger))
		}
	case BoundBefore:
		if t.MaxSec != nil {
			return fmt.Sprintf("before %s elapse%s", prettyDuration(*t.MaxSec), prettyTrigger(t.Trigger))
		}
	case BoundBetween:
		if t.MinSec != nil && t.MaxSec != nil {
			return fmt.Sprintf("between %s and %s%s",
				prettyDuration(*t.MinSec), prettyDuration(*t.MaxSec), prettyTrigger(t.Trigger))
		}
	}
	return fmt.Sprintf("<malformed timing %q>", t.Bound)
}

func prettyTrigger(trigger string) string {
	if trigger == "" {
		return ""
	}
	return " of " + trigger
}

func prettyDuration(sec int) string {
	switch {
	case sec >= 86400 && sec%86400 == 0:
		return pluralUnit(sec/86400, "day")
	case sec >= 3600 && sec%3600 == 0:
		return pluralUnit(sec/3600, "hour")
	case sec >= 60 && sec%60 == 0:
		return pluralUnit(sec/60, "minute")
	default:
		return pluralUnit(sec, "second")
	}
}

func pluralUnit(n int, unit string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", unit)
	}
	return fmt.Sprintf("%d %ss", n, unit)
}
