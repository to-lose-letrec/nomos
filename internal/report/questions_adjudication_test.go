package report

import (
	"testing"

	"github.com/to-lose-letrec/nomos/internal/actionidentity"
	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// questions_adjudication_test.go covers the ADJUDICATION-TIME PREVIEW fields
// RenderActionIdentityQuestions threads onto the locked escalation-contract shape:
//   - each side's Line is the VERBATIM owning paragraph Text (recovered by hash),
//   - the CONFIRM option carries the supplied confirmPreviews (one inner slice per
//     question) as its Preview.Changes,
//   - the distinguish/reword options carry NO Preview (nil).
// It is pure rendering — no z3.

// adjDoc is a two-paragraph document whose paragraph Text is KNOWN, so a rendered
// side's Line can be asserted byte-for-byte against the owning paragraph's prose.
func adjDoc() dsl.Document {
	return dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		SourceFile:    "spec.md",
		Paragraphs: []dsl.Paragraph{
			{
				Hash: "hashOblig", StartLine: 1, EndLine: 2,
				Text:        "When retention has elapsed, the controller shall purge the record.",
				Constraints: []dsl.Constraint{{ID: "O.1", Kind: dsl.KindObligation}},
			},
			{
				Hash: "hashProhib", StartLine: 5, EndLine: 6,
				Text:        "When a legal hold is active, the controller shall not delete the record.",
				Constraints: []dsl.Constraint{{ID: "P.1", Kind: dsl.KindProhibition}},
			},
		},
	}
}

// adjQuestion is the near-miss carrier the renderer maps over adjDoc.
func adjQuestion() actionidentity.Question {
	return actionidentity.Question{
		PairKey:        "hashOblig\x00O.1\x01hashProhib\x00P.1",
		ActorCanonical: "the controller",
		UnifiedAction:  "purge record",
		Sides: [2]actionidentity.Side{
			{ParagraphHash: "hashOblig", ConstraintID: "O.1", Action: "purge the record", Disposition: "required"},
			{ParagraphHash: "hashProhib", ConstraintID: "P.1", Action: "delete the record", Disposition: "forbidden"},
		},
	}
}

// adjPreview is one question's confirm-preview: two labeled before→after hunks the
// caller (the repair layer) threads in for the confirm option.
func adjPreview() []LabeledChange {
	return []LabeledChange{
		{
			Label: "retract obligation", File: "spec.md", StartLine: 1, EndLine: 2,
			ChangeKind: "delete", Before: "When retention has elapsed, the controller shall purge the record.", After: "",
		},
		{
			Label: "weaken prohibition", File: "spec.md", StartLine: 5, EndLine: 6,
			ChangeKind: "replace",
			Before:     "When a legal hold is active, the controller shall not delete the record.",
			After:      "When a legal hold is active, the controller may delete the record.",
		},
	}
}

// TestRenderActionIdentitySideLineIsVerbatimParagraphText: each rendered side's
// Line equals the VERBATIM Text of the paragraph it owns, recovered by
// ParagraphHash — the adjudication-time prose display the contract specifies.
func TestRenderActionIdentitySideLineIsVerbatimParagraphText(t *testing.T) {
	doc := adjDoc()
	confirmPreviews := [][]LabeledChange{adjPreview()}

	got := RenderActionIdentityQuestions([]actionidentity.Question{adjQuestion()}, doc, confirmPreviews)
	if len(got) != 1 {
		t.Fatalf("want 1 rendered question, got %d", len(got))
	}
	q := got[0]
	if len(q.Sides) != 2 {
		t.Fatalf("want exactly two sides, got %d: %+v", len(q.Sides), q.Sides)
	}

	textByHash := map[string]string{}
	for _, p := range doc.Paragraphs {
		textByHash[p.Hash] = p.Text
	}
	for i, s := range q.Sides {
		want := textByHash[s.ParagraphHash]
		if want == "" {
			t.Fatalf("side %d has an unexpected paragraph hash %q", i, s.ParagraphHash)
		}
		if s.Line != want {
			t.Errorf("side %d Line = %q, want the verbatim owning paragraph Text %q", i, s.Line, want)
		}
	}
}

// TestRenderActionIdentityConfirmCarriesThreadedPreview: the CONFIRM option's
// Preview.Changes equals exactly the supplied per-question preview, and the
// distinguish/reword options carry NO preview (nil).
func TestRenderActionIdentityConfirmCarriesThreadedPreview(t *testing.T) {
	doc := adjDoc()
	preview := adjPreview()
	confirmPreviews := [][]LabeledChange{preview}

	got := RenderActionIdentityQuestions([]actionidentity.Question{adjQuestion()}, doc, confirmPreviews)
	if len(got) != 1 {
		t.Fatalf("want 1 rendered question, got %d", len(got))
	}
	q := got[0]

	optByID := map[string]QuestionOption{}
	for _, o := range q.Options {
		optByID[o.ID] = o
	}

	confirm, ok := optByID["confirm"]
	if !ok {
		t.Fatal("no 'confirm' option rendered")
	}
	if confirm.Preview == nil {
		t.Fatal("confirm option Preview is nil — the threaded confirm-preview must be attached")
	}
	if len(confirm.Preview.Changes) != len(preview) {
		t.Fatalf("confirm Preview.Changes len = %d, want %d (the supplied previews verbatim)", len(confirm.Preview.Changes), len(preview))
	}
	for i := range preview {
		if confirm.Preview.Changes[i] != preview[i] {
			t.Errorf("confirm Preview.Changes[%d] = %+v, want supplied preview %+v", i, confirm.Preview.Changes[i], preview[i])
		}
	}

	// distinguish / reword carry no preview.
	for _, id := range []string{"distinguish", "reword"} {
		o, ok := optByID[id]
		if !ok {
			t.Errorf("no %q option rendered", id)
			continue
		}
		if o.Preview != nil {
			t.Errorf("option %q must carry NO preview, got %+v", id, o.Preview)
		}
	}
}

// TestRenderActionIdentityNoPreviewWhenNotThreaded: with a nil confirmPreviews the
// confirm option carries no Preview — the preview is OPTIONAL and only attached
// when the caller threads one. Guards against a spurious empty OptionPreview.
func TestRenderActionIdentityNoPreviewWhenNotThreaded(t *testing.T) {
	got := RenderActionIdentityQuestions([]actionidentity.Question{adjQuestion()}, adjDoc(), nil)
	if len(got) != 1 {
		t.Fatalf("want 1 rendered question, got %d", len(got))
	}
	for _, o := range got[0].Options {
		if o.Preview != nil {
			t.Errorf("option %q must have no Preview when none is threaded, got %+v", o.ID, o.Preview)
		}
	}
}

// TestRenderActionIdentityEmptyPreviewSliceSkipped: an EMPTY per-question preview
// slice is treated as "no preview" (not an empty OptionPreview{}), so the confirm
// option stays nil. This pins the len()>0 guard in the renderer.
func TestRenderActionIdentityEmptyPreviewSliceSkipped(t *testing.T) {
	confirmPreviews := [][]LabeledChange{{}} // one question, empty preview
	got := RenderActionIdentityQuestions([]actionidentity.Question{adjQuestion()}, adjDoc(), confirmPreviews)
	if len(got) != 1 {
		t.Fatalf("want 1 rendered question, got %d", len(got))
	}
	for _, o := range got[0].Options {
		if o.Preview != nil {
			t.Errorf("an empty preview slice must yield no Preview; option %q has %+v", o.ID, o.Preview)
		}
	}
}
