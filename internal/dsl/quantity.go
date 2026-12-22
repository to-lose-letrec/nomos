package dsl

import "strings"

// CanonicalizeQuantity normalizes a numeric-quantity name to a stable form used
// ONLY as a collision key when deciding whether two value-domain bounds refer to
// the same quantity. It is a PURE, model-free string operation: same input always
// yields the same output, with no external state.
//
// It is the value-domain analogue of CanonicalizeAction (the synonym fold): STOP-WORD /
// ARTICLE NORMALIZATION followed by a SMALL, HAND-AUDITED SYNONYM FOLD. It
// collapses surface differences that a human reads as the same quantity but that
// a verbatim quantity key would otherwise treat as distinct — e.g. "serial
// number", "serialNumber", and "serial" all naming the certificate serial.
//
// It deliberately does NOT fold ANTONYMS — a quantity has no
// obligation/prohibition polarity, so there is nothing to sign-fold (mirrors
// ensureIntTime's deliberate exclusion of ResolveAntonym in lowering). It also
// does NOT fold SEMANTICALLY-DISTINCT quantities: every synonym entry must be a
// true same-quantity surface, so collapsing two surfaces onto one collision key
// can only ever recover a genuine contradiction, never invent one.
//
// The transform, in order:
//
//  1. lowercase,
//  2. split on whitespace (collapsing internal runs and trimming as a side
//     effect),
//  3. drop every token that is a stop word (articles + a small filler set; see
//     quantityStopWords),
//  4. fold every surviving token that is a known synonym to its representative
//     (see quantitySynonyms), applied per-token AFTER stop-word removal,
//  5. rejoin the surviving tokens with single spaces.
//
// IMPORTANT: this is used for the COLLISION KEY only. The original quantity name
// is never replaced — the stored DomainBound.Var and all human-facing output
// continue to cite the verbatim surface. Canonicalization is invisible outside
// the keying.
func CanonicalizeQuantity(quantity string) string {
	// Normalize the SEPARATOR CONVENTION (snake_case '_' and camelCase
	// boundaries -> spaces) BEFORE tokenizing, so that "serial_number",
	// "serialNumber", and "serial number" tokenize identically and all fold to
	// "serial" ("number" is a stop word). This MUST run before the
	// stop-word/synonym maps below — see splitIdentifierSurface's load-bearing
	// ordering guardrail: the maps are audited against the post-split token
	// stream, and a future synonym could be newly exposed by mid-identifier
	// splitting.
	fields := strings.Fields(strings.ToLower(splitIdentifierSurface(quantity)))
	kept := fields[:0]
	for _, tok := range fields {
		if quantityStopWords[tok] {
			continue
		}
		if rep, ok := quantitySynonyms[tok]; ok {
			tok = rep
		}
		kept = append(kept, tok)
	}
	return strings.Join(kept, " ")
}

// quantityStopWords is the conservative, fixed set of tokens stripped by
// CanonicalizeQuantity. Articles plus "number" — a generic counting noun that
// never carries the identity of a quantity on its own (a quantity IS already a
// number, so the word is redundant: "serial number" and "serial" name the same
// thing). Grow this set only with the same care: every addition must be a word
// whose presence or absence cannot change which quantity a bound refers to.
var quantityStopWords = map[string]bool{
	"a":      true,
	"an":     true,
	"the":    true,
	"number": true,
}

// quantitySynonyms maps spec-equivalent quantity surfaces to ONE representative
// form, applied per-token AFTER stop-word removal. It is intentionally TINY and
// HAND-AUDITED: every entry must be a TRUE same-quantity surface. A token that
// merely shares a topic but names a DIFFERENT quantity must be excluded, or it
// would manufacture a false contradiction by joining two unrelated bounds onto
// one Int.
//
// Current entry folds the camelCase single-token form onto the stop-word-split
// surface so "serialNumber", "serial number", and "serial" all canonicalize to
// "serial":
//
//	serialnumber -> serial   (the lift may emit either surface for the same field)
var quantitySynonyms = map[string]string{
	"serialnumber": "serial",
}
