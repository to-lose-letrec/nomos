package report

import (
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/ambiguity"
	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// questions_ambiguity_test.go locks RenderAmbiguityQuestions onto the SAME locked
// escalation-contract JSONQuestion shape the other two channels use:
// Kind/Class "ambiguity", one side per reading, the fixed confirm/distinguish/
// reword vocabulary (with the divergent advisory confirm move), recovered spans,
// and a stable q_-prefixed id. The clustering itself is locked in
// internal/ambiguity; here we pin the report contract.

// ambigDoc is a two-paragraph document the rendered question can recover spans
// from: hashA at lines 1-3, hashB at lines 7-9.
func ambigDoc() dsl.Document {
	return dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		SourceFile:    "spec.md",
		Paragraphs: []dsl.Paragraph{
			{Hash: "hashA", StartLine: 1, EndLine: 3, Text: "the client retries on a fatal error"},
			{Hash: "hashB", StartLine: 7, EndLine: 9, Text: "another paragraph"},
		},
	}
}

// kindDispersionQuestion is the carrier ambiguity.Probe would emit for a paragraph
// whose 6 samples split 3 obligation / 3 prohibition (axis "kind").
func kindDispersionQuestion(hash string) ambiguity.Question {
	oblig := dsl.Constraint{Kind: dsl.KindObligation, Actor: "client", Action: "retry"}
	prohib := dsl.Constraint{Kind: dsl.KindProhibition, Actor: "client", Action: "retry"}
	return ambiguity.Question{
		ParagraphHash: hash,
		SampleCount:   6,
		DisagreeAxis:  "kind",
		Readings: []ambiguity.Reading{
			{Signature: "sig-obligation", Support: 3, Constraints: []dsl.Constraint{oblig}},
			{Signature: "sig-prohibition", Support: 3, Constraints: []dsl.Constraint{prohib}},
		},
	}
}

// TestRenderAmbiguityContractShape proves the ambiguity producer renders into the
// locked JSONQuestion shape: a stable q_-prefixed id, Kind/Class "ambiguity", one
// side per reading (each anchored to the paragraph and carrying a rendered
// structure), recovered spans, and the fixed confirm/distinguish/reword options
// mapping to affirm/dismiss/revise.
func TestRenderAmbiguityContractShape(t *testing.T) {
	got := RenderAmbiguityQuestions([]ambiguity.Question{kindDispersionQuestion("hashA")}, ambigDoc())
	if len(got) != 1 {
		t.Fatalf("want 1 rendered question, got %d", len(got))
	}
	q := got[0]

	if !strings.HasPrefix(q.ID, "q_") || len(q.ID) <= len("q_") {
		t.Errorf("id = %q, want a non-empty 'q_'-prefixed hash", q.ID)
	}
	if q.Kind != "ambiguity" {
		t.Errorf("kind = %q, want ambiguity", q.Kind)
	}
	if q.Class != "ambiguity" {
		t.Errorf("class = %q, want ambiguity", q.Class)
	}
	if q.ParagraphHash != "hashA" {
		t.Errorf("paragraph hash = %q, want hashA", q.ParagraphHash)
	}

	// One side per reading, each anchored, span-recovered, and carrying a surface.
	if len(q.Sides) != 2 {
		t.Fatalf("want one side per reading (2), got %d: %+v", len(q.Sides), q.Sides)
	}
	wantSpan := SourceSpan{File: "spec.md", StartLine: 1, EndLine: 3}
	for i, s := range q.Sides {
		if s.ParagraphHash != "hashA" {
			t.Errorf("side %d paragraph hash = %q, want hashA (all readings share the paragraph)", i, s.ParagraphHash)
		}
		if s.ConstraintID == "" {
			t.Errorf("side %d must carry the reading signature as its discriminator anchor", i)
		}
		if s.SourceSpan != wantSpan {
			t.Errorf("side %d span = %+v, want %+v (recovered from doc)", i, s.SourceSpan, wantSpan)
		}
		if s.Action == "" {
			t.Errorf("side %d must render the reading structure, got empty", i)
		}
	}
	// The two sides must carry DISTINCT signature anchors (so the id is stable
	// AND the sides are distinguishable).
	if q.Sides[0].ConstraintID == q.Sides[1].ConstraintID {
		t.Errorf("both sides share a signature anchor %q; readings must be distinct", q.Sides[0].ConstraintID)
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

// TestRenderAmbiguityTextNamesAxisAndSamples proves the human question text
// surfaces the dispersion axis and N, so the author knows WHY it fired.
func TestRenderAmbiguityTextNamesAxisAndSamples(t *testing.T) {
	got := RenderAmbiguityQuestions([]ambiguity.Question{kindDispersionQuestion("hashA")}, ambigDoc())
	if len(got) != 1 {
		t.Fatalf("want 1 rendered question, got %d", len(got))
	}
	text := got[0].Text
	if !strings.Contains(text, "kind") {
		t.Errorf("question text must name the disagreement axis 'kind', got %q", text)
	}
	if !strings.Contains(text, "ambiguous") {
		t.Errorf("question text must describe the paragraph as ambiguous, got %q", text)
	}
}

// TestRenderAmbiguityIDStable locks the load-bearing CI property: the same
// dispersion renders to the SAME id across independent calls, so an offline
// answer survives re-runs.
func TestRenderAmbiguityIDStable(t *testing.T) {
	doc := ambigDoc()
	first := RenderAmbiguityQuestions([]ambiguity.Question{kindDispersionQuestion("hashA")}, doc)
	second := RenderAmbiguityQuestions([]ambiguity.Question{kindDispersionQuestion("hashA")}, doc)
	if len(first) != 1 || len(second) != 1 {
		t.Fatalf("want 1 question each, got %d and %d", len(first), len(second))
	}
	if first[0].ID != second[0].ID {
		t.Errorf("id not stable across runs: %q vs %q", first[0].ID, second[0].ID)
	}
}

// TestRenderAmbiguityDistinctParagraphsDistinctIDs proves two dispersing
// paragraphs get DISTINCT ids (the paragraph hash is folded into the condition),
// so answers do not collide across paragraphs.
func TestRenderAmbiguityDistinctParagraphsDistinctIDs(t *testing.T) {
	doc := ambigDoc()
	got := RenderAmbiguityQuestions([]ambiguity.Question{
		kindDispersionQuestion("hashA"),
		kindDispersionQuestion("hashB"),
	}, doc)
	if len(got) != 2 {
		t.Fatalf("want 2 rendered questions, got %d", len(got))
	}
	if got[0].ID == got[1].ID {
		t.Errorf("two distinct paragraphs produced the same id %q", got[0].ID)
	}
}

// TestRenderAmbiguityEmptyInput proves an empty question slice renders to an
// empty (non-panicking) result — the off / no-dispersion path.
func TestRenderAmbiguityEmptyInput(t *testing.T) {
	if got := RenderAmbiguityQuestions(nil, ambigDoc()); len(got) != 0 {
		t.Errorf("nil input must render to empty, got %+v", got)
	}
}
