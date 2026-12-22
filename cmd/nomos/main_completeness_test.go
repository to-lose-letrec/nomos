package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/completeness"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/report"
)

// main_completeness_test.go locks the read-only completeness coverage-gap prober
// at the CLI boundary. The fire rule itself
// is locked deterministically in internal/completeness and the render contract in
// internal/report; here we pin the END-TO-END seam:
// that with --completeness=on AND an evidenced gap the
// rendered JSON envelope's questions[] CONTAINS the completeness question, and
// with the flag off questions[] is byte-identical. Plus the read-only / inert /
// default-off / CI-gate properties.
//
// The evidenced gap is produced DETERMINISTICALLY via the stub backend: a spec
// whose three paragraphs lift to two guards (method==GET, method==POST) and one
// domain bound (method==PUT). PUT is named but ungoverned → exactly one
// completeness question. No live model.

// completenessGapSpecContent is a spec whose lifted form (via the stubs below)
// names method == PUT in a domain bound yet governs method only at GET and POST.
const completenessGapSpecContent = "# Method handling\n\nThe system shall serve a GET request.\n\nThe system shall serve a POST request.\n\nThe method may be PUT.\n"

// completenessGapStubs lift the gap spec: two == guards on method (GET, POST,
// both covering their value) and a domain bound naming method == PUT (named,
// ungoverned). PUT ∈ MENTIONED \ COVERED → one completeness question.
var completenessGapStubs = map[string]liftFixture{
	"The system shall serve a GET request.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "system", Action: "serve_get",
				When: &dsl.Condition{Variable: "method", Op: dsl.OpEq, Value: "GET"}},
		},
	},
	"The system shall serve a POST request.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "system", Action: "serve_post",
				When: &dsl.Condition{Variable: "method", Op: dsl.OpEq, Value: "POST"}},
		},
	},
	"The method may be PUT.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "method", Op: dsl.OpEq, Value: "PUT"}},
		},
	},
}

// completenessCleanPartitionSpecContent is the FLOOD TRAP: a spec that partitions
// method into GET and POST and names NO third value. With the stubs below it must
// raise ZERO completeness questions even with the flag on.
const completenessCleanPartitionSpecContent = "# Method handling\n\nThe system shall serve a GET request.\n\nThe system shall serve a POST request.\n"

var completenessCleanPartitionStubs = map[string]liftFixture{
	"The system shall serve a GET request.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "system", Action: "serve_get",
				When: &dsl.Condition{Variable: "method", Op: dsl.OpEq, Value: "GET"}},
		},
	},
	"The system shall serve a POST request.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "system", Action: "serve_post",
				When: &dsl.Condition{Variable: "method", Op: dsl.OpEq, Value: "POST"}},
		},
	},
}

// runCompletenessJSON runs the CLI check with the given completeness setting,
// returning the parsed envelope, exit code, and RAW stdout (for byte-identity).
// The gate is left at its default (on) unless the caller overrides via extra.
func runCompletenessJSON(t *testing.T, specPath, stubDir, completeness string, extra ...string) (report.JSONEnvelope, int, []byte) {
	t.Helper()
	args := []string{
		"check", "--format=json",
		"--cache-dir=" + t.TempDir(),
		"--stub-dir=" + stubDir,
		"--completeness=" + completeness,
	}
	args = append(args, extra...)
	args = append(args, specPath)
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	var env report.JSONEnvelope
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("stdout not valid JSON (completeness=%s): %v\nexit=%d\nstdout: %s\nstderr: %s", completeness, err, code, stdout.String(), stderr.String())
	}
	return env, code, stdout.Bytes()
}

// completenessQuestionsIn returns only the completeness-kind questions in env.
func completenessQuestionsIn(env report.JSONEnvelope) []report.JSONQuestion {
	var out []report.JSONQuestion
	for _, q := range env.Questions {
		if q.Kind == "completeness" {
			out = append(out, q)
		}
	}
	return out
}

// --- 4. EMIT END-TO-END ---

// TestCompletenessEmitsQuestionEndToEnd proves the FULL seam: --completeness=on
// over an evidenced gap surfaces exactly one completeness question in the rendered
// JSON envelope's questions[], with Kind="completeness" and the (method, put) gap.
// This verifies prober → check.Result → report assembly → CLI emit.
func TestCompletenessEmitsQuestionEndToEnd(t *testing.T) {
	specPath, stubDir := writeSpecWithStubs(t, completenessGapSpecContent, completenessGapStubs)
	// Gate off so the surfaced question does not change the exit code under test.
	env, _, _ := runCompletenessJSON(t, specPath, stubDir, "on", "--fail-on-questions=false")

	cqs := completenessQuestionsIn(env)
	if len(cqs) != 1 {
		t.Fatalf("want exactly 1 completeness question in the envelope, got %d: %+v", len(cqs), env.Questions)
	}
	q := cqs[0]
	if q.Class != "completeness" {
		t.Errorf("class = %q, want completeness", q.Class)
	}
	// The uncovered value (put) and the variable (method) must surface in the text.
	for _, want := range []string{"method", "put"} {
		if !bytesContains(q.Text, want) {
			t.Errorf("question text must mention %q, got %q", want, q.Text)
		}
	}
	if q.ID == "" {
		t.Errorf("completeness question must carry a stable id")
	}
}

// bytesContains is a tiny case-sensitive substring helper (the rendered text uses
// the canonical lowercase values, so a direct check suffices).
func bytesContains(hay, needle string) bool {
	return bytes.Contains([]byte(hay), []byte(needle))
}

// --- 3. READ-ONLY: defects[]/verdicts byte-identical on vs off ---

// assertCompletenessReadOnly runs the SAME spec with --completeness off then on
// and asserts defects[], paragraphs[], coverage_loss, AND exit code are identical.
// The prober only adds to questions[], so the load-bearing surfaces never move.
func assertCompletenessReadOnly(t *testing.T, specPath, stubDir string) {
	t.Helper()
	// Gate off so a surfaced question (gap spec) cannot change the exit code — the
	// read-only invariant is about defects/verdicts, not the question gate.
	offEnv, offCode, _ := runCompletenessJSON(t, specPath, stubDir, "off", "--fail-on-questions=false")
	onEnv, onCode, _ := runCompletenessJSON(t, specPath, stubDir, "on", "--fail-on-questions=false")

	if offCode != onCode {
		t.Errorf("exit code changed with --completeness on: off=%d on=%d", offCode, onCode)
	}
	offD, _ := json.Marshal(offEnv.Defects)
	onD, _ := json.Marshal(onEnv.Defects)
	if !bytes.Equal(offD, onD) {
		t.Errorf("defects[] changed with --completeness on:\noff=%s\non=%s", offD, onD)
	}
	offP, _ := json.Marshal(offEnv.Paragraphs)
	onP, _ := json.Marshal(onEnv.Paragraphs)
	if !bytes.Equal(offP, onP) {
		t.Errorf("paragraphs[] changed with --completeness on:\noff=%s\non=%s", offP, onP)
	}
	offC, _ := json.Marshal(offEnv.CoverageLoss)
	onC, _ := json.Marshal(onEnv.CoverageLoss)
	if !bytes.Equal(offC, onC) {
		t.Errorf("coverage_loss changed with --completeness on:\noff=%s\non=%s", offC, onC)
	}
}

// TestCompletenessReadOnlyCleanSpecByteIdentical proves the read-only invariant on
// a CLEAN spec (no gap, no defects): defects[]/verdicts/coverage unchanged.
func TestCompletenessReadOnlyCleanSpecByteIdentical(t *testing.T) {
	specPath, stubDir := writeSpecWithStubs(t, cleanSpecContent, cleanStubs)
	assertCompletenessReadOnly(t, specPath, stubDir)
}

// TestCompletenessReadOnlyDefectiveSpecByteIdentical proves the SAME on a
// DEFECTIVE spec (the deadline contradiction): the proven defect set, verdicts,
// and coverage are byte-identical with the prober on. The prober adds questions,
// never defects (project_detection_sound_at_scale).
func TestCompletenessReadOnlyDefectiveSpecByteIdentical(t *testing.T) {
	specPath, stubDir := writeSpecWithStubs(t, contradictionSpecContent, contradictionDeadlineStubs)
	assertCompletenessReadOnly(t, specPath, stubDir)
}

// TestCompletenessReadOnlyGapSpecDefectsUnchanged proves that EVEN on the spec
// that DOES surface a completeness question, defects[] is byte-identical on vs
// off — the question rides a separate channel and adds nothing to the proven set.
func TestCompletenessReadOnlyGapSpecDefectsUnchanged(t *testing.T) {
	specPath, stubDir := writeSpecWithStubs(t, completenessGapSpecContent, completenessGapStubs)
	assertCompletenessReadOnly(t, specPath, stubDir)
}

// --- 4(b)/5. questions[] byte-identical when off, and default-off inert ---

// TestCompletenessOffQuestionsByteIdentical proves that with --completeness=off
// the questions[] channel is byte-identical to a baseline run WITHOUT the flag at
// all (default off): the prober contributes nothing.
func TestCompletenessOffQuestionsByteIdentical(t *testing.T) {
	specPath, stubDir := writeSpecWithStubs(t, completenessGapSpecContent, completenessGapStubs)

	defEnv, _, _ := runCompletenessJSONDefault(t, specPath, stubDir)
	offEnv, _, _ := runCompletenessJSON(t, specPath, stubDir, "off", "--fail-on-questions=false")

	defQ, _ := json.Marshal(defEnv.Questions)
	offQ, _ := json.Marshal(offEnv.Questions)
	if !bytes.Equal(defQ, offQ) {
		t.Errorf("questions[] differ between default and --completeness=off:\ndefault=%s\noff=%s", defQ, offQ)
	}
	// And neither carries a completeness question.
	if got := len(completenessQuestionsIn(defEnv)); got != 0 {
		t.Errorf("default run surfaced %d completeness questions, want 0", got)
	}
	if got := len(completenessQuestionsIn(offEnv)); got != 0 {
		t.Errorf("--completeness=off surfaced %d completeness questions, want 0", got)
	}
}

// runCompletenessJSONDefault runs the CLI WITHOUT any --completeness flag (default
// off) and gate off, returning the parsed envelope.
func runCompletenessJSONDefault(t *testing.T, specPath, stubDir string) (report.JSONEnvelope, int, []byte) {
	t.Helper()
	args := []string{
		"check", "--format=json",
		"--cache-dir=" + t.TempDir(),
		"--stub-dir=" + stubDir,
		"--fail-on-questions=false",
		specPath,
	}
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	var env report.JSONEnvelope
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("default stdout not valid JSON: %v\nstdout: %s\nstderr: %s", err, stdout.String(), stderr.String())
	}
	return env, code, stdout.Bytes()
}

// TestCompletenessOnNoGapInert proves inertness: --completeness
// =on over a spec with NO evidenced gap (a clean GET/POST partition) raises ZERO
// completeness questions and the envelope is byte-identical to off. This is the
// FLOOD GUARD — a benign partition must not fire.
func TestCompletenessOnNoGapInert(t *testing.T) {
	specPath, stubDir := writeSpecWithStubs(t, completenessCleanPartitionSpecContent, completenessCleanPartitionStubs)

	onEnv, _, _ := runCompletenessJSON(t, specPath, stubDir, "on", "--fail-on-questions=false")
	if got := len(completenessQuestionsIn(onEnv)); got != 0 {
		t.Fatalf("clean GET/POST partition (no PUT named) must raise 0 completeness questions, got %d: %+v", got, onEnv.Questions)
	}

	// And the questions[] channel is byte-identical to off (nothing added).
	onQ, _ := json.Marshal(onEnv.Questions)
	offEnv, _, _ := runCompletenessJSON(t, specPath, stubDir, "off", "--fail-on-questions=false")
	offQ, _ := json.Marshal(offEnv.Questions)
	if !bytes.Equal(onQ, offQ) {
		t.Errorf("no-gap spec: questions[] differ on vs off:\non=%s\noff=%s", onQ, offQ)
	}
}

// TestCompletenessFlagRejectsBadValue proves the flag validation: an unknown
// --completeness value is a usage error (exitUsage), mirroring --ambiguity.
func TestCompletenessFlagRejectsBadValue(t *testing.T) {
	specPath, stubDir := writeSpecWithStubs(t, cleanSpecContent, cleanStubs)
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"check",
		"--cache-dir=" + t.TempDir(),
		"--stub-dir=" + stubDir,
		"--completeness=maybe",
		specPath,
	}, &stdout, &stderr)
	if code != exitUsage {
		t.Errorf("bad --completeness value: exit = %d, want %d (exitUsage)\nstderr: %s", code, exitUsage, stderr.String())
	}
}

// --- 6. CI gate (exit-code matrix over the four decisions) ---

// firstCompletenessID probes the gap spec (gate off) and returns the stable id of
// its single completeness question — the SAME id the answers file keys on, read
// from a real probe (never reinvented).
func firstCompletenessID(t *testing.T, specPath, stubDir string) string {
	t.Helper()
	env, _, _ := runCompletenessJSON(t, specPath, stubDir, "on", "--fail-on-questions=false")
	cqs := completenessQuestionsIn(env)
	if len(cqs) != 1 {
		t.Fatalf("want 1 completeness question to key the answers file, got %d: %+v", len(cqs), env.Questions)
	}
	return cqs[0].ID
}

// runGapWithDecision runs the gap spec under --completeness=on with the DEFAULT
// gate (--fail-on-questions on) and the given decision in an answers file (or no
// answers when decision is ""), returning the exit code and the parsed envelope.
func runGapWithDecision(t *testing.T, specPath, stubDir, decision string) (report.JSONEnvelope, int) {
	t.Helper()
	args := []string{
		"check", "--format=json",
		"--cache-dir=" + t.TempDir(),
		"--stub-dir=" + stubDir,
		"--completeness=on",
	}
	if decision != "" {
		qID := firstCompletenessID(t, specPath, stubDir)
		answersPath := filepath.Join(t.TempDir(), "answers.json")
		writeAnswers(t, answersPath, map[string]string{qID: decision})
		args = append(args, "--answers="+answersPath)
	}
	args = append(args, specPath)
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	var env report.JSONEnvelope
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("gap-decision stdout not valid JSON (decision=%q): %v\nexit=%d\nstdout: %s\nstderr: %s", decision, err, code, stdout.String(), stderr.String())
	}
	return env, code
}

// TestCompletenessCIGateUnansweredBlocks proves an open completeness question with
// no answer BLOCKS under the default gate: exit 5 (exitQuestions), no defect.
func TestCompletenessCIGateUnansweredBlocks(t *testing.T) {
	specPath, stubDir := writeSpecWithStubs(t, completenessGapSpecContent, completenessGapStubs)
	env, code := runGapWithDecision(t, specPath, stubDir, "")
	if code != exitQuestions {
		t.Errorf("unanswered completeness question: exit = %d, want %d (exitQuestions)", code, exitQuestions)
	}
	if len(env.Defects) != 0 {
		t.Errorf("an open completeness question must materialize NO defect, got %d", len(env.Defects))
	}
}

// TestCompletenessCIGateDistinguishClears proves distinguish ("X is exhaustive as
// covered") CLEARS the question: exit 0, no defect.
func TestCompletenessCIGateDistinguishClears(t *testing.T) {
	specPath, stubDir := writeSpecWithStubs(t, completenessGapSpecContent, completenessGapStubs)
	env, code := runGapWithDecision(t, specPath, stubDir, "distinguish")
	if code != exitOK {
		t.Errorf("distinguish completeness question: exit = %d, want %d (exitOK)", code, exitOK)
	}
	if len(env.Defects) != 0 {
		t.Errorf("distinguish must materialize NO defect, got %d", len(env.Defects))
	}
}

// TestCompletenessCIGateConfirmClearsAdvisoryNoDefect is the LOAD-BEARING
// divergence: confirm ("yes, that is a gap") CLEARS the question
// ADVISORY-ONLY — exit 0 — and materializes NO defect (an uncovered value is a
// missing rule, not a clash z3 can prove). This is the only confirm that clears
// without proving anything.
func TestCompletenessCIGateConfirmClearsAdvisoryNoDefect(t *testing.T) {
	specPath, stubDir := writeSpecWithStubs(t, completenessGapSpecContent, completenessGapStubs)
	env, code := runGapWithDecision(t, specPath, stubDir, "confirm")
	if code != exitOK {
		t.Errorf("confirm completeness (advisory): exit = %d, want %d (exitOK)", code, exitOK)
	}
	if len(env.Defects) != 0 {
		t.Errorf("confirm completeness must materialize NO defect (advisory-only), got %d: %+v", len(env.Defects), env.Defects)
	}
}

// TestCompletenessCIGateRewordBlocks proves reword ("reword the requirement")
// BLOCKS: the author will edit, so until re-checked the build stays red — exit 5,
// no defect.
func TestCompletenessCIGateRewordBlocks(t *testing.T) {
	specPath, stubDir := writeSpecWithStubs(t, completenessGapSpecContent, completenessGapStubs)
	env, code := runGapWithDecision(t, specPath, stubDir, "reword")
	if code != exitQuestions {
		t.Errorf("reword completeness question: exit = %d, want %d (exitQuestions)", code, exitQuestions)
	}
	if len(env.Defects) != 0 {
		t.Errorf("reword must materialize NO defect, got %d", len(env.Defects))
	}
}

// TestCompletenessCIGateAdvisoryOffNeverBlocks proves --fail-on-questions=false
// makes the open completeness question advisory: exit 0 even unanswered. The
// question still rides the envelope; only the gate is silenced.
func TestCompletenessCIGateAdvisoryOffNeverBlocks(t *testing.T) {
	specPath, stubDir := writeSpecWithStubs(t, completenessGapSpecContent, completenessGapStubs)
	env, code, _ := runCompletenessJSON(t, specPath, stubDir, "on", "--fail-on-questions=false")
	if code != exitOK {
		t.Errorf("advisory mode: exit = %d, want %d (exitOK)", code, exitOK)
	}
	if got := len(completenessQuestionsIn(env)); got != 1 {
		t.Errorf("advisory mode still surfaces the question, got %d", got)
	}
}

// TestCompletenessProbeMatchesEnvelope is a belt-and-braces cross-check: the
// completeness.Probe call over the lifted gap doc and the rendered envelope agree
// on the (variable, value) gap, so the unit-level fire rule and the end-to-end
// emit cannot silently diverge.
func TestCompletenessProbeMatchesEnvelope(t *testing.T) {
	specPath, stubDir := writeSpecWithStubs(t, completenessGapSpecContent, completenessGapStubs)
	env, _, _ := runCompletenessJSON(t, specPath, stubDir, "on", "--fail-on-questions=false")
	cqs := completenessQuestionsIn(env)
	if len(cqs) != 1 {
		t.Fatalf("want 1 completeness question, got %d", len(cqs))
	}
	// The probe over the same lifted constraints (constructed directly) yields the
	// same single (method, put) gap — the contract the envelope must carry.
	doc := dsl.Document{
		SchemaVersion: dsl.SchemaVersion, SourceFile: "spec.md",
		Paragraphs: []dsl.Paragraph{
			{Hash: "h1", Constraints: []dsl.Constraint{{ID: "h1:0", Kind: dsl.KindObligation, Actor: "system", Action: "serve_get",
				When: &dsl.Condition{Variable: "method", Op: dsl.OpEq, Value: "GET"}}}},
			{Hash: "h2", Constraints: []dsl.Constraint{{ID: "h2:0", Kind: dsl.KindObligation, Actor: "system", Action: "serve_post",
				When: &dsl.Condition{Variable: "method", Op: dsl.OpEq, Value: "POST"}}}},
			{Hash: "h3", Constraints: []dsl.Constraint{{ID: "h3:0", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "method", Op: dsl.OpEq, Value: "PUT"}}}},
		},
	}
	probed := completeness.Probe(doc)
	if len(probed) != 1 || probed[0].VariableCanonical != "method" || probed[0].UncoveredValue != "put" {
		t.Fatalf("probe disagreed with the envelope: %+v", probed)
	}
}
