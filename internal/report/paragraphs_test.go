package report

import (
	"bytes"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// liftedPara builds a paragraph that DID lift constraints (so the
// constraint-count gate sees it as non-empty), for the checked/defective and
// the load-bearing needs_classification-with-constraints cases.
func liftedPara(hash string, start, end int) dsl.Paragraph {
	return dsl.Paragraph{
		Hash: hash, StartLine: start, EndLine: end,
		Text: "lifted prose " + hash,
		Constraints: []dsl.Constraint{
			{ID: hash + ":0", Kind: dsl.KindObligation, Actor: "system", Action: "act_" + hash},
		},
	}
}

// shellPara builds a provenance-only shell (no constraints), the shape a
// genuine drop leaves behind (lift.paragraphShellFor).
func shellPara(hash string, start, end int) dsl.Paragraph {
	return dsl.Paragraph{
		Hash: hash, StartLine: start, EndLine: end,
		Text: "dropped prose " + hash,
	}
}

// TestParagraphsAllThreeVerdicts: a checked paragraph (lifted, no drop), a
// defective one (in a defect), and an unverifiable one (a non-advisory drop on
// a constraint-free shell) each get the right verdict, in document order.
func TestParagraphsAllThreeVerdicts(t *testing.T) {
	doc := dsl.Document{
		SourceFile: "spec.md",
		Paragraphs: []dsl.Paragraph{
			liftedPara("checked", 3, 3),
			liftedPara("defect", 5, 5),
			shellPara("dropped", 7, 7),
		},
	}
	defects := []defect.Defect{
		{Kind: defect.KindContradiction, ParagraphHashes: []string{"defect"}},
	}
	diags := []JSONDiagnostic{
		{Reason: "llm_error", ParagraphHash: "dropped", SourceFile: "spec.md", StartLine: 7, EndLine: 7, Detail: "stub miss", Advisory: false},
	}

	got := buildJSONParagraphs(doc, defects, diags)
	if len(got) != 3 {
		t.Fatalf("expected 3 entries, got %d: %+v", len(got), got)
	}
	assertVerdict(t, got[0], VerdictChecked, "")
	assertVerdict(t, got[1], VerdictDefective, "")
	assertVerdict(t, got[2], VerdictUnverifiable, "llm_error")

	// The unverifiable entry carries the drop's reason AND detail; the others do not.
	if got[2].Detail != "stub miss" {
		t.Errorf("unverifiable detail = %q, want %q", got[2].Detail, "stub miss")
	}
	if got[0].Reason != "" || got[1].Reason != "" {
		t.Errorf("checked/defective must not carry a reason: %+v %+v", got[0], got[1])
	}
	// Source file defaults from the document when the paragraph omits it.
	if got[0].SourceFile != "spec.md" {
		t.Errorf("source_file should default to doc.SourceFile, got %q", got[0].SourceFile)
	}
}

// TestParagraphsNeedsClassificationWithConstraintsStaysChecked is the
// LOAD-BEARING regression: needs_classification is a NON-advisory
// diagnostic, but when it lands on a paragraph that DID lift constraints, the
// constraint-count gate keeps it CHECKED (not unverifiable). The non-advisory
// reason surfaces as an ADVISORY NOTE only — the verdict is unchanged.
func TestParagraphsNeedsClassificationWithConstraintsStaysChecked(t *testing.T) {
	doc := dsl.Document{
		SourceFile: "spec.md",
		Paragraphs: []dsl.Paragraph{liftedPara("p1", 3, 3)},
	}
	diags := []JSONDiagnostic{
		{Reason: "needs_classification", ParagraphHash: "p1", SourceFile: "spec.md", StartLine: 3, EndLine: 3, Advisory: false},
	}

	got := buildJSONParagraphs(doc, nil, diags)
	if len(got) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(got))
	}
	if got[0].Verdict != VerdictChecked {
		t.Fatalf("needs_classification on a LIFTED paragraph must stay checked (constraint-count gate), got %q", got[0].Verdict)
	}
	// Verdict is checked, so reason/detail are empty; the note rides on Advisory.
	if got[0].Reason != "" || got[0].Detail != "" {
		t.Errorf("checked paragraph must not carry reason/detail: %+v", got[0])
	}
	if got[0].Advisory != "needs_classification" {
		t.Errorf("the non-advisory diagnostic that did NOT drive the verdict should surface as the advisory note, got %q", got[0].Advisory)
	}
}

// TestParagraphsNeedsClassificationDefectiveStaysDefective: the same
// non-advisory needs_classification on a paragraph that is ALSO in a defect must
// stay DEFECTIVE (precedence defective > unverifiable > checked), again with the
// diagnostic only as an advisory note.
func TestParagraphsNeedsClassificationDefectiveStaysDefective(t *testing.T) {
	doc := dsl.Document{
		SourceFile: "spec.md",
		Paragraphs: []dsl.Paragraph{liftedPara("p1", 3, 3)},
	}
	defects := []defect.Defect{{Kind: defect.KindContradiction, ParagraphHashes: []string{"p1"}}}
	diags := []JSONDiagnostic{
		{Reason: "needs_classification", ParagraphHash: "p1", Advisory: false},
	}

	got := buildJSONParagraphs(doc, defects, diags)
	if got[0].Verdict != VerdictDefective {
		t.Fatalf("defective must win over a needs_classification note, got %q", got[0].Verdict)
	}
	if got[0].Advisory != "needs_classification" {
		t.Errorf("advisory note should still ride on a defective entry, got %q", got[0].Advisory)
	}
}

// TestParagraphsAdvisoryNoteOnChecked: an advisory lift_incomplete on a lifted
// paragraph is a NOTE — the verdict stays checked.
func TestParagraphsAdvisoryNoteOnChecked(t *testing.T) {
	doc := dsl.Document{
		SourceFile: "spec.md",
		Paragraphs: []dsl.Paragraph{liftedPara("p1", 3, 3)},
	}
	diags := []JSONDiagnostic{
		{Reason: "lift_incomplete", ParagraphHash: "p1", Advisory: true},
	}

	got := buildJSONParagraphs(doc, nil, diags)
	if got[0].Verdict != VerdictChecked {
		t.Fatalf("lift_incomplete is advisory; verdict must stay checked, got %q", got[0].Verdict)
	}
	if got[0].Advisory != "lift_incomplete" {
		t.Errorf("advisory note = %q, want lift_incomplete", got[0].Advisory)
	}
}

// TestParagraphsEmptyDocIsEmptySlice: an empty document yields a non-nil empty
// slice so the envelope marshals `paragraphs: []`, not null.
func TestParagraphsEmptyDocIsEmptySlice(t *testing.T) {
	got := buildJSONParagraphs(dsl.Document{}, nil, nil)
	if got == nil {
		t.Fatalf("empty doc must yield a non-nil empty slice (marshals as []), got nil")
	}
	if len(got) != 0 {
		t.Fatalf("empty doc must yield 0 entries, got %d", len(got))
	}
}

// TestParagraphsDupHashTwoEntries: two paragraph occurrences with the SAME
// content hash produce TWO entries (their own line numbers), sharing the verdict
// — the dup-hash contract, unlike a defect's deduped source_spans.
func TestParagraphsDupHashTwoEntries(t *testing.T) {
	doc := dsl.Document{
		SourceFile: "spec.md",
		Paragraphs: []dsl.Paragraph{
			{Hash: "same", StartLine: 3, EndLine: 3, Text: "dup"},
			{Hash: "same", StartLine: 9, EndLine: 9, Text: "dup"},
		},
	}
	// The shared hash is in a defect → both occurrences are defective.
	defects := []defect.Defect{{Kind: defect.KindContradiction, ParagraphHashes: []string{"same"}}}

	got := buildJSONParagraphs(doc, defects, nil)
	if len(got) != 2 {
		t.Fatalf("dup hash must list every occurrence, got %d entries", len(got))
	}
	if got[0].Verdict != VerdictDefective || got[1].Verdict != VerdictDefective {
		t.Errorf("both occurrences share the verdict: %+v", got)
	}
	if got[0].StartLine != 3 || got[1].StartLine != 9 {
		t.Errorf("occurrences must keep their own line numbers: %d, %d", got[0].StartLine, got[1].StartLine)
	}
}

// TestParagraphsEmptyHashesDefectContributesNothing: the !anyResolved synthetic
// fallback defect carries empty ParagraphHashes — it must not flip any paragraph
// to defective.
func TestParagraphsEmptyHashesDefectContributesNothing(t *testing.T) {
	doc := dsl.Document{
		SourceFile: "spec.md",
		Paragraphs: []dsl.Paragraph{liftedPara("p1", 3, 3)},
	}
	defects := []defect.Defect{{Kind: defect.KindContradiction, ParagraphHashes: nil}}

	got := buildJSONParagraphs(doc, defects, nil)
	if got[0].Verdict != VerdictChecked {
		t.Fatalf("an empty-ParagraphHashes defect must contribute nothing, got verdict %q", got[0].Verdict)
	}
}

func assertVerdict(t *testing.T, p JSONParagraph, verdict, reason string) {
	t.Helper()
	if p.Verdict != verdict {
		t.Errorf("paragraph %q: verdict = %q, want %q", p.ParagraphHash, p.Verdict, verdict)
	}
	if reason != "" && p.Reason != reason {
		t.Errorf("paragraph %q: reason = %q, want %q", p.ParagraphHash, p.Reason, reason)
	}
}

// --- TextSummary (the honesty roll-up) ---

// TestTextSummarySoundWhereChecked: no defects + ≥1 distinct unverifiable hash →
// the tool says "sound where checked; K paragraph(s) unverifiable", NEVER a bare
// "sound".
func TestTextSummarySoundWhereChecked(t *testing.T) {
	doc := dsl.Document{
		SourceFile: "spec.md",
		Paragraphs: []dsl.Paragraph{
			liftedPara("ok", 3, 3),
			shellPara("blind", 5, 5),
		},
	}
	diags := []JSONDiagnostic{{Reason: "llm_error", ParagraphHash: "blind", Advisory: false}}

	var buf bytes.Buffer
	if err := TextSummary(&buf, nil, doc, diags, true, true); err != nil {
		t.Fatalf("TextSummary: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "consistent as lifted where checked") {
		t.Errorf("honesty rule: want \"consistent as lifted where checked\", got: %q", out)
	}
	if !strings.Contains(out, "1 paragraph(s) unverifiable") {
		t.Errorf("want K=1 unverifiable in summary, got: %q", out)
	}
	// It must NOT claim a bare "sound:".
	if strings.Contains(out, "consistent as lifted: ") {
		t.Errorf("must not claim a bare \"sound\" when prose is unverifiable: %q", out)
	}
}

// TestTextSummaryBareSoundWhenAllChecked: no defects, no unverifiable → a clean
// "sound: N paragraph(s) checked".
func TestTextSummaryBareSoundWhenAllChecked(t *testing.T) {
	doc := dsl.Document{
		SourceFile: "spec.md",
		Paragraphs: []dsl.Paragraph{liftedPara("a", 3, 3), liftedPara("b", 5, 5)},
	}
	var buf bytes.Buffer
	if err := TextSummary(&buf, nil, doc, nil, true, true); err != nil {
		t.Fatalf("TextSummary: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "consistent as lifted: 2 paragraph(s) checked") {
		t.Errorf("want bare-sound summary for an all-checked doc, got: %q", out)
	}
}

// TestTextSummaryUndecidedNeverConsistent pins the undecided honesty rule (the
// exit-3 guard's text twin): z3 PRESENT but not every solver check decided
// (timeout / truncation mid-stream after a sat verdict) + 0 defects must NEVER
// read "consistent as lifted" — the summary says "cannot verify" instead, so the
// stdout surface can never claim clean while the process exits 3.
func TestTextSummaryUndecidedNeverConsistent(t *testing.T) {
	doc := dsl.Document{
		SourceFile: "spec.md",
		Paragraphs: []dsl.Paragraph{liftedPara("a", 3, 3), liftedPara("b", 5, 5)},
	}
	var buf bytes.Buffer
	if err := TextSummary(&buf, nil, doc, nil, true, false); err != nil {
		t.Fatalf("TextSummary: %v", err)
	}
	out := buf.String()
	if strings.Contains(out, "consistent as lifted") {
		t.Errorf("undecided run must NOT claim consistency in any form (false green): %q", out)
	}
	if !strings.Contains(out, "cannot verify: solver checks undecided") {
		t.Errorf("undecided run must say 'cannot verify: solver checks undecided', got: %q", out)
	}
	if !strings.Contains(out, "2 paragraph(s) lifted but not certified") {
		t.Errorf("undecided line must name the lifted-but-uncertified count, got: %q", out)
	}
}

// TestTextSummaryDupUnverifiableHashKCountsOnce is the distinct-hash arm of the
// honesty contract: two OCCURRENCES of the SAME unverifiable content hash
// list as two roster entries, but the summary's K (DistinctUnverifiable) counts
// the unit ONCE. Without the dedup the line would over-report blindness (K=2 for
// one blind unit), so this pins K = distinct unverifiable hashes, not occurrences.
func TestTextSummaryDupUnverifiableHashKCountsOnce(t *testing.T) {
	doc := dsl.Document{
		SourceFile: "spec.md",
		Paragraphs: []dsl.Paragraph{
			liftedPara("ok", 3, 3),
			// Same content hash "blind" appears at two line ranges → two
			// occurrences, one distinct unverifiable unit.
			shellPara("blind", 5, 5),
			shellPara("blind", 11, 11),
		},
	}
	diags := []JSONDiagnostic{{Reason: "llm_error", ParagraphHash: "blind", Advisory: false}}

	// Cross-check the count primitive directly: 2 unverifiable occurrences,
	// 1 distinct hash.
	paras := buildJSONParagraphs(doc, nil, diags)
	c := countParagraphVerdicts(paras)
	if c.Unverifiable != 2 {
		t.Errorf("two occurrences of the unverifiable hash must list twice, got %d", c.Unverifiable)
	}
	if c.DistinctUnverifiable != 1 {
		t.Fatalf("K (distinct unverifiable hashes) must dedup to 1, got %d", c.DistinctUnverifiable)
	}

	var buf bytes.Buffer
	if err := TextSummary(&buf, nil, doc, diags, true, true); err != nil {
		t.Fatalf("TextSummary: %v", err)
	}
	out := buf.String()
	// The honesty line reports K=1 (distinct), NOT 2 (occurrences).
	if !strings.Contains(out, "1 paragraph(s) unverifiable") {
		t.Errorf("honesty K must be the DISTINCT hash count (1), got: %q", out)
	}
	if strings.Contains(out, "2 paragraph(s) unverifiable") {
		t.Errorf("K must NOT count dup-hash occurrences (must be 1, not 2): %q", out)
	}
}

// TestTextSummaryWithDefects: a defect-bearing run names the defective bucket in
// the summary (the detail blocks are printed separately by Text).
func TestTextSummaryWithDefects(t *testing.T) {
	doc := dsl.Document{
		SourceFile: "spec.md",
		Paragraphs: []dsl.Paragraph{liftedPara("d", 3, 3)},
	}
	defects := []defect.Defect{{Kind: defect.KindContradiction, ParagraphHashes: []string{"d"}}}

	var buf bytes.Buffer
	if err := TextSummary(&buf, defects, doc, nil, true, true); err != nil {
		t.Fatalf("TextSummary: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "1 defective") {
		t.Errorf("defect summary must name the defective count, got: %q", out)
	}
	if strings.Contains(out, "sound") {
		t.Errorf("a defect-bearing summary must not say \"sound\", got: %q", out)
	}
}
