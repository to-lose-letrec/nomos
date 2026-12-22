package report

import (
	"bytes"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interpret"
)

// TestCountVerdictsDistinctBuckets proves the distinct-hash partition
// (LOAD-BEARING): a DUPLICATE hash is counted ONCE in its distinct bucket,
// and the three distinct buckets sum to TotalDistinct — each hash sits in
// exactly one bucket, so the checkable% denominator never double-penalizes a
// repeated paragraph.
func TestCountVerdictsDistinctBuckets(t *testing.T) {
	// "checked" appears TWICE (two occurrences, one distinct unit). One
	// defective, one unverifiable, all distinct.
	doc := dsl.Document{
		SourceFile: "spec.md",
		Paragraphs: []dsl.Paragraph{
			liftedPara("checked", 1, 1),
			liftedPara("checked", 9, 9), // duplicate hash → same verdict, one distinct unit
			liftedPara("defect", 3, 3),
			shellPara("dropped", 5, 5),
		},
	}
	defects := []defect.Defect{{Kind: defect.KindContradiction, ParagraphHashes: []string{"defect"}}}
	diags := []JSONDiagnostic{
		{Reason: "llm_error", ParagraphHash: "dropped", SourceFile: "spec.md", StartLine: 5, EndLine: 5, Advisory: false},
	}

	c := CountVerdicts(doc, defects, diags)

	// Occurrences: checked counts both copies.
	if c.Checked != 2 {
		t.Errorf("occurrence Checked = %d, want 2 (dup counted twice)", c.Checked)
	}
	// Distinct: the dup checked hash is ONE unit.
	if c.DistinctChecked != 1 {
		t.Errorf("DistinctChecked = %d, want 1 (dup counted once)", c.DistinctChecked)
	}
	if c.DistinctDefective != 1 {
		t.Errorf("DistinctDefective = %d, want 1", c.DistinctDefective)
	}
	if c.DistinctUnverifiable != 1 {
		t.Errorf("DistinctUnverifiable = %d, want 1", c.DistinctUnverifiable)
	}
	// The partition: the three distinct buckets sum to TotalDistinct.
	if c.TotalDistinct != 3 {
		t.Errorf("TotalDistinct = %d, want 3 (distinct hashes)", c.TotalDistinct)
	}
	if c.DistinctChecked+c.DistinctDefective+c.DistinctUnverifiable != c.TotalDistinct {
		t.Errorf("partition VIOLATED: %d+%d+%d != %d",
			c.DistinctChecked, c.DistinctDefective, c.DistinctUnverifiable, c.TotalDistinct)
	}
}

// TestCountVerdictsDuplicateUnverifiableNotDoublePenalized is the LOAD-BEARING
// distinct-hash proof for the UNVERIFIABLE bucket specifically: a
// doc with the SAME unverifiable paragraph appearing TWICE (one content hash,
// two occurrences) must count that paragraph ONCE in the checkable% denominator,
// never twice — otherwise a repeated unseen line double-penalizes coverage. The
// occurrence tally sees both copies; the distinct tally sees one unit; and the
// three distinct buckets still partition TotalDistinct.
func TestCountVerdictsDuplicateUnverifiableNotDoublePenalized(t *testing.T) {
	// One checked paragraph + the SAME unverifiable shell twice (duplicate hash).
	doc := dsl.Document{
		SourceFile: "spec.md",
		Paragraphs: []dsl.Paragraph{
			liftedPara("seen", 1, 1),
			shellPara("unseen", 3, 3),
			shellPara("unseen", 7, 7), // duplicate unverifiable hash → one distinct unit
		},
	}
	// The drop diagnostic is keyed by hash, so it lands on BOTH occurrences.
	diags := []JSONDiagnostic{
		{Reason: "llm_error", ParagraphHash: "unseen", SourceFile: "spec.md", StartLine: 3, EndLine: 3, Advisory: false},
	}

	c := CountVerdicts(doc, nil, diags)

	// Occurrence space: the duplicate unverifiable is counted twice.
	if c.Unverifiable != 2 {
		t.Errorf("occurrence Unverifiable = %d, want 2 (dup counted twice)", c.Unverifiable)
	}
	// Distinct space: the duplicate unverifiable is ONE unit — NOT double-penalized.
	if c.DistinctUnverifiable != 1 {
		t.Errorf("DistinctUnverifiable = %d, want 1 (dup counted ONCE — no double penalty)", c.DistinctUnverifiable)
	}
	if c.DistinctChecked != 1 {
		t.Errorf("DistinctChecked = %d, want 1", c.DistinctChecked)
	}
	if c.DistinctDefective != 0 {
		t.Errorf("DistinctDefective = %d, want 0", c.DistinctDefective)
	}
	// TotalDistinct counts the dup once → 2 distinct units (seen + unseen), so
	// checkable% = 1/2 = 50%, NOT 1/3 (which the occurrence count would give).
	if c.TotalDistinct != 2 {
		t.Errorf("TotalDistinct = %d, want 2 (dup unverifiable counted once)", c.TotalDistinct)
	}
	// The CONTRACT partition invariant, asserted directly:
	// DistinctChecked + DistinctDefective + DistinctUnverifiable == TotalDistinct.
	if c.DistinctChecked+c.DistinctDefective+c.DistinctUnverifiable != c.TotalDistinct {
		t.Errorf("partition VIOLATED: %d+%d+%d != %d",
			c.DistinctChecked, c.DistinctDefective, c.DistinctUnverifiable, c.TotalDistinct)
	}
	// And the metric itself: distinct-hash ratio is 50%, the occurrence ratio
	// (1/3 ≈ 33%) would be the double-penalized WRONG answer.
	pct := 100.0 * float64(c.DistinctChecked+c.DistinctDefective) / float64(c.TotalDistinct)
	if pct < 49.9 || pct > 50.1 {
		t.Errorf("checkable%% = %.1f, want 50.0 (distinct ratio, not the 33%% occurrence double-penalty)", pct)
	}
}

// TestTriageTextZ3AbsentNoHundredPercentClaim pins the CRITICAL no-false-green
// rule from a second angle: even when EVERY distinct paragraph is
// checked (so the raw checkable% IS 100), a z3-absent run must NOT present that
// as a clean green — the "100% checkable" phrasing must never co-occur with a
// soundness CLAIM, and the banner must lead. (The numeric "100% checkable" may
// still appear, but only behind the neutral, soundness-free lead + banner.)
func TestTriageTextZ3AbsentNoHundredPercentClaim(t *testing.T) {
	// All-checked doc: raw checkable% is 100.
	doc := dsl.Document{SourceFile: "spec.md", Paragraphs: []dsl.Paragraph{
		liftedPara("a", 1, 1), liftedPara("b", 3, 3),
	}}
	out := renderTriage(t, doc, nil, nil, nil, nil, false, true)

	// Banner present and leads.
	if !strings.HasPrefix(out, "BANNER: z3 unavailable: contradiction checking SKIPPED") {
		t.Errorf("z3-absent run must LEAD with the banner:\n%s", out)
	}
	// No soundness claim of ANY form.
	for _, claim := range []string{"certified sound", "sound where checked"} {
		if strings.Contains(out, claim) {
			t.Errorf("z3-absent run must NOT claim %q (false green):\n%s", claim, out)
		}
	}
	// The neutral lead must explicitly disclaim contradiction soundness.
	if !strings.Contains(out, "contradiction checking NOT run") {
		t.Errorf("z3-absent lead must disclaim contradiction checking:\n%s", out)
	}
}

// renderTriage renders the text triage to a string for the phrasing assertions.
func renderTriage(t *testing.T, doc dsl.Document, defects []defect.Defect, diags []JSONDiagnostic, menus []TriageMenu, questions []interpret.Question, z3 bool, allDecided bool) string {
	t.Helper()
	var buf bytes.Buffer
	if err := TriageText(&buf, defects, doc, diags, menus, questions, z3, allDecided); err != nil {
		t.Fatalf("TriageText: %v", err)
	}
	return buf.String()
}

// TestTriageTextSoundAllCheckedZ3: a fully-checked, defect-free doc WITH z3
// reads "certified sound" at 100%.
func TestTriageTextSoundAllCheckedZ3(t *testing.T) {
	doc := dsl.Document{SourceFile: "spec.md", Paragraphs: []dsl.Paragraph{
		liftedPara("a", 1, 1), liftedPara("b", 3, 3),
	}}
	out := renderTriage(t, doc, nil, nil, nil, nil, true, true)
	if !strings.Contains(out, "consistent as lifted") || !strings.Contains(out, "NOT adversarially probed") {
		t.Errorf("all-checked + z3 should read 'consistent as lifted ... NOT adversarially probed':\n%s", out)
	}
	if !strings.Contains(out, "100% checkable") {
		t.Errorf("expected 100%% checkable headline:\n%s", out)
	}
}

// TestTriageTextSoundSuppressedWhenZ3Absent: the SAME clean doc WITHOUT z3 must
// NOT read "sound/certified" and MUST carry the banner.
func TestTriageTextSoundSuppressedWhenZ3Absent(t *testing.T) {
	doc := dsl.Document{SourceFile: "spec.md", Paragraphs: []dsl.Paragraph{
		liftedPara("a", 1, 1), liftedPara("b", 3, 3),
	}}
	out := renderTriage(t, doc, nil, nil, nil, nil, false, true)
	// The banner legitimately says "contradiction soundness"; what must NOT
	// appear is a soundness CLAIM about the spec ("certified sound" / "sound
	// where checked").
	if strings.Contains(out, "consistent as lifted") {
		t.Errorf("z3-absent run must NOT claim consistency in any form (false green):\n%s", out)
	}
	if !strings.Contains(out, "z3 unavailable: contradiction checking SKIPPED") {
		t.Errorf("z3-absent run must carry the banner:\n%s", out)
	}
}

// TestTriageTextSoundSuppressedWhenUndecided: the SAME clean doc WITH z3 but an
// UNDER-DECIDED solve (a check timed out / the stream truncated mid-run) must NOT
// read "consistent as lifted" and MUST carry the undecided banner — the exit-3
// undecided guard's triage twin (no false green while the process exits 3).
func TestTriageTextSoundSuppressedWhenUndecided(t *testing.T) {
	doc := dsl.Document{SourceFile: "spec.md", Paragraphs: []dsl.Paragraph{
		liftedPara("a", 1, 1), liftedPara("b", 3, 3),
	}}
	out := renderTriage(t, doc, nil, nil, nil, nil, true, false)
	if strings.Contains(out, "consistent as lifted") {
		t.Errorf("undecided run must NOT claim consistency in any form (false green):\n%s", out)
	}
	if !strings.HasPrefix(out, "BANNER: solver checks undecided: contradiction checking INCOMPLETE") {
		t.Errorf("undecided run must LEAD with the undecided banner:\n%s", out)
	}
	if !strings.Contains(out, "cannot verify: solver checks undecided") {
		t.Errorf("undecided headline must lead with 'cannot verify: solver checks undecided':\n%s", out)
	}
}

// TestTriageTextSoundWhereChecked: a clean (defect-free) doc with an unverifiable
// paragraph reads "sound where checked" and names K unverifiable — never a bare
// "sound".
func TestTriageTextSoundWhereChecked(t *testing.T) {
	doc := dsl.Document{SourceFile: "spec.md", Paragraphs: []dsl.Paragraph{
		liftedPara("a", 1, 1), shellPara("dropped", 3, 3),
	}}
	diags := []JSONDiagnostic{{Reason: "confidence_gate_low", ParagraphHash: "dropped", SourceFile: "spec.md", StartLine: 3, EndLine: 3, Advisory: false}}
	out := renderTriage(t, doc, nil, diags, nil, nil, true, true)
	if !strings.Contains(out, "consistent as lifted where checked") {
		t.Errorf("clean+unverifiable should read 'consistent as lifted where checked':\n%s", out)
	}
	if strings.Contains(out, "NOT adversarially probed") {
		t.Errorf("a doc with an unverifiable paragraph must NOT read the strong clean claim:\n%s", out)
	}
	if !strings.Contains(out, "50% checkable") {
		t.Errorf("1 checked of 2 distinct should read 50%% checkable:\n%s", out)
	}
	if !strings.Contains(out, "confidence_gate_low") {
		t.Errorf("unverifiable section must name the reason:\n%s", out)
	}
}

// TestTriageTextZeroPercentCheckable: a doc where the ONLY paragraph is
// unverifiable reads "0% checkable" and never "sound".
func TestTriageTextZeroPercentCheckable(t *testing.T) {
	doc := dsl.Document{SourceFile: "spec.md", Paragraphs: []dsl.Paragraph{
		shellPara("dropped", 1, 1),
	}}
	diags := []JSONDiagnostic{{Reason: "llm_error", ParagraphHash: "dropped", SourceFile: "spec.md", StartLine: 1, EndLine: 1, Advisory: false}}
	out := renderTriage(t, doc, nil, diags, nil, nil, true, true)
	if !strings.Contains(out, "0% checkable") {
		t.Errorf("all-unverifiable should read '0%% checkable':\n%s", out)
	}
	if strings.Contains(out, "NOT adversarially probed") {
		t.Errorf("0%%-checkable doc must NEVER read 'certified sound':\n%s", out)
	}
}

// TestTriageTextEmptyDoc: an empty doc (no paragraphs parsed) reads "nothing to
// check" — never a %, never NaN, never sound.
func TestTriageTextEmptyDoc(t *testing.T) {
	out := renderTriage(t, dsl.Document{SourceFile: "spec.md"}, nil, nil, nil, nil, true, true)
	if !strings.Contains(out, "nothing to check") {
		t.Errorf("empty doc should read 'nothing to check':\n%s", out)
	}
	if strings.Contains(out, "%") {
		t.Errorf("empty doc must never print a %%:\n%s", out)
	}
	if strings.Contains(out, "sound") {
		t.Errorf("empty doc must never read 'sound':\n%s", out)
	}
}

// TestTriageTextDefectWithMenu: a defective doc names the defect and renders its
// verified repair menu lines; the headline says "defects found" with the
// defect_count.
func TestTriageTextDefectWithMenu(t *testing.T) {
	doc := dsl.Document{SourceFile: "spec.md", Paragraphs: []dsl.Paragraph{
		liftedPara("a", 1, 1), liftedPara("b", 3, 3),
	}}
	defects := []defect.Defect{
		{Kind: defect.KindContradiction, Explanation: "a and b conflict",
			ParagraphHashes: []string{"a", "b"}, ConstraintIDs: []string{"a:0", "b:0"}},
	}
	menus := []TriageMenu{{
		{Kind: "retract", Description: "retract a:0"},
		{Kind: "weaken_modal", Description: "weaken a:0 to MAY"},
	}}
	out := renderTriage(t, doc, defects, nil, menus, nil, true, true)
	if !strings.Contains(out, "1 proven defect") {
		t.Errorf("headline should count the defect:\n%s", out)
	}
	if strings.Contains(out, "NOT adversarially probed") {
		t.Errorf("a doc with a defect must not read 'certified sound':\n%s", out)
	}
	if !strings.Contains(out, "Repair menu:") || !strings.Contains(out, "retract a:0") {
		t.Errorf("defect's verified menu must render:\n%s", out)
	}
}
