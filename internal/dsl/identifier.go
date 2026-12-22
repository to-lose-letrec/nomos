package dsl

import (
	"strings"
	"unicode"
)

// splitIdentifierSurface normalizes the SEPARATOR CONVENTION of an identifier
// surface BEFORE tokenization, so that the same identifier written with
// different separator/case styles tokenizes identically:
//
//	"serial_number" -> "serial number"
//	"serialNumber"  -> "serial Number"   (the caller lowercases afterward)
//	"serial number" -> "serial number"   (unchanged)
//	"use_of_symbol_::" -> "use of symbol ::"
//
// It performs two transforms:
//
//  1. Replace '_' with a space (the snake_case separator).
//  2. Insert a space at camelCase and digit boundaries — specifically at a
//     lowercase/digit -> uppercase transition and at a letter <-> digit
//     transition — so "serialNumber" and "tls13" split into their words.
//
// This is NORMALIZATION, NOT SYNONYMY: a separator convention carries no
// identity, so folding "a_b" <-> "a b" <-> "aB" can only ever join surfaces
// that are LITERALLY THE SAME identifier. It therefore cannot merge two
// genuinely distinct identifiers (the separator-not-semantic invariant).
//
// LOAD-BEARING ORDERING GUARDRAIL: the separator-not-semantic
// invariant is safe ONLY because this split runs BEFORE the tiny, hand-audited
// stop-word and synonym maps in CanonicalizeAction / CanonicalizeQuantity. The
// split exposes mid-identifier tokens that were previously hidden inside a
// single fused token (e.g. "serialNumber" -> "serial" + "number", and "number"
// is a quantity stop word). That is correct ONLY while every stop-word/synonym
// entry is a separator-insensitive same-identity fold. A FUTURE synonym
// addition could be newly (and wrongly) exposed by this mid-identifier
// splitting — e.g. a synonym keyed on a word that only ever appeared as a
// sub-token of a compound identifier. Any new stop-word/synonym entry MUST be
// re-audited against the post-split token stream, NOT the raw surface. Do not
// reorder this split to run after the maps, and do not add a map entry without
// checking what mid-identifier tokens the split now exposes.
func splitIdentifierSurface(s string) string {
	if s == "" {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 4)
	prev := rune(-1)
	for _, r := range s {
		if r == '_' {
			b.WriteRune(' ')
			prev = ' '
			continue
		}
		// Insert a boundary space when the previous rune and this rune sit on a
		// camelCase or letter/digit boundary. We never insert before the first
		// rune or directly after a space we just emitted.
		if prev != rune(-1) && prev != ' ' && isCaseOrDigitBoundary(prev, r) {
			b.WriteRune(' ')
		}
		b.WriteRune(r)
		prev = r
	}
	return b.String()
}

// isCaseOrDigitBoundary reports whether a space should be inserted between two
// adjacent runes to split a camelCase or alphanumeric identifier into words:
//
//   - lowercase/digit -> uppercase  ("serialNumber" -> "serial Number")
//   - letter <-> digit              ("tls13" -> "tls 13", "13tls" -> "13 tls")
//
// It deliberately does NOT split inside a run of uppercase letters
// ("HTTPServer" is left as one token rather than "H T T P Server"); the
// downstream maps are case-folded and key on whole tokens, so over-splitting
// acronyms would only fragment a single identity, never merge two — but leaving
// them intact keeps the surface closest to its written form.
func isCaseOrDigitBoundary(prev, cur rune) bool {
	switch {
	case (unicode.IsLower(prev) || unicode.IsDigit(prev)) && unicode.IsUpper(cur):
		return true
	case unicode.IsLetter(prev) && unicode.IsDigit(cur):
		return true
	case unicode.IsDigit(prev) && unicode.IsLetter(cur):
		return true
	default:
		return false
	}
}
