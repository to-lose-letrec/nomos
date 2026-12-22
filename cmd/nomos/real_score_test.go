package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These tests cover the `nomos real-score` CLI surface (runRealScore in
// real_score.go and its dispatch in main.go's run), mirroring the
// run([]string{...})-driven pattern of the sibling corpus_test.go and
// fidelity_test.go. They exercise the documented exit-code contract from
// real_score.go's doc comment:
//
//	exit 2 (usage)   — missing/invalid flag (here: --out-dir omitted)
//	exit 3 (error)   — a realscore.Score load failure (a gold with no output)
//	exit 1 (defects) — a precision-arm false positive (cried wolf on clean prose)
//	exit 0 (ok)      — no precision-arm false positive (a clean external check)
//
// Inputs are hand-written synthetic <fixture>.json (the report.JSONEnvelope
// shape `nomos check --format=json` emits) and <fixture>.expected.json gold in
// temp dirs — no network, no LLM — consistent with how the sibling CLI tests
// and internal/realscore/realscore_test.go construct inputs.

// rsGoldPrecisionEmpty is a precision-arm gold: empty defects, so any predicted
// defect in the matching output is a false positive. Mirrors the precision
// fixtures (gold defects empty by construction) the scorer reads.
const rsGoldPrecisionEmpty = `{
  "source": "synthetic precision fixture",
  "provenance": "precision",
  "dsl_expressible": "n/a (precision check)",
  "verification": "synthetic; clean prose, any defect is a candidate FP.",
  "defects": []
}`

// rsEnvelopeNoDefects is a synthetic `nomos check --format=json` envelope with
// no defects (a clean run). On a precision-arm gold this scores zero FPs.
const rsEnvelopeNoDefects = `{"schema_version": "v0", "generated_at": "2026-05-31T00:00:00Z", "defects": []}`

// rsEnvelopeOneDefect is the same envelope carrying one contradiction over
// lines 7 and 9. On a precision-arm gold (empty defects) this is one false
// positive — the one "nomos is wrong" signal that gates exitDefects.
const rsEnvelopeOneDefect = `{"schema_version": "v0", "generated_at": "2026-05-31T00:00:00Z", "defects": [` +
	`{"kind": "contradiction", "source_spans": [` +
	`{"file": "precision-a.md", "start_line": 7, "end_line": 7}, ` +
	`{"file": "precision-a.md", "start_line": 9, "end_line": 9}]}]}`

// rsWrite writes content to dir/name, failing the test on any I/O error.
func rsWrite(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// TestRealScoreMissingOutDirIsUsageError omits the required --out-dir; the
// subcommand must exit with the usage code (2) and name the missing flag on
// stderr. Drives through run(...) so the main.go dispatch is exercised too.
func TestRealScoreMissingOutDirIsUsageError(t *testing.T) {
	goldDir := t.TempDir()
	var stdout, stderr bytes.Buffer
	code := run([]string{"real-score", "--gold-dir=" + goldDir}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("real-score without --out-dir exit = %d, want %d (usage)\nstderr: %s", code, exitUsage, stderr.String())
	}
	if !strings.Contains(stderr.String(), "--out-dir is required") {
		t.Errorf("expected stderr to name the required --out-dir flag, got: %q", stderr.String())
	}
}

// TestRealScoreLoadFailureIsError points --gold-dir at a gold with no matching
// <fixture>.json in --out-dir. realscore.Score treats a gold without its output
// as a hard load failure, which runRealScore maps to exit 3 (error).
func TestRealScoreLoadFailureIsError(t *testing.T) {
	goldDir := t.TempDir()
	outDir := t.TempDir()
	// A gold exists but its output is missing from out-dir ⇒ Score errors.
	rsWrite(t, goldDir, "precision-a.expected.json", rsGoldPrecisionEmpty)

	var stdout, stderr bytes.Buffer
	code := run([]string{"real-score", "--gold-dir=" + goldDir, "--out-dir=" + outDir}, &stdout, &stderr)
	if code != exitError {
		t.Fatalf("real-score with a missing output exit = %d, want %d (error)\nstderr: %s", code, exitError, stderr.String())
	}
	if !strings.Contains(stderr.String(), "real-score") {
		t.Errorf("expected stderr to carry the real-score error prefix, got: %q", stderr.String())
	}
}

// TestRealScorePrecisionFPExitsDefects scores a precision-arm gold (empty
// defects) against an output that predicts a defect: exactly one precision-arm
// false positive, which gates exit 1 (defects) — the same convention as a
// `nomos check` that found a defect.
func TestRealScorePrecisionFPExitsDefects(t *testing.T) {
	goldDir := t.TempDir()
	outDir := t.TempDir()
	rsWrite(t, goldDir, "precision-a.expected.json", rsGoldPrecisionEmpty)
	rsWrite(t, outDir, "precision-a.json", rsEnvelopeOneDefect)

	var stdout, stderr bytes.Buffer
	code := run([]string{"real-score", "--gold-dir=" + goldDir, "--out-dir=" + outDir}, &stdout, &stderr)
	if code != exitDefects {
		t.Fatalf("real-score with a precision-arm FP exit = %d, want %d (defects)\nstderr: %s", code, exitDefects, stderr.String())
	}
	// The aggregate report prints to stdout and must name the false positive.
	out := stdout.String()
	if !strings.Contains(out, "precision arm") {
		t.Errorf("stdout missing the precision-arm report section; got:\n%s", out)
	}
	if !strings.Contains(out, "FP precision-a") {
		t.Errorf("stdout missing the named false positive; got:\n%s", out)
	}
}

// TestRealScoreCleanExitsOK scores a precision-arm gold against a clean output
// (no predicted defects): zero false positives, so the external check is clean
// and the subcommand exits 0.
func TestRealScoreCleanExitsOK(t *testing.T) {
	goldDir := t.TempDir()
	outDir := t.TempDir()
	rsWrite(t, goldDir, "precision-a.expected.json", rsGoldPrecisionEmpty)
	rsWrite(t, outDir, "precision-a.json", rsEnvelopeNoDefects)

	var stdout, stderr bytes.Buffer
	code := run([]string{"real-score", "--gold-dir=" + goldDir, "--out-dir=" + outDir}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("real-score with a clean output exit = %d, want %d (ok)\nstderr: %s", code, exitOK, stderr.String())
	}
	// A clean precision arm reports zero false positives.
	out := stdout.String()
	if !strings.Contains(out, "0 false positive(s)") {
		t.Errorf("stdout should report zero false positives on a clean run; got:\n%s", out)
	}
}
