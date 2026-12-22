package report

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
)

func sampleDoc() dsl.Document {
	thirty := 30
	sixty := 60
	return dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		SourceFile:    "spec.md",
		Paragraphs: []dsl.Paragraph{
			{
				Hash: "p1", StartLine: 3, EndLine: 3,
				Text: "The system shall respond within 30 seconds of receipt.",
				Constraints: []dsl.Constraint{
					{
						ID:     "p1:0",
						Kind:   dsl.KindObligation,
						Actor:  "system",
						Action: "respond",
						Timing: &dsl.Timing{Bound: dsl.BoundWithin, MaxSec: &thirty},
					},
				},
			},
			{
				Hash: "p2", StartLine: 5, EndLine: 5,
				Text: "The system shall respond no sooner than 60 seconds after receipt.",
				Constraints: []dsl.Constraint{
					{
						ID:     "p2:0",
						Kind:   dsl.KindObligation,
						Actor:  "system",
						Action: "respond",
						Timing: &dsl.Timing{Bound: dsl.BoundAfter, MinSec: &sixty},
					},
				},
			},
		},
	}
}

func sampleDefects() []defect.Defect {
	return []defect.Defect{
		{
			Kind:            defect.KindContradiction,
			ParagraphHashes: []string{"p1", "p2"},
			ConstraintIDs:   []string{"p1:0", "p2:0"},
			Explanation:     "Within-30s and after-60s on the same response action are jointly unsatisfiable.",
			Confidence:      defect.TierHigh,
			AgreementRatio:  1.0,
		},
	}
}

func TestTextReport(t *testing.T) {
	var buf bytes.Buffer
	if err := Text(&buf, sampleDefects(), sampleDoc()); err != nil {
		t.Fatalf("Text: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "[CONTRADICTION]") {
		t.Errorf("missing kind header: %s", out)
	}
	if !strings.Contains(out, "These requirements cannot both hold:") {
		t.Errorf("missing conflict-shape lead sentence: %s", out)
	}
	// Each side is letter-labelled, pairing its file:line with the lifted
	// interpretation on one line (single-line spans collapse to one number).
	if !strings.Contains(out, "(A) spec.md:3 — ") || !strings.Contains(out, "(B) spec.md:5 — ") {
		t.Errorf("missing letter-labelled file:line + interpretation lines: %s", out)
	}
	if !strings.Contains(out, "respond within 30 seconds") || !strings.Contains(out, "no sooner than 60 seconds") {
		t.Errorf("missing source paragraph text: %s", out)
	}
	if !strings.Contains(out, "confidence: high") {
		t.Errorf("missing confidence tier label in header: %s", out)
	}
	if !strings.Contains(out, "agreement: 1.00") {
		t.Errorf("missing agreement ratio in header: %s", out)
	}
	if !strings.Contains(out, "within 30 seconds") {
		t.Errorf("expected pretty-printed lifted DSL to mention the 30-second bound; got: %s", out)
	}
	// The trailing correlation line pairs each label with its constraint id
	// (short ids pass through unchanged).
	if !strings.Contains(out, "constraint ids: (A) p1:0 · (B) p2:0") {
		t.Errorf("missing constraint-ids correlation line: %s", out)
	}
	// The sample defect has no conflation flag, so no conflation label should
	// leak into the header.
	if strings.Contains(out, "conflation:") {
		t.Errorf("unexpected conflation label for unflagged defect: %s", out)
	}
}

// TestTextReportShortIDs asserts that full 64-char constraint-id hashes never
// reach the text surface: the letter-labelled body is id-free and the
// trailing correlation line carries git-style 8-char prefixes (plus the
// :index) so a reader can still correlate with the JSON envelope, which keeps
// the full ids.
func TestTextReportShortIDs(t *testing.T) {
	const (
		hashA = "f572c96a23482e257a625e97a5860a641505329ed7ec30412ca06b067212b3f4"
		hashB = "19b10bfbf2092ad4e3046caa0e477d0dde381b4779578af2855efb91ee484687"
	)
	doc := sampleDoc()
	doc.Paragraphs[0].Hash = hashA
	doc.Paragraphs[0].Constraints[0].ID = hashA + ":0"
	doc.Paragraphs[1].Hash = hashB
	doc.Paragraphs[1].Constraints[0].ID = hashB + ":0"
	defects := sampleDefects()
	defects[0].ParagraphHashes = []string{hashA, hashB}
	defects[0].ConstraintIDs = []string{hashA + ":0", hashB + ":0"}

	var buf bytes.Buffer
	if err := Text(&buf, defects, doc); err != nil {
		t.Fatalf("Text: %v", err)
	}
	out := buf.String()
	if strings.Contains(out, hashA) || strings.Contains(out, hashB) {
		t.Errorf("full 64-char id leaked into text output: %s", out)
	}
	if !strings.Contains(out, "constraint ids: (A) f572c96a:0 · (B) 19b10bfb:0") {
		t.Errorf("missing 8-char-prefix correlation line: %s", out)
	}
}

// TestTextReportMultiParty asserts a >2-party contradiction leads with the
// "cannot all hold" shape and seats every constraint with its own letter.
func TestTextReportMultiParty(t *testing.T) {
	doc := sampleDoc()
	doc.Paragraphs = append(doc.Paragraphs, dsl.Paragraph{
		Hash: "p3", StartLine: 7, EndLine: 8,
		Text: "The system shall respond within 10 seconds.\nAlways.",
		Constraints: []dsl.Constraint{
			{ID: "p3:0", Kind: dsl.KindObligation, Actor: "system", Action: "respond"},
		},
	})
	defects := sampleDefects()
	defects[0].ParagraphHashes = append(defects[0].ParagraphHashes, "p3")
	defects[0].ConstraintIDs = append(defects[0].ConstraintIDs, "p3:0")

	var buf bytes.Buffer
	if err := Text(&buf, defects, doc); err != nil {
		t.Fatalf("Text: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "These requirements cannot all hold:") {
		t.Errorf("missing multi-party lead sentence: %s", out)
	}
	// A multi-line span keeps its start-end range.
	if !strings.Contains(out, "(C) spec.md:7-8 — ") {
		t.Errorf("missing third letter-labelled seat: %s", out)
	}
	if !strings.Contains(out, "constraint ids: (A) p1:0 · (B) p2:0 · (C) p3:0") {
		t.Errorf("missing three-seat correlation line: %s", out)
	}
}

// TestTextReportUnattributed asserts the unattributed-UNSAT fallback (no
// constraint resolves against the document — e.g. an UNSAT with no usable
// core) renders the classifier's explanation sentence as-is: there is nothing
// to letter-label, and no correlation line is fabricated.
func TestTextReportUnattributed(t *testing.T) {
	explanation := "Solver reported UNSAT but returned no unsat core; the contradiction could not be attributed to specific constraints and involves the document as a whole."
	defects := []defect.Defect{
		{
			Kind:           defect.KindContradiction,
			Explanation:    explanation,
			Confidence:     defect.TierHigh,
			AgreementRatio: 1.0,
		},
	}
	var buf bytes.Buffer
	if err := Text(&buf, defects, sampleDoc()); err != nil {
		t.Fatalf("Text: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, explanation) {
		t.Errorf("unattributed defect must render its explanation as-is: %s", out)
	}
	if strings.Contains(out, "cannot both hold") || strings.Contains(out, "constraint ids:") {
		t.Errorf("unattributed defect must not fabricate seats or a correlation line: %s", out)
	}
}

// TestTextReportGap asserts a gap defect keeps its (genuinely informative,
// id-free) explanation sentence as the lead, with the witnessing constraint
// letter-labelled beneath it.
func TestTextReportGap(t *testing.T) {
	doc := sampleDoc()
	defects := []defect.Defect{
		{
			Kind:            defect.KindGap,
			ParagraphHashes: []string{"p1"},
			ConstraintIDs:   []string{"p1:0"},
			Explanation:     `Variable "mode" is constrained only when mode == "active". No constraint covers the negative branch; behaviour on that branch is undefined.`,
			Confidence:      defect.TierMedium,
			AgreementRatio:  1.0,
		},
	}
	var buf bytes.Buffer
	if err := Text(&buf, defects, doc); err != nil {
		t.Fatalf("Text: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "[GAP] confidence: medium · agreement: 1.00") {
		t.Errorf("missing gap header annotations: %s", out)
	}
	if !strings.Contains(out, `Variable "mode" is constrained only when`) {
		t.Errorf("gap must keep its explanation lead: %s", out)
	}
	if !strings.Contains(out, "(A) spec.md:3 — ") {
		t.Errorf("missing letter-labelled witness: %s", out)
	}
	if !strings.Contains(out, "constraint ids: (A) p1:0") {
		t.Errorf("missing gap correlation line: %s", out)
	}
}

// TestTextReportConflation asserts that a conflation-suspected defect renders
// a "conflation: suspected" label next to the confidence annotation in the
// header.
func TestTextReportConflation(t *testing.T) {
	defects := sampleDefects()
	defects[0].Conflation = defect.ConflationSuspected
	defects[0].ConflationReason = "confident-but-wrong lift"
	var buf bytes.Buffer
	if err := Text(&buf, defects, sampleDoc()); err != nil {
		t.Fatalf("Text: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "conflation: suspected") {
		t.Errorf("missing conflation label in header: %s", out)
	}
	// Confidence and conflation should coexist in the same annotation block.
	if !strings.Contains(out, "confidence: high") {
		t.Errorf("conflation label clobbered confidence annotation: %s", out)
	}
}

func TestTextReportEmpty(t *testing.T) {
	var buf bytes.Buffer
	if err := Text(&buf, nil, sampleDoc()); err != nil {
		t.Fatalf("Text: %v", err)
	}
	if buf.Len() != 0 {
		t.Errorf("expected zero-byte output on empty defect list, got %q", buf.String())
	}
}

func TestJSONReport(t *testing.T) {
	var buf bytes.Buffer
	now := func() time.Time { return time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC) }
	if err := JSON(&buf, sampleDefects(), sampleDoc(), now, nil, JSONCoverageLoss{}, nil, nil, nil, nil, nil, false, false); err != nil {
		t.Fatalf("JSON: %v", err)
	}
	var env JSONEnvelope
	if err := json.Unmarshal(buf.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v\noutput: %s", err, buf.String())
	}
	if env.SchemaVersion != JSONSchemaVersion {
		t.Errorf("schema_version = %q, want %q", env.SchemaVersion, JSONSchemaVersion)
	}
	if env.GeneratedAt != "2026-05-20T12:00:00Z" {
		t.Errorf("generated_at = %q, want 2026-05-20T12:00:00Z", env.GeneratedAt)
	}
	if len(env.Defects) != 1 {
		t.Fatalf("expected 1 defect, got %d", len(env.Defects))
	}
	d := env.Defects[0]
	if d.Kind != "contradiction" {
		t.Errorf("kind = %q, want contradiction", d.Kind)
	}
	if len(d.SourceSpans) != 2 {
		t.Errorf("expected 2 source spans, got %d", len(d.SourceSpans))
	}
	if d.SourceSpans[0].StartLine != 3 || d.SourceSpans[1].StartLine != 5 {
		t.Errorf("source spans wrong: %+v", d.SourceSpans)
	}
	if len(d.LiftedDSL) != 2 {
		t.Errorf("expected 2 lifted-DSL entries, got %d", len(d.LiftedDSL))
	}
	if d.Confidence != "high" {
		t.Errorf("confidence = %q, want high", d.Confidence)
	}
	if d.AgreementRatio != 1.0 {
		t.Errorf("agreement_ratio = %v, want 1.0", d.AgreementRatio)
	}
	// Assert the additive fields are present in the raw JSON, not just the
	// unmarshalled struct, so a downstream consumer reading the envelope by
	// key sees them.
	raw := buf.String()
	if !strings.Contains(raw, `"confidence": "high"`) {
		t.Errorf("raw JSON missing confidence field: %s", raw)
	}
	if !strings.Contains(raw, `"agreement_ratio": 1`) {
		t.Errorf("raw JSON missing agreement_ratio field: %s", raw)
	}
	// The sample defect carries no conflation flag, so the additive fields
	// must be omitted entirely (omitempty) — not rendered as empty strings.
	if d.Conflation != "" {
		t.Errorf("conflation = %q, want empty for unflagged defect", d.Conflation)
	}
	if strings.Contains(raw, `"conflation"`) || strings.Contains(raw, `"conflation_reason"`) {
		t.Errorf("raw JSON should omit conflation fields when unset: %s", raw)
	}
}

// TestJSONReportConflation asserts the conflation and conflation_reason fields
// are populated from the defect and present in the raw envelope when flagged.
func TestJSONReportConflation(t *testing.T) {
	defects := sampleDefects()
	defects[0].Conflation = defect.ConflationSuspected
	defects[0].ConflationReason = "confident-but-wrong lift"
	var buf bytes.Buffer
	now := func() time.Time { return time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC) }
	if err := JSON(&buf, defects, sampleDoc(), now, nil, JSONCoverageLoss{}, nil, nil, nil, nil, nil, false, false); err != nil {
		t.Fatalf("JSON: %v", err)
	}
	var env JSONEnvelope
	if err := json.Unmarshal(buf.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v\noutput: %s", err, buf.String())
	}
	if len(env.Defects) != 1 {
		t.Fatalf("expected 1 defect, got %d", len(env.Defects))
	}
	d := env.Defects[0]
	if d.Conflation != "suspected" {
		t.Errorf("conflation = %q, want suspected", d.Conflation)
	}
	if d.ConflationReason != "confident-but-wrong lift" {
		t.Errorf("conflation_reason = %q, want confident-but-wrong lift", d.ConflationReason)
	}
	raw := buf.String()
	if !strings.Contains(raw, `"conflation": "suspected"`) {
		t.Errorf("raw JSON missing conflation field: %s", raw)
	}
	if !strings.Contains(raw, `"conflation_reason": "confident-but-wrong lift"`) {
		t.Errorf("raw JSON missing conflation_reason field: %s", raw)
	}
	// Conflation fields are additive within the envelope; the envelope
	// itself is now v1 (the diagnostics/coverage_loss bump).
	if env.SchemaVersion != "v1" {
		t.Errorf("schema_version = %q, want v1", env.SchemaVersion)
	}
}

// TestJSONRoundTrip ensures the envelope marshals and unmarshals without
// field loss. Guards against accidental json:"-" or missing tags.
func TestJSONRoundTrip(t *testing.T) {
	thirty := 30
	original := JSONEnvelope{
		SchemaVersion: JSONSchemaVersion,
		GeneratedAt:   "2026-05-20T12:00:00Z",
		Defects: []JSONDefect{
			{
				Kind:          "contradiction",
				ParagraphHash: []string{"p1", "p2"},
				ConstraintIDs: []string{"p1:0", "p2:0"},
				SourceSpans: []SourceSpan{
					{File: "spec.md", StartLine: 3, EndLine: 3},
					{File: "spec.md", StartLine: 5, EndLine: 5},
				},
				LiftedDSL: []dsl.Constraint{
					{
						ID:     "p1:0",
						Kind:   dsl.KindObligation,
						Actor:  "system",
						Action: "respond",
						Timing: &dsl.Timing{Bound: dsl.BoundWithin, MaxSec: &thirty},
					},
				},
				Explanation: "contradictory bounds",
			},
		},
	}
	bs, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var round JSONEnvelope
	if err := json.Unmarshal(bs, &round); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if round.SchemaVersion != original.SchemaVersion {
		t.Errorf("schema_version lost: %q", round.SchemaVersion)
	}
	if len(round.Defects) != 1 || round.Defects[0].Kind != "contradiction" {
		t.Errorf("defects round-tripped wrong: %+v", round.Defects)
	}
	if round.Defects[0].LiftedDSL[0].Timing == nil || round.Defects[0].LiftedDSL[0].Timing.MaxSec == nil || *round.Defects[0].LiftedDSL[0].Timing.MaxSec != 30 {
		t.Errorf("lifted DSL timing field lost: %+v", round.Defects[0].LiftedDSL[0])
	}
}
