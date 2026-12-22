package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/report"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// parity_questions_test.go is the questions[] arm of the CLI==HTTP==MCP parity
// contract. It proves two things end-to-end:
//
//  1. With --interpret on, an ssh-shaped spec surfaces an only-if QUESTION in the
//     envelope's questions[] — identical across CLI and HTTP — citing the right
//     partner paragraph.
//  2. The QUESTION channel is SEPARATE: Result.Defects and paragraphs[] are
//     BYTE-IDENTICAL with and without --interpret (the 0-FP / read-only invariant).

// sshParitySpec is the ssh-shaped stub doc: para A obliges
// "respond" when unrecognized, para B obliges "respond" when want_reply. Both PLAIN
// → no contradiction. Reading either "if" as "only if" collides them; the prober
// asks ONE deduped question.
const sshParitySpec = "# ssh interpretation fixture\n\n" +
	"When the packet is unrecognized, the recipient responds with a notification.\n\n" +
	"When want_reply is true, the recipient responds to the sender.\n"

// sshParityStubs lifts the two paragraphs to PLAIN conditional obligations on the
// SAME actor + same canonical act, gated on DIFFERENT variables (the ssh shape).
var sshParityStubs = map[string]liftFixture{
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
}

// questionKey renders a question's parity-relevant identity: class, the
// paragraph/constraint it asks about, the rewrite, the would-yield hash set, and the
// source-span set — everything load-bearing, order-independent on the span/hash sets.
func questionKey(q report.JSONQuestion) string {
	spans := make([]string, 0, len(q.SourceSpans))
	for _, s := range q.SourceSpans {
		spans = append(spans, fmt.Sprintf("%s:%d-%d", s.File, s.StartLine, s.EndLine))
	}
	sort.Strings(spans)
	hashes := append([]string(nil), q.WouldYieldHashes...)
	sort.Strings(hashes)
	return fmt.Sprintf("class=%s|para=%s|cid=%s|rewrite=%s/%s|yield=[%s]|spans=[%s]",
		q.Class, q.ParagraphHash, q.ConstraintID, q.Rewrite.Kind, q.Rewrite.ConstraintID,
		strings.Join(hashes, ","), strings.Join(spans, ","))
}

// assertQuestionsEqual is the questions[] arm of the parity oracle. Like the
// defect/diagnostic arms it compares as an order-independent multiset keyed on the
// full question identity, failing with the SPECIFIC question that diverged.
func assertQuestionsEqual(t *testing.T, cli, srv []report.JSONQuestion) {
	t.Helper()
	if len(cli) != len(srv) {
		t.Errorf("PARITY BREAK [questions length]: cli=%d server=%d\ncli=%v\nserver=%v",
			len(cli), len(srv), questionKeys(cli), questionKeys(srv))
	}
	cliSet := map[string]int{}
	for _, q := range cli {
		cliSet[questionKey(q)]++
	}
	srvSet := map[string]int{}
	for _, q := range srv {
		srvSet[questionKey(q)]++
	}
	for k, n := range cliSet {
		if srvSet[k] != n {
			t.Errorf("PARITY BREAK [questions]: present %d× in CLI, %d× on server: %s", n, srvSet[k], k)
		}
	}
	for k, n := range srvSet {
		if cliSet[k] != n {
			t.Errorf("PARITY BREAK [questions]: present %d× on server, %d× in CLI: %s", n, cliSet[k], k)
		}
	}
	// Text is human-facing; cross-check it per matched question so a renderer
	// divergence is caught too.
	cliByKey := map[string]report.JSONQuestion{}
	for _, q := range cli {
		cliByKey[questionKey(q)] = q
	}
	for _, sq := range srv {
		if cq, ok := cliByKey[questionKey(sq)]; ok && cq.Text != sq.Text {
			t.Errorf("PARITY BREAK [questions.text] for %s: cli=%q server=%q", questionKey(sq), cq.Text, sq.Text)
		}
	}
}

func questionKeys(qs []report.JSONQuestion) []string {
	out := make([]string, 0, len(qs))
	for _, q := range qs {
		out = append(out, questionKey(q))
	}
	sort.Strings(out)
	return out
}

// TestParityQuestionsCLIvsServer is the headline questions[] parity proof: the ssh
// spec under --interpret surfaces an only-if question identical on both transports,
// and that question is precise (cites the partner paragraph, drafts a set_only_if
// rewrite).
func TestParityQuestionsCLIvsServer(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the interpret prober needs the live solver")
	}
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(specPath, []byte(sshParitySpec), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, specPath, []byte(sshParitySpec), stubDir, sshParityStubs)

	cliEnv, _ := runCLICheckJSON(t, specPath, stubDir, "--interpret=on")

	ts := newTestServer(t, stubDir)
	srvEnv, status := postCheckEnvelopeDirect(t, ts, sshParitySpec, specPath, map[string]json.RawMessage{
		"interpret": json.RawMessage("true"),
	})
	if status != 200 {
		t.Fatalf("server status = %d, want 200", status)
	}

	// Full-envelope parity, INCLUDING the questions[] arm.
	assertEnvelopesEqual(t, cliEnv, srvEnv)
	assertQuestionsEqual(t, cliEnv.Questions, srvEnv.Questions)

	// Guard against a vacuous pass: the question must actually fire.
	if len(srvEnv.Questions) != 1 {
		t.Fatalf("expected exactly one only-if question on both transports, got %d: %+v", len(srvEnv.Questions), srvEnv.Questions)
	}
	q := srvEnv.Questions[0]
	if q.Class != "only_if" {
		t.Errorf("question class = %q, want only_if", q.Class)
	}
	if q.Rewrite.Kind != "set_only_if" {
		t.Errorf("rewrite kind = %q, want set_only_if", q.Rewrite.Kind)
	}
	// The question cites the question paragraph AND its would-yield partner: two
	// source spans (the mechanical partner, derived in the report layer).
	if len(q.SourceSpans) != 2 {
		t.Errorf("only-if question should carry 2 source spans (paragraph + partner), got %d: %+v",
			len(q.SourceSpans), q.SourceSpans)
	}
	if len(q.WouldYieldHashes) != 1 {
		t.Errorf("only-if question should cite exactly one would-yield partner, got %v", q.WouldYieldHashes)
	}
}

// TestParityInterpretReadOnly is the 0-FP / read-only proof at the transport seam:
// the SAME ssh spec checked WITH and WITHOUT --interpret yields BYTE-IDENTICAL
// defects[] and paragraphs[] — the question channel never perturbs the proven
// result. Only questions[] differs (empty without, one with).
func TestParityInterpretReadOnly(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the interpret prober needs the live solver")
	}
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(specPath, []byte(sshParitySpec), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, specPath, []byte(sshParitySpec), stubDir, sshParityStubs)

	off, offCode := runCLICheckJSON(t, specPath, stubDir)
	// Gate OFF: the read-only proof asserts the prober perturbs neither the
	// report channels NOR the exit code. The default-on CI gate (exit 5 on an
	// open question) is the deliberate exception, covered by TestFailOnQuestionsGate.
	on, onCode := runCLICheckJSON(t, specPath, stubDir, "--interpret=on", "--fail-on-questions=false")

	if offCode != onCode {
		t.Errorf("exit code changed with --interpret (gate off): off=%d on=%d (the question channel must not affect exit codes when not gating)", offCode, onCode)
	}

	// defects[] BYTE-IDENTICAL.
	offDefects, _ := json.Marshal(off.Defects)
	onDefects, _ := json.Marshal(on.Defects)
	if string(offDefects) != string(onDefects) {
		t.Errorf("defects[] diverged with --interpret (0-FP/read-only VIOLATED):\noff=%s\non =%s", offDefects, onDefects)
	}
	// paragraphs[] BYTE-IDENTICAL.
	offParas, _ := json.Marshal(off.Paragraphs)
	onParas, _ := json.Marshal(on.Paragraphs)
	if string(offParas) != string(onParas) {
		t.Errorf("paragraphs[] diverged with --interpret (verdict-gate VIOLATED):\noff=%s\non =%s", offParas, onParas)
	}

	// The ONLY difference: questions[] is empty without, populated with.
	if len(off.Questions) != 0 {
		t.Errorf("questions[] must be empty without --interpret, got %d: %+v", len(off.Questions), off.Questions)
	}
	if len(on.Questions) != 1 {
		t.Errorf("questions[] must carry the only-if question with --interpret, got %d", len(on.Questions))
	}
}

// --- The end-to-end read-only proof, WIDENED past the single ssh shape. ---

// defectiveSpec is a doc that is GENUINELY contradictory under the plain reading:
// para A obliges "respond" when want_reply, para B PROHIBITS "respond" when
// want_reply (same antecedent). The baseline already carries the contradiction, so
// both paragraphs are `defective` → the verdict gate skips them and NO question
// fires. The end-to-end read-only proof must hold here too: --interpret changes
// neither the proven defect nor the verdicts nor the exit code.
const defectiveSpec = "# defective fixture\n\n" +
	"When want_reply is true, the recipient responds to the sender.\n\n" +
	"When want_reply is true, the recipient must not respond to the sender.\n"

var defectiveStubs = map[string]liftFixture{
	"When want_reply is true, the recipient responds to the sender.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "recipient", Action: "respond",
				When: &dsl.Condition{Variable: "want_reply", Op: dsl.OpEq, Value: "true"}},
		},
	},
	"When want_reply is true, the recipient must not respond to the sender.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindProhibition, Actor: "recipient", Action: "respond",
				When: &dsl.Condition{Variable: "want_reply", Op: dsl.OpEq, Value: "true"}},
		},
	},
}

// cleanNonFiringSpec is a doc with a plain conditional obligation that has NO
// opposing partner, so no only-if flip ever collides: the prober runs its full
// per-constraint loop but emits NO question. It exercises the read-only proof on
// the never-fire branch end-to-end (questions[] stays empty WITH --interpret).
const cleanNonFiringSpec = "# clean non-firing fixture\n\n" +
	"When the packet is unrecognized, the recipient responds with a notification.\n\n" +
	"When idle is true, the system logs an audit record.\n"

var cleanNonFiringStubs = map[string]liftFixture{
	"When the packet is unrecognized, the recipient responds with a notification.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "recipient", Action: "respond",
				When: &dsl.Condition{Variable: "unrecognized", Op: dsl.OpEq, Value: "true"}},
		},
	},
	"When idle is true, the system logs an audit record.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "system", Action: "log_audit",
				When: &dsl.Condition{Variable: "idle", Op: dsl.OpEq, Value: "true"}},
		},
	},
}

// assertInterpretReadOnly is the reusable end-to-end read-only oracle: it checks
// the SAME spec WITH and WITHOUT --interpret and asserts defects[], paragraphs[],
// and the exit code are BYTE-IDENTICAL — the question channel never perturbs the
// proven result. wantQuestions is the expected question count WITH --interpret
// (0 for the no-fire shapes, >0 for ssh), guarding the proof against vacuity.
func assertInterpretReadOnly(t *testing.T, content string, stubs map[string]liftFixture, wantQuestions, wantBaselineDefects int) {
	t.Helper()
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(specPath, []byte(content), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, specPath, []byte(content), stubDir, stubs)

	off, offCode := runCLICheckJSON(t, specPath, stubDir)
	// Gate OFF: the read-only proof holds across shapes with the CI gate disabled,
	// so a surfaced question perturbs neither the report channels nor the exit code.
	// The default-on gate (exit 5) is the intended exception (TestFailOnQuestionsGate).
	on, onCode := runCLICheckJSON(t, specPath, stubDir, "--interpret=on", "--fail-on-questions=false")

	if offCode != onCode {
		t.Errorf("CRITICAL: exit code changed with --interpret (gate off): off=%d on=%d", offCode, onCode)
	}
	offDefects, _ := json.Marshal(off.Defects)
	onDefects, _ := json.Marshal(on.Defects)
	if string(offDefects) != string(onDefects) {
		t.Errorf("CRITICAL: defects[] diverged with --interpret (0-FP/read-only VIOLATED):\noff=%s\non =%s", offDefects, onDefects)
	}
	offParas, _ := json.Marshal(off.Paragraphs)
	onParas, _ := json.Marshal(on.Paragraphs)
	if string(offParas) != string(onParas) {
		t.Errorf("CRITICAL: paragraphs[] verdicts diverged with --interpret (verdict-gate VIOLATED):\noff=%s\non =%s", offParas, onParas)
	}
	if len(off.Questions) != 0 {
		t.Errorf("questions[] must be empty without --interpret, got %d: %+v", len(off.Questions), off.Questions)
	}
	if len(on.Questions) != wantQuestions {
		t.Errorf("questions[] with --interpret = %d, want %d: %+v", len(on.Questions), wantQuestions, on.Questions)
	}
	// Guard the shape against vacuity: the baseline defect count must match what the
	// fixture is meant to exercise (e.g. the defective-baseline shape must really be
	// defective, else "verdicts byte-identical even when defective" proves nothing).
	if len(off.Defects) != wantBaselineDefects {
		t.Errorf("baseline defect count = %d, want %d (fixture shape not as intended): %+v",
			len(off.Defects), wantBaselineDefects, off.Defects)
	}
}

// TestInterpretReadOnlyAcrossShapes widens the end-to-end read-only / 0-FP proof
// past the single ssh spec to three shapes: the firing ssh near-miss (1 question),
// a genuinely-defective baseline (verdict gate skips it → 0 questions), and a clean
// non-firing doc (no opposing partner → 0 questions). On EVERY shape --interpret
// must leave defects[], paragraphs[] verdicts, and the exit code byte-identical.
func TestInterpretReadOnlyAcrossShapes(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the interpret prober needs the live solver")
	}
	t.Run("ssh_near_miss_fires", func(t *testing.T) {
		// ssh is clean at baseline (0 defects), 1 question with --interpret.
		assertInterpretReadOnly(t, sshParitySpec, sshParityStubs, 1, 0)
	})
	t.Run("defective_baseline_no_fire", func(t *testing.T) {
		// Genuinely contradictory at baseline (1 defect); verdict gate → 0 questions.
		assertInterpretReadOnly(t, defectiveSpec, defectiveStubs, 0, 1)
	})
	t.Run("clean_non_firing", func(t *testing.T) {
		// Clean baseline (0 defects), no opposing partner → 0 questions.
		assertInterpretReadOnly(t, cleanNonFiringSpec, cleanNonFiringStubs, 0, 0)
	})
}

// TestThreeWayParityQuestions extends the questions[] parity to the FULL triangle:
// CLI == HTTP == MCP under --interpret on the ssh spec. assertThreeWayParity runs
// the pairwise oracle (which now includes the questions arm) on every edge, so a
// single MCP divergence on the question channel fails NAMING the field.
func TestThreeWayParityQuestions(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the interpret prober needs the live solver")
	}
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(specPath, []byte(sshParitySpec), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, specPath, []byte(sshParitySpec), stubDir, sshParityStubs)

	opts := map[string]json.RawMessage{"interpret": json.RawMessage("true")}

	cliEnv, _ := runCLICheckJSON(t, specPath, stubDir, "--interpret=on")
	ts := newTestServer(t, stubDir)
	srvEnv, status := postCheckEnvelopeDirect(t, ts, sshParitySpec, specPath, opts)
	if status != 200 {
		t.Fatalf("HTTP status = %d, want 200", status)
	}
	mcpEnv := runMCPCheckEnvelope(t, sshParitySpec, specPath, stubDir, opts)

	assertThreeWayParity(t, cliEnv, srvEnv, mcpEnv)

	// Guard against a vacuous all-empty pass: MCP must actually carry the question.
	if len(mcpEnv.Questions) != 1 {
		t.Fatalf("expected one only-if question on the MCP transport, got %d: %+v", len(mcpEnv.Questions), mcpEnv.Questions)
	}
	if mcpEnv.Questions[0].Class != "only_if" {
		t.Errorf("MCP question class = %q, want only_if", mcpEnv.Questions[0].Class)
	}
}
