package dsl

import "strings"

// CanonicalizeAttribute normalizes an OUTCOME-ATTRIBUTE surface string to a
// stable form used ONLY as the attribute component of the value-distinctness
// outcome key (lower.ensureOutcome's `actor|attribute` key). It is a PURE,
// model-free string operation: same input always yields the same output, with
// no external state.
//
// It applies EXACTLY the CanonicalizeActor CONTRACT — separator/case/whitespace
// normalization ONLY (splitIdentifierSurface + lowercase + whitespace-collapse),
// with NO stop-word strip, NO synonym fold, and NO antonym fold:
//
//	"alert"        -> "alert"
//	"alert_code"   -> "alert code"
//	"alertCode"    -> "alert code"
//	"alert code"   -> "alert code"   (unchanged)
//
// The separator-only contract is SOUNDNESS-CRITICAL.
// An attribute is an identifier-like noun phrase; a synonym or stop-word fold
// would conflate two genuinely distinct attributes (a false-positive value
// clash) OR — applied on the value axis below — fold two distinct alert codes
// onto one constant and MISS a genuine contradiction. Separator/case is the
// ONLY axis on which two attribute surfaces denote the SAME attribute with
// certainty (the separator-not-semantic invariant), so it is the only axis
// folded here. This is the same reasoning CanonicalizeActor documents for the
// actor axis, and the attribute canon shares its implementation deliberately.
//
// IMPORTANT: this feeds the COLLISION KEY only. The stored
// dsl.ValueMandate.Attribute and all human-facing output continue to cite the
// verbatim attribute prose. Canonicalization is invisible outside the keying.
//
// An attribute that is empty or all-whitespace canonicalizes to the empty
// string.
func CanonicalizeAttribute(attribute string) string {
	fields := strings.Fields(strings.ToLower(splitIdentifierSurface(attribute)))
	return strings.Join(fields, " ")
}

// CanonicalizeValue normalizes a categorical OUTCOME-VALUE surface string (an
// alert code, a status name — an opaque identifier) to a stable form used both
// (a) by lower.ensureValueConst as the `mval_<canon>` keying surface and (b) by
// the "different value" filter in lower.emitMandateProbeBlocks. Keying and the
// filter run through the SAME canon, so they always agree.
//
// It applies EXACTLY the CanonicalizeActor CONTRACT — separator/case/whitespace
// normalization ONLY:
//
//	"illegal_parameter"   -> "illegal parameter"
//	"illegal-parameter"   -> "illegal parameter"   ('-' is a separator)
//	"illegalParameter"    -> "illegal parameter"
//	"illegal parameter"   -> "illegal parameter"   (unchanged)
//	"unsupported_extension" stays DISTINCT from "illegal_parameter"
//
// Alert codes are OPAQUE identifiers: "illegal_parameter" ≡ "illegal parameter"
// ≡ "illegal-parameter" (separator variance — the same value, fold) but
// "illegal_parameter" ≠ "unsupported_extension" (distinct values — never fold).
// A synonym/stop-word fold here would be UNSOUND on the value axis: it could
// collapse two distinct alert codes onto one constant, making
// `out==A ∧ out==B ∧ distinct` spuriously SAT and MISSING the contradiction
// . Separator/case is the only safe axis, so it is the
// only one folded.
//
// In addition to the CanonicalizeActor separators, the hyphen '-' is treated as
// a separator here: alert codes and status tokens are routinely written with
// hyphens ("illegal-parameter") as a pure surface variant of the underscore
// form, and folding that variance is the same separator-not-semantic invariant.
//
// A value that is empty or all-whitespace canonicalizes to the empty string.
func CanonicalizeValue(value string) string {
	// Treat '-' as a separator (in addition to the snake_case '_' and camelCase
	// boundaries splitIdentifierSurface already folds) so the hyphenated and
	// underscored surfaces of one categorical code collapse. This is a pure
	// separator fold — it can only join surfaces of the SAME identifier, never
	// merge two distinct codes.
	value = strings.ReplaceAll(value, "-", " ")
	fields := strings.Fields(strings.ToLower(splitIdentifierSurface(value)))
	return strings.Join(fields, " ")
}
