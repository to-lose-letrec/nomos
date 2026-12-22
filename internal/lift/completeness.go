package lift

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// CompletenessDiagnostic is a RECALL safeguard, complementary to the
// confidence gate's precision safeguard. Where the confidence gate drops
// lifts that say too much (internally-contradictory over-extraction), this
// signal warns when a lift may have said too little — when the source prose
// reads as several normative clauses but only a handful of constraints came
// back.
//
// It is a pure function: it does not touch the cache, the solver, or the
// pipeline. The cmd layer calls it after Lift and surfaces the result; Lift
// itself is unchanged. The returned *Diagnostic (Reason "lift_incomplete")
// is advisory — it never drops constraints, only flags a possible gap.
//
// The estimate is a heuristic, so the rule is deliberately CONSERVATIVE:
// it flags only clear under-lifts. A false positive here erodes trust in
// every other signal the tool emits (the same discipline as the confidence
// gate), so the bar to flag is high — see the rule in the function body.
//
// Returns nil when there is no evidence of an under-lift.
func CompletenessDiagnostic(chunk parse.Chunk, lifted dsl.Paragraph) *Diagnostic {
	estimate := estimateNormativeClauses(chunk.Text)
	got := len(lifted.Constraints)

	// Conservative flag rule: flag only when the gap between the raw modal
	// count and the lifted constraints is at least 2:
	//
	//     estimate - got >= 2
	//
	// The estimate is now a RAW MODAL COUNT (every normative-modal
	// occurrence in the prose, not "sentences containing a modal"). That
	// change is what lets this signal SEE under-lifts in dense normative
	// prose: a compound single sentence "the system shall do X and shall
	// do Y and must do Z" carries three modals, so a one-constraint lift of
	// it now reaches a gap of 2 and flags — the old sentence-count proxy
	// collapsed that whole sentence to an estimate of 1 and went blind.
	//
	// The gap-of-2 threshold is the conservative half of the trade. We NEVER
	// flag a gap of exactly 1, which is what kills the single-modal false
	// positive the old splitter could create: a lone "shall ... shall ..."?
	// no — a lone "shall" whose clause was split across two pieces, or one
	// modal that legitimately yielded zero constraints, is a gap of at most
	// 1 and is suppressed. Equality and over-lifts (got >= estimate, gap <=
	// 0) are likewise complete. We only act on a gap that survives the noise
	// in the raw count (permissive/non-deontic modals like "may"/"will" are
	// part of that noise — see normativeModal).
	if estimate-got < 2 {
		return nil
	}

	return &Diagnostic{
		ParagraphHash: chunk.Hash,
		StartLine:     chunk.StartLine,
		EndLine:       chunk.EndLine,
		Reason:        "lift_incomplete",
		Detail: fmt.Sprintf(
			"paragraph has ~%d normative modal(s) but only %d constraint(s) were lifted; some may be missing",
			estimate, got,
		),
	}
}

// normativeModal matches the explicit deontic-OBLIGATION modal vocabulary.
// Word-boundary, case-insensitive. We count what ears would treat as a
// requirement shape: the bare modals (shall/must/will/should), the
// periphrastic forms ("is/are required to", "is/are obligated to",
// "is/are prohibited from"), and — because the estimate is now a RAW count
// of occurrences rather than of sentences — the negated one-word forms
// ("shall not"/"must not") are still counted correctly via their bare modal
// ("shall not" contains "shall"), so they need no separate alternative.
//
// `may` is DELIBERATELY EXCLUDED. `may` is permissive ("the system MAY
// cache responses"), not an obligation, so it does not denote a normative
// clause a lift was responsible for capturing. Under the old
// sentence-counting proxy a stray `may` only mattered when it was the lone
// modal in a sentence, so its noise was largely absorbed; under a raw
// occurrence count it would inflate the gap directly (a permissive "may"
// sitting next to a genuine "shall" would push a complete 1-shall/1-
// constraint lift toward a false gap). Excluding it keeps the count
// strictly obligation-bearing and conservative. (`will`/`should` are
// retained: they routinely carry obligation force in spec prose, and the
// gap-of-2 threshold tolerates the occasional non-deontic use.)
//
// We intentionally do NOT reuse ears.Classify here: it is anchored to a
// full EARS sentence shape and returns at most one match for an entire
// text block, so it cannot count multiple normative modals within a
// paragraph. A direct modal scan is simpler and strictly more permissive
// (it counts normative prose that does not parse as a clean EARS shape,
// which is exactly the recall direction this safeguard wants).
var normativeModal = regexp.MustCompile(
	`(?i)\b(shall|must|will|should|is required to|are required to|` +
		`is obligated to|are obligated to|is prohibited from|are prohibited from)\b`,
)

// estimateNormativeClauses returns the RAW COUNT of normative-modal
// occurrences in text. This is the input to the gap-of-2 flag rule in
// CompletenessDiagnostic.
//
// Counting raw occurrences (rather than "sentences containing a modal", the
// old proxy) is what lets the signal see under-lifts in dense normative
// prose: a compound single sentence "the system shall do X and shall do Y
// and must do Z" carries three modals and so contributes 3, whereas the old
// sentence proxy collapsed it to 1 and went blind. It also sidesteps
// sentence segmentation entirely — no fragile [.!?]+ splitter, so the
// false positives that splitter created (mis-splitting "e.g." / "Fig. 3"
// inside a clause) are gone.
//
// The conservatism that the old sentence-count carried is now wholly in the
// gap-of-2 threshold: a single modal split across two prose pieces still
// counts exactly once (one occurrence), giving a gap of at most 1 against a
// zero-constraint lift, which never flags.
func estimateNormativeClauses(text string) int {
	if strings.TrimSpace(text) == "" {
		return 0
	}
	return len(normativeModal.FindAllString(text, -1))
}
