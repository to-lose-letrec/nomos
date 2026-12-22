package main

import (
	"bytes"
	"encoding/json"
	"sort"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/solve"
)

// cwlEnvelope is the slice of the JSON report this test asserts on:
// each defect's kind, confidence tier, and source span start-lines.
type cwlEnvelope struct {
	Defects []struct {
		Kind        string `json:"kind"`
		Confidence  string `json:"confidence"`
		SourceSpans []struct {
			StartLine int `json:"start_line"`
		} `json:"source_spans"`
	} `json:"defects"`
}

// TestConfidentWrongLiftIsHighConfidenceFalsePositive locks in a documented
// boundary of the confidence model: a HIGH-confidence defect can still be
// WRONG.
//
// testdata/confident-wrong-lift.md is actually internally CONSISTENT. It says
// "When a token is VALID, the gateway shall forward the request" and "When a
// token is EXPIRED, the gateway shall reject the request" — two obligations
// gated on DIFFERENT, mutually-exclusive token states. No real contradiction
// exists.
//
// The emitted contradiction is therefore a DELIBERATE FALSE POSITIVE. It
// arises because the lift collapses both distinct antecedents ("valid" and
// "expired") onto the single canonical condition token_state == present, then
// emits an obligation and a prohibition on the same action under that one
// shared antecedent — which z3 correctly finds jointly unsatisfiable. The
// defect is sound w.r.t. the LIFTED DSL but unsound w.r.t. the SPEC.
//
// Confidence cannot and structurally does NOT flag this. The confidence model
// grades lift AGREEMENT and STABILITY (do repeated/ resampled lifts of the
// same paragraph produce the same constraints?), not lift CORRECTNESS (does
// the lift faithfully capture the spec's meaning?). The stub lifts here are
// deterministic, so every sample and every resample round is identical →
// survival 1.0 → the highest tier ("high"). A model that only measures
// self-agreement has no signal that the agreed-upon lift is wrong.
//
// This test pins that boundary so it cannot regress silently: it asserts the
// false positive is emitted at HIGH confidence under both a single-pass run
// and a resample run, proving neither the agreement gate nor the stability
// resampler catches it. See docs/confidence.md for the
// design rationale (confidence is calibrated to lift agreement, with lift
// correctness an explicitly out-of-scope, fidelity-layer concern).
func TestConfidentWrongLiftIsHighConfidenceFalsePositive(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the contradiction check requires the full solver")
	}

	// Test binaries run with cwd = the package dir (cmd/nomos), so testdata
	// under the repo root is reached via ../../ — matching the sibling
	// pipeline tests in main_test.go and ood_test.go.
	const specPath = "../../testdata/confident-wrong-lift.md"
	const stubDir = "../../testdata/confident-wrong-lift.stub-lifts"

	// assertSingleHighContradiction parses the JSON envelope and asserts there
	// is EXACTLY ONE defect, that it is a high-confidence contradiction, and
	// that its source spans start on lines {3, 5} (the two gated paragraphs).
	assertSingleHighContradiction := func(t *testing.T, out []byte) {
		t.Helper()
		var env cwlEnvelope
		if err := json.Unmarshal(out, &env); err != nil {
			t.Fatalf("stdout not valid JSON: %v\noutput: %s", err, out)
		}
		if len(env.Defects) != 1 {
			t.Fatalf("expected exactly one defect, got %d\noutput: %s", len(env.Defects), out)
		}
		d := env.Defects[0]
		if d.Kind != "contradiction" {
			t.Errorf("kind = %q, want \"contradiction\"", d.Kind)
		}
		if d.Confidence != "high" {
			t.Errorf("confidence = %q, want \"high\" (the false positive is graded high, not flagged)", d.Confidence)
		}
		lines := make([]int, 0, len(d.SourceSpans))
		for _, s := range d.SourceSpans {
			lines = append(lines, s.StartLine)
		}
		sort.Ints(lines)
		if len(lines) != 2 || lines[0] != 3 || lines[1] != 5 {
			t.Errorf("source span start_lines = %v, want [3 5]", lines)
		}
	}

	// Invocation 1: single-pass run. Deterministic stub lift → the collapsed
	// antecedent produces one high-confidence contradiction on lines 3 and 5.
	t.Run("single_pass", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := run([]string{
			"check", "--format=json",
			"--stub-dir=" + stubDir,
			"--lift-samples=1",
			specPath,
		}, &stdout, &stderr)
		if code != exitDefects {
			t.Fatalf("exit = %d, want %d (defects)\nstdout: %s\nstderr: %s", code, exitDefects, stdout.String(), stderr.String())
		}
		assertSingleHighContradiction(t, stdout.Bytes())
	})

	// Invocation 2: resample run. --resample-rounds forces a fresh lift
	// (cache-bypass), so we point at an isolated cache dir. Because the stub
	// samples are identical on every round, every resampled document variant is
	// identical → the contradiction survives every round → survival 1.0 → high.
	// The stability signal therefore does NOT catch the false positive either.
	t.Run("resample_does_not_catch_it", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := run([]string{
			"check", "--format=json",
			"--stub-dir=" + stubDir,
			"--lift-samples=1",
			"--resample-rounds=8",
			"--cache-dir=" + t.TempDir(),
			specPath,
		}, &stdout, &stderr)
		if code != exitDefects {
			t.Fatalf("exit = %d, want %d (defects)\nstdout: %s\nstderr: %s", code, exitDefects, stdout.String(), stderr.String())
		}
		assertSingleHighContradiction(t, stdout.Bytes())
	})
}
