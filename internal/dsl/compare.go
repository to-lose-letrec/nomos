package dsl

import (
	"fmt"
	"sort"
	"strings"
)

// CanonicalConstraintKey produces a sort-stable signature for a constraint
// that captures every field reflect.DeepEqual would distinguish. The
// signature is used purely for ordering; the actual equality check
// remains reflect.DeepEqual after sort.
func CanonicalConstraintKey(c Constraint) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s|%s|%s|", c.Kind, c.Actor, c.Action)
	if c.When != nil {
		fmt.Fprintf(&b, "W:%s%s%s|", c.When.Variable, c.When.Op, c.When.Value)
	} else {
		b.WriteString("W:nil|")
	}
	if c.Timing != nil {
		fmt.Fprintf(&b, "T:%s/", c.Timing.Bound)
		if c.Timing.MinSec != nil {
			fmt.Fprintf(&b, "min=%d/", *c.Timing.MinSec)
		}
		if c.Timing.MaxSec != nil {
			fmt.Fprintf(&b, "max=%d/", *c.Timing.MaxSec)
		}
		fmt.Fprintf(&b, "trigger=%s|", c.Timing.Trigger)
	} else {
		b.WriteString("T:nil|")
	}
	if len(c.Excludes) > 0 {
		excludes := append([]string(nil), c.Excludes...)
		sort.Strings(excludes)
		fmt.Fprintf(&b, "X:%s|", strings.Join(excludes, ","))
	} else {
		b.WriteString("X:|")
	}
	return b.String()
}
