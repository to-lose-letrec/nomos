package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// triageSpec is a single doc exercising ALL THREE triage categories at once:
//   - a CONTRADICTION pair (accept vs not-accept-when-admin) → 1 defect with a
//     verified repair menu.
//   - an ssh near-miss pair (two PLAIN conditional obligations on the same act,
//     different variables) → both CHECKED, 1 only-if QUESTION.
//   - one paragraph with NO stub → unverifiable.
const triageSpec = "# triage fixture\n\n" +
	"The server shall accept the request.\n\n" +
	"When the role is admin, the server shall not accept the request.\n\n" +
	"When the packet is unrecognized, the recipient responds with a notification.\n\n" +
	"When want_reply is true, the recipient responds to the sender.\n\n" +
	"The system shall log every authentication attempt.\n"

// triageStubs seeds every paragraph EXCEPT the audit-log line (left absent → a
// stub miss → unverifiable).
var triageStubs = map[string]liftFixture{
	"The server shall accept the request.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "the server", Action: "accept the request"},
		},
	},
	"When the role is admin, the server shall not accept the request.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindProhibition, Actor: "the server", Action: "accept the request",
				When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}},
		},
	},
	"When the packet is unrecognized, the recipient responds with a notification.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "recipient", Action: "respond",
				When: &dsl.Condition{Variable: "unrecognized", Op: dsl.OpEq, Value: "true"}},
		},
	},
	"When want_reply is true, the recipient responds to the sender.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "recipient", Action: "respond",
				When: &dsl.Condition{Variable: "want_reply", Op: dsl.OpEq, Value: "true"}},
		},
	},
	// "The system shall log every authentication attempt." intentionally ABSENT.
}

// writeTriageSpec writes the fixture and seeds its stubs, returning the spec path
// and stub dir.
func writeTriageSpec(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(specPath, []byte(triageSpec), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	stubDir := t.TempDir()
	// seedStubsFromContentSome OMITS the absent paragraph entirely (a genuine
	// stub miss → a drop diagnostic → unverifiable), unlike seedStubsFromContent
	// which writes an empty shell (which stays CHECKED).
	seedStubsFromContentSome(t, specPath, []byte(triageSpec), stubDir, triageStubs)
	return specPath, stubDir
}

// runTriage runs `nomos check --triage` and returns stdout/stderr/code.
func runTriage(t *testing.T, specPath, stubDir string, extraFlags ...string) (string, string, int) {
	t.Helper()
	args := []string{"check", "--triage", "--cache-dir=" + t.TempDir(), "--stub-dir=" + stubDir, "--lift-samples=1"}
	args = append(args, extraFlags...)
	args = append(args, specPath)
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	return stdout.String(), stderr.String(), code
}

// TestTriageTextEndToEnd: `nomos check --triage` (text) over a doc with a defect
// (with menu), an unverifiable paragraph, and a checked paragraph with a
// question renders all four channels honestly.
func TestTriageTextEndToEnd(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; triage menu + question computation need the solver")
	}
	specPath, stubDir := writeTriageSpec(t)
	out, stderr, _ := runTriage(t, specPath, stubDir)

	// Headline: defects found, NOT certified sound (there is a defect + an
	// unverifiable).
	if !strings.Contains(out, "1 proven defect") {
		t.Errorf("expected 1 proven defect in headline:\n%s\nstderr: %s", out, stderr)
	}
	if strings.Contains(out, "consistent as lifted") {
		t.Errorf("a doc with a defect must not read the clean 'consistent as lifted' claim:\n%s", out)
	}
	// 5 distinct paragraphs, 1 unverifiable → 4/5 = 80% checkable (the two
	// defective + two checked are all checkable).
	if !strings.Contains(out, "80% checkable") {
		t.Errorf("expected 80%% checkable (4/5 distinct):\n%s", out)
	}
	// The verified repair menu rendered for the defect.
	if !strings.Contains(out, "Repair menu:") {
		t.Errorf("defect's verified repair menu must render:\n%s", out)
	}
	// The unverifiable section names the absent paragraph.
	if !strings.Contains(out, "unverifiable:") {
		t.Errorf("unverifiable section missing:\n%s", out)
	}
	// The question section (ssh near-miss).
	if !strings.Contains(out, "questions:") {
		t.Errorf("expected an only-if question section:\n%s", out)
	}
	// Non-additivity note.
	if !strings.Contains(out, "do not partition") {
		t.Errorf("non-additivity note missing:\n%s", out)
	}
}

// TestTriageJSONEndToEnd: `nomos check --triage --format json` carries the
// distinct-hash checkable%, defect_count == defects listed, the verified menus,
// the unverifiable list, and the questions.
func TestTriageJSONEndToEnd(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; triage menu + question computation need the solver")
	}
	specPath, stubDir := writeTriageSpec(t)
	out, stderr, _ := runTriage(t, specPath, stubDir, "--format=json")

	var tr JSONTriage
	if err := json.Unmarshal([]byte(out), &tr); err != nil {
		t.Fatalf("triage stdout not valid JSON: %v\nstdout: %s\nstderr: %s", err, out, stderr)
	}

	// DISTINCT-HASH checkable%: 5 distinct, 1 unverifiable → 80%.
	if tr.TotalParagraphs != 5 {
		t.Errorf("total_paragraphs (distinct) = %d, want 5", tr.TotalParagraphs)
	}
	if tr.CheckableCount != 4 {
		t.Errorf("checkable_count = %d, want 4", tr.CheckableCount)
	}
	if tr.CheckablePct == nil || *tr.CheckablePct < 79.9 || *tr.CheckablePct > 80.1 {
		t.Errorf("checkable_pct = %v, want ~80.0 (distinct-hash ratio)", tr.CheckablePct)
	}
	if tr.UnverifiableCount != 1 || len(tr.Unverifiable) != 1 {
		t.Errorf("unverifiable: count=%d list=%d, want 1/1", tr.UnverifiableCount, len(tr.Unverifiable))
	}
	if tr.Unverifiable[0].Reason == "" {
		t.Errorf("unverifiable entry must carry a taxonomy reason: %+v", tr.Unverifiable[0])
	}

	// defect_count MUST equal the defects listed.
	if tr.DefectCount != len(tr.Defects) {
		t.Errorf("defect_count (%d) != defects listed (%d)", tr.DefectCount, len(tr.Defects))
	}
	if tr.DefectCount != 1 {
		t.Errorf("expected exactly 1 defect, got %d", tr.DefectCount)
	}
	// The defect carries a non-empty, verified repair menu.
	if len(tr.Defects[0].Repairs) == 0 {
		t.Errorf("contradiction defect must carry a verified menu: %+v", tr.Defects[0])
	}
	for _, r := range tr.Defects[0].Repairs {
		if !r.Verified {
			t.Errorf("repair %q must be verified:true", r.Kind)
		}
	}

	// At least one question (ssh near-miss).
	if tr.QuestionCount < 1 || len(tr.Questions) != tr.QuestionCount {
		t.Errorf("question_count=%d list=%d, want >=1 and equal", tr.QuestionCount, len(tr.Questions))
	}

	// z3 present → sound flag is false (there IS a defect + unverifiable), banner
	// absent, z3_available true.
	if tr.Sound {
		t.Errorf("a doc with a defect + unverifiable must not be sound")
	}
	if !tr.Z3Available {
		t.Errorf("z3 is on PATH; z3_available must be true")
	}
	if tr.Banner != "" {
		t.Errorf("z3 present → no banner, got %q", tr.Banner)
	}
	if tr.Note == "" {
		t.Errorf("non-additivity note must be present")
	}
}

// TestTriageJSONNonAdditiveQuestionsOverlapChecked drives the FULL end-to-end
// triage JSON (stub backend + z3) and proves the contract's NON-ADDITIVITY:
// the four headline numbers do NOT partition the document.
// Concretely the ssh near-miss yields a QUESTION attached to a CHECKED
// paragraph, so checkable_count + unverifiable_count + question_count exceeds
// total_paragraphs — the question is double-counted against checked, NOT
// subtracted from checkable. A consumer that summed the four would overcount.
func TestTriageJSONNonAdditiveQuestionsOverlapChecked(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; triage menu + question computation need the solver")
	}
	specPath, stubDir := writeTriageSpec(t)
	out, stderr, _ := runTriage(t, specPath, stubDir, "--format=json")

	var tr JSONTriage
	if err := json.Unmarshal([]byte(out), &tr); err != nil {
		t.Fatalf("triage stdout not valid JSON: %v\nstdout: %s\nstderr: %s", err, out, stderr)
	}

	// There IS at least one question for this fixture (the ssh near-miss).
	if tr.QuestionCount < 1 {
		t.Fatalf("fixture must produce >=1 question to exercise non-additivity, got %d", tr.QuestionCount)
	}

	// NON-ADDITIVITY: the four headline numbers are NOT a partition. For this
	// fixture (5 distinct: 2 checked, 2 defective, 1 unverifiable, +>=1 question
	// on a checked paragraph) the naive sum strictly EXCEEDS total_paragraphs.
	sum := tr.CheckableCount + tr.UnverifiableCount + tr.QuestionCount
	if sum <= tr.TotalParagraphs {
		t.Errorf("non-additivity broken: checkable(%d)+unverifiable(%d)+question(%d)=%d should EXCEED total_paragraphs(%d) because questions overlap checked",
			tr.CheckableCount, tr.UnverifiableCount, tr.QuestionCount, sum, tr.TotalParagraphs)
	}

	// The partition that DOES hold (the honest denominator): checkable +
	// unverifiable == total. Questions are NOT in this partition.
	if tr.CheckableCount+tr.UnverifiableCount != tr.TotalParagraphs {
		t.Errorf("checkable(%d)+unverifiable(%d) must equal total(%d) — defective counts as checkable",
			tr.CheckableCount, tr.UnverifiableCount, tr.TotalParagraphs)
	}

	// Each question attaches to a CHECKED (or defective) paragraph, NEVER an
	// unverifiable one — questions are a SEPARATE category from unverifiable.
	// Build the
	// unverifiable hash set and assert disjointness.
	unverifiableHashes := map[string]bool{}
	for _, u := range tr.Unverifiable {
		unverifiableHashes[u.ParagraphHash] = true
	}
	for _, q := range tr.Questions {
		if unverifiableHashes[q.ParagraphHash] {
			t.Errorf("question on hash %q overlaps an UNVERIFIABLE paragraph; questions must attach only to checked paragraphs", q.ParagraphHash)
		}
		if q.ParagraphHash == "" {
			t.Errorf("question must carry the paragraph it attaches to: %+v", q)
		}
	}
}

// TestTriageJSONDuplicateUnverifiableDedupCLI is the LOAD-BEARING distinct-hash
// proof at the CLI/JSON boundary: a spec whose ONLY unverifiable
// paragraph appears TWICE (verbatim duplicate) is counted ONCE in
// total_paragraphs and unverifiable_count — never double-penalized — and the
// emitted JSON unverifiable[] lists the unit once. Driven through the real
// `nomos check --triage --format json` pipeline (not a unit shim), so the dedup
// holds end-to-end across parse → lift → roster → triage.
func TestTriageJSONDuplicateUnverifiableDedupCLI(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	// One checked paragraph + the SAME unverifiable paragraph TWICE. The audit
	// line is left un-stubbed (a genuine drop → unverifiable); repeating it
	// verbatim yields one content hash, two occurrences.
	const dupSpec = "# dup-unverifiable fixture\n\n" +
		"The server shall accept the request.\n\n" +
		"The system shall log every authentication attempt.\n\n" +
		"The system shall log every authentication attempt.\n"
	dupStubs := map[string]liftFixture{
		"The server shall accept the request.": {
			Constraints: []dsl.Constraint{
				{Kind: dsl.KindObligation, Actor: "the server", Action: "accept the request"},
			},
		},
		// The audit line is intentionally ABSENT (both copies) → unverifiable.
	}

	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(specPath, []byte(dupSpec), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	stubDir := t.TempDir()
	seedStubsFromContentSome(t, specPath, []byte(dupSpec), stubDir, dupStubs)

	out, stderr, _ := runTriage(t, specPath, stubDir, "--format=json")
	var tr JSONTriage
	if err := json.Unmarshal([]byte(out), &tr); err != nil {
		t.Fatalf("triage stdout not valid JSON: %v\nstdout: %s\nstderr: %s", err, out, stderr)
	}

	// 2 DISTINCT paragraphs (1 checked + 1 unverifiable), NOT 3 occurrences.
	if tr.TotalParagraphs != 2 {
		t.Errorf("total_paragraphs (distinct) = %d, want 2 (dup unverifiable counted once)", tr.TotalParagraphs)
	}
	if tr.UnverifiableCount != 1 || len(tr.Unverifiable) != 1 {
		t.Errorf("unverifiable: count=%d list=%d, want 1/1 (dup counted ONCE, not double-penalized)",
			tr.UnverifiableCount, len(tr.Unverifiable))
	}
	if tr.CheckableCount != 1 {
		t.Errorf("checkable_count = %d, want 1", tr.CheckableCount)
	}
	// The metric: 1/2 = 50%, NOT 1/3 (the double-penalized occurrence ratio).
	if tr.CheckablePct == nil || *tr.CheckablePct < 49.9 || *tr.CheckablePct > 50.1 {
		t.Errorf("checkable_pct = %v, want ~50.0 (distinct ratio, not the 33%% occurrence double-penalty)", tr.CheckablePct)
	}
	// The contract partition invariant via the public counts.
	if tr.CheckableCount+tr.UnverifiableCount != tr.TotalParagraphs {
		t.Errorf("partition VIOLATED: checkable(%d)+unverifiable(%d) != total(%d)",
			tr.CheckableCount, tr.UnverifiableCount, tr.TotalParagraphs)
	}
}

// TestTriageZ3AbsentBannerNoFalseGreen: with z3Present=false the CLI assembly
// (the SAME emitTriage the CLI calls) carries the LOAD-BEARING banner and never
// a false green — in BOTH text and JSON — even on a clean, fully-checked doc.
// Driven directly at z3Present=false so it runs regardless of whether z3 is on
// PATH (the CLI derives z3Present from solve.Available(), which a test cannot
// flip without uninstalling the binary).
func TestTriageZ3AbsentBannerNoFalseGreen(t *testing.T) {
	// A clean, fully-checked doc: were z3 present this would be "consistent as lifted".
	doc := dsl.Document{SourceFile: "spec.md", Paragraphs: []dsl.Paragraph{
		{Hash: "a", StartLine: 1, EndLine: 1, Text: "x", Constraints: []dsl.Constraint{
			{ID: "a:0", Kind: dsl.KindObligation, Actor: "system", Action: "act"}}},
	}}

	// Text.
	var txt bytes.Buffer
	if err := emitTriage(&txt, "text", nil, doc, nil, nil, false, true); err != nil {
		t.Fatalf("emitTriage text: %v", err)
	}
	if !strings.Contains(txt.String(), "z3 unavailable: contradiction checking SKIPPED") {
		t.Errorf("z3-absent text must carry the banner:\n%s", txt.String())
	}
	if strings.Contains(txt.String(), "consistent as lifted") {
		t.Errorf("z3-absent text must NOT claim sound (false green):\n%s", txt.String())
	}

	// JSON.
	var js bytes.Buffer
	if err := emitTriage(&js, "json", nil, doc, nil, nil, false, true); err != nil {
		t.Fatalf("emitTriage json: %v", err)
	}
	var tr JSONTriage
	if err := json.Unmarshal(js.Bytes(), &tr); err != nil {
		t.Fatalf("triage json: %v\n%s", err, js.String())
	}
	if tr.Sound {
		t.Errorf("z3-absent run must have sound=false (no false green)")
	}
	if tr.Z3Available {
		t.Errorf("z3-absent run must have z3_available=false")
	}
	if tr.Banner == "" {
		t.Errorf("z3-absent JSON must carry the banner")
	}
}

// TestTriageUndecidedNoFalseGreen: with z3Present=true but allDecided=false (a
// solve timeout / truncation mid-stream after a sat verdict) the CLI assembly
// must never render a false green — sound=false + the undecided banner in JSON,
// no "consistent as lifted" in text — matching the exit-3 undecided guard, so
// stdout can never say clean while the process exits 3. Driven directly at
// allDecided=false because a test cannot make the real z3 time out mid-stream
// deterministically.
func TestTriageUndecidedNoFalseGreen(t *testing.T) {
	// A clean, fully-checked doc: were the solve fully decided this would be
	// "consistent as lifted" / sound=true.
	doc := dsl.Document{SourceFile: "spec.md", Paragraphs: []dsl.Paragraph{
		{Hash: "a", StartLine: 1, EndLine: 1, Text: "x", Constraints: []dsl.Constraint{
			{ID: "a:0", Kind: dsl.KindObligation, Actor: "system", Action: "act"}}},
	}}

	// Text.
	var txt bytes.Buffer
	if err := emitTriage(&txt, "text", nil, doc, nil, nil, true, false); err != nil {
		t.Fatalf("emitTriage text: %v", err)
	}
	if !strings.Contains(txt.String(), "solver checks undecided: contradiction checking INCOMPLETE") {
		t.Errorf("undecided text must carry the undecided banner:\n%s", txt.String())
	}
	if strings.Contains(txt.String(), "consistent as lifted") {
		t.Errorf("undecided text must NOT claim consistency (false green):\n%s", txt.String())
	}
	if !strings.Contains(txt.String(), "cannot verify: solver checks undecided") {
		t.Errorf("undecided text headline must read 'cannot verify':\n%s", txt.String())
	}

	// JSON.
	var js bytes.Buffer
	if err := emitTriage(&js, "json", nil, doc, nil, nil, true, false); err != nil {
		t.Fatalf("emitTriage json: %v", err)
	}
	var tr JSONTriage
	if err := json.Unmarshal(js.Bytes(), &tr); err != nil {
		t.Fatalf("triage json: %v\n%s", err, js.String())
	}
	if tr.Sound {
		t.Errorf("undecided run must have sound=false (no false green)")
	}
	if !tr.Z3Available {
		t.Errorf("undecided run has z3 present; z3_available must stay true")
	}
	if tr.Banner != undecidedBanner {
		t.Errorf("undecided JSON must carry the undecided banner, got %q", tr.Banner)
	}
}

// TestTriageEmptyDocCLI: an empty doc → checkable_pct null (no NaN), "nothing to
// check" in text — never a false 100%/sound.
func TestTriageEmptyDocCLI(t *testing.T) {
	doc := dsl.Document{SourceFile: "spec.md"}

	var js bytes.Buffer
	if err := emitTriage(&js, "json", nil, doc, nil, nil, true, true); err != nil {
		t.Fatalf("emitTriage json: %v", err)
	}
	var tr JSONTriage
	if err := json.Unmarshal(js.Bytes(), &tr); err != nil {
		t.Fatalf("triage json: %v\n%s", err, js.String())
	}
	if tr.CheckablePct != nil {
		t.Errorf("empty doc must marshal checkable_pct as null, got %v", *tr.CheckablePct)
	}
	if tr.Sound {
		t.Errorf("empty doc must not be sound")
	}
	if !strings.Contains(js.String(), "\"checkable_pct\": null") {
		t.Errorf("empty doc checkable_pct must serialize as null:\n%s", js.String())
	}

	var txt bytes.Buffer
	if err := emitTriage(&txt, "text", nil, doc, nil, nil, true, true); err != nil {
		t.Fatalf("emitTriage text: %v", err)
	}
	if !strings.Contains(txt.String(), "nothing to check") {
		t.Errorf("empty doc text must read 'nothing to check':\n%s", txt.String())
	}
}

// TestTriageOffByteIdenticalText: `--triage` OFF produces BYTE-IDENTICAL text to
// the plain report (the parity invariant — the whole triage path is gated
// behind the bool).
func TestTriageOffByteIdenticalText(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	specPath, stubDir := writeTriageSpec(t)

	base := []string{"check", "--format=text", "--stub-dir=" + stubDir, "--lift-samples=1"}

	var off, offErr bytes.Buffer
	offCode := run(append(append([]string{}, base...), "--cache-dir="+t.TempDir(), specPath), &off, &offErr)

	// A SECOND plain run (different cache dir) must be byte-identical to the
	// first: this pins the baseline so the triage-off assertion is meaningful.
	var off2, off2Err bytes.Buffer
	off2Code := run(append(append([]string{}, base...), "--cache-dir="+t.TempDir(), specPath), &off2, &off2Err)

	if offCode != off2Code || off.String() != off2.String() {
		t.Fatalf("plain text run is not deterministic across cache dirs:\nrun1(%d): %s\nrun2(%d): %s",
			offCode, off.String(), off2Code, off2.String())
	}

	// The plain run must NOT contain any triage-only wording: --triage off is the
	// untouched path.
	if strings.Contains(off.String(), "triage:") || strings.Contains(off.String(), "checkable") {
		t.Errorf("plain (non-triage) text output leaked triage wording:\n%s", off.String())
	}
}

// TestTriageOffByteIdenticalJSON: `--triage` OFF produces the SAME schema-v1
// envelope as without the flag (a JSONEnvelope, NOT a JSONTriage) — the triage format never
// perturbs the plain --format json path.
func TestTriageOffByteIdenticalJSON(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	specPath, stubDir := writeTriageSpec(t)

	// Plain JSON: parses as the schema-v1 envelope (has schema_version).
	plain, plainCode := runCLICheckJSON(t, specPath, stubDir, "--lift-samples=1")
	if plain.SchemaVersion == "" {
		t.Errorf("plain --format json must be the schema-v1 envelope")
	}

	// Triage JSON: parses as JSONTriage (has total_paragraphs, no schema_version).
	out, _, _ := runTriage(t, specPath, stubDir, "--format=json")
	if strings.Contains(out, "schema_version") {
		t.Errorf("triage JSON must NOT be the schema-v1 envelope (separate format):\n%s", out)
	}
	if !strings.Contains(out, "total_paragraphs") {
		t.Errorf("triage JSON must carry total_paragraphs:\n%s", out)
	}
	_ = plainCode
}
