package repair

import (
	"strings"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// Change is the harness-agnostic preview of the source edit a Repair would make.
// It is the SURFACE-LEVEL realization of the structural transform (retract /
// weakenModal / scopeAntecedent) the repair package verifies and applies: a
// report or diff transport can render it without re-running the solver and
// without any knowledge of dsl internals.
//
// Before is the VERBATIM author prose of the paragraph that owns the target
// constraint (the line(s) a human wrote). After is the proposed replacement:
// empty for a delete, a conservative surface edit of Before when one is cleanly
// derivable, or — when no clean surface edit exists — a dsl.Pretty rendering of
// the transformed constraint. AfterRendered distinguishes those last two: true
// means After is the Pretty FALLBACK (a normalized re-rendering, not a minimal
// edit of the author's own words), so a consumer can flag it as such.
type Change struct {
	File               string
	StartLine, EndLine int
	ChangeKind         string // "replace" | "delete" | "insert"
	Before, After      string
	AfterRendered      bool // true when After is a dsl.Pretty fallback, not a surface edit
}

// PreviewChange derives the source-edit preview for repair r against doc. It is
// pure and deterministic and NEVER mutates doc (the Pretty-fallback paths
// deep-copy the target constraint before changing its Kind/When).
//
// Before is the target paragraph's verbatim Text, located by r.ParagraphHash.
// After is computed per r.Kind:
//   - KindRetract: ChangeKind "delete", After "" (the line is removed).
//   - KindWeakenModal: ChangeKind "replace". A conservative surface edit weakens
//     the RFC-2119 modal in Before to a permission ("may …"); if no recognized
//     modal phrase is found, After falls back to dsl.Pretty(target with Kind =
//     permission) and AfterRendered is set.
//   - KindScopeAntecedent: ChangeKind "replace". An " unless <¬C>" clause is
//     appended to Before; if Before cannot be cleanly extended, After falls back
//     to dsl.Pretty(target with When = r.ScopedWhen) and AfterRendered is set.
//
// A target paragraph that does not resolve yields a zero-ish Change (it should
// always resolve, since r came from Enumerate over this doc).
func PreviewChange(r Repair, doc dsl.Document) Change {
	para, constraint, ok := locate(doc, r)
	if !ok {
		return Change{}
	}
	file := para.SourceFile
	if file == "" {
		file = doc.SourceFile
	}
	ch := Change{
		File:      file,
		StartLine: para.StartLine,
		EndLine:   para.EndLine,
		Before:    para.Text,
	}

	switch r.Kind {
	case KindRetract:
		ch.ChangeKind = "delete"
		ch.After = ""
	case KindWeakenModal:
		ch.ChangeKind = "replace"
		if after, ok := surfaceWeaken(para.Text); ok {
			ch.After = after
		} else {
			c := constraint
			c.Kind = dsl.KindPermission
			ch.After = dsl.Pretty(c)
			ch.AfterRendered = true
		}
	case KindScopeAntecedent:
		ch.ChangeKind = "replace"
		if after, ok := surfaceScope(para.Text, r.ScopedWhen); ok {
			ch.After = after
		} else {
			c := constraint
			when := *r.ScopedWhen
			c.When = &when
			ch.After = dsl.Pretty(c)
			ch.AfterRendered = true
		}
	}
	return ch
}

// locate finds the paragraph owning the target constraint by r.ParagraphHash,
// and the target constraint within it by r.TargetConstraintID. The returned
// constraint is a VALUE COPY — callers that change its Kind/When for a Pretty
// fallback never touch doc's stored constraint.
func locate(doc dsl.Document, r Repair) (dsl.Paragraph, dsl.Constraint, bool) {
	for _, p := range doc.Paragraphs {
		if p.Hash != r.ParagraphHash {
			continue
		}
		for _, c := range p.Constraints {
			if c.ID == r.TargetConstraintID {
				return p, c, true
			}
		}
		return p, dsl.Constraint{}, true // paragraph found even if the constraint id drifted
	}
	return dsl.Paragraph{}, dsl.Constraint{}, false
}

// negatedModals are the RFC-2119 prohibition phrases weakenModal turns into a
// permission. The act FOLLOWS the phrase, so "<X> shall not <act>" becomes
// "<X> may <act>": we replace the phrase with "may" and drop the negation. A
// SMALL CLOSED set — only clearly-recognized phrases fire (a wrong surface edit
// is worse than an honest Pretty fallback).
var negatedModals = []string{
	"shall not",
	"must not",
	"may not",
	"is forbidden from",
	"is not permitted to",
}

// obligationModals are the RFC-2119 obligation phrases weakenModal turns into a
// permission ("<X> shall <act>" -> "<X> may <act>"). Same closed-set discipline.
var obligationModals = []string{
	"shall",
	"must",
	"is required to",
	"has to",
}

// surfaceWeaken attempts a conservative surface edit weakening the FIRST
// clearly-recognized RFC-2119 modal phrase in text to "may". Prohibition phrases
// (negated modals) are tried before bare obligation phrases so "shall not" is
// never mis-matched as the obligation "shall". It returns ok == false when no
// recognized phrase is found, so the caller falls back to a Pretty rendering
// rather than emit a wrong edit.
func surfaceWeaken(text string) (string, bool) {
	if out, ok := replaceFirstModal(text, negatedModals, "may"); ok {
		return out, true
	}
	return replaceFirstModal(text, obligationModals, "may")
}

// replaceFirstModal replaces the first whole-word, case-insensitive occurrence
// of any phrase in phrases with repl, preserving the rest of text verbatim. It
// matches on word boundaries (the char before/after the phrase is not a letter
// or digit) so "may" inside "maybe" or "must" inside "muster" never fires.
func replaceFirstModal(text string, phrases []string, repl string) (string, bool) {
	lower := strings.ToLower(text)
	best := -1
	var bestPhrase string
	for _, phrase := range phrases {
		i := indexWord(lower, phrase)
		if i >= 0 && (best < 0 || i < best) {
			best, bestPhrase = i, phrase
		}
	}
	if best < 0 {
		return "", false
	}
	// Gerund guard: "may" expects a bare verb. If the act following the modal is a
	// gerund (e.g. "is forbidden from DELETING ..."), the swap reads
	// ungrammatically ("may deleting"). A wrong surface edit is worse than an
	// honest Pretty fallback, so refuse the edit and let the caller render.
	if firstWordIsGerund(text[best+len(bestPhrase):]) {
		return "", false
	}
	return text[:best] + repl + text[best+len(bestPhrase):], true
}

// firstWordIsGerund reports whether the first word of s (after leading
// whitespace) ends in "-ing" and is long enough to be a verb gerund, excluding a
// small set of common non-verb "-ing" words. Conservative by design: a false
// negative just allows a clean surface edit; a false positive only forces the
// safe Pretty fallback.
func firstWordIsGerund(s string) bool {
	w := strings.TrimLeft(s, " \t")
	if i := strings.IndexAny(w, " \t.,;:"); i >= 0 {
		w = w[:i]
	}
	w = strings.ToLower(w)
	if len(w) < 6 || !strings.HasSuffix(w, "ing") {
		return false
	}
	switch w {
	case "nothing", "anything", "something", "everything", "morning", "ceiling", "evening":
		return false
	}
	return true
}

// indexWord returns the index of the first whole-word occurrence of phrase
// (already lowercased) in lower, or -1. A match is whole-word when neither the
// preceding nor following byte is alphanumeric.
func indexWord(lower, phrase string) int {
	from := 0
	for {
		rel := strings.Index(lower[from:], phrase)
		if rel < 0 {
			return -1
		}
		i := from + rel
		if !alnumBoundary(lower, i-1) && !alnumBoundary(lower, i+len(phrase)) {
			return i
		}
		from = i + 1
	}
}

// alnumBoundary reports whether the byte at index i (if in range) is an ASCII
// letter or digit — used to reject a phrase abutting another word character.
func alnumBoundary(s string, i int) bool {
	if i < 0 || i >= len(s) {
		return false
	}
	c := s[i]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// surfaceScope appends an " unless <C>" clause to text. The scoped `when` IS the
// negated condition ¬C the repair applies (scope_antecedent sets When = ¬C, so the
// rule fires only when ¬C). "X unless C" reads as "X holds when ¬C", which is
// exactly that applied semantics — so we render the POSITIVE C (the negation of
// `when`), NOT `when` itself. Rendering `when` (¬C) after "unless" would invert the
// meaning (it would read as "fires when C") and disagree with the Pretty fallback,
// which renders When = ¬C directly. It returns ok == false when the condition is
// nil or text is empty/blank, so the caller falls back to a Pretty rendering.
func surfaceScope(text string, when *dsl.Condition) (string, bool) {
	if when == nil {
		return "", false
	}
	trimmed := strings.TrimRight(text, " \t\r\n")
	if trimmed == "" {
		return "", false
	}
	tail := ""
	if strings.HasSuffix(trimmed, ".") {
		trimmed = strings.TrimSuffix(trimmed, ".")
		tail = "."
	}
	// "unless C" == "when not C" == when ¬C (the applied scope). `when` is ¬C, so C
	// is its negation — flip the operator back to the positive condition.
	positive := dsl.Condition{Variable: when.Variable, Op: dsl.NegateOp(when.Op), Value: when.Value}
	return trimmed + " unless " + renderConditionEnglish(positive) + tail, true
}

// renderConditionEnglish renders a condition as plain English for the "unless"
// clause: equality/inequality read as "is"/"is not", the ordered comparisons
// keep their operator symbol. Variable and value names are spelled as words
// (private_mode reads "private mode"), since the clause lands in the prose.
func renderConditionEnglish(c dsl.Condition) string {
	name, value := asWords(c.Variable), asWords(c.Value)
	switch c.Op {
	case dsl.OpEq:
		return name + " is " + value
	case dsl.OpNe:
		return name + " is not " + value
	default:
		return name + " " + string(c.Op) + " " + value
	}
}

// asWords spells an identifier as the words it is made of.
func asWords(id string) string {
	return strings.Join(strings.FieldsFunc(id, func(r rune) bool { return r == '_' }), " ")
}
