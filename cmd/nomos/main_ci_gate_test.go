package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/solve"
)

// main_ci_gate_test.go is the EXIT-CODE MATRIX for the CI gate,
// end-to-end over the CLI `run` with the stub backend.
// It COMPLEMENTS TestFailOnQuestionsGate (main_adjudication_test.go), which covers
// the basic 5/0/1 action_identity ladder; here we add the backward-compat byte
// identity, the advisory off-switch, the distinguish-all clear, the defects-dominate
// precedence, the bad-path usage error, and the interpret-confirm soundness rule.
// z3-dependent cases are gated on solve.Available().

// runCLICheckCode runs the CLI `check` over specPath with the stub backend and a
// fresh cache, returning ONLY the exit code (and capturing stdout for the
// backward-compat byte comparison). Unlike runCLICheckJSON it does NOT force
// --format=json, so the caller controls the format flags (needed for the
// pre-gate-baseline byte comparison, which is over the default text report).
func runCLICheckCode(t *testing.T, specPath, stubDir string, extraFlags ...string) (string, int) {
	t.Helper()
	args := []string{
		"check",
		"--cache-dir=" + t.TempDir(),
		"--stub-dir=" + stubDir,
	}
	args = append(args, extraFlags...)
	args = append(args, specPath)

	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	return stdout.String(), code
}

// writeSpec writes spec content to spec.md under a fresh temp dir and returns the
// path plus a fresh stub dir, with stubs seeded from the content.
func writeSpecWithStubs(t *testing.T, content string, stubs map[string]liftFixture) (specPath, stubDir string) {
	t.Helper()
	dir := t.TempDir()
	specPath = filepath.Join(dir, "spec.md")
	if err := os.WriteFile(specPath, []byte(content), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	stubDir = t.TempDir()
	seedStubsFromContent(t, specPath, []byte(content), stubDir, stubs)
	return specPath, stubDir
}

// firstActionIdentityID probes the spec (gate off) and returns the stable id of its
// single action_identity question, failing if none surfaced. This is the SAME id the
// answers file keys on (read from a real probe run, never reinvented).
func firstActionIdentityID(t *testing.T, specPath, stubDir string, probeFlags ...string) string {
	t.Helper()
	flags := append([]string{"--fail-on-questions=false"}, probeFlags...)
	probe, _ := runCLICheckJSON(t, specPath, stubDir, flags...)
	for _, q := range probe.Questions {
		if q.Kind == "action_identity" {
			return q.ID
		}
	}
	t.Fatalf("no action_identity question surfaced to key the answers file: %+v", probe.Questions)
	return ""
}

// firstInterpretID probes the spec (gate off, --interpret) and returns the stable id
// of its single interpret_only_if question.
func firstInterpretID(t *testing.T, specPath, stubDir string) string {
	t.Helper()
	probe, _ := runCLICheckJSON(t, specPath, stubDir, "--interpret=on", "--fail-on-questions=false")
	for _, q := range probe.Questions {
		if q.Kind == "interpret_only_if" {
			return q.ID
		}
	}
	t.Fatalf("no interpret_only_if question surfaced to key the answers file: %+v", probe.Questions)
	return ""
}

// ---------------------------------------------------------------------------
// (a) No probers → exit 0 AND output byte-identical to a pre-gate baseline run.
// ---------------------------------------------------------------------------

// TestCIGateNoProbersByteIdenticalToBaseline proves the load-bearing backward-compat
// property on a CLEAN spec. NOTE the prober is no longer "default-off": the action-identity
// prober now runs by default, but on a CLEAN spec it raises 0 candidate pairs ⇒ 0 questions, so the
// gate stays INERT. A clean spec exits 0, and the text report is BYTE-IDENTICAL
// whether the gate flags are present or not — passing --fail-on-questions or an
// --answers file changes nothing when no question exists. (The default-on-but-
// silent-on-clean property is locked directly in
// TestActionIdentityDefaultOnCleanSpecExitsZeroByteIdentical.)
func TestCIGateNoProbersByteIdenticalToBaseline(t *testing.T) {
	specPath, stubDir := writeSpecWithStubs(t, cleanSpecContent, cleanStubs)

	// The "pre-gate baseline": a plain check with no gate flags at all.
	baselineOut, baselineCode := runCLICheckCode(t, specPath, stubDir)
	if baselineCode != exitOK {
		t.Fatalf("clean spec baseline: exit=%d, want %d (exitOK)", baselineCode, exitOK)
	}

	// The same spec with the default-on gate flag explicit: no question exists, so the
	// gate cannot bite — exit and output must be identical to the baseline.
	gateOut, gateCode := runCLICheckCode(t, specPath, stubDir, "--fail-on-questions")
	if gateCode != baselineCode {
		t.Errorf("gate flag changed the exit code on a no-question run: baseline=%d gate=%d", baselineCode, gateCode)
	}
	if gateOut != baselineOut {
		t.Errorf("gate flag changed stdout on a no-question run (backward-compat VIOLATED):\nbaseline=%q\ngate=%q", baselineOut, gateOut)
	}

	// And an --answers file (even non-empty) is equally inert when nothing matches.
	answersPath := filepath.Join(t.TempDir(), "answers.json")
	writeAnswers(t, answersPath, map[string]string{"q_nomatch": "distinguish"})
	ansOut, ansCode := runCLICheckCode(t, specPath, stubDir, "--answers="+answersPath)
	if ansCode != baselineCode {
		t.Errorf("--answers changed the exit code on a no-question run: baseline=%d answers=%d", baselineCode, ansCode)
	}
	if ansOut != baselineOut {
		t.Errorf("--answers changed stdout on a no-question run (backward-compat VIOLATED):\nbaseline=%q\nanswers=%q", baselineOut, ansOut)
	}
}

// ---------------------------------------------------------------------------
// (b) --action-identity, open question, no --answers, default gate → exit 5.
// (c) (b) with --fail-on-questions=false → exit 0 (advisory).
// ---------------------------------------------------------------------------

// TestCIGateOpenActionIdentityBlocksByDefault proves the default-on gate blocks an
// unanswered action_identity question with exit 5, and that turning the gate OFF
// makes the same question advisory (exit 0). This complements TestFailOnQuestionsGate
// by asserting the advisory off-switch explicitly.
func TestCIGateOpenActionIdentityBlocksByDefault(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the action-identity gate needs the live solver")
	}
	specPath, stubDir := writeSpecWithStubs(t, aiNearMissSpec, aiNearMissStubs)

	// (b) Default-on gate, open question, no answers → exit 5.
	if _, code := runCLICheckJSON(t, specPath, stubDir, "--action-identity"); code != exitQuestions {
		t.Errorf("(b) default-on gate, open question: exit=%d, want %d (exitQuestions)", code, exitQuestions)
	}

	// (c) Same run with the gate OFF → advisory, exit 0; the question still surfaces.
	env, code := runCLICheckJSON(t, specPath, stubDir, "--action-identity", "--fail-on-questions=false")
	if code != exitOK {
		t.Errorf("(c) advisory gate (--fail-on-questions=false): exit=%d, want %d (exitOK)", code, exitOK)
	}
	if len(env.Questions) != 1 {
		t.Errorf("(c) advisory run must still surface the question, got %d: %+v", len(env.Questions), env.Questions)
	}
	if len(env.Defects) != 0 {
		t.Errorf("(c) advisory run must materialize no defect, got %d: %+v", len(env.Defects), env.Defects)
	}
}

// ---------------------------------------------------------------------------
// (d) --answers distinguishing every question → exit 0.
// ---------------------------------------------------------------------------

// TestCIGateDistinguishAllClears proves a "distinguish" decision on the open
// action_identity question clears it (the author asserts the acts are distinct):
// exit 0, no defect materialized.
func TestCIGateDistinguishAllClears(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the action-identity gate needs the live solver")
	}
	specPath, stubDir := writeSpecWithStubs(t, aiNearMissSpec, aiNearMissStubs)
	qID := firstActionIdentityID(t, specPath, stubDir, "--action-identity")

	answersPath := filepath.Join(t.TempDir(), "distinguish.json")
	writeAnswers(t, answersPath, map[string]string{qID: "distinguish"})

	env, code := runCLICheckJSON(t, specPath, stubDir, "--action-identity", "--answers="+answersPath)
	if code != exitOK {
		t.Errorf("(d) distinguish-all: exit=%d, want %d (exitOK)", code, exitOK)
	}
	if len(env.Defects) != 0 {
		t.Errorf("(d) distinguish must not materialize a defect, got %d: %+v", len(env.Defects), env.Defects)
	}
}

// ---------------------------------------------------------------------------
// (e) --answers with a confirm whose clash z3-proves → exit 1, defect in defects[].
// ---------------------------------------------------------------------------

// TestCIGateConfirmMaterializesDefect proves a "confirm" on the action_identity
// question re-proves the clash through ProveClash and materializes it as a real
// contradiction in defects[], failing with exit 1. (TestFailOnQuestionsGate asserts
// the exit code; here we additionally assert the materialized defect's KIND.)
func TestCIGateConfirmMaterializesDefect(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the action-identity gate needs the live solver")
	}
	specPath, stubDir := writeSpecWithStubs(t, aiNearMissSpec, aiNearMissStubs)
	qID := firstActionIdentityID(t, specPath, stubDir, "--action-identity")

	answersPath := filepath.Join(t.TempDir(), "confirm.json")
	writeAnswers(t, answersPath, map[string]string{qID: "confirm"})

	env, code := runCLICheckJSON(t, specPath, stubDir, "--action-identity", "--answers="+answersPath)
	if code != exitDefects {
		t.Fatalf("(e) confirm: exit=%d, want %d (exitDefects)", code, exitDefects)
	}
	if len(env.Defects) == 0 {
		t.Fatal("(e) confirm must materialize a contradiction defect, got none")
	}
	var sawContradiction bool
	for _, d := range env.Defects {
		if d.Kind == "contradiction" {
			sawContradiction = true
		}
	}
	if !sawContradiction {
		t.Errorf("(e) the materialized defect must be a contradiction, got kinds: %+v", env.Defects)
	}
}

// ---------------------------------------------------------------------------
// (f) --answers with reword → exit 5.
// ---------------------------------------------------------------------------

// TestCIGateRewordBlocks proves a "reword" decision is block-pending: the source edit
// is acknowledged but not yet made, so the question still stands and the build blocks
// with exit 5 (a gate must never pass a spec whose ambiguity is still in the file).
func TestCIGateRewordBlocks(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the action-identity gate needs the live solver")
	}
	specPath, stubDir := writeSpecWithStubs(t, aiNearMissSpec, aiNearMissStubs)
	qID := firstActionIdentityID(t, specPath, stubDir, "--action-identity")

	answersPath := filepath.Join(t.TempDir(), "reword.json")
	writeAnswers(t, answersPath, map[string]string{qID: "reword"})

	env, code := runCLICheckJSON(t, specPath, stubDir, "--action-identity", "--answers="+answersPath)
	if code != exitQuestions {
		t.Errorf("(f) reword: exit=%d, want %d (exitQuestions — block-pending)", code, exitQuestions)
	}
	if len(env.Defects) != 0 {
		t.Errorf("(f) reword must not materialize a defect, got %d: %+v", len(env.Defects), env.Defects)
	}
}

// ---------------------------------------------------------------------------
// (g) precedence: a real defect + an open question → exit 1 (defects dominate).
// ---------------------------------------------------------------------------

// ciGateMixedSpec carries BOTH a real defect (the deadline contradiction: two
// obligations on the same act with incompatible time bounds) AND an action-identity
// near-miss (the amber obligation/prohibition pair). With --action-identity on and no
// answers, the locked precedence (defects dominate open questions) must select exit 1.
const ciGateMixedSpec = "# mixed: real defect + open question\n\n" +
	"The system shall respond to a request within 30 seconds of receipt.\n\n" +
	"The system shall respond to a request no sooner than 60 seconds after receipt.\n\n" +
	"When mode is normal, the controller pulses the amber signal.\n\n" +
	"When mode is normal, the controller must not blink the amber phase.\n"

// TestCIGatePrecedenceDefectsDominateQuestions proves the locked precedence: when a
// run has BOTH a real defect and an open (unanswered) question, defects dominate and
// the exit code is 1, NOT 5 — even under the default-on gate. The question still
// surfaces in the envelope (read-only), but it does not override the defect exit.
func TestCIGatePrecedenceDefectsDominateQuestions(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the precedence case needs the live solver for the near-miss proof")
	}
	// Merge the deadline-contradiction stubs with the amber near-miss stubs so every
	// paragraph in the combined spec resolves.
	stubs := map[string]liftFixture{}
	for k, v := range contradictionDeadlineStubs {
		stubs[k] = v
	}
	for k, v := range aiNearMissStubs {
		stubs[k] = v
	}
	specPath, stubDir := writeSpecWithStubs(t, ciGateMixedSpec, stubs)

	env, code := runCLICheckJSON(t, specPath, stubDir, "--action-identity")
	if code != exitDefects {
		t.Fatalf("(g) defect + open question: exit=%d, want %d (exitDefects — defects dominate)", code, exitDefects)
	}
	if len(env.Defects) == 0 {
		t.Error("(g) the real (deadline) contradiction must be present in defects[]")
	}
	// The open question must still surface (read-only channel), proving the exit code
	// is precedence, not the question's absence.
	var sawQuestion bool
	for _, q := range env.Questions {
		if q.Kind == "action_identity" {
			sawQuestion = true
		}
	}
	if !sawQuestion {
		t.Error("(g) the action_identity question must still surface alongside the defect (read-only channel)")
	}
}

// ---------------------------------------------------------------------------
// (h) interpret-confirm MATERIALIZES; interpret distinguish clears.
// ---------------------------------------------------------------------------

// TestCIGateInterpretConfirmMaterializes is case (a):
// an interpret "confirm" whose only-if reading re-collides under the
// production chain now MATERIALIZES a real contradiction and exits 1 (defects
// dominate questions), exactly like an action_identity confirm. The sshParity spec's
// only-if flip re-proves a contradiction citing both paragraphs, so the confirm
// becomes a defect rather than blocking.
func TestCIGateInterpretConfirmMaterializes(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the interpret prober needs the live solver")
	}
	specPath, stubDir := writeSpecWithStubs(t, sshParitySpec, sshParityStubs)
	qID := firstInterpretID(t, specPath, stubDir)

	confirmPath := filepath.Join(t.TempDir(), "confirm.json")
	writeAnswers(t, confirmPath, map[string]string{qID: "confirm"})

	env, code := runCLICheckJSON(t, specPath, stubDir, "--interpret=on", "--answers="+confirmPath)
	if code != exitDefects {
		t.Errorf("(a) interpret confirm that re-collides MUST materialize → exit=%d, want %d (exitDefects)", code, exitDefects)
	}
	if len(env.Defects) == 0 {
		t.Errorf("(a) interpret confirm must materialize a real contradiction defect, got 0")
	}
}

// TestCIGateInterpretRewordBlocks is the interpret-channel mirror of
// TestCIGateRewordBlocks: an
// interpret only-if question answered "reword" is block-pending — the source edit is
// acknowledged but not yet made, so the ambiguity still stands in the file. It must
// NOT clear: exit 5 (exitQuestions), no defect materialized. ("reword" falls into the
// default arm of the three-way interpret switch alongside the unanswered case.)
func TestCIGateInterpretRewordBlocks(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the interpret prober needs the live solver")
	}
	specPath, stubDir := writeSpecWithStubs(t, sshParitySpec, sshParityStubs)
	qID := firstInterpretID(t, specPath, stubDir)

	rewordPath := filepath.Join(t.TempDir(), "reword.json")
	writeAnswers(t, rewordPath, map[string]string{qID: "reword"})

	env, code := runCLICheckJSON(t, specPath, stubDir, "--interpret=on", "--answers="+rewordPath)
	if code != exitQuestions {
		t.Errorf("interpret reword: exit=%d, want %d (exitQuestions — block-pending)", code, exitQuestions)
	}
	if len(env.Defects) != 0 {
		t.Errorf("interpret reword must not materialize a defect, got %d: %+v", len(env.Defects), env.Defects)
	}
}

// TestCIGateInterpretUnansweredBlocks proves the unanswered interpret question (an
// --answers file present but keying NO decision for this question) is block-pending:
// the default-on gate fires with exit 5, never exit 0. This is the gate's whole point
// — an open interpretation ambiguity that the author has not adjudicated must not pass.
func TestCIGateInterpretUnansweredBlocks(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the interpret prober needs the live solver")
	}
	specPath, stubDir := writeSpecWithStubs(t, sshParitySpec, sshParityStubs)

	// An answers file that keys some OTHER id — the real question stays unanswered.
	otherPath := filepath.Join(t.TempDir(), "other.json")
	writeAnswers(t, otherPath, map[string]string{"q_nomatch": "distinguish"})

	env, code := runCLICheckJSON(t, specPath, stubDir, "--interpret=on", "--answers="+otherPath)
	if code != exitQuestions {
		t.Errorf("interpret unanswered: exit=%d, want %d (exitQuestions — block-pending)", code, exitQuestions)
	}
	if len(env.Defects) != 0 {
		t.Errorf("interpret unanswered must not materialize a defect, got %d: %+v", len(env.Defects), env.Defects)
	}
}

// TestCIGateInterpretDistinguishClears is the other half of (h): an interpret
// "distinguish" DOES clear (the author asserts the readings are distinct — the same
// safe self-responsibility as an action_identity distinguish), so the build exits 0.
func TestCIGateInterpretDistinguishClears(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the interpret prober needs the live solver")
	}
	specPath, stubDir := writeSpecWithStubs(t, sshParitySpec, sshParityStubs)
	qID := firstInterpretID(t, specPath, stubDir)

	distinguishPath := filepath.Join(t.TempDir(), "distinguish.json")
	writeAnswers(t, distinguishPath, map[string]string{qID: "distinguish"})

	env, code := runCLICheckJSON(t, specPath, stubDir, "--interpret=on", "--answers="+distinguishPath)
	if code != exitOK {
		t.Errorf("(h) interpret distinguish must clear: exit=%d, want %d (exitOK)", code, exitOK)
	}
	if len(env.Defects) != 0 {
		t.Errorf("(h) interpret distinguish must not materialize a defect, got %d: %+v", len(env.Defects), env.Defects)
	}
}

// ---------------------------------------------------------------------------
// (i) bad --answers path → exitUsage(2).
// ---------------------------------------------------------------------------

// TestCIGateBadAnswersPathIsUsageError proves a non-existent --answers path is a CLI
// input error (exit 2), surfaced on stderr — never silently treated as "no answers"
// (which would let an open question slip through, or a clean run pass on a typo).
func TestCIGateBadAnswersPathIsUsageError(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the action-identity prober needs the live solver to raise a question")
	}
	specPath, stubDir := writeSpecWithStubs(t, aiNearMissSpec, aiNearMissStubs)

	missing := filepath.Join(t.TempDir(), "no-such-answers.json")
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"check", "--format=json",
		"--cache-dir=" + t.TempDir(),
		"--stub-dir=" + stubDir,
		"--action-identity",
		"--answers=" + missing,
		specPath,
	}, &stdout, &stderr)
	if code != exitUsage {
		t.Errorf("(i) bad --answers path: exit=%d, want %d (exitUsage)", code, exitUsage)
	}
	if stderr.Len() == 0 {
		t.Error("(i) bad --answers path must surface an error on stderr, got none")
	}
}
