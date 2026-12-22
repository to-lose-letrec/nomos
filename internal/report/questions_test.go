package report

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interpret"
)

// questionDoc is a two-paragraph document the rendered questions can recover spans
// from: hashA at lines 1-2, hashB at lines 5-6.
func questionDoc() dsl.Document {
	return dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		SourceFile:    "spec.md",
		Paragraphs: []dsl.Paragraph{
			{Hash: "hashA", StartLine: 1, EndLine: 2, Constraints: []dsl.Constraint{{ID: "A.1", Kind: dsl.KindObligation}}},
			{Hash: "hashB", StartLine: 5, EndLine: 6, Constraints: []dsl.Constraint{{ID: "B.1", Kind: dsl.KindObligation}}},
		},
	}
}

// TestBuildJSONQuestionsRecoversSpans proves the report layer derives a question's
// SourceSpans from the document: the question paragraph first, then each
// would-yield partner, with the flipped paragraph excluded from partners.
func TestBuildJSONQuestionsRecoversSpans(t *testing.T) {
	q := interpret.Question{
		Class:            interpret.ClassOnlyIf,
		ParagraphHash:    "hashA",
		ConstraintID:     "A.1",
		Text:             "does this if mean only if?",
		Rewrite:          interpret.Rewrite{Kind: interpret.RewriteSetOnlyIf, ConstraintID: "A.1"},
		WouldYieldHashes: []string{"hashB"},
	}
	got := buildJSONQuestions([]interpret.Question{q}, questionDoc())
	if len(got) != 1 {
		t.Fatalf("want 1 rendered question, got %d", len(got))
	}
	jq := got[0]
	// Two spans: the question paragraph (hashA, 1-2) then the partner (hashB, 5-6).
	if len(jq.SourceSpans) != 2 {
		t.Fatalf("want 2 source spans (paragraph + partner), got %d: %+v", len(jq.SourceSpans), jq.SourceSpans)
	}
	if jq.SourceSpans[0] != (SourceSpan{File: "spec.md", StartLine: 1, EndLine: 2}) {
		t.Errorf("span[0] (question paragraph) = %+v, want hashA 1-2", jq.SourceSpans[0])
	}
	if jq.SourceSpans[1] != (SourceSpan{File: "spec.md", StartLine: 5, EndLine: 6}) {
		t.Errorf("span[1] (partner) = %+v, want hashB 5-6", jq.SourceSpans[1])
	}
	if jq.Rewrite.Kind != "set_only_if" || jq.Rewrite.ConstraintID != "A.1" {
		t.Errorf("rewrite = %+v, want set_only_if/A.1", jq.Rewrite)
	}
}

// TestJSONEnvelopeQuestionsAlwaysPresent proves the FOURTH additive-in-v1 field is
// ALWAYS present: a run with no questions marshals "questions": [] (a non-nil empty
// array), never null and never absent, so a consumer never branches on presence.
func TestJSONEnvelopeQuestionsAlwaysPresent(t *testing.T) {
	var buf bytes.Buffer
	now := func() time.Time { return time.Unix(0, 0).UTC() }
	if err := JSON(&buf, nil, questionDoc(), now, nil, JSONCoverageLoss{}, nil, nil, nil, nil, nil, false, false); err != nil {
		t.Fatalf("JSON: %v", err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(buf.Bytes(), &raw); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	q, ok := raw["questions"]
	if !ok {
		t.Fatalf("envelope is missing the always-present questions[] key")
	}
	if string(q) != "[]" {
		t.Errorf("questions on a no-question run = %s, want [] (non-nil empty, never null)", q)
	}
	// Schema stays v1 (additive, no bump).
	var env JSONEnvelope
	if err := json.Unmarshal(buf.Bytes(), &env); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if env.SchemaVersion != JSONSchemaVersion {
		t.Errorf("schema = %q, want %q (additive field, no bump)", env.SchemaVersion, JSONSchemaVersion)
	}
}
