package report

import (
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/completeness"
	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// questions_completeness_test.go locks RenderCompletenessQuestions onto the SAME
// locked escalation-contract JSONQuestion shape the other three channels use:
// Kind/Class "completeness", one side per COVERED case + one for the UNCOVERED
// value, the fixed confirm/distinguish/reword vocabulary (with the divergent
// advisory confirm move that materializes NOTHING), recovered spans, and a stable
// q_-prefixed id keyed on VariableCanonical+UncoveredValue. The fire rule itself
// is locked in internal/completeness; here we pin the report contract.

// completenessDoc is a three-paragraph document the rendered question recovers
// spans from: the two covered guards plus the uncovered value's first-mention
// paragraph.
func completenessDoc() dsl.Document {
	return dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		SourceFile:    "spec.md",
		Paragraphs: []dsl.Paragraph{
			{Hash: "pGet", StartLine: 1, EndLine: 2, Text: "serve GET"},
			{Hash: "pPost", StartLine: 5, EndLine: 6, Text: "serve POST"},
			{Hash: "pPut", StartLine: 9, EndLine: 10, Text: "method may be PUT"},
		},
	}
}

// methodGapQuestion is the carrier completeness.Probe emits for method guarded at
// GET/POST with PUT named (domain bound) but ungoverned: two covered sides then
// the uncovered value.
func methodGapQuestion() completeness.Question {
	return completeness.Question{
		VariableCanonical: "method",
		UncoveredValue:    "put",
		Sides: []completeness.Side{
			{ParagraphHash: "pGet", ConstraintID: "pGet:0", Value: "get", Governed: true},
			{ParagraphHash: "pPost", ConstraintID: "pPost:0", Value: "post", Governed: true},
			{ParagraphHash: "pPut", Value: "put", Governed: false},
		},
	}
}

// TestRenderCompletenessContractShape proves the completeness producer renders
// into the locked JSONQuestion shape: a stable q_-prefixed id, Kind/Class
// "completeness", one side per covered case plus the uncovered value, recovered
// spans, and the fixed confirm/distinguish/reword options mapping to
// affirm/dismiss/revise.
func TestRenderCompletenessContractShape(t *testing.T) {
	got := RenderCompletenessQuestions([]completeness.Question{methodGapQuestion()}, completenessDoc())
	if len(got) != 1 {
		t.Fatalf("want 1 rendered question, got %d", len(got))
	}
	q := got[0]

	if !strings.HasPrefix(q.ID, "q_") || len(q.ID) <= len("q_") {
		t.Errorf("id = %q, want a non-empty 'q_'-prefixed hash", q.ID)
	}
	if q.Kind != "completeness" {
		t.Errorf("kind = %q, want completeness", q.Kind)
	}
	if q.Class != "completeness" {
		t.Errorf("class = %q, want completeness", q.Class)
	}
	// The carrier paragraph hash is the uncovered value's first-mention paragraph.
	if q.ParagraphHash != "pPut" {
		t.Errorf("paragraph hash = %q, want pPut (the uncovered value's paragraph)", q.ParagraphHash)
	}

	// One side per covered case (2) plus the uncovered value (1) = 3.
	if len(q.Sides) != 3 {
		t.Fatalf("want 3 sides (2 covered + 1 uncovered), got %d: %+v", len(q.Sides), q.Sides)
	}
	// Covered sides recover their governing constraint + span.
	wantSpans := map[string]SourceSpan{
		"pGet":  {File: "spec.md", StartLine: 1, EndLine: 2},
		"pPost": {File: "spec.md", StartLine: 5, EndLine: 6},
		"pPut":  {File: "spec.md", StartLine: 9, EndLine: 10},
	}
	for i, s := range q.Sides {
		if s.SourceSpan != wantSpans[s.ParagraphHash] {
			t.Errorf("side %d (%s) span = %+v, want %+v (recovered from doc)", i, s.ParagraphHash, s.SourceSpan, wantSpans[s.ParagraphHash])
		}
		if s.Action == "" {
			t.Errorf("side %d must render the X == value surface, got empty", i)
		}
	}
	// The covered sides carry their constraint id; the uncovered side carries none.
	if q.Sides[0].ConstraintID != "pGet:0" || q.Sides[1].ConstraintID != "pPost:0" {
		t.Errorf("covered sides must carry their governing constraint ids, got %q/%q", q.Sides[0].ConstraintID, q.Sides[1].ConstraintID)
	}
	if q.Sides[2].ConstraintID != "" {
		t.Errorf("uncovered side must carry NO constraint id (display-only), got %q", q.Sides[2].ConstraintID)
	}

	// Options: exactly {confirm->affirm, distinguish->dismiss, reword->revise}.
	wantMoves := map[string]string{"confirm": "affirm", "distinguish": "dismiss", "reword": "revise"}
	gotMoves := map[string]string{}
	for _, o := range q.Options {
		gotMoves[o.ID] = o.Resolution.Move
	}
	if len(gotMoves) != len(wantMoves) {
		t.Fatalf("option ids = %v, want exactly %v", gotMoves, wantMoves)
	}
	for id, move := range wantMoves {
		if gotMoves[id] != move {
			t.Errorf("option %q move = %q, want %q", id, gotMoves[id], move)
		}
	}
}

// TestRenderCompletenessTextNamesCoveredAndUncovered proves the human question
// text surfaces the covered set and the uncovered value, so the author sees what
// IS governed and what is referenced-but-ungoverned.
func TestRenderCompletenessTextNamesCoveredAndUncovered(t *testing.T) {
	got := RenderCompletenessQuestions([]completeness.Question{methodGapQuestion()}, completenessDoc())
	if len(got) != 1 {
		t.Fatalf("want 1 rendered question, got %d", len(got))
	}
	text := got[0].Text
	for _, want := range []string{"method", "get", "post", "put", "ungoverned"} {
		if !strings.Contains(text, want) {
			t.Errorf("question text must mention %q, got %q", want, text)
		}
	}
}

// TestRenderCompletenessIDStable locks the CI property: the same gap renders to
// the SAME id across independent calls, so an offline answer survives re-runs.
func TestRenderCompletenessIDStable(t *testing.T) {
	doc := completenessDoc()
	first := RenderCompletenessQuestions([]completeness.Question{methodGapQuestion()}, doc)
	second := RenderCompletenessQuestions([]completeness.Question{methodGapQuestion()}, doc)
	if len(first) != 1 || len(second) != 1 {
		t.Fatalf("want 1 question each, got %d and %d", len(first), len(second))
	}
	if first[0].ID != second[0].ID {
		t.Errorf("id not stable across runs: %q vs %q", first[0].ID, second[0].ID)
	}
}

// TestRenderCompletenessDistinctValuesDistinctIDs proves two uncovered values on
// the SAME variable get DISTINCT ids (UncoveredValue is folded into the
// condition), so answers do not collide.
func TestRenderCompletenessDistinctValuesDistinctIDs(t *testing.T) {
	doc := completenessDoc()
	putGap := methodGapQuestion()
	deleteGap := methodGapQuestion()
	deleteGap.UncoveredValue = "delete"
	deleteGap.Sides[2] = completeness.Side{ParagraphHash: "pPut", Value: "delete", Governed: false}

	got := RenderCompletenessQuestions([]completeness.Question{putGap, deleteGap}, doc)
	if len(got) != 2 {
		t.Fatalf("want 2 rendered questions, got %d", len(got))
	}
	if got[0].ID == got[1].ID {
		t.Errorf("two distinct uncovered values on the same variable produced the same id %q", got[0].ID)
	}
}

// TestRenderCompletenessEmptyInput proves an empty question slice renders to an
// empty (non-panicking) result — the off / no-gap path.
func TestRenderCompletenessEmptyInput(t *testing.T) {
	if got := RenderCompletenessQuestions(nil, completenessDoc()); len(got) != 0 {
		t.Errorf("nil input must render to empty, got %+v", got)
	}
}
