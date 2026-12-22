package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// main_adjudication_test.go is the end-to-end (CLI + stub backend) proof that the
// --action-identity prober surfaces a question carrying the adjudication-time
// shape — sides[].line populated and the confirm option carrying preview.changes —
// AND that turning the prober OFF leaves the envelope BYTE-IDENTICAL (the
// read-only / additive-in-v1 invariant). Gated on solve.Available(): the
// near-miss proof needs the live z3.

// aiNearMissSpec lifts (via stubs below) to an OBLIGATION "pulse the amber signal"
// and a PROHIBITION "blink the amber phase" over the SAME actor under the SAME
// co-satisfiable guard (mode==normal). The actions are different surfaces that
// plausibly name the same act, so unifying them is z3-proven to clash — exactly
// the action-identity near-miss the prober surfaces.
const aiNearMissSpec = "# action-identity near-miss fixture\n\n" +
	"When mode is normal, the controller pulses the amber signal.\n\n" +
	"When mode is normal, the controller must not blink the amber phase.\n"

var aiNearMissStubs = map[string]liftFixture{
	"When mode is normal, the controller pulses the amber signal.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "controller", Action: "pulse the amber signal",
				When: &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "normal"}},
		},
	},
	"When mode is normal, the controller must not blink the amber phase.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindProhibition, Actor: "controller", Action: "blink the amber phase",
				When: &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "normal"}},
		},
	},
}

// TestActionIdentityAdjudicationFieldsPopulated is the headline: with
// --action-identity on, the envelope's action_identity question has each side's
// line populated (the verbatim owning paragraph prose) and its confirm option
// carries a non-empty preview.changes.
func TestActionIdentityAdjudicationFieldsPopulated(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the action-identity prober needs the live solver")
	}
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(specPath, []byte(aiNearMissSpec), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, specPath, []byte(aiNearMissSpec), stubDir, aiNearMissStubs)

	env, _ := runCLICheckJSON(t, specPath, stubDir, "--action-identity")

	// Exactly one action_identity question must fire (guard against a vacuous pass).
	var ai []int
	for i, q := range env.Questions {
		if q.Kind == "action_identity" {
			ai = append(ai, i)
		}
	}
	if len(ai) != 1 {
		t.Fatalf("want exactly one action_identity question with --action-identity, got %d: %+v", len(ai), env.Questions)
	}
	q := env.Questions[ai[0]]

	// sides[].line populated with the verbatim owning paragraph prose.
	if len(q.Sides) != 2 {
		t.Fatalf("action_identity question must have two sides, got %d: %+v", len(q.Sides), q.Sides)
	}
	for i, s := range q.Sides {
		if s.Line == "" {
			t.Errorf("side %d line is empty — the adjudication preview must carry the owning paragraph prose: %+v", i, s)
		}
	}

	// The confirm option carries a non-empty preview.changes.
	var confirm *struct {
		hasPreview bool
		nChanges   int
	}
	for _, o := range q.Options {
		if o.ID != "confirm" {
			if o.Preview != nil {
				t.Errorf("non-confirm option %q must carry no preview, got %+v", o.ID, o.Preview)
			}
			continue
		}
		if o.Preview == nil {
			t.Fatal("confirm option preview is nil — the would-be repair preview must be threaded")
		}
		confirm = &struct {
			hasPreview bool
			nChanges   int
		}{hasPreview: true, nChanges: len(o.Preview.Changes)}
	}
	if confirm == nil || !confirm.hasPreview {
		t.Fatal("no confirm option with a preview was rendered")
	}
	if confirm.nChanges == 0 {
		t.Error("confirm preview.changes is empty — the verified would-be repair menu must populate it")
	}
}

// TestActionIdentityOffByteIdenticalToOn is the read-only / additive-in-v1 proof:
// the SAME spec checked WITHOUT --action-identity is BYTE-IDENTICAL to the run
// WITH it on every channel EXCEPT questions[] — defects[], paragraphs[],
// diagnostics, coverage_loss, and the exit code all match. The prober is opt-in
// and never perturbs the proven result.
func TestActionIdentityOffByteIdenticalToOn(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the action-identity prober needs the live solver")
	}
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(specPath, []byte(aiNearMissSpec), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, specPath, []byte(aiNearMissSpec), stubDir, aiNearMissStubs)

	off, offCode := runCLICheckJSON(t, specPath, stubDir, "--action-identity=false")
	// The CI gate makes open questions block by default,
	// so the read-only/additive proof is checked with the gate OFF
	// (--fail-on-questions=false): the prober still never perturbs defects[],
	// paragraphs[], diagnostics, coverage_loss, OR the exit code. The default-on
	// gate (exit 5 on an open question) is covered by TestFailOnQuestionsGate.
	on, onCode := runCLICheckJSON(t, specPath, stubDir, "--action-identity", "--fail-on-questions=false")

	if offCode != onCode {
		t.Errorf("exit code changed with --action-identity (gate off): off=%d on=%d (the question channel must not affect exit codes when not gating)", offCode, onCode)
	}

	// defects[] BYTE-IDENTICAL.
	offDefects, _ := json.Marshal(off.Defects)
	onDefects, _ := json.Marshal(on.Defects)
	if string(offDefects) != string(onDefects) {
		t.Errorf("defects[] diverged with --action-identity (0-FP/read-only VIOLATED):\noff=%s\non =%s", offDefects, onDefects)
	}

	// paragraphs[] BYTE-IDENTICAL.
	offParas, _ := json.Marshal(off.Paragraphs)
	onParas, _ := json.Marshal(on.Paragraphs)
	if string(offParas) != string(onParas) {
		t.Errorf("paragraphs[] verdicts diverged with --action-identity (verdict-gate VIOLATED):\noff=%s\non =%s", offParas, onParas)
	}

	// diagnostics + coverage_loss BYTE-IDENTICAL.
	offDiag, _ := json.Marshal(off.Diagnostics)
	onDiag, _ := json.Marshal(on.Diagnostics)
	if string(offDiag) != string(onDiag) {
		t.Errorf("diagnostics[] diverged with --action-identity:\noff=%s\non =%s", offDiag, onDiag)
	}
	if off.CoverageLoss != on.CoverageLoss {
		t.Errorf("coverage_loss diverged with --action-identity: off=%+v on=%+v", off.CoverageLoss, on.CoverageLoss)
	}

	// The ONLY difference: questions[] is empty without, populated with.
	if len(off.Questions) != 0 {
		t.Errorf("questions[] must be empty without --action-identity, got %d: %+v", len(off.Questions), off.Questions)
	}
	if len(on.Questions) != 1 {
		t.Errorf("questions[] must carry the action-identity question with --action-identity, got %d: %+v", len(on.Questions), on.Questions)
	}
}

// TestFailOnQuestionsGate is the CI-gate proof: on the
// SAME action-identity near-miss spec, the default-on gate blocks the build with
// exit 5 when the question is open, a "distinguish" answer clears it back to exit
// 0, and a "confirm" answer materializes the re-proven contradiction as a real
// defect that fails with exit 1. The answers file is keyed by the stable q_<hash>
// id the envelope emits — read from a first probe run and written verbatim.
func TestFailOnQuestionsGate(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the action-identity gate needs the live solver")
	}
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(specPath, []byte(aiNearMissSpec), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, specPath, []byte(aiNearMissSpec), stubDir, aiNearMissStubs)

	// Probe once (gate off) to read the stable question id the answers file keys on.
	probe, _ := runCLICheckJSON(t, specPath, stubDir, "--action-identity", "--fail-on-questions=false")
	var qID string
	for _, q := range probe.Questions {
		if q.Kind == "action_identity" {
			qID = q.ID
			break
		}
	}
	if qID == "" {
		t.Fatalf("no action_identity question id surfaced to key the answers file: %+v", probe.Questions)
	}

	// 1. Default-on gate, no answers → the open question blocks with exit 5.
	if _, code := runCLICheckJSON(t, specPath, stubDir, "--action-identity"); code != exitQuestions {
		t.Errorf("default-on gate with an open question: exit=%d, want %d (exitQuestions)", code, exitQuestions)
	}

	// 2. distinguish clears the question → clean exit 0, no defect materialized.
	distinguishPath := filepath.Join(dir, "distinguish.json")
	writeAnswers(t, distinguishPath, map[string]string{qID: "distinguish"})
	if env, code := runCLICheckJSON(t, specPath, stubDir, "--action-identity", "--answers="+distinguishPath); code != exitOK {
		t.Errorf("distinguish-all answers: exit=%d, want %d (exitOK)", code, exitOK)
	} else if len(env.Defects) != 0 {
		t.Errorf("distinguish must not materialize a defect, got %d: %+v", len(env.Defects), env.Defects)
	}

	// 3. confirm materializes the re-proven contradiction → exit 1 with a real defect.
	confirmPath := filepath.Join(dir, "confirm.json")
	writeAnswers(t, confirmPath, map[string]string{qID: "confirm"})
	if env, code := runCLICheckJSON(t, specPath, stubDir, "--action-identity", "--answers="+confirmPath); code != exitDefects {
		t.Errorf("confirm answer: exit=%d, want %d (exitDefects)", code, exitDefects)
	} else if len(env.Defects) == 0 {
		t.Error("confirm must materialize a contradiction defect, got none")
	}
}

// writeAnswers marshals decisions to a JSON answers file at path.
func writeAnswers(t *testing.T, path string, decisions map[string]string) {
	t.Helper()
	data, err := json.Marshal(decisions)
	if err != nil {
		t.Fatalf("marshal answers: %v", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write answers file: %v", err)
	}
}
