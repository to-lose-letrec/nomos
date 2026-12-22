package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fidelityReport mirrors the snake_case JSON view emitted by
// `nomos lift-fidelity --format=json` (see fidelityJSON in fidelity.go). Tests
// unmarshal stdout into this so assertions are structural rather than scraping
// formatted text.
type fidelityReport struct {
	StrictPrecision float64 `json:"strict_precision"`
	StrictRecall    float64 `json:"strict_recall"`
	ExactMatches    int     `json:"exact_matches"`
	PredTotal       int     `json:"pred_total"`
	GoldTotal       int     `json:"gold_total"`
	FalsePositives  int     `json:"false_positives"`
	FalseNegatives  int     `json:"false_negatives"`
	FieldMatchRates struct {
		Action struct {
			Match int `json:"match"`
			Total int `json:"total"`
		} `json:"action"`
	} `json:"field_match_rates"`
}

const (
	tcSpec     = "../../testdata/ood-traffic-control.md"
	tcStubLift = "../../testdata/ood-traffic-control.stub-lifts"
)

// TestLiftFidelityGoldEqualsPredScoresPerfect drives the subcommand with the
// SAME directory as both gold and pred over the in-scope spec. Every paragraph
// hash carries one constraint that is trivially exact against itself, so the
// run must report zero false positives, zero false negatives, and strict
// precision/recall of 1.0 over all 11 constraints.
func TestLiftFidelityGoldEqualsPredScoresPerfect(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"lift-fidelity",
		"--gold-dir=" + tcStubLift,
		"--pred-dir=" + tcStubLift,
		"--format=json",
		tcSpec,
	}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, want %d\nstdout: %s\nstderr: %s", code, exitOK, stdout.String(), stderr.String())
	}

	var got fidelityReport
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("stdout not valid JSON: %v\noutput: %s", err, stdout.String())
	}

	if got.FalsePositives != 0 {
		t.Errorf("false_positives = %d, want 0", got.FalsePositives)
	}
	if got.FalseNegatives != 0 {
		t.Errorf("false_negatives = %d, want 0", got.FalseNegatives)
	}
	if got.StrictPrecision != 1.0 {
		t.Errorf("strict_precision = %v, want 1.0", got.StrictPrecision)
	}
	if got.StrictRecall != 1.0 {
		t.Errorf("strict_recall = %v, want 1.0", got.StrictRecall)
	}
	// The headline counts must agree: every gold/pred constraint is an exact
	// match, and gold==pred total.
	if got.ExactMatches != got.GoldTotal || got.ExactMatches != got.PredTotal {
		t.Errorf("exact=%d gold=%d pred=%d; want all equal", got.ExactMatches, got.GoldTotal, got.PredTotal)
	}
	if got.GoldTotal == 0 {
		t.Errorf("gold_total = 0; expected the in-scope spec to carry constraints")
	}
}

// TestLiftFidelityTextReportShowsPerfectScore exercises the default text
// renderer on the same gold==pred input and asserts the human-readable block
// reports a perfect score (1.000 precision/recall, 0 FP, 0 FN). This guards the
// text formatting path that emitFidelityText owns, complementing the JSON case.
func TestLiftFidelityTextReportShowsPerfectScore(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"lift-fidelity",
		"--gold-dir=" + tcStubLift,
		"--pred-dir=" + tcStubLift,
		tcSpec, // default --format=text
	}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, want %d\nstdout: %s\nstderr: %s", code, exitOK, stdout.String(), stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "strict precision : 1.000") {
		t.Errorf("expected perfect strict precision in text report, got:\n%s", out)
	}
	if !strings.Contains(out, "strict recall    : 1.000") {
		t.Errorf("expected perfect strict recall in text report, got:\n%s", out)
	}
	if !strings.Contains(out, "false positives  : 0") {
		t.Errorf("expected zero false positives in text report, got:\n%s", out)
	}
	if !strings.Contains(out, "false negatives  : 0") {
		t.Errorf("expected zero false negatives in text report, got:\n%s", out)
	}
}

// TestLiftFidelityActionDivergenceIsNotPerfect copies the gold stub-lifts into
// a temp dir, then mutates ONE stub's action string to a genuinely different
// verb phrase (not a casing/article near-miss). The mutated constraint still
// shares Kind+Actor with its gold partner, so it aligns and is scored — but its
// canonical key no longer matches gold, so it drops out of the exact-match set.
// The report must therefore show a less-than-perfect score with an action-field
// mismatch over the aligned pairs.
func TestLiftFidelityActionDivergenceIsNotPerfect(t *testing.T) {
	predDir := t.TempDir()
	copyStubLifts(t, tcStubLift, predDir)

	// Mutate the "open barrier" obligation (line 15 stub) so its action becomes
	// a different phrase. "raise gate" does not normalize-equal "open barrier",
	// so this is a real field error, not a near-miss.
	mutateStubAction(t, predDir,
		"bb102e805ce0808d0eafe80d9acc089fe002e87a81cec4e7dc1973560c300a9c.json",
		"open barrier", "raise gate")

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"lift-fidelity",
		"--gold-dir=" + tcStubLift,
		"--pred-dir=" + predDir,
		"--format=json",
		tcSpec,
	}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, want %d\nstdout: %s\nstderr: %s", code, exitOK, stdout.String(), stderr.String())
	}

	var got fidelityReport
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("stdout not valid JSON: %v\noutput: %s", err, stdout.String())
	}

	// The divergence must register: gold-vs-altered is NOT a perfect score.
	if got.StrictPrecision >= 1.0 {
		t.Errorf("strict_precision = %v; expected < 1.0 after an action divergence", got.StrictPrecision)
	}
	if got.StrictRecall >= 1.0 {
		t.Errorf("strict_recall = %v; expected < 1.0 after an action divergence", got.StrictRecall)
	}
	// The mutated constraint still aligns on Kind+Actor, so the action field is
	// scored: exactly one of the aligned pairs must mismatch on action.
	if got.FieldMatchRates.Action.Total == 0 {
		t.Fatalf("action field had no aligned pairs; cannot observe the divergence: %+v", got)
	}
	mismatches := got.FieldMatchRates.Action.Total - got.FieldMatchRates.Action.Match
	if mismatches != 1 {
		t.Errorf("action field mismatches = %d (match=%d total=%d), want exactly 1",
			mismatches, got.FieldMatchRates.Action.Match, got.FieldMatchRates.Action.Total)
	}
	// One constraint's key changed; the other 10 still match exactly.
	if got.ExactMatches != got.GoldTotal-1 {
		t.Errorf("exact_matches = %d, want gold_total-1 = %d", got.ExactMatches, got.GoldTotal-1)
	}
}

// TestLiftFidelityMissingGoldDirIsUsageError omits --gold-dir; the subcommand
// must exit with the usage code and name the missing flag on stderr.
func TestLiftFidelityMissingGoldDirIsUsageError(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"lift-fidelity",
		"--pred-dir=" + tcStubLift,
		tcSpec,
	}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d (usage)\nstderr: %s", code, exitUsage, stderr.String())
	}
	if !strings.Contains(stderr.String(), "--gold-dir") {
		t.Errorf("expected stderr to name the missing --gold-dir flag, got: %q", stderr.String())
	}
}

// TestLiftFidelityMissingPredDirIsUsageError omits --pred-dir; same contract as
// the gold-dir case.
func TestLiftFidelityMissingPredDirIsUsageError(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"lift-fidelity",
		"--gold-dir=" + tcStubLift,
		tcSpec,
	}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d (usage)\nstderr: %s", code, exitUsage, stderr.String())
	}
	if !strings.Contains(stderr.String(), "--pred-dir") {
		t.Errorf("expected stderr to name the missing --pred-dir flag, got: %q", stderr.String())
	}
}

// TestLiftFidelityMissingSpecPathIsUsageError supplies both dirs but no spec
// positional; the subcommand must reject it as a usage error naming the spec
// requirement.
func TestLiftFidelityMissingSpecPathIsUsageError(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"lift-fidelity",
		"--gold-dir=" + tcStubLift,
		"--pred-dir=" + tcStubLift,
	}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d (usage)\nstderr: %s", code, exitUsage, stderr.String())
	}
	if !strings.Contains(stderr.String(), "spec") {
		t.Errorf("expected stderr to name the missing spec path, got: %q", stderr.String())
	}
}

// copyStubLifts copies every *.json file from src into dst verbatim, giving a
// writable mirror of the gold stub-lifts that a test can mutate without
// touching the shared testdata fixtures.
func copyStubLifts(t *testing.T, src, dst string) {
	t.Helper()
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatalf("read stub-lift dir %s: %v", src, err)
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		bs, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatalf("read stub %s: %v", e.Name(), err)
		}
		if err := os.WriteFile(filepath.Join(dst, e.Name()), bs, 0o644); err != nil {
			t.Fatalf("write stub %s: %v", e.Name(), err)
		}
	}
}

// mutateStubAction rewrites the named stub file's single-constraint action from
// oldAction to newAction by round-tripping through a generic JSON map, so the
// edit does not depend on the exact dsl.Paragraph field set. It fails the test
// if oldAction is not the action actually present (so the fixture drifting out
// from under the test is loud, not silent).
func mutateStubAction(t *testing.T, dir, name, oldAction, newAction string) {
	t.Helper()
	path := filepath.Join(dir, name)
	bs, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read stub to mutate %s: %v", path, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(bs, &doc); err != nil {
		t.Fatalf("unmarshal stub %s: %v", path, err)
	}
	cons, ok := doc["constraints"].([]any)
	if !ok || len(cons) == 0 {
		t.Fatalf("stub %s has no constraints to mutate", name)
	}
	c0, ok := cons[0].(map[string]any)
	if !ok {
		t.Fatalf("stub %s constraint[0] is not an object", name)
	}
	if c0["action"] != oldAction {
		t.Fatalf("stub %s action = %v, expected %q; fixture drifted", name, c0["action"], oldAction)
	}
	c0["action"] = newAction
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("re-marshal mutated stub %s: %v", name, err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatalf("write mutated stub %s: %v", name, err)
	}
}
