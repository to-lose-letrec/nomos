package lift

import (
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// cons returns a slice of n placeholder constraints. Only the count
// matters to CompletenessDiagnostic; the bodies are irrelevant.
func cons(n int) []dsl.Constraint {
	out := make([]dsl.Constraint, n)
	for i := range out {
		out[i] = dsl.Constraint{Kind: dsl.KindObligation}
	}
	return out
}

func TestCompleteness_UnderLiftFlagged(t *testing.T) {
	// Three normative modals, one constraint lifted: a clear under-lift.
	// rawModalCount=3, got=1 -> gap 2 -> flag.
	chunk := parse.Chunk{
		Hash:      "h1",
		StartLine: 10,
		EndLine:   12,
		Text: "The system shall log each request. " +
			"The system must alert on failure. " +
			"The operator shall acknowledge the alert.",
	}
	lifted := dsl.Paragraph{Hash: "h1", Constraints: cons(1)}

	diag := CompletenessDiagnostic(chunk, lifted)
	if diag == nil {
		t.Fatal("expected a lift_incomplete diagnostic, got nil")
	}
	if diag.Reason != "lift_incomplete" {
		t.Errorf("Reason = %q, want lift_incomplete", diag.Reason)
	}
	if diag.ParagraphHash != "h1" || diag.StartLine != 10 || diag.EndLine != 12 {
		t.Errorf("provenance not carried through: %+v", diag)
	}
	if diag.Detail == "" {
		t.Error("Detail should name the gap")
	}
}

func TestCompleteness_CompoundMultiModalSingleSentenceFlagged(t *testing.T) {
	// The case the old sentence-counting proxy was BLIND to: a single
	// compound sentence carrying three modals, with one constraint lifted.
	// Old proxy: 1 sentence-with-a-modal -> estimate 1 -> never flags.
	// Raw count: 3 modals, got 1 -> gap 2 -> flags. No sentence boundary
	// anywhere in the text, so this cannot be a splitter artifact.
	chunk := parse.Chunk{
		Hash:      "hc",
		StartLine: 20,
		EndLine:   20,
		Text:      "The system shall do X and shall do Y and must do Z.",
	}
	lifted := dsl.Paragraph{Hash: "hc", Constraints: cons(1)}

	diag := CompletenessDiagnostic(chunk, lifted)
	if diag == nil {
		t.Fatal("expected a lift_incomplete diagnostic for a compound multi-modal sentence, got nil")
	}
	if diag.Reason != "lift_incomplete" {
		t.Errorf("Reason = %q, want lift_incomplete", diag.Reason)
	}
}

func TestCompleteness_GapOfExactlyOneNil(t *testing.T) {
	// Two modals, one constraint: gap is exactly 1, below the gap-of-2 bar,
	// so NOT flagged. This is the conservative guarantee that kills the
	// single-modal-split false positive (which is also a gap of at most 1).
	chunk := parse.Chunk{
		Hash: "hg1",
		Text: "The system shall encrypt data. The system must rotate keys.",
	}
	lifted := dsl.Paragraph{Hash: "hg1", Constraints: cons(1)}

	if diag := CompletenessDiagnostic(chunk, lifted); diag != nil {
		t.Errorf("gap of exactly 1 should not flag, got %+v", diag)
	}
}

func TestCompleteness_CompleteLiftNil(t *testing.T) {
	// Two modals, two constraints: gap 0 (modals - constraints < 2) -> nil.
	chunk := parse.Chunk{
		Hash: "h2",
		Text: "The system shall encrypt data at rest. " +
			"The system must rotate keys monthly.",
	}
	lifted := dsl.Paragraph{Hash: "h2", Constraints: cons(2)}

	if diag := CompletenessDiagnostic(chunk, lifted); diag != nil {
		t.Errorf("complete lift should not flag, got %+v", diag)
	}
}

func TestCompleteness_OverLiftNil(t *testing.T) {
	// More constraints than normative modals (a compound clause carrying two
	// obligations under one modal) is never an under-lift: gap is negative.
	chunk := parse.Chunk{
		Hash: "h2b",
		Text: "The system shall encrypt data at rest. " +
			"The system must rotate and archive keys.",
	}
	lifted := dsl.Paragraph{Hash: "h2b", Constraints: cons(4)}

	if diag := CompletenessDiagnostic(chunk, lifted); diag != nil {
		t.Errorf("over-lift should not flag, got %+v", diag)
	}
}

func TestCompleteness_NoNormativeProseNil(t *testing.T) {
	// Descriptive prose with no deontic modal: estimate=0 -> nil, even
	// with zero constraints lifted.
	chunk := parse.Chunk{
		Hash: "h3",
		Text: "This section describes the data model and its lifecycle. " +
			"The cache fills over time as requests arrive.",
	}
	lifted := dsl.Paragraph{Hash: "h3", Constraints: nil}

	if diag := CompletenessDiagnostic(chunk, lifted); diag != nil {
		t.Errorf("non-normative prose should not flag, got %+v", diag)
	}
}

func TestCompleteness_SingleModalNotFlagged(t *testing.T) {
	// A single 'shall' whose clause spans two prose pieces must NOT
	// spuriously flag. With zero constraints, raw modal count is exactly 1
	// (only one 'shall' occurs), giving a gap of 1 — below the gap-of-2 bar.
	// This is the former splitter false positive, now suppressed by the
	// threshold rather than by sentence segmentation.
	chunk := parse.Chunk{
		Hash: "h4",
		Text: "Upon receiving a valid request, the gateway shall forward it " +
			"to the upstream service. The upstream is described in section 4.",
	}
	lifted := dsl.Paragraph{Hash: "h4", Constraints: nil}

	if diag := CompletenessDiagnostic(chunk, lifted); diag != nil {
		t.Errorf("single normative clause should not flag, got %+v", diag)
	}
}

func TestCompleteness_SingleNormativeSentenceZeroConstraintsNil(t *testing.T) {
	// One modal, zero constraints lifted. Raw count 1, gap 1, below the
	// gap-of-2 bar -> still nil: a lone clause is never "materially below"
	// anything.
	chunk := parse.Chunk{
		Hash: "h5",
		Text: "The system shall reject malformed packets.",
	}
	lifted := dsl.Paragraph{Hash: "h5", Constraints: nil}

	if diag := CompletenessDiagnostic(chunk, lifted); diag != nil {
		t.Errorf("lone normative sentence should not flag, got %+v", diag)
	}
}

func TestCompleteness_PermissiveMayNotCounted(t *testing.T) {
	// `may` is permissive, not an obligation, and must not contribute to the
	// raw count. Here: one genuine 'shall', one 'may', one constraint. If
	// 'may' counted, raw=2, gap=1 (still nil here) — but to make the
	// exclusion observable, pair the 'may' with a zero-constraint lift: a
	// lone 'shall' plus a 'may' must give raw=1, gap=1, nil. If 'may'
	// counted it would be raw=2, gap=2, and flag.
	chunk := parse.Chunk{
		Hash: "hmay",
		Text: "The system shall reject bad input. The system may cache responses.",
	}
	lifted := dsl.Paragraph{Hash: "hmay", Constraints: nil}

	if diag := CompletenessDiagnostic(chunk, lifted); diag != nil {
		t.Errorf("permissive 'may' must not count toward the gap, got %+v", diag)
	}
}

func TestEstimateNormativeClauses(t *testing.T) {
	// estimateNormativeClauses now returns a RAW COUNT of normative-modal
	// occurrences (no sentence segmentation).
	cases := []struct {
		name string
		text string
		want int
	}{
		{"empty", "", 0},
		{"whitespace only", "   \n\t ", 0},
		{"descriptive", "The module loads configuration from disk.", 0},
		{"single shall", "The system shall log requests.", 1},
		{"two sentences two modals", "X shall a. Y must b.", 2},
		{"two modals one sentence", "The system shall log and must alert.", 2},
		{"compound three modals one sentence", "The system shall do X and shall do Y and must do Z.", 3},
		{"periphrastic only", "The agent is required to retry. The peer is prohibited from caching.", 2},
		{"negated counts via bare modal", "The system shall not drop frames.", 1},
		{"permissive may not counted", "The system may cache responses.", 0},
		{"may alongside shall counts only shall", "The system shall log and may cache.", 1},
	}
	for _, c := range cases {
		if got := estimateNormativeClauses(c.text); got != c.want {
			t.Errorf("%s: estimateNormativeClauses(%q) = %d, want %d", c.name, c.text, got, c.want)
		}
	}
}
