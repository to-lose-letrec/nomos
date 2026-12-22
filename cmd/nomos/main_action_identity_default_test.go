package main

import (
	"encoding/json"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/solve"
)

// main_action_identity_default_test.go LOCKS the new default-on behavior of the
// --action-identity prober. The flip
// changed the flag's default from false → true. These tests pin the properties
// the flip leans on:
//
//  1. DEFAULT-ON, CLEAN ⇒ exit 0 + byte-identical defects/coverage to off (the
//     measured 0/18 do-no-harm gate, as a standing test).
//  2. READ-ONLY ⇒ defects[]/verdicts identical on-vs-off for clean AND defective
//     specs (the prober never touches defects).
//  3. NEAR-MISS BY DEFAULT ⇒ a genuine near-miss surfaces a question with NO flag
//     and exits 5 under the default-on --fail-on-questions.
//  4. ESCAPE HATCH ⇒ --action-identity=false fully disables it (0 questions on the
//     near-miss).
//  5. --interpret stays default OFF ⇒ no only-if questions by default.
//
// The near-miss z3-dependent cases are gated on solve.Available().

// TestActionIdentityDefaultOnCleanSpecExitsZeroByteIdentical is property (1): the
// 0-harm gate as a standing test. A CLEAN spec checked with NO flags (so the
// now-default action-identity prober runs) exits 0, surfaces 0 questions, and its
// defects[]/paragraphs[]/coverage are BYTE-IDENTICAL to the same spec run with the
// prober explicitly disabled (--action-identity=false). This is the measured
// do-no-harm result locked at the DEFAULT.
func TestActionIdentityDefaultOnCleanSpecExitsZeroByteIdentical(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the end-to-end clean-spec pipeline needs the live solver")
	}
	specPath, stubDir := writeSpecWithStubs(t, cleanSpecContent, cleanStubs)

	// Default run: NO flags. action-identity is now default-on.
	def, defCode := runCLICheckJSON(t, specPath, stubDir)
	// Explicit off run: the prober disabled.
	off, offCode := runCLICheckJSON(t, specPath, stubDir, "--action-identity=false")

	// A clean spec stays exit 0 on the DEFAULT (no question can be raised).
	if defCode != exitOK {
		t.Errorf("clean spec on the default (action-identity default-on): exit=%d, want %d (exitOK)", defCode, exitOK)
	}
	if offCode != exitOK {
		t.Errorf("clean spec with --action-identity=false: exit=%d, want %d (exitOK)", offCode, exitOK)
	}
	if defCode != offCode {
		t.Errorf("clean spec exit code diverged default-on vs off: default=%d off=%d", defCode, offCode)
	}

	// 0 questions on the default — the do-no-harm property the flip leans on.
	if len(def.Questions) != 0 {
		t.Errorf("clean spec on the default must surface 0 questions, got %d: %+v", len(def.Questions), def.Questions)
	}

	// defects[] BYTE-IDENTICAL default-on vs off.
	defDefects, _ := json.Marshal(def.Defects)
	offDefects, _ := json.Marshal(off.Defects)
	if string(defDefects) != string(offDefects) {
		t.Errorf("clean spec defects[] diverged default-on vs off (0-FP/read-only VIOLATED):\ndefault=%s\noff    =%s", defDefects, offDefects)
	}

	// paragraphs[] verdicts BYTE-IDENTICAL.
	defParas, _ := json.Marshal(def.Paragraphs)
	offParas, _ := json.Marshal(off.Paragraphs)
	if string(defParas) != string(offParas) {
		t.Errorf("clean spec paragraphs[] verdicts diverged default-on vs off:\ndefault=%s\noff    =%s", defParas, offParas)
	}

	// coverage_loss BYTE-IDENTICAL.
	if def.CoverageLoss != off.CoverageLoss {
		t.Errorf("clean spec coverage_loss diverged default-on vs off: default=%+v off=%+v", def.CoverageLoss, off.CoverageLoss)
	}
}

// TestActionIdentityReadOnlyDefectsUnchanged is property (2): the prober is
// READ-ONLY — defects[] and paragraphs[] verdicts are byte-identical on-vs-off for
// BOTH a clean spec AND an already-defective spec (the deadline contradiction). The
// prober is a question channel and never adds, removes, or mutates a defect.
func TestActionIdentityReadOnlyDefectsUnchanged(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the end-to-end pipeline needs the live solver")
	}
	cases := []struct {
		name    string
		content string
		stubs   map[string]liftFixture
	}{
		{"clean", cleanSpecContent, cleanStubs},
		{"defective", contradictionSpecContent, contradictionDeadlineStubs},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			specPath, stubDir := writeSpecWithStubs(t, tc.content, tc.stubs)

			// --fail-on-questions=false on BOTH arms so the comparison is over the
			// data channels alone (a near-miss-free spec raises no question anyway,
			// but this keeps the read-only proof independent of the gate).
			on, _ := runCLICheckJSON(t, specPath, stubDir, "--action-identity", "--fail-on-questions=false")
			off, _ := runCLICheckJSON(t, specPath, stubDir, "--action-identity=false", "--fail-on-questions=false")

			onDefects, _ := json.Marshal(on.Defects)
			offDefects, _ := json.Marshal(off.Defects)
			if string(onDefects) != string(offDefects) {
				t.Errorf("%s: defects[] diverged on-vs-off (read-only VIOLATED):\non =%s\noff=%s", tc.name, onDefects, offDefects)
			}

			onParas, _ := json.Marshal(on.Paragraphs)
			offParas, _ := json.Marshal(off.Paragraphs)
			if string(onParas) != string(offParas) {
				t.Errorf("%s: paragraphs[] verdicts diverged on-vs-off:\non =%s\noff=%s", tc.name, onParas, offParas)
			}
		})
	}
}

// TestActionIdentityNearMissSurfacesQuestionByDefault is property (3): a genuine
// action-identity near-miss (the pulse/blink shape: same actor, obligation
// vs prohibition, DIFFERENT head verbs, plausibly-same-act, z3-proven clash)
// surfaces an action_identity question WITHOUT passing --action-identity, and exits
// 5 under the default-on --fail-on-questions gate. This is the intended behavior
// change of the flip: a proven near-miss now blocks the build by default.
func TestActionIdentityNearMissSurfacesQuestionByDefault(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the near-miss proof needs the live solver")
	}
	specPath, stubDir := writeSpecWithStubs(t, aiNearMissSpec, aiNearMissStubs)

	// NO --action-identity flag — it is default-on now.
	env, code := runCLICheckJSON(t, specPath, stubDir)

	if code != exitQuestions {
		t.Errorf("near-miss on the DEFAULT (no flag): exit=%d, want %d (exitQuestions — blocks by default)", code, exitQuestions)
	}

	var ai int
	for _, q := range env.Questions {
		if q.Kind == "action_identity" {
			ai++
		}
	}
	if ai != 1 {
		t.Errorf("near-miss on the DEFAULT must surface exactly one action_identity question, got %d: %+v", ai, env.Questions)
	}

	// Read-only even on the near-miss: an OPEN (unanswered) question never
	// materializes a defect on the default run.
	if len(env.Defects) != 0 {
		t.Errorf("an open near-miss question must NOT materialize a defect on the default run, got %d: %+v", len(env.Defects), env.Defects)
	}
}

// TestActionIdentityEscapeHatchDisablesOnNearMiss is property (4): --action-identity=false
// fully disables the prober even on the genuine near-miss spec — 0 questions, exit 0.
// This is the operator's "restore the old silent path" switch.
func TestActionIdentityEscapeHatchDisablesOnNearMiss(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the near-miss proof needs the live solver")
	}
	specPath, stubDir := writeSpecWithStubs(t, aiNearMissSpec, aiNearMissStubs)

	env, code := runCLICheckJSON(t, specPath, stubDir, "--action-identity=false")

	if code != exitOK {
		t.Errorf("near-miss with --action-identity=false: exit=%d, want %d (exitOK — prober disabled)", code, exitOK)
	}
	if len(env.Questions) != 0 {
		t.Errorf("--action-identity=false must surface 0 questions even on the near-miss spec, got %d: %+v", len(env.Questions), env.Questions)
	}
	if len(env.Defects) != 0 {
		t.Errorf("--action-identity=false must materialize no defect on the near-miss spec, got %d: %+v", len(env.Defects), env.Defects)
	}
}

// TestInterpretStaysDefaultOff is property (5): the --interpret channel is UNCHANGED
// by this flip — it stays default OFF. An ssh-shaped only-if spec checked with NO
// flags surfaces 0 interpret_only_if questions (the action-identity default-on flip
// did not touch the interpret default), so the spec exits 0 by default.
func TestInterpretStaysDefaultOff(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the interpret prober needs the live solver when on")
	}
	specPath, stubDir := writeSpecWithStubs(t, sshParitySpec, sshParityStubs)

	// NO flags: interpret must stay off, and the ssh spec carries no action-identity
	// near-miss (same head verb "respond" on both sides), so the default run is clean.
	env, code := runCLICheckJSON(t, specPath, stubDir)

	for _, q := range env.Questions {
		if q.Kind == "interpret_only_if" {
			t.Errorf("--interpret must stay default-off: an interpret_only_if question surfaced with no flag: %+v", q)
		}
	}
	if len(env.Questions) != 0 {
		t.Errorf("ssh-shaped spec on the default must surface 0 questions (interpret off, no action-identity near-miss), got %d: %+v", len(env.Questions), env.Questions)
	}
	if code != exitOK {
		t.Errorf("ssh-shaped spec on the default: exit=%d, want %d (exitOK)", code, exitOK)
	}
}
