package report

import (
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/actionidentity"
	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// actionIdentityDoc is a two-paragraph document the rendered near-miss can recover
// spans from: hashOblig at lines 1-2, hashProhib at lines 5-6.
func actionIdentityDoc() dsl.Document {
	return dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		SourceFile:    "spec.md",
		Paragraphs: []dsl.Paragraph{
			{Hash: "hashOblig", StartLine: 1, EndLine: 2, Constraints: []dsl.Constraint{{ID: "O.1", Kind: dsl.KindObligation}}},
			{Hash: "hashProhib", StartLine: 5, EndLine: 6, Constraints: []dsl.Constraint{{ID: "P.1", Kind: dsl.KindProhibition}}},
		},
	}
}

// sampleQuestion is the carrier shape Probe would emit for the amber near-miss.
func sampleQuestion() actionidentity.Question {
	return actionidentity.Question{
		PairKey:        "hashOblig\x00O.1\x01hashProhib\x00P.1",
		ActorCanonical: "the controller",
		UnifiedAction:  "pulse amber signal",
		Sides: [2]actionidentity.Side{
			{ParagraphHash: "hashOblig", ConstraintID: "O.1", Action: "pulse the amber signal", Disposition: "required"},
			{ParagraphHash: "hashProhib", ConstraintID: "P.1", Action: "blink the amber phase", Disposition: "forbidden"},
		},
	}
}

// TestRenderActionIdentityQuestionsContractShape proves the action-identity producer
// renders into the SAME locked escalation-contract JSONQuestion shape as the
// interpret channel: a stable "q_"-prefixed id, Kind=="action_identity", exactly two
// sides with recovered spans, and the fixed confirm/distinguish/reword options
// mapping to affirm/dismiss/revise.
func TestRenderActionIdentityQuestionsContractShape(t *testing.T) {
	got := RenderActionIdentityQuestions([]actionidentity.Question{sampleQuestion()}, actionIdentityDoc(), nil)
	if len(got) != 1 {
		t.Fatalf("want 1 rendered question, got %d", len(got))
	}
	q := got[0]

	// Stable, non-empty, "q_"-prefixed id.
	if !strings.HasPrefix(q.ID, "q_") {
		t.Errorf("id = %q, want a 'q_' prefix", q.ID)
	}
	if len(q.ID) <= len("q_") {
		t.Errorf("id = %q, want a non-empty hash after the prefix", q.ID)
	}

	// Kind.
	if q.Kind != "action_identity" {
		t.Errorf("kind = %q, want action_identity", q.Kind)
	}

	// Exactly two sides, each with its constraint anchor and a recovered span.
	if len(q.Sides) != 2 {
		t.Fatalf("want exactly two sides, got %d: %+v", len(q.Sides), q.Sides)
	}
	wantSpans := map[string]SourceSpan{
		"hashOblig":  {File: "spec.md", StartLine: 1, EndLine: 2},
		"hashProhib": {File: "spec.md", StartLine: 5, EndLine: 6},
	}
	for i, s := range q.Sides {
		if s.ConstraintID == "" || s.ParagraphHash == "" {
			t.Errorf("side %d missing anchor: %+v", i, s)
		}
		if want := wantSpans[s.ParagraphHash]; s.SourceSpan != want {
			t.Errorf("side %d (%s) span = %+v, want %+v (recovered from doc)", i, s.ParagraphHash, s.SourceSpan, want)
		}
		if s.Action == "" {
			t.Errorf("side %d must carry its un-unified action surface, got empty", i)
		}
	}

	// Options: exactly {confirm->affirm, distinguish->dismiss, reword->revise}.
	if len(q.Options) != 3 {
		t.Fatalf("want exactly three options, got %d: %+v", len(q.Options), q.Options)
	}
	wantMoves := map[string]string{
		"confirm":     "affirm",
		"distinguish": "dismiss",
		"reword":      "revise",
	}
	gotMoves := map[string]string{}
	for _, o := range q.Options {
		gotMoves[o.ID] = o.Resolution.Move
	}
	if len(gotMoves) != len(wantMoves) {
		t.Fatalf("option ids = %v, want exactly %v", gotMoves, wantMoves)
	}
	for id, move := range wantMoves {
		if gotMoves[id] != move {
			t.Errorf("option %q resolution move = %q, want %q", id, gotMoves[id], move)
		}
	}
}

// TestRenderActionIdentityQuestionsIDStable locks the load-bearing CI property: the
// same near-miss input renders to the SAME id across two independent calls, so an
// offline answer survives re-runs.
func TestRenderActionIdentityQuestionsIDStable(t *testing.T) {
	doc := actionIdentityDoc()
	first := RenderActionIdentityQuestions([]actionidentity.Question{sampleQuestion()}, doc, nil)
	second := RenderActionIdentityQuestions([]actionidentity.Question{sampleQuestion()}, doc, nil)
	if len(first) != 1 || len(second) != 1 {
		t.Fatalf("want 1 question per call, got %d and %d", len(first), len(second))
	}
	if first[0].ID != second[0].ID {
		t.Errorf("id is not stable: %q != %q across two calls of the same input", first[0].ID, second[0].ID)
	}
}
