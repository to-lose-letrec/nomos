package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/actionidentity"
	"github.com/to-lose-letrec/nomos/internal/ambiguity"
	"github.com/to-lose-letrec/nomos/internal/answers"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interpret"
	"github.com/to-lose-letrec/nomos/internal/report"
)

// main_ambiguity_test.go locks the read-only general-ambiguity-via-sampling
// prober at the CLI boundary. Two layers:
//
//  1. resolveQuestions ambiguity-channel SEMANTICS: confirm and distinguish
//     CLEAR (advisory, neither materializes a defect); reword and unanswered
//     BLOCK (pending++). This is the divergence from the sibling channels —
//     ambiguity's confirm clears WITHOUT proof and never enters a confirmed slice.
//  2. READ-ONLY / INERT end-to-end: under the stub backend every
//     sample for a paragraph is byte-identical (one stub file per hash), so the
//     dispersion signal is structurally zero — exactly the "identical samples
//     raise 0 questions" guarantee. We exploit that to prove --ambiguity=on is
//     byte-identical to --ambiguity=off on BOTH a clean and a defective spec.
//
// The clustering/firing behaviour itself (which needs VARIED samples a stub
// cannot produce) is locked deterministically in internal/ambiguity,
// with constructed retained samples and no live model.

// --- helpers for the resolveQuestions semantics layer ---

// ambigGateDoc is a one-paragraph doc the rendered ambiguity question recovers a
// span from. The hash matches the questions below.
func ambigGateDoc() dsl.Document {
	return dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		SourceFile:    "spec.md",
		Paragraphs: []dsl.Paragraph{
			{Hash: "ambHashA", StartLine: 1, EndLine: 2, Text: "the client retries on a fatal error"},
		},
	}
}

// ambigGateQuestion is the carrier ambiguity.Probe would emit for a 3/3 kind
// dispersion on the paragraph ambHashA.
func ambigGateQuestion() ambiguity.Question {
	return ambiguity.Question{
		ParagraphHash: "ambHashA",
		SampleCount:   6,
		DisagreeAxis:  "kind",
		Readings: []ambiguity.Reading{
			{Signature: "sig-obligation", Support: 3, Constraints: []dsl.Constraint{{Kind: dsl.KindObligation, Actor: "client", Action: "retry"}}},
			{Signature: "sig-prohibition", Support: 3, Constraints: []dsl.Constraint{{Kind: dsl.KindProhibition, Actor: "client", Action: "retry"}}},
		},
	}
}

// ambigQuestionID returns the stable q_ id the renderer assigns the single
// ambiguity question, read from a real render (never reinvented) so the answers
// map keys exactly as the gate does.
func ambigQuestionID(t *testing.T) string {
	t.Helper()
	rendered := report.RenderAmbiguityQuestions([]ambiguity.Question{ambigGateQuestion()}, ambigGateDoc())
	if len(rendered) != 1 {
		t.Fatalf("want 1 rendered ambiguity question, got %d", len(rendered))
	}
	return rendered[0].ID
}

// resolveAmbiguityOnly runs resolveQuestions with ONLY the ambiguity channel
// populated (the other two channels empty), returning the pending count and the
// two confirmed slices. Ambiguity must NEVER contribute to either confirmed slice.
func resolveAmbiguityOnly(t *testing.T, decision string) (pending int, confirmedAI []actionidentity.Question, confirmedInterpret []interpret.Question) {
	t.Helper()
	ans := answers.Answers{}
	if decision != "" {
		ans[ambigQuestionID(t)] = decision
	}
	return resolveQuestions(ans, nil, nil, []ambiguity.Question{ambigGateQuestion()}, nil, ambigGateDoc())
}

// TestResolveAmbiguityUnansweredBlocks proves an unanswered ambiguity question
// blocks: pending == 1, and it enters NEITHER confirmed slice (read-only).
func TestResolveAmbiguityUnansweredBlocks(t *testing.T) {
	pending, ai, interp := resolveAmbiguityOnly(t, "")
	if pending != 1 {
		t.Errorf("unanswered ambiguity: pending = %d, want 1 (blocks)", pending)
	}
	if len(ai) != 0 || len(interp) != 0 {
		t.Errorf("ambiguity must never materialize: confirmedAI=%d confirmedInterpret=%d, want 0/0", len(ai), len(interp))
	}
}

// TestResolveAmbiguityRewordBlocks proves reword blocks (the author will edit the
// prose; until re-checked the build stays red) and materializes nothing.
func TestResolveAmbiguityRewordBlocks(t *testing.T) {
	pending, ai, interp := resolveAmbiguityOnly(t, "reword")
	if pending != 1 {
		t.Errorf("reword ambiguity: pending = %d, want 1 (blocks)", pending)
	}
	if len(ai) != 0 || len(interp) != 0 {
		t.Errorf("reword must materialize nothing, got confirmedAI=%d confirmedInterpret=%d", len(ai), len(interp))
	}
}

// TestResolveAmbiguityDistinguishClears proves distinguish ("the prose is
// unambiguous") clears: pending == 0, no materialization.
func TestResolveAmbiguityDistinguishClears(t *testing.T) {
	pending, ai, interp := resolveAmbiguityOnly(t, "distinguish")
	if pending != 0 {
		t.Errorf("distinguish ambiguity: pending = %d, want 0 (clears)", pending)
	}
	if len(ai) != 0 || len(interp) != 0 {
		t.Errorf("distinguish must materialize nothing, got confirmedAI=%d confirmedInterpret=%d", len(ai), len(interp))
	}
}

// TestResolveAmbiguityConfirmClearsAdvisoryNoMaterialize is the load-bearing
// divergence: ambiguity's confirm (pick-a-reading) CLEARS advisory-only —
// pending == 0 — and, crucially, enters NEITHER confirmed slice, so it can never
// be materialized into a defect. This is the ONLY confirm that clears without proof.
func TestResolveAmbiguityConfirmClearsAdvisoryNoMaterialize(t *testing.T) {
	pending, ai, interp := resolveAmbiguityOnly(t, "confirm")
	if pending != 0 {
		t.Errorf("confirm ambiguity (pick-a-reading): pending = %d, want 0 (clears advisory-only)", pending)
	}
	if len(ai) != 0 {
		t.Errorf("ambiguity confirm must NOT enter the action-identity confirmed slice, got %d", len(ai))
	}
	if len(interp) != 0 {
		t.Errorf("ambiguity confirm must NOT enter the interpret confirmed slice, got %d", len(interp))
	}
}

// TestResolveAmbiguityPendingMapsToExitCode locks the CI-gate exit-code
// TRANSLATION end-to-end through the documented precedence (main.go runCheck):
// a pending count > 0 under the default --fail-on-questions blocks with
// exitQuestions (5), and a pending count of 0 (no defects, no coverage loss)
// passes with exitOK (0). The ambiguity channel reaches the gate ONLY via the
// pending count resolveQuestions returns, so this matrix — keyed by the four
// decisions over the SAME ambiguity question — pins which decisions block (exit
// 5) and which clear (exit 0). It mirrors the gateExitCode the runCheck epilogue
// computes (defects dominate, then pending questions under the gate, then
// coverage loss).
func TestResolveAmbiguityPendingMapsToExitCode(t *testing.T) {
	// gateExit replays the runCheck epilogue precedence for the ambiguity-only
	// case (no defects, no pipeline error, no coverage loss): pending > 0 under
	// the default-on gate → exitQuestions, else exitOK.
	gateExit := func(pending int, failOnQuestions bool) int {
		if pending > 0 && failOnQuestions {
			return exitQuestions
		}
		return exitOK
	}
	cases := []struct {
		decision string
		want     int
	}{
		{"", exitQuestions},       // unanswered → blocks
		{"reword", exitQuestions}, // reword → blocks
		{"distinguish", exitOK},   // distinguish → clears
		{"confirm", exitOK},       // confirm (advisory) → clears
	}
	for _, c := range cases {
		pending, ai, interp := resolveAmbiguityOnly(t, c.decision)
		if len(ai) != 0 || len(interp) != 0 {
			t.Fatalf("decision %q: ambiguity must never materialize, got confirmedAI=%d confirmedInterpret=%d", c.decision, len(ai), len(interp))
		}
		if got := gateExit(pending, true); got != c.want {
			t.Errorf("decision %q (default --fail-on-questions): exit = %d, want %d", c.decision, got, c.want)
		}
		// And advisory mode (--fail-on-questions=false) never blocks on a
		// question, regardless of decision.
		if got := gateExit(pending, false); got != exitOK {
			t.Errorf("decision %q with --fail-on-questions=false: exit = %d, want %d (advisory)", c.decision, got, exitOK)
		}
	}
}

// --- end-to-end read-only / inert layer ---

// runAmbiguityJSON runs the CLI check with the given ambiguity setting and a
// fresh cache, returning the parsed envelope, the exit code, and the RAW stdout
// bytes (for the byte-identity assertion). --lift-samples>1 and a temperature are
// passed so the prober's three inertness conditions are otherwise satisfied — the
// only thing keeping it silent is the stub backend's identical samples.
func runAmbiguityJSON(t *testing.T, specPath, stubDir, ambiguity string) (report.JSONEnvelope, int, []byte) {
	t.Helper()
	args := []string{
		"check", "--format=json",
		"--cache-dir=" + t.TempDir(),
		"--stub-dir=" + stubDir,
		"--lift-samples=3",
		"--lift-temperature=0.7",
		"--ambiguity=" + ambiguity,
		specPath,
	}
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	var env report.JSONEnvelope
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("stdout not valid JSON (ambiguity=%s): %v\nstdout: %s\nstderr: %s", ambiguity, err, stdout.String(), stderr.String())
	}
	return env, code, stdout.Bytes()
}

// assertReadOnlyByteIdentical runs the SAME spec with --ambiguity off then on and
// asserts the defects[], paragraphs[], coverage, AND exit code are identical. The
// stub backend yields identical samples per paragraph, so the prober raises 0
// questions; the whole envelope must be byte-identical (there is nothing for
// ambiguity to add). This is the 0-FP / read-only invariant.
func assertReadOnlyByteIdentical(t *testing.T, specPath, stubDir string) {
	t.Helper()
	offEnv, offCode, offBytes := runAmbiguityJSON(t, specPath, stubDir, "off")
	onEnv, onCode, onBytes := runAmbiguityJSON(t, specPath, stubDir, "on")

	if offCode != onCode {
		t.Errorf("exit code changed with --ambiguity on: off=%d on=%d", offCode, onCode)
	}
	// With identical stub samples the prober is silent, so even the questions[]
	// (and thus the whole envelope) is byte-identical — EXCEPT the generated_at
	// timestamp, which is wall-clock and orthogonal to the prober (comparing the
	// raw bytes would be flaky across a second boundary). Neutralize it before
	// the comparison so the test is deterministic.
	if !bytes.Equal(stripGeneratedAt(offBytes), stripGeneratedAt(onBytes)) {
		t.Errorf("envelope NOT byte-identical with --ambiguity on under identical samples (generated_at neutralized):\noff=%s\non=%s", offBytes, onBytes)
	}
	// Belt-and-braces on the load-bearing read-only fields specifically.
	offD, _ := json.Marshal(offEnv.Defects)
	onD, _ := json.Marshal(onEnv.Defects)
	if !bytes.Equal(offD, onD) {
		t.Errorf("defects[] changed with --ambiguity on:\noff=%s\non=%s", offD, onD)
	}
	offP, _ := json.Marshal(offEnv.Paragraphs)
	onP, _ := json.Marshal(onEnv.Paragraphs)
	if !bytes.Equal(offP, onP) {
		t.Errorf("paragraphs[] changed with --ambiguity on:\noff=%s\non=%s", offP, onP)
	}
}

// generatedAtRE matches the wall-clock generated_at line in the JSON envelope.
// It is the ONE non-deterministic field (an RFC3339 timestamp regenerated per
// run); the prober never touches it, so byte-identity comparisons neutralize it.
var generatedAtRE = regexp.MustCompile(`"generated_at": *"[^"]*"`)

// stripGeneratedAt blanks the generated_at value so two envelopes produced at
// different wall-clock instants compare equal on everything the prober could
// actually affect.
func stripGeneratedAt(b []byte) []byte {
	return generatedAtRE.ReplaceAll(b, []byte(`"generated_at":""`))
}

// TestAmbiguityReadOnlyCleanSpecByteIdentical proves --ambiguity on is
// byte-identical to off on a CLEAN spec (no defects, exit 0): read-only and inert.
func TestAmbiguityReadOnlyCleanSpecByteIdentical(t *testing.T) {
	specPath, stubDir := writeSpecWithStubs(t, cleanSpecContent, cleanStubs)
	assertReadOnlyByteIdentical(t, specPath, stubDir)
}

// TestAmbiguityReadOnlyDefectiveSpecByteIdentical proves the same on a DEFECTIVE
// spec (the deadline contradiction): the defect set, verdicts, and exit code are
// unchanged by the prober. defects[] is byte-identical.
func TestAmbiguityReadOnlyDefectiveSpecByteIdentical(t *testing.T) {
	specPath, stubDir := writeSpecWithStubs(t, contradictionSpecContent, contradictionDeadlineStubs)
	assertReadOnlyByteIdentical(t, specPath, stubDir)
}

// TestAmbiguityDefaultOffInert proves the default (no --ambiguity flag) is
// byte-identical to an explicit --ambiguity=off run: default off => no behaviour
// change at all.
func TestAmbiguityDefaultOffInert(t *testing.T) {
	specPath, stubDir := writeSpecWithStubs(t, cleanSpecContent, cleanStubs)

	baseArgs := func(extra ...string) []string {
		args := []string{
			"check", "--format=json",
			"--cache-dir=" + t.TempDir(),
			"--stub-dir=" + stubDir,
			"--lift-samples=3", "--lift-temperature=0.7",
		}
		args = append(args, extra...)
		return append(args, specPath)
	}

	var defStdout, defStderr bytes.Buffer
	defCode := run(baseArgs(), &defStdout, &defStderr)

	var offStdout, offStderr bytes.Buffer
	offCode := run(baseArgs("--ambiguity=off"), &offStdout, &offStderr)

	if defCode != offCode {
		t.Errorf("default vs --ambiguity=off exit codes differ: default=%d off=%d", defCode, offCode)
	}
	if !bytes.Equal(stripGeneratedAt(defStdout.Bytes()), stripGeneratedAt(offStdout.Bytes())) {
		t.Errorf("default run not byte-identical to --ambiguity=off (generated_at neutralized):\ndefault=%s\noff=%s", defStdout.String(), offStdout.String())
	}
}

// TestAmbiguityOnIdenticalSamplesRaisesNoQuestions proves the do-no-harm guarantee
// directly: --ambiguity=on over identical stub samples adds ZERO ambiguity
// questions to the envelope's questions[] (no ambiguity-kind question appears).
func TestAmbiguityOnIdenticalSamplesRaisesNoQuestions(t *testing.T) {
	specPath, stubDir := writeSpecWithStubs(t, cleanSpecContent, cleanStubs)
	env, _, _ := runAmbiguityJSON(t, specPath, stubDir, "on")
	for _, q := range env.Questions {
		if q.Kind == "ambiguity" {
			t.Errorf("identical samples must raise no ambiguity question, got %+v", q)
		}
	}
}

// TestAmbiguityFlagRejectsBadValue proves the flag validation: an unknown
// --ambiguity value is a usage error (exit code exitUsage), mirroring the
// on/off switch the other string flags use.
func TestAmbiguityFlagRejectsBadValue(t *testing.T) {
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(specPath, []byte(cleanSpecContent), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, specPath, []byte(cleanSpecContent), stubDir, cleanStubs)

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"check",
		"--cache-dir=" + t.TempDir(),
		"--stub-dir=" + stubDir,
		"--ambiguity=maybe",
		specPath,
	}, &stdout, &stderr)
	if code != exitUsage {
		t.Errorf("bad --ambiguity value: exit = %d, want %d (exitUsage)\nstderr: %s", code, exitUsage, stderr.String())
	}
}
