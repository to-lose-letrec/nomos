package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/parse"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// TestRunCleanSpecExits0 runs the pipeline end-to-end on a known-clean
// fixture and verifies exit 0 with an empty report. Skips when z3 is not
// on PATH because the contradiction check otherwise degrades to gaps-only
// and the assertion would be on a partial pipeline.
func TestRunCleanSpecExits0(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	cacheDir := t.TempDir()
	stubDir := t.TempDir()
	specPath := "../../testdata/clean-01.md"
	seedStubsForFile(t, specPath, stubDir, cleanStubs)

	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--format=text", "--cache-dir=" + cacheDir, "--stub-dir=" + stubDir, specPath}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, want %d\nstdout: %s\nstderr: %s", code, exitOK, stdout.String(), stderr.String())
	}
	// A clean run prints NO defect blocks but DOES print the honesty
	// summary line ("sound: N paragraph(s) checked"). The exit code (exitOK
	// above) remains the load-bearing clean signal; the summary is the
	// human-readable confirmation that every paragraph was checked.
	out := stdout.String()
	if !strings.Contains(out, "consistent as lifted") {
		t.Errorf("clean spec: text report should carry the honesty summary, got %q", out)
	}
	if strings.Contains(out, "[CONTRADICTION]") || strings.Contains(out, "[GAP]") {
		t.Errorf("clean spec: text report must not carry a defect block, got %q", out)
	}
}

// TestRunContradictionDeadlineExits1 runs the pipeline on the seeded
// contradiction-deadline fixture and verifies exit 1 with a contradiction
// report citing both source paragraphs.
func TestRunContradictionDeadlineExits1(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	cacheDir := t.TempDir()
	stubDir := t.TempDir()
	specPath := "../../testdata/contradiction-deadline.md"
	seedStubsForFile(t, specPath, stubDir, contradictionDeadlineStubs)

	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--format=text", "--cache-dir=" + cacheDir, "--stub-dir=" + stubDir, specPath}, &stdout, &stderr)
	if code != exitDefects {
		t.Fatalf("exit = %d, want %d\nstdout: %s\nstderr: %s", code, exitDefects, stdout.String(), stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "CONTRADICTION") {
		t.Errorf("expected CONTRADICTION marker in report, got: %s", out)
	}
	if !strings.Contains(out, "contradiction-deadline.md:3") || !strings.Contains(out, "contradiction-deadline.md:5") {
		t.Errorf("expected file:line citations for both source paragraphs, got: %s", out)
	}
}

// TestRunJSONFormat verifies the --format=json path produces a parseable
// envelope.
func TestRunJSONFormat(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	cacheDir := t.TempDir()
	stubDir := t.TempDir()
	specPath := "../../testdata/contradiction-deadline.md"
	seedStubsForFile(t, specPath, stubDir, contradictionDeadlineStubs)

	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--format=json", "--cache-dir=" + cacheDir, "--stub-dir=" + stubDir, specPath}, &stdout, &stderr)
	if code != exitDefects {
		t.Fatalf("exit = %d, want %d\nstdout: %s\nstderr: %s", code, exitDefects, stdout.String(), stderr.String())
	}
	var env map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("stdout not valid JSON: %v\noutput: %s", err, stdout.String())
	}
	if env["schema_version"] != "v1" {
		t.Errorf("schema_version = %v, want v1", env["schema_version"])
	}
	defects, ok := env["defects"].([]any)
	if !ok || len(defects) == 0 {
		t.Fatalf("expected defects in JSON envelope, got: %v", env)
	}
}

// TestRunDeterminacy runs the pipeline twice on the same fixture and
// verifies byte-identical stdout. Cache must hit perfectly on the second
// run.
func TestRunDeterminacy(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	cacheDir := t.TempDir()
	stubDir := t.TempDir()
	specPath := "../../testdata/contradiction-deadline.md"
	seedStubsForFile(t, specPath, stubDir, contradictionDeadlineStubs)

	// JSON contains a generated_at timestamp; use text format for
	// byte-identical comparison.
	var out1, out2 bytes.Buffer
	_ = run([]string{"check", "--format=text", "--cache-dir=" + cacheDir, "--stub-dir=" + stubDir, specPath}, &out1, &bytes.Buffer{})
	_ = run([]string{"check", "--format=text", "--cache-dir=" + cacheDir, "--stub-dir=" + stubDir, specPath}, &out2, &bytes.Buffer{})
	if out1.String() != out2.String() {
		t.Errorf("output differs between two runs:\nrun 1: %s\nrun 2: %s", out1.String(), out2.String())
	}
}

// TestRunLiftDumpDoesNotAlterStdout is the run()-level E2E proof of the
// --lift-dump stdout-identity guarantee: the same check, run with and without
// --lift-dump, must produce BYTE-identical stdout, and the flagged run must
// leave per-paragraph artifacts in the dump directory. Each run uses its own
// fresh cache dir so both perform a real fresh lift (the dump fires on the
// fresh-lift path, not on a cache hit).
//
// Mutation guard: break the byte-identity (e.g. teach the dump to also write
// to stdout, or perturb the Document on the dump path) and the equality
// assertion fails; suppress the artifact writes and the presence assertion
// fails.
func TestRunLiftDumpDoesNotAlterStdout(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	specPath := "../../testdata/contradiction-deadline.md"

	// Run WITHOUT --lift-dump.
	stubDirOff := t.TempDir()
	seedStubsForFile(t, specPath, stubDirOff, contradictionDeadlineStubs)
	var outOff, errOff bytes.Buffer
	codeOff := run([]string{"check", "--format=text", "--cache-dir=" + t.TempDir(), "--stub-dir=" + stubDirOff, specPath}, &outOff, &errOff)

	// Run WITH --lift-dump pointed at a fresh directory.
	stubDirOn := t.TempDir()
	seedStubsForFile(t, specPath, stubDirOn, contradictionDeadlineStubs)
	dumpDir := t.TempDir()
	var outOn, errOn bytes.Buffer
	codeOn := run([]string{"check", "--format=text", "--cache-dir=" + t.TempDir(), "--stub-dir=" + stubDirOn, "--lift-dump=" + dumpDir, specPath}, &outOn, &errOn)

	if codeOff != codeOn {
		t.Fatalf("exit code differs with --lift-dump: off=%d on=%d", codeOff, codeOn)
	}
	if outOff.String() != outOn.String() {
		t.Errorf("--lift-dump altered stdout (must be byte-identical):\noff=%q\non =%q", outOff.String(), outOn.String())
	}

	// The flagged run must have produced one <hash>.json artifact per lifted
	// paragraph. The fixture has two paragraphs.
	entries, err := filepath.Glob(filepath.Join(dumpDir, "*.json"))
	if err != nil {
		t.Fatalf("glob dump artifacts: %v", err)
	}
	if len(entries) != 2 {
		t.Errorf("expected 2 dump artifacts in %s, got %d: %v", dumpDir, len(entries), entries)
	}
}

// TestRunMutuallyExclusiveAntecedentsExits0 locks in the (A) bug fix.
// Two obligations on the same action with opposing bodies under
// mutually-exclusive numeric antecedents are semantically consistent
// (only one antecedent can hold at a time) and must be reported as
// defect-free. The pre-fix encoding would have reported this as UNSAT.
func TestRunMutuallyExclusiveAntecedentsExits0(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	cacheDir := t.TempDir()
	stubDir := t.TempDir()
	specPath := "../../testdata/clean-06-mutually-exclusive-antecedents.md"
	seedStubsForFile(t, specPath, stubDir, mutuallyExclusiveAntecedentsStubs)

	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--format=text", "--cache-dir=" + cacheDir, "--stub-dir=" + stubDir, specPath}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, want %d (should report no defects)\nstdout: %s\nstderr: %s", code, exitOK, stdout.String(), stderr.String())
	}
	// No defect blocks (the report is clean); the honesty summary
	// confirms it as "sound". exitOK above is the load-bearing clean signal.
	if strings.Contains(stdout.String(), "[CONTRADICTION]") {
		t.Errorf("mutually-exclusive antecedents must not contradict, got a defect block: %q", stdout.String())
	}
	if !strings.Contains(stdout.String(), "consistent as lifted") {
		t.Errorf("clean run should carry the honesty summary line, got %q", stdout.String())
	}
}

// TestRunAnthropicBackendNoKeyExits2 verifies the anthropic backend
// rejects a missing API key with a usage-shaped exit code rather than
// silently falling back or crashing inside the lift call.
func TestRunAnthropicBackendNoKeyExits2(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--llm-backend=anthropic", "../../testdata/clean-01.md"}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d (usage)\nstdout: %s\nstderr: %s", code, exitUsage, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "ANTHROPIC_API_KEY") {
		t.Errorf("expected stderr to mention ANTHROPIC_API_KEY, got %q", stderr.String())
	}
}

// TestRunFireworksBackendNoKeyExits2 verifies that the fireworks
// backend rejects a missing API key with a usage exit code rather than
// silently falling back or crashing inside the lift call.
func TestRunFireworksBackendNoKeyExits2(t *testing.T) {
	t.Setenv("FIREWORKS_API_KEY", "")
	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--llm-backend=fireworks", "../../testdata/clean-01.md"}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d (usage)\nstdout: %s\nstderr: %s", code, exitUsage, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "FIREWORKS_API_KEY") {
		t.Errorf("expected stderr to mention FIREWORKS_API_KEY, got %q", stderr.String())
	}
}

// TestRunModelFlagThreadsToFireworksClient verifies that --model is
// honoured for the fireworks backend. We don't make a real API call —
// we just check that the FireworksClient instantiated by
// buildLLMClient carries the model name from the flag.
func TestRunModelFlagThreadsToFireworksClient(t *testing.T) {
	t.Setenv("FIREWORKS_API_KEY", "test-key")
	llm, code := buildLLMClient("fireworks", "", "accounts/x/deployments/abc", 0.7, false, false, false, &bytes.Buffer{})
	if code != 0 {
		t.Fatalf("buildLLMClient returned exit %d", code)
	}
	c, ok := llm.(*lift.FireworksClient)
	if !ok {
		t.Fatalf("expected *lift.FireworksClient, got %T", llm)
	}
	if c.Model != "accounts/x/deployments/abc" {
		t.Errorf("Model = %q, want %q", c.Model, "accounts/x/deployments/abc")
	}
	if c.Temperature != 0.7 {
		t.Errorf("Temperature = %v, want 0.7 (--lift-temperature must thread through)", c.Temperature)
	}
}

// TestRunModelFlagThreadsToAnthropicClient verifies the same for
// anthropic backend.
func TestRunModelFlagThreadsToAnthropicClient(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	llm, code := buildLLMClient("anthropic", "", "claude-opus-5-5", 0, false, false, false, &bytes.Buffer{})
	if code != 0 {
		t.Fatalf("buildLLMClient returned exit %d", code)
	}
	c, ok := llm.(*lift.AnthropicClient)
	if !ok {
		t.Fatalf("expected *lift.AnthropicClient, got %T", llm)
	}
	if c.Model != "claude-opus-5-5" {
		t.Errorf("Model = %q, want %q", c.Model, "claude-opus-5-5")
	}
}

// TestRunUnknownLLMBackendExits2 covers a typo'd backend name.
func TestRunUnknownLLMBackendExits2(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--llm-backend=ollama", "../../testdata/clean-01.md"}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d (usage)", code, exitUsage)
	}
}

// TestRunHighCoverageLossExits4 verifies the new exitCoverageLoss
// path. We use the clean-02.md fixture (5 paragraphs) and seed stubs
// for only 1 of them. The other 4 fire ErrStubMiss → llm_error
// diagnostics → 4 of 5 (80%) > 50% threshold → exit 4.
func TestRunHighCoverageLossExits4(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	cacheDir := t.TempDir()
	stubDir := t.TempDir()
	specPath := "../../testdata/clean-02.md"
	// Seed only ONE of clean-02.md's five paragraphs. The other four
	// will fire llm_error from the stub miss.
	partial := map[string]liftFixture{
		"The system shall require a password of at least 12 characters.": {
			Constraints: []dsl.Constraint{
				{Kind: dsl.KindObligation, Actor: "system", Action: "require_long_password"},
			},
		},
	}
	seedStubsForSomeParagraphs(t, specPath, stubDir, partial)

	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--format=text", "--cache-dir=" + cacheDir, "--stub-dir=" + stubDir, "--lift-samples=1", specPath}, &stdout, &stderr)
	if code != exitCoverageLoss {
		t.Fatalf("exit = %d, want %d (coverage loss)\nstdout: %s\nstderr: %s", code, exitCoverageLoss, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "high coverage loss") {
		t.Errorf("expected 'high coverage loss' substring in stderr, got %q", stderr.String())
	}
}

// TestRunDefectsDominateOverCoverage verifies that when both defects
// AND coverage loss would fire, exit 1 (defects) wins. Two of three
// paragraphs are dropped (>50% coverage loss) AND a contradiction
// fires from the seeded pair.
func TestRunDefectsDominateOverCoverage(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	cacheDir := t.TempDir()
	stubDir := t.TempDir()
	// clean-02.md has 5 paragraphs; seed the two we want as a
	// contradiction (require + reject the same action) and leave the
	// other 3 unseeded (60% drop).
	specPath := "../../testdata/clean-02.md"
	contradictoryStubs := map[string]liftFixture{
		"The system shall require a password of at least 12 characters.": {
			Constraints: []dsl.Constraint{
				{Kind: dsl.KindObligation, Actor: "system", Action: "enforce_pw"},
			},
		},
		"The system shall lock an account after 5 failed login attempts.": {
			Constraints: []dsl.Constraint{
				{Kind: dsl.KindProhibition, Actor: "system", Action: "enforce_pw"},
			},
		},
	}
	seedStubsForSomeParagraphs(t, specPath, stubDir, contradictoryStubs)

	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--format=text", "--cache-dir=" + cacheDir, "--stub-dir=" + stubDir, "--lift-samples=1", specPath}, &stdout, &stderr)
	if code != exitDefects {
		t.Fatalf("exit = %d, want %d (defects dominate over coverage)\nstdout: %s\nstderr: %s", code, exitDefects, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "CONTRADICTION") {
		t.Errorf("expected contradiction defect in stdout, got %q", stdout.String())
	}
}

// TestRunLiftAgreementFlagValidation: strict and majority are accepted;
// anything else exits 2.
func TestRunLiftAgreementFlagValidation(t *testing.T) {
	cases := []struct {
		val      string
		wantCode int
	}{
		{"", exitOK},         // default (empty) accepted
		{"strict", exitOK},   // explicit strict accepted
		{"majority", exitOK}, // explicit majority accepted
		{"loose", exitUsage}, // anything else rejected
	}
	if !solve.Available() {
		t.Skip("z3 not on PATH; running this test requires the full pipeline to reach clean exit on the valid cases")
	}
	for _, c := range cases {
		t.Run(c.val, func(t *testing.T) {
			cacheDir := t.TempDir()
			stubDir := t.TempDir()
			specPath := "../../testdata/clean-01.md"
			seedStubsForFile(t, specPath, stubDir, cleanStubs)
			args := []string{"check", "--cache-dir=" + cacheDir, "--stub-dir=" + stubDir, "--lift-samples=1"}
			if c.val != "" {
				args = append(args, "--lift-agreement="+c.val)
			}
			args = append(args, specPath)
			var stdout, stderr bytes.Buffer
			code := run(args, &stdout, &stderr)
			if code != c.wantCode {
				t.Errorf("val=%q exit=%d want=%d stderr=%s", c.val, code, c.wantCode, stderr.String())
			}
		})
	}
}

// gapStubs lifts testdata/gap-undefined-condition.md to exactly one gap
// defect: paragraph 3 is an obligation gated on the DEFINED state term
// "full" (single signature → undefined negative branch), and paragraph 5
// is the definitional constraint that defines "full". A gap on a defined
// state with ungraded (single-sample) agreement scores as the MEDIUM tier
// — below "high", at-or-above "low".
var gapStubs = map[string]liftFixture{
	"When the cache is full, the system shall evict the least-recently-used entry.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "system", Action: "evict lru entry",
				When: &dsl.Condition{Variable: "cache_state", Op: dsl.OpEq, Value: "full"}},
		},
	},
	"The cache shall be considered full when it holds more than 1024 entries.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "system", Action: "consider full when entries exceed 1024",
				When: &dsl.Condition{Variable: "cache_entries", Op: dsl.OpGt, Value: "1024"}},
		},
	},
}

// TestRunMinConfidenceFiltersMediumGap exercises the --min-confidence
// filter and its effect on the exit code. The seeded fixture yields a
// single MEDIUM-confidence gap defect (ungraded single-sample gap on a
// defined state). With the default threshold (low) it surfaces and the
// run exits 1; with --min-confidence=high it is filtered out, the report
// is clean, and the run exits 0 — recovering a proven-contradictions-only
// gate.
func TestRunMinConfidenceFiltersMediumGap(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	specPath := "../../testdata/gap-undefined-condition.md"

	// Default threshold (low): the medium gap surfaces → exit 1.
	t.Run("default_low_surfaces_gap", func(t *testing.T) {
		cacheDir := t.TempDir()
		stubDir := t.TempDir()
		seedStubsForFile(t, specPath, stubDir, gapStubs)
		var stdout, stderr bytes.Buffer
		code := run([]string{"check", "--format=text", "--cache-dir=" + cacheDir, "--stub-dir=" + stubDir, "--lift-samples=1", specPath}, &stdout, &stderr)
		if code != exitDefects {
			t.Fatalf("exit = %d, want %d (gap surfaced under default low)\nstdout: %s\nstderr: %s", code, exitDefects, stdout.String(), stderr.String())
		}
		if !strings.Contains(stdout.String(), "GAP") {
			t.Errorf("expected GAP marker in report, got: %s", stdout.String())
		}
	})

	// --min-confidence=high: the medium gap is filtered → clean exit 0.
	t.Run("high_filters_gap", func(t *testing.T) {
		cacheDir := t.TempDir()
		stubDir := t.TempDir()
		seedStubsForFile(t, specPath, stubDir, gapStubs)
		var stdout, stderr bytes.Buffer
		code := run([]string{"check", "--format=text", "--cache-dir=" + cacheDir, "--stub-dir=" + stubDir, "--lift-samples=1", "--min-confidence=high", specPath}, &stdout, &stderr)
		if code != exitOK {
			t.Fatalf("exit = %d, want %d (medium gap filtered by --min-confidence=high)\nstdout: %s\nstderr: %s", code, exitOK, stdout.String(), stderr.String())
		}
		if strings.Contains(stdout.String(), "GAP") {
			t.Errorf("expected gap to be filtered out under --min-confidence=high, got: %s", stdout.String())
		}
	})
}

// TestRunInvalidMinConfidenceExits2 covers a typo'd --min-confidence
// value: it must be rejected with a usage exit code.
func TestRunInvalidMinConfidenceExits2(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--min-confidence=highest", "../../testdata/clean-01.md"}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d (usage)\nstderr: %s", code, exitUsage, stderr.String())
	}
	if !strings.Contains(stderr.String(), "min-confidence") {
		t.Errorf("expected stderr to mention min-confidence, got %q", stderr.String())
	}
}

// disagreeingClient returns a DIFFERENT constraint set on each successive
// sample for a given paragraph hash, so the N-sample agreement gate grades
// (plurality + agreement ratio) rather than dropping the paragraph. It is
// keyed nowhere on the chunk hash because each chunk only needs to disagree
// with itself across samples; the per-call counter resets per chunk via the
// callsByHash map so every paragraph in a file disagrees independently.
type disagreeingClient struct {
	mu          sync.Mutex // Lift is called from several goroutines at once
	callsByHash map[string]int
}

func (d *disagreeingClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	_ = vocab
	_ = schema
	d.mu.Lock()
	if d.callsByHash == nil {
		d.callsByHash = map[string]int{}
	}
	n := d.callsByHash[chunk.Hash]
	d.callsByHash[chunk.Hash] = n + 1
	d.mu.Unlock()
	// Alternate the action across samples so the canonical constraint sets
	// differ → ConstraintsAgree is false → the gate grades, not drops.
	action := "respond_fast"
	if n%2 == 1 {
		action = "respond_slow"
	}
	p := dsl.Paragraph{
		Hash: chunk.Hash, SourceFile: chunk.SourceFile,
		StartLine: chunk.StartLine, EndLine: chunk.EndLine, Text: chunk.Text,
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "system", Action: action},
		},
	}
	bs, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return string(bs), nil
}

// TestRunDisagreementDoesNotTripCoverageLoss locks in the
// coverage-accounting invariant: a paragraph whose samples DISAGREE is now
// GRADED (kept with an agreement ratio) rather than dropped, so it must NOT
// contribute a drop diagnostic and must NOT count toward the
// coverage-loss threshold. Every paragraph in the fixture disagrees, yet
// because none drops, exit must be the clean 0 — never exit 4.
func TestRunDisagreementDoesNotTripCoverageLoss(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	cacheDir := t.TempDir()
	specPath := "../../testdata/clean-01.md"
	llm := &disagreeingClient{}

	// Drive the pipeline directly with the disagreeing client (buildLLMClient
	// would otherwise pick the StubClient). lift-samples defaults to 3 here
	// (sampleCount=3) so the agreement gate is active and grades the split.
	defects, mergedDoc, drops, _, _, _, _, _, _, anyErr := processFiles(context.Background(), []string{specPath}, llm, cacheDir, false, 3, "", 0, defaultResampleSeed, true, false, false, false, false, false, false, "", &bytes.Buffer{})
	if anyErr {
		t.Fatalf("unexpected pipeline error on disagreeing-but-graded fixture")
	}
	// No paragraph dropped: the gate graded both → zero drop diagnostics.
	if got := countDistinctDroppedParagraphs(drops); got != 0 {
		t.Fatalf("disagreement must grade, not drop: got %d dropped paragraphs, drops=%+v", got, drops)
	}
	// The graded reps are plain obligations: no contradiction, no gap.
	if len(filterByConfidence(defects, defect.TierLow)) != 0 {
		t.Fatalf("expected no defects from graded obligations, got %+v", defects)
	}
	// Sanity: the document still records both paragraphs (provenance kept).
	if len(mergedDoc.Paragraphs) != 2 {
		t.Fatalf("expected 2 paragraphs retained, got %d", len(mergedDoc.Paragraphs))
	}
}

// canonErrorClient implements both lift.LLMClient and canon.Normalizer.
// Lift returns canned per-paragraph fixtures (no failure). Normalize
// always returns an error — used to test graceful degradation:
// the pipeline must continue past canon failure rather than aborting
// the file with exit 3.
type canonErrorClient struct {
	delegate     lift.LLMClient // delegated for Lift calls
	normalizeErr error
}

func (c *canonErrorClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	return c.delegate.Lift(ctx, chunk, vocab, schema)
}

func (c *canonErrorClient) Normalize(ctx context.Context, phrases []string, schema string) (string, error) {
	return "", c.normalizeErr
}

// TestRunCanonNormalizeErrorDegradesGracefully locks in graceful degradation: a
// canon.Normalize error must NOT abort the file with exit 3. The
// pipeline continues with empty vocab, lift pass produces a Document,
// and the canon error is visible on stderr.
func TestRunCanonNormalizeErrorDegradesGracefully(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	cacheDir := t.TempDir()
	stubDir := t.TempDir()
	// clean-03.md has antecedent-bearing paragraphs ("When the request
	// is a read, ..."), so canon.Build will collect phrases and invoke
	// the Normalizer — which is where canonErrorClient forces a
	// failure. clean-01.md's Ubiquitous-only paragraphs would skip
	// Normalize entirely (empty phrases → no LLM call → no error).
	specPath := "../../testdata/clean-03.md"
	seedStubsForFile(t, specPath, stubDir, cleanStubs)

	// Wrap StubClient with a Normalizer that always errors. StubClient
	// itself doesn't implement Normalizer, so the wrapper effectively
	// promotes it into a Normalizer that always fails.
	llm := &canonErrorClient{
		delegate:     &lift.StubClient{StubDir: stubDir},
		normalizeErr: errCanonFake,
	}

	var stdout, stderr bytes.Buffer
	// Build the LLMClient directly and skip buildLLMClient (which would
	// otherwise pick StubClient by default). We call processFiles
	// indirectly via the same code path runCheck uses — easiest is to
	// invoke run() with a custom flag... actually, simpler: do a direct
	// build of args + tweaked llm.
	// Since runCheck always builds the llm itself, the cleanest path is
	// to verify the graceful-degradation behaviour via processFiles
	// directly with this custom client.
	defects, _, drops, _, _, _, _, _, _, anyErr := processFiles(context.Background(), []string{specPath}, llm, cacheDir, false, 1, "", 0, defaultResampleSeed, true, false, false, false, false, false, false, "", &stderr)
	if anyErr {
		t.Fatalf("expected canon error to be non-fatal; processFiles reported pipeline error\nstderr: %s", stderr.String())
	}
	if !strings.Contains(stderr.String(), "canon: ") {
		t.Errorf("expected stderr to contain 'canon:' explaining the degradation, got %q", stderr.String())
	}
	if !strings.Contains(stderr.String(), "continuing without cross-paragraph vocabulary") {
		t.Errorf("expected explicit degradation message, got %q", stderr.String())
	}
	// clean-01.md is a clean spec — even without vocab, lift should
	// produce no defects.
	if len(defects) != 0 {
		t.Errorf("expected no defects on clean fixture even with canon failure, got %+v", defects)
	}
	// Drops list may be non-empty if canon emitted needs_classification
	// diagnostics before erroring — that's fine; the test just
	// verifies the pipeline didn't abort.
	_ = drops
	_ = stdout
}

// TestRunCanonStubMissBehavesAsToday: StubClient doesn't implement
// canon.Normalizer; existing behaviour preserved (canon never invoked,
// empty vocab, lift proceeds). Regression guard for the no-Normalizer
// path.
func TestRunCanonStubMissBehavesAsToday(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	cacheDir := t.TempDir()
	stubDir := t.TempDir()
	specPath := "../../testdata/clean-01.md"
	seedStubsForFile(t, specPath, stubDir, cleanStubs)

	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--cache-dir=" + cacheDir, "--stub-dir=" + stubDir, "--lift-samples=1", specPath}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("expected clean exit on clean fixture with StubClient, got %d\nstderr: %s", code, stderr.String())
	}
	if strings.Contains(stderr.String(), "canon: ") {
		t.Errorf("did not expect canon-degradation message when StubClient is in use, got %q", stderr.String())
	}
}

var errCanonFake = errors.New("forced canon normalizer failure for test")

var errCensusFake = errors.New("forced census builder failure for test")

// censusErrorClient implements lift.LLMClient (delegated to a stub) and
// canon.CensusBuilder. BuildCensus always errors — used to lock in the
// best-effort degrade: a pass-1 census failure must NOT abort the run; the
// pipeline continues with an empty census and the lift produces a Document
// unchanged (the do-no-harm floor).
type censusErrorClient struct {
	delegate  lift.LLMClient
	censusErr error
}

func (c *censusErrorClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	return c.delegate.Lift(ctx, chunk, vocab, schema)
}

func (c *censusErrorClient) BuildCensus(ctx context.Context, paragraphs []string, schema string) (string, error) {
	return "", c.censusErr
}

// TestRunCensusBuildErrorDegradesGracefully locks in the best-effort
// degrade: a canon.BuildCensus error must NOT abort the file. The pipeline
// continues with an empty census, the lift pass produces a Document, and the
// census error is visible on stderr.
func TestRunCensusBuildErrorDegradesGracefully(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	cacheDir := t.TempDir()
	stubDir := t.TempDir()
	specPath := "../../testdata/clean-01.md"
	seedStubsForFile(t, specPath, stubDir, cleanStubs)

	llm := &censusErrorClient{
		delegate:  &lift.StubClient{StubDir: stubDir},
		censusErr: errCensusFake,
	}

	var stderr bytes.Buffer
	defects, _, _, _, _, _, _, _, _, anyErr := processFiles(context.Background(), []string{specPath}, llm, cacheDir, false, 1, "", 0, defaultResampleSeed, true, false, false, false, false, false, false, "", &stderr)
	if anyErr {
		t.Fatalf("expected census error to be non-fatal; processFiles reported pipeline error\nstderr: %s", stderr.String())
	}
	if !strings.Contains(stderr.String(), "census: ") {
		t.Errorf("expected stderr to explain the census degradation, got %q", stderr.String())
	}
	if !strings.Contains(stderr.String(), "continuing without document-level census") {
		t.Errorf("expected explicit census-degradation message, got %q", stderr.String())
	}
	if len(defects) != 0 {
		t.Errorf("expected no defects on clean fixture even with census failure, got %+v", defects)
	}
}

// TestRunPipelineErrorExits3 exercises the exitError path: a path that
// looks valid (passes the no-paths usage check) but cannot be read
// produces exit 3, distinct from exit 1 (defects) and exit 2 (usage).
func TestRunPipelineErrorExits3(t *testing.T) {
	var stdout, stderr bytes.Buffer
	missing := filepath.Join(t.TempDir(), "this-file-does-not-exist.md")
	code := run([]string{"check", missing}, &stdout, &stderr)
	if code != exitError {
		t.Fatalf("exit = %d, want %d (pipeline error)\nstdout: %s\nstderr: %s", code, exitError, stdout.String(), stderr.String())
	}
}

func TestRunUsageWithoutSubcommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(nil, &stdout, &stderr)
	if code != exitUsage {
		t.Errorf("exit = %d, want %d", code, exitUsage)
	}
}

func TestRunUnknownFormat(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--format=xml", "../../testdata/clean-01.md"}, &stdout, &stderr)
	if code != exitUsage {
		t.Errorf("exit = %d, want %d", code, exitUsage)
	}
}

// resamplingContradictionClient drives the stability resampler. The first
// paragraph (by text) lifts deterministically to an obligation on action
// "respond". The second paragraph alternates across samples between a
// prohibition on the SAME action "respond" (which is jointly UNSAT with the
// first paragraph → a contradiction) and an unrelated obligation (no
// contradiction). With the default 3-sample gate the second paragraph
// retains a mixed sample set, so only SOME resampled document variants
// contain the contradiction → its survival is < 1.0 → a medium/low tier.
//
// Each per-sample paragraph is internally SAT on its own (a lone obligation
// or prohibition), so every sample passes the per-paragraph confidence gate
// and is retained; the contradiction only emerges at the whole-document
// level the resampler assembles.
type resamplingContradictionClient struct {
	mu          sync.Mutex // Lift is called from several goroutines at once
	callsByHash map[string]int
}

func (c *resamplingContradictionClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	_ = vocab
	_ = schema
	c.mu.Lock()
	if c.callsByHash == nil {
		c.callsByHash = map[string]int{}
	}
	n := c.callsByHash[chunk.Hash]
	c.callsByHash[chunk.Hash] = n + 1
	c.mu.Unlock()

	var cons dsl.Constraint
	switch {
	case strings.Contains(chunk.Text, "close idle sessions"):
		// Fixed anchor: always an obligation on "respond".
		cons = dsl.Constraint{Kind: dsl.KindObligation, Actor: "system", Action: "respond"}
	default:
		// Alternating: even samples contradict the anchor (prohibition on
		// the same action); odd samples are unrelated (no contradiction).
		if n%2 == 0 {
			cons = dsl.Constraint{Kind: dsl.KindProhibition, Actor: "system", Action: "respond"}
		} else {
			cons = dsl.Constraint{Kind: dsl.KindObligation, Actor: "system", Action: "log_close"}
		}
	}
	// Stamp a stable constraint ID just like the real lift (<hash>:<index>);
	// lowering keys solver assertions off the ID, so an empty ID would be
	// silently dropped and no contradiction could form.
	cons.ID = chunk.Hash + ":0"
	p := dsl.Paragraph{
		Hash: chunk.Hash, SourceFile: chunk.SourceFile,
		StartLine: chunk.StartLine, EndLine: chunk.EndLine, Text: chunk.Text,
		Constraints: []dsl.Constraint{cons},
	}
	bs, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return string(bs), nil
}

// TestRunResampleGradesContradictionBySurvival exercises --resample-rounds
// (case a): a paragraph whose lift samples disagree (sometimes producing a
// contradiction with a sibling paragraph, sometimes not) yields a defect
// whose survival across resampled variants is < 1.0, so it lands below the
// "high" tier. The default --min-confidence=low surfaces it (exit 1); a
// --min-confidence=high run filters it out (clean exit 0).
func TestRunResampleGradesContradictionBySurvival(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; resample grading needs the solver")
	}
	specPath := "../../testdata/clean-01.md"

	// Drive processFiles directly with the disagreeing client (run/buildLLMClient
	// would pick StubClient). SampleCount=3 so the gate retains a mixed sample
	// set for the second paragraph; resample 20 rounds with the fixed seed.
	t.Run("default_low_surfaces_graded_contradiction", func(t *testing.T) {
		cacheDir := t.TempDir()
		llm := &resamplingContradictionClient{}
		defects, _, _, _, _, _, _, _, _, anyErr := processFiles(context.Background(), []string{specPath}, llm, cacheDir, false, 3, "", 20, defaultResampleSeed, true, false, false, false, false, false, false, "", &bytes.Buffer{})
		if anyErr {
			t.Fatalf("unexpected pipeline error")
		}
		// Exactly one contradiction should surface, graded below high.
		var contras []defect.Defect
		for _, d := range defects {
			if d.Kind == defect.KindContradiction {
				contras = append(contras, d)
			}
		}
		if len(contras) != 1 {
			t.Fatalf("expected exactly one contradiction defect, got %d: %+v", len(contras), defects)
		}
		c := contras[0]
		if c.AgreementRatio >= 1.0 {
			t.Fatalf("expected survival < 1.0 for a sometimes-present contradiction, got %v", c.AgreementRatio)
		}
		if c.Confidence == defect.TierHigh {
			t.Fatalf("expected a sub-high tier for survival %v, got %q", c.AgreementRatio, c.Confidence)
		}
		// Default low threshold keeps it.
		if len(filterByConfidence(defects, defect.TierLow)) == 0 {
			t.Fatalf("default low threshold must surface the graded contradiction")
		}
		// high threshold filters it out.
		if got := filterByConfidence(append([]defect.Defect(nil), defects...), defect.TierHigh); len(got) != 0 {
			t.Fatalf("--min-confidence=high must filter the sub-high contradiction, got %+v", got)
		}
	})
}

// TestRunResampleRoundsNegativeExits2 covers case (b): a negative
// --resample-rounds is a usage error.
func TestRunResampleRoundsNegativeExits2(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--resample-rounds=-1", "../../testdata/clean-01.md"}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d (usage)\nstderr: %s", code, exitUsage, stderr.String())
	}
	if !strings.Contains(stderr.String(), "resample-rounds") {
		t.Errorf("expected stderr to mention resample-rounds, got %q", stderr.String())
	}
}

// TestRunResampleDeterministicFixtureMatchesSinglePass covers case (c): on a
// DETERMINISTIC stub fixture (the OOD traffic-control gold lifts), every lift
// sample is identical, so every resampled variant is identical and each
// defect survives every round (survival == 1.0). The resampled defect set
// must therefore match a rounds=0 single-pass run exactly — same (kind,
// paragraph-hash set) multiset — with contradictions graded high and the gap
// graded medium.
func TestRunResampleDeterministicFixtureMatchesSinglePass(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; deterministic resample comparison needs the solver")
	}
	specPath := "../../testdata/ood-traffic-control.md"
	stubDir := "../../testdata/ood-traffic-control.stub-lifts"

	llm := &lift.StubClient{StubDir: stubDir}

	// Single-pass baseline (rounds=0).
	base, _, _, _, _, _, _, _, _, baseErr := processFiles(context.Background(), []string{specPath}, llm, t.TempDir(), false, 1, "", 0, defaultResampleSeed, true, false, false, false, false, false, false, "", &bytes.Buffer{})
	if baseErr {
		t.Fatalf("single-pass run reported a pipeline error")
	}
	// Resampled run (rounds>0) on the same deterministic fixture.
	resampled, _, _, _, _, _, _, _, _, rsErr := processFiles(context.Background(), []string{specPath}, llm, t.TempDir(), false, 1, "", 5, defaultResampleSeed, true, false, false, false, false, false, false, "", &bytes.Buffer{})
	if rsErr {
		t.Fatalf("resampled run reported a pipeline error")
	}

	if !sameDefectSet(base, resampled) {
		t.Fatalf("resampled defect set differs from single-pass on a deterministic fixture\n single-pass: %s\n resampled:   %s",
			defectMultiset(base), defectMultiset(resampled))
	}

	// Every resampled defect survived every round → full-survival tiers:
	// contradictions high, gap medium.
	for _, d := range resampled {
		if d.AgreementRatio != 1.0 {
			t.Errorf("expected survival 1.0 on deterministic fixture, got %v for %s", d.AgreementRatio, d.Kind)
		}
		switch d.Kind {
		case defect.KindContradiction:
			if d.Confidence != defect.TierHigh {
				t.Errorf("contradiction with full survival want high, got %q", d.Confidence)
			}
		case defect.KindGap:
			if d.Confidence != defect.TierMedium {
				t.Errorf("gap with full survival want medium, got %q", d.Confidence)
			}
		}
	}
}

// TestRunResampleWarmCacheStillReportsDefects is the regression for the
// cache-hit footgun: with --resample-rounds>0, a warm lift cache must NOT
// silence the defect report. lift.Lift only retains the per-paragraph sample
// set on a cache MISS; a HIT returns just the cached plurality paragraph, so
// RetainSamples comes back empty, stability.Resample builds zero document
// variants, and the defect set is silently empty (exit 0 = false "clean").
// The fix forces a fresh lift whenever resampling is on (effectiveNoCache),
// so the SECOND run against the same cache dir re-lifts and still finds the
// defects. Before the fix this second run reported an empty set (exit 0).
func TestRunResampleWarmCacheStillReportsDefects(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; resample needs the solver")
	}
	specPath := "../../testdata/ood-traffic-control.md"
	stubDir := "../../testdata/ood-traffic-control.stub-lifts"

	// One shared cache dir across both runs. The first run warms the cache;
	// the second would hit it (and, pre-fix, return zero retained samples).
	cacheDir := t.TempDir()
	args := []string{
		"check", "--format=json",
		"--resample-rounds=4",
		"--cache-dir=" + cacheDir,
		"--stub-dir=" + stubDir,
		specPath,
	}

	countDefects := func(out string) int {
		var env struct {
			Defects []json.RawMessage `json:"defects"`
		}
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatalf("parse JSON report: %v\n%s", err, out)
		}
		return len(env.Defects)
	}

	// First run: warms the cache. Must already find defects.
	var out1, err1 bytes.Buffer
	code1 := run(args, &out1, &err1)
	first := countDefects(out1.String())
	if first == 0 {
		t.Fatalf("first run found no defects; fixture should yield >=1\nstderr: %s", err1.String())
	}
	if code1 != exitDefects {
		t.Fatalf("first run exit = %d, want %d (defects)\nstderr: %s", code1, exitDefects, err1.String())
	}

	// Second run: cache is now warm. The fresh-lift override must defeat the
	// cache-hit footgun and still report the same defect set.
	var out2, err2 bytes.Buffer
	code2 := run(args, &out2, &err2)
	second := countDefects(out2.String())
	if second == 0 {
		t.Fatalf("second run found NO defects on a warm cache — fresh-lift override did not fire (this is the regression)\nstderr: %s", err2.String())
	}
	if second != first {
		t.Fatalf("warm-cache run defect count %d != cold-cache run %d", second, first)
	}
	if code2 != exitDefects {
		t.Fatalf("second run exit = %d, want %d (defects)\nstderr: %s", code2, exitDefects, err2.String())
	}
	// The override must announce itself on the cache-bypass (no --no-cache given).
	if !strings.Contains(err2.String(), "forces a fresh lift") {
		t.Errorf("expected the fresh-lift override notice on stderr, got %q", err2.String())
	}
}

// sameDefectSet reports whether two defect slices carry the same multiset of
// (kind, sorted paragraph-hash set) keys.
func sameDefectSet(a, b []defect.Defect) bool {
	return defectMultiset(a) == defectMultiset(b)
}

// defectMultiset renders a defect slice as a sorted, newline-joined multiset
// of "<kind>|<sorted hashes>" keys for comparison and diagnostics.
func defectMultiset(ds []defect.Defect) string {
	keys := make([]string, 0, len(ds))
	for _, d := range ds {
		hs := append([]string(nil), d.ParagraphHashes...)
		sort.Strings(hs)
		keys = append(keys, string(d.Kind)+"|"+strings.Join(hs, ","))
	}
	sort.Strings(keys)
	return strings.Join(keys, "\n")
}

// seedStubsForSomeParagraphs writes stub fixtures ONLY for paragraphs
// whose normalised text appears in the stubs map. Paragraphs absent
// from the map have no fixture written, so the stub client will return
// ErrStubMiss for them — surfaced downstream as an llm_error drop
// diagnostic. Used to construct coverage-loss test scenarios.
func seedStubsForSomeParagraphs(t *testing.T, specPath, stubDir string, stubs map[string]liftFixture) {
	t.Helper()
	src, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("read spec: %v", err)
	}
	chunks, err := parse.Paragraphs(specPath, src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	for _, c := range chunks {
		fixture, ok := stubs[trimText(c.Text)]
		if !ok {
			continue
		}
		para := dsl.Paragraph{
			Hash:      c.Hash,
			StartLine: c.StartLine,
			EndLine:   c.EndLine,
			Text:      c.Text,
		}
		for i, cons := range fixture.Constraints {
			cons.ID = c.Hash + ":" + itoa(i)
			para.Constraints = append(para.Constraints, cons)
		}
		bs, err := json.Marshal(para)
		if err != nil {
			t.Fatalf("marshal stub: %v", err)
		}
		if err := os.WriteFile(filepath.Join(stubDir, c.Hash+".json"), bs, 0o644); err != nil {
			t.Fatalf("write stub: %v", err)
		}
	}
}

// seedStubsForFile parses the spec file and writes one stub fixture per
// paragraph to stubDir, using the provided map[paragraphText -> lifted
// paragraph] for the constraints. Paragraphs whose text is absent from the
// map are seeded with an empty constraints list (so the lift produces a
// shell paragraph rather than failing on a stub miss).
func seedStubsForFile(t *testing.T, specPath, stubDir string, stubs map[string]liftFixture) {
	t.Helper()
	src, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("read spec: %v", err)
	}
	chunks, err := parse.Paragraphs(specPath, src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	for _, c := range chunks {
		fixture, ok := stubs[trimText(c.Text)]
		para := dsl.Paragraph{
			Hash:      c.Hash,
			StartLine: c.StartLine,
			EndLine:   c.EndLine,
			Text:      c.Text,
		}
		if ok {
			for i, cons := range fixture.Constraints {
				cons.ID = c.Hash + ":" + itoa(i)
				para.Constraints = append(para.Constraints, cons)
			}
		}
		bs, err := json.Marshal(para)
		if err != nil {
			t.Fatalf("marshal stub: %v", err)
		}
		if err := os.WriteFile(filepath.Join(stubDir, c.Hash+".json"), bs, 0o644); err != nil {
			t.Fatalf("write stub: %v", err)
		}
	}
}

func trimText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func itoa(i int) string {
	const digits = "0123456789"
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{digits[i%10]}, b...)
		i /= 10
	}
	return string(b)
}

// liftFixture is a tiny wrapper over a constraint list so test stubs can
// be written declaratively.
type liftFixture struct {
	Constraints []dsl.Constraint
}

// Fixture map for clean-01.md. The clean fixture's two paragraphs both
// lift to a single timeless obligation, no contradictions across them.
var cleanStubs = map[string]liftFixture{
	"The system shall close idle sessions after 30 minutes.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "system", Action: "close_idle_session"},
		},
	},
	"The system shall log every session close.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "system", Action: "log_session_close"},
		},
	},
}

// Fixture map for contradiction-deadline.md. Two obligations on the same
// action with incompatible time bounds → joint UNSAT.
var contradictionDeadlineStubs = map[string]liftFixture{
	"The system shall respond to a request within 30 seconds of receipt.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "system", Action: "respond",
				Timing: &dsl.Timing{Bound: dsl.BoundWithin, MaxSec: intPtr(30)}},
		},
	},
	"The system shall respond to a request no sooner than 60 seconds after receipt.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "system", Action: "respond",
				Timing: &dsl.Timing{Bound: dsl.BoundAfter, MinSec: intPtr(60)}},
		},
	},
}

func intPtr(i int) *int { return &i }

// Fixture map for clean-06-mutually-exclusive-antecedents.md. Two
// obligations sharing the variable "retries" with mutually-exclusive
// numeric antecedents and opposing bodies on the same action. Under the
// pre-(A)-fix encoding this would false-positive UNSAT (both antecedent
// Bool sentinels asserted true simultaneously); post-fix it is correctly
// reported as defect-free.
var mutuallyExclusiveAntecedentsStubs = map[string]liftFixture{
	"When the retry count exceeds 3, the system shall escalate the request.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "system", Action: "escalate",
				When: &dsl.Condition{Variable: "retries", Op: dsl.OpGt, Value: "3"}},
		},
	},
	"When the retry count is at most 3, the system shall not escalate the request.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindProhibition, Actor: "system", Action: "escalate",
				When: &dsl.Condition{Variable: "retries", Op: dsl.OpLe, Value: "3"}},
		},
	},
}

// conflationEnvelope is the slice of the JSON report the --conflation-check
// tests assert on: each defect's kind, confidence tier, and conflation flag.
type conflationEnvelope struct {
	Defects []struct {
		Kind       string `json:"kind"`
		Confidence string `json:"confidence"`
		Conflation string `json:"conflation"`
	} `json:"defects"`
}

// TestRunConflationCheckFlagsConfidentWrongLift is the HEADLINE: with
// --conflation-check=on the deliberate false-positive contradiction from the
// confident-wrong-lift fixture (valid→forward / expired→reject, two distinct
// prose requirements the lift collapsed onto one signature) is ADVISORY-stamped
// conflation=suspected — while still graded confidence=high. The stamp is
// orthogonal to confidence: a high-confidence defect can be conflation-suspected
// at once.
func TestRunConflationCheckFlagsConfidentWrongLift(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the contradiction check requires the full solver")
	}
	var stdout, stderr bytes.Buffer
	code := run([]string{
		"check", "--format=json",
		"--conflation-check=on",
		"--stub-dir=../../testdata/confident-wrong-lift.stub-lifts",
		"--lift-samples=1",
		"../../testdata/confident-wrong-lift.md",
	}, &stdout, &stderr)
	if code != exitDefects {
		t.Fatalf("exit = %d, want %d (defects)\nstdout: %s\nstderr: %s", code, exitDefects, stdout.String(), stderr.String())
	}
	var env conflationEnvelope
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("stdout not valid JSON: %v\noutput: %s", err, stdout.String())
	}
	var contras int
	for _, d := range env.Defects {
		if d.Kind != "contradiction" {
			continue
		}
		contras++
		if d.Confidence != "high" {
			t.Errorf("confidence = %q, want \"high\"", d.Confidence)
		}
		if d.Conflation != "suspected" {
			t.Errorf("conflation = %q, want \"suspected\" (advisory stamp on the collapsed-prose contradiction)", d.Conflation)
		}
	}
	if contras != 1 {
		t.Fatalf("expected exactly one contradiction, got %d\noutput: %s", contras, stdout.String())
	}
}

// TestRunConflationCheckNoFalseAlarmOnOOD is the NO FALSE ALARM guard: the OOD
// traffic-control and battery-management fixtures carry GENUINE contradictions
// (near-identical prose collapsed onto one signature is NOT what produced them).
// With --conflation-check=on, NONE of their contradictions may be stamped
// conflation — the heuristic must stay silent on genuine findings.
func TestRunConflationCheckNoFalseAlarmOnOOD(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the contradiction check requires the full solver")
	}
	for _, fix := range []string{"ood-traffic-control", "ood-battery-management"} {
		t.Run(fix, func(t *testing.T) {
			specPath := "../../testdata/" + fix + ".md"
			stubDir := "../../testdata/" + fix + ".stub-lifts"
			var stdout, stderr bytes.Buffer
			code := run([]string{
				"check", "--format=json",
				"--conflation-check=on",
				"--cache-dir=" + t.TempDir(),
				"--stub-dir=" + stubDir,
				"--lift-samples=1",
				specPath,
			}, &stdout, &stderr)
			if code != exitDefects {
				t.Fatalf("exit = %d, want %d (genuine defects)\nstderr: %s", code, exitDefects, stderr.String())
			}
			var env conflationEnvelope
			if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
				t.Fatalf("stdout not valid JSON: %v\noutput: %s", err, stdout.String())
			}
			var contras int
			for _, d := range env.Defects {
				if d.Kind != "contradiction" {
					continue
				}
				contras++
				if d.Conflation != "" {
					t.Errorf("contradiction unexpectedly flagged conflation=%q on genuine fixture %s", d.Conflation, fix)
				}
			}
			if contras == 0 {
				t.Fatalf("expected at least one genuine contradiction in %s, got none\noutput: %s", fix, stdout.String())
			}
		})
	}
}

// TestRunInvalidConflationCheckExits2 covers a typo'd --conflation-check value:
// it must be rejected with a usage exit code.
func TestRunInvalidConflationCheckExits2(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--conflation-check=bogus", "../../testdata/clean-01.md"}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d (usage)\nstderr: %s", code, exitUsage, stderr.String())
	}
	if !strings.Contains(stderr.String(), "conflation-check") {
		t.Errorf("expected stderr to mention conflation-check, got %q", stderr.String())
	}
}

// TestRunLiftInterfaceWiresFireworksForceToolCall verifies the
// --lift-interface flag maps onto FireworksClient.ForceToolCall:
// "response_format" (the default) leaves it false; "tool-call" sets it true.
// The --few-shot default ("on") must leave NoFewShot false throughout, so the
// default lift interface remains byte-identical to before.
func TestRunLiftInterfaceWiresFireworksForceToolCall(t *testing.T) {
	t.Setenv("FIREWORKS_API_KEY", "test-key")
	cases := []struct {
		iface         string
		wantForceTool bool
	}{
		{"response_format", false}, // default
		{"tool-call", true},
	}
	for _, c := range cases {
		t.Run(c.iface, func(t *testing.T) {
			forceToolCall := c.iface == "tool-call"
			llm, code := buildLLMClient("fireworks", "", "", 0, forceToolCall, false, false, &bytes.Buffer{})
			if code != 0 {
				t.Fatalf("buildLLMClient returned exit %d", code)
			}
			fc, ok := llm.(*lift.FireworksClient)
			if !ok {
				t.Fatalf("expected *lift.FireworksClient, got %T", llm)
			}
			if fc.ForceToolCall != c.wantForceTool {
				t.Errorf("ForceToolCall = %v, want %v for --lift-interface=%s", fc.ForceToolCall, c.wantForceTool, c.iface)
			}
			if fc.NoFewShot {
				t.Errorf("NoFewShot = true with --few-shot defaulting on; want false (default few-shot must stay byte-identical)")
			}
		})
	}
}

// TestRunFewShotWiresNoFewShot verifies the --few-shot flag maps onto
// NoFewShot for both API-backed backends: "on" (default) → NoFewShot false;
// "off" → NoFewShot true. --lift-interface has no effect on anthropic.
func TestRunFewShotWiresNoFewShot(t *testing.T) {
	cases := []struct {
		fewShot       string
		wantNoFewShot bool
	}{
		{"on", false}, // default
		{"off", true},
	}
	for _, c := range cases {
		noFewShot := c.fewShot == "off"
		t.Run("fireworks_"+c.fewShot, func(t *testing.T) {
			t.Setenv("FIREWORKS_API_KEY", "test-key")
			llm, code := buildLLMClient("fireworks", "", "", 0, false, noFewShot, false, &bytes.Buffer{})
			if code != 0 {
				t.Fatalf("buildLLMClient returned exit %d", code)
			}
			fc, ok := llm.(*lift.FireworksClient)
			if !ok {
				t.Fatalf("expected *lift.FireworksClient, got %T", llm)
			}
			if fc.NoFewShot != c.wantNoFewShot {
				t.Errorf("NoFewShot = %v, want %v for --few-shot=%s", fc.NoFewShot, c.wantNoFewShot, c.fewShot)
			}
		})
		t.Run("anthropic_"+c.fewShot, func(t *testing.T) {
			t.Setenv("ANTHROPIC_API_KEY", "test-key")
			// --lift-interface=tool-call passed but must be ignored by anthropic.
			llm, code := buildLLMClient("anthropic", "", "", 0, true, noFewShot, false, &bytes.Buffer{})
			if code != 0 {
				t.Fatalf("buildLLMClient returned exit %d", code)
			}
			ac, ok := llm.(*lift.AnthropicClient)
			if !ok {
				t.Fatalf("expected *lift.AnthropicClient, got %T", llm)
			}
			if ac.NoFewShot != c.wantNoFewShot {
				t.Errorf("NoFewShot = %v, want %v for --few-shot=%s", ac.NoFewShot, c.wantNoFewShot, c.fewShot)
			}
		})
	}
}

// TestRunLiftInterfaceAndFewShotDefaultsParse verifies that an end-to-end run
// WITHOUT the new flags parses cleanly and exits 0 on a clean stub fixture —
// i.e. the defaults (response_format + few-shot on) leave the run unchanged.
func TestRunLiftInterfaceAndFewShotDefaultsParse(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	cacheDir := t.TempDir()
	stubDir := t.TempDir()
	specPath := "../../testdata/clean-01.md"
	seedStubsForFile(t, specPath, stubDir, cleanStubs)

	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--format=text", "--cache-dir=" + cacheDir, "--stub-dir=" + stubDir, specPath}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, want %d (defaults must leave a clean run clean)\nstdout: %s\nstderr: %s", code, exitOK, stdout.String(), stderr.String())
	}
	// Defaults leave a clean run clean: no defect blocks, exitOK, and the
	// honesty summary confirms "sound".
	if strings.Contains(stdout.String(), "[CONTRADICTION]") || strings.Contains(stdout.String(), "[GAP]") {
		t.Errorf("defaults must leave a clean run clean, got a defect block: %q", stdout.String())
	}
	if !strings.Contains(stdout.String(), "consistent as lifted") {
		t.Errorf("clean run should carry the honesty summary line, got %q", stdout.String())
	}
}

// TestRunInvalidLiftInterfaceExits2 covers a typo'd --lift-interface value.
func TestRunInvalidLiftInterfaceExits2(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--lift-interface=grammar", "../../testdata/clean-01.md"}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d (usage)\nstderr: %s", code, exitUsage, stderr.String())
	}
	if !strings.Contains(stderr.String(), "lift-interface") {
		t.Errorf("expected stderr to mention lift-interface, got %q", stderr.String())
	}
}

// TestRunInvalidFewShotExits2 covers a typo'd --few-shot value.
func TestRunInvalidFewShotExits2(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--few-shot=maybe", "../../testdata/clean-01.md"}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d (usage)\nstderr: %s", code, exitUsage, stderr.String())
	}
	if !strings.Contains(stderr.String(), "few-shot") {
		t.Errorf("expected stderr to mention few-shot, got %q", stderr.String())
	}
}

// TestRunNewFlagsStubPathByteIdentical pins the two behaviours the flags
// must preserve on the StubClient path, where --lift-interface and --few-shot
// are inert (the stub backend ignores the structured-output interface and the
// few-shot toggle entirely):
//
//  1. A run that omits the new flags is byte-identical on stdout to a run that
//     passes their defaults explicitly (--lift-interface=response_format
//     --few-shot=on). This is the "default run is byte-identical to pre-flag
//     behaviour" guarantee, asserted against a NON-empty report (the
//     contradiction-deadline fixture) so byte-identity is load-bearing, not a
//     vacuous zero-byte comparison.
//
//  2. A run with --lift-interface=tool-call --few-shot=off produces the SAME
//     stdout and the SAME exit code as the default run. Through the StubClient
//     the interface/few-shot selection is a no-op, so the report must not move.
//
// The buildLLMClient unit tests already cover the wiring (ForceToolCall/NoFewShot field
// mapping) in isolation; this test closes the end-to-end run() gap for the
// stub path that those unit tests do not exercise.
func TestRunNewFlagsStubPathByteIdentical(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	specPath := "../../testdata/contradiction-deadline.md"

	// runStub seeds a fresh stub+cache dir and returns (exit, stdout, stderr).
	// A fresh cache per run keeps the runs independent (no order coupling).
	runStub := func(extraArgs ...string) (int, string, string) {
		cacheDir := t.TempDir()
		stubDir := t.TempDir()
		seedStubsForFile(t, specPath, stubDir, contradictionDeadlineStubs)
		args := append([]string{
			"check", "--format=text",
			"--cache-dir=" + cacheDir,
			"--stub-dir=" + stubDir,
		}, extraArgs...)
		args = append(args, specPath)
		var stdout, stderr bytes.Buffer
		code := run(args, &stdout, &stderr)
		return code, stdout.String(), stderr.String()
	}

	baseCode, baseOut, baseErr := runStub()
	if baseCode != exitDefects {
		t.Fatalf("baseline exit = %d, want %d (contradiction fixture)\nstderr: %s", baseCode, exitDefects, baseErr)
	}
	if baseOut == "" {
		t.Fatal("baseline produced empty stdout; byte-identity check would be vacuous")
	}

	// Case 1: explicit defaults must reproduce the baseline byte-for-byte.
	defCode, defOut, _ := runStub("--lift-interface=response_format", "--few-shot=on")
	if defCode != baseCode {
		t.Errorf("explicit-defaults exit = %d, want %d (baseline)", defCode, baseCode)
	}
	if defOut != baseOut {
		t.Errorf("explicit-defaults stdout differs from baseline:\n baseline=%q\n explicit=%q", baseOut, defOut)
	}

	// Case 2: tool-call + few-shot=off is inert on the stub path; same output.
	liftCode, liftOut, _ := runStub("--lift-interface=tool-call", "--few-shot=off")
	if liftCode != baseCode {
		t.Errorf("tool-call/few-shot=off exit = %d, want %d (stub ignores the interface)", liftCode, baseCode)
	}
	if liftOut != baseOut {
		t.Errorf("tool-call/few-shot=off stdout differs from baseline (stub path must be inert):\n baseline=%q\n flagged =%q", baseOut, liftOut)
	}
}

// TestRunNewFlagsCleanFixtureExitsClean confirms that --lift-interface=tool-call
// --few-shot=off runs cleanly (exit 0, zero-byte stdout) on a CLEAN stub
// fixture — i.e. the flags do not perturb the "no defects" verdict on the stub
// path. Pairs with the contradiction-fixture byte-identity check above to cover
// both the clean and defect branches under the new flags.
func TestRunNewFlagsCleanFixtureExitsClean(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	cacheDir := t.TempDir()
	stubDir := t.TempDir()
	specPath := "../../testdata/clean-01.md"
	seedStubsForFile(t, specPath, stubDir, cleanStubs)

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"check", "--format=text",
		"--cache-dir=" + cacheDir,
		"--stub-dir=" + stubDir,
		"--lift-interface=tool-call",
		"--few-shot=off",
		specPath,
	}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, want %d (clean fixture under tool-call/few-shot=off)\nstdout: %s\nstderr: %s", code, exitOK, stdout.String(), stderr.String())
	}
	// The text report prints no DEFECT blocks on a clean fixture, but the
	// honesty summary now emits a "sound" roll-up line (the three-verdict
	// envelope ships a per-paragraph verdict summary even on a clean run). The
	// exit code (exitOK above) is the load-bearing clean signal; the summary is
	// the human-readable confirmation.
	if !strings.Contains(stdout.String(), "consistent as lifted") {
		t.Errorf("clean fixture text report should carry the honesty summary line, got %q", stdout.String())
	}
}

// TestRunJSONDiagnosticsParity is the load-bearing parity test for the
// diagnostics-into-JSON change.
// It drives a stub-backed run that produces BOTH a genuine drop family
// (llm_error from stub misses) AND an advisory lift_incomplete, plus a
// coverage-loss trip, then asserts:
//
//  1. the JSON diagnostics[] set equals the EXPECTED in-memory family
//     (same reason / span / advisory) reconstructed from the fixture —
//     no stderr re-parsing;
//  2. advisory is true ONLY for lift_incomplete;
//  3. coverage_loss.high == (exit code was 4);
//  4. the stderr (text) channel still prints every family line, so the
//     JSON channel GAINED the signal without the text channel losing it;
//  5. the operational lines are NOT in diagnostics[].
func TestRunJSONDiagnosticsParity(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}

	// Fixture: 4 paragraphs.
	//   P1 — multi-modal (3 modals), seeded with ZERO constraints → it
	//        lifts cleanly (no drop) but fires lift_incomplete (advisory).
	//   P2,P3,P4 — single-modal, UNSEEDED → each a stub miss → llm_error
	//        drop. 3 of 4 distinct paragraphs dropped (0.75 > 0.5) → exit 4.
	dir := t.TempDir()
	specPath := filepath.Join(dir, "diag-parity.md")
	spec := "# Diagnostics parity fixture\n\n" +
		"The system shall log every request and shall retain logs for 90 days and must encrypt them at rest.\n\n" +
		"The system shall require a password of at least 12 characters.\n\n" +
		"The system shall lock an account after 5 failed login attempts.\n\n" +
		"The system shall release a locked account after 1 hour.\n"
	if err := os.WriteFile(specPath, []byte(spec), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}

	// Seed ONLY the multi-modal paragraph, with zero constraints so it
	// reads as under-lifted (lift_incomplete) rather than dropped.
	multiModal := "The system shall log every request and shall retain logs for 90 days and must encrypt them at rest."
	seedStubsForSomeParagraphs(t, specPath, dir, map[string]liftFixture{
		multiModal: {Constraints: nil},
	})

	// Reconstruct the EXPECTED family directly from the fixture (this IS
	// the in-memory family the run builds): P1 → one advisory
	// lift_incomplete; P2..P4 → one llm_error drop each.
	src, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("read spec: %v", err)
	}
	chunks, err := parse.Paragraphs(specPath, src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	type famKey struct {
		reason    string
		startLine int
		endLine   int
		advisory  bool
	}
	want := map[famKey]bool{}
	for _, c := range chunks {
		if trimText(c.Text) == multiModal {
			want[famKey{"lift_incomplete", c.StartLine, c.EndLine, true}] = true
		} else {
			want[famKey{"llm_error", c.StartLine, c.EndLine, false}] = true
		}
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"check", "--format=json",
		"--cache-dir=" + t.TempDir(),
		"--stub-dir=" + dir,
		"--lift-samples=1",
		specPath,
	}, &stdout, &stderr)
	if code != exitCoverageLoss {
		t.Fatalf("exit = %d, want %d (coverage loss)\nstderr: %s", code, exitCoverageLoss, stderr.String())
	}

	var env struct {
		SchemaVersion string `json:"schema_version"`
		Diagnostics   []struct {
			Reason        string `json:"reason"`
			SourceFile    string `json:"source_file"`
			StartLine     int    `json:"start_line"`
			EndLine       int    `json:"end_line"`
			Detail        string `json:"detail"`
			ParagraphHash string `json:"paragraph_hash"`
			Advisory      bool   `json:"advisory"`
		} `json:"diagnostics"`
		CoverageLoss struct {
			TotalParagraphs int     `json:"total_paragraphs"`
			DistinctDropped int     `json:"distinct_dropped"`
			Threshold       float64 `json:"threshold"`
			High            bool    `json:"high"`
		} `json:"coverage_loss"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("stdout not valid JSON: %v\noutput: %s", err, stdout.String())
	}

	// (1)+(2) parity: the JSON diagnostics[] set equals the expected family,
	// reason/span/advisory matched. Build the got set the same way.
	got := map[famKey]bool{}
	for _, d := range env.Diagnostics {
		got[famKey{d.Reason, d.StartLine, d.EndLine, d.Advisory}] = true
		// Advisory is true IFF lift_incomplete.
		if (d.Reason == "lift_incomplete") != d.Advisory {
			t.Errorf("advisory mapping wrong for %q: advisory=%v", d.Reason, d.Advisory)
		}
		// Every diagnostic must carry its source file and paragraph hash.
		if d.SourceFile != specPath {
			t.Errorf("diagnostic %q source_file = %q, want %q", d.Reason, d.SourceFile, specPath)
		}
		if d.ParagraphHash == "" {
			t.Errorf("diagnostic %q has empty paragraph_hash", d.Reason)
		}
	}
	if len(got) != len(want) || len(env.Diagnostics) != len(want) {
		t.Errorf("diagnostics set size mismatch: got %d entries (%d distinct), want %d", len(env.Diagnostics), len(got), len(want))
	}
	for k := range want {
		if !got[k] {
			t.Errorf("expected family entry missing from JSON diagnostics: %+v", k)
		}
	}
	for k := range got {
		if !want[k] {
			t.Errorf("unexpected family entry in JSON diagnostics: %+v", k)
		}
	}

	// (3) coverage_loss.high == (exit was 4).
	if !env.CoverageLoss.High {
		t.Errorf("coverage_loss.high = false, but exit was %d (coverage loss); high must track exit 4", code)
	}
	if env.CoverageLoss.TotalParagraphs != len(chunks) {
		t.Errorf("coverage_loss.total_paragraphs = %d, want %d", env.CoverageLoss.TotalParagraphs, len(chunks))
	}
	if env.CoverageLoss.DistinctDropped != 3 {
		t.Errorf("coverage_loss.distinct_dropped = %d, want 3 (advisory lift_incomplete must not count)", env.CoverageLoss.DistinctDropped)
	}
	if env.CoverageLoss.Threshold != coverageLossThreshold {
		t.Errorf("coverage_loss.threshold = %v, want %v", env.CoverageLoss.Threshold, coverageLossThreshold)
	}

	// (4) text channel unchanged: every family line still on stderr, in the
	// file:line-line: reason shape. The JSON GAINED the signal; stderr kept it.
	errStr := stderr.String()
	if !strings.Contains(errStr, "lift_incomplete") {
		t.Errorf("stderr missing lift_incomplete family line:\n%s", errStr)
	}
	if !strings.Contains(errStr, "llm_error") {
		t.Errorf("stderr missing llm_error family line:\n%s", errStr)
	}
	if !strings.Contains(errStr, "high coverage loss") {
		t.Errorf("stderr missing coverage-loss line:\n%s", errStr)
	}

	// (5) operational lines are NOT diagnostics[]. With the stub backend the
	// only operational notice that could appear is none of these reasons; assert
	// no diagnostic carries an operational reason regardless.
	operational := map[string]bool{
		"normative-gate":   true,
		"z3 not available": true, "census": true, "canon": true,
	}
	for _, d := range env.Diagnostics {
		if operational[d.Reason] {
			t.Errorf("operational notice leaked into diagnostics[]: %q", d.Reason)
		}
	}
}

// TestRunJSONCleanRunShapeAndExit0 is the CLI-level round-trip/shape guard
// for the diagnostics-into-JSON change ("round-trip" + "always present"). It complements internal/report's unit
// shape test by exercising the FULL cmd pipeline: a clean fixture, fully
// seeded, runs to exit 0 and emits a JSON envelope on stdout that
//
//   - decodes without error;
//   - carries schema_version == "v1";
//   - has "diagnostics": [] in the RAW bytes (the [] not null contract — a
//     clean run still carries an explicit "no partiality" signal);
//   - has a coverage_loss OBJECT with all four keys present (total_paragraphs,
//     distinct_dropped, threshold, high) and high == false.
//
// This is the clean (high==false / exit 0) half of the coverage-loss matrix;
// TestRunJSONCoverageLossHighAndExit4 is the high==true / exit 4 half.
func TestRunJSONCleanRunShapeAndExit0(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	cacheDir := t.TempDir()
	stubDir := t.TempDir()
	specPath := "../../testdata/clean-01.md"
	seedStubsForFile(t, specPath, stubDir, cleanStubs)

	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--format=json", "--cache-dir=" + cacheDir, "--stub-dir=" + stubDir, specPath}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit = %d, want %d (clean run)\nstdout: %s\nstderr: %s", code, exitOK, stdout.String(), stderr.String())
	}

	raw := stdout.String()

	// diagnostics must be [] not null in the RAW bytes: a clean run carries
	// an explicit empty-array partiality signal, never an absent/null key.
	if !strings.Contains(raw, `"diagnostics": []`) {
		t.Errorf("clean run: diagnostics should marshal as [], got: %s", raw)
	}
	if strings.Contains(raw, `"diagnostics": null`) {
		t.Errorf("clean run: diagnostics marshalled as null, must be []: %s", raw)
	}
	// coverage_loss key is always present, and high is explicitly false.
	if !strings.Contains(raw, `"coverage_loss"`) {
		t.Errorf("clean run: coverage_loss key missing: %s", raw)
	}
	if !strings.Contains(raw, `"high": false`) {
		t.Errorf("clean run: coverage_loss.high should be false in raw bytes: %s", raw)
	}

	// Decode into a typed envelope and assert shape.
	var env struct {
		SchemaVersion string          `json:"schema_version"`
		Diagnostics   json.RawMessage `json:"diagnostics"`
		CoverageLoss  struct {
			TotalParagraphs *int     `json:"total_paragraphs"`
			DistinctDropped *int     `json:"distinct_dropped"`
			Threshold       *float64 `json:"threshold"`
			High            *bool    `json:"high"`
		} `json:"coverage_loss"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("stdout not valid JSON: %v\noutput: %s", err, raw)
	}
	if env.SchemaVersion != "v1" {
		t.Errorf("schema_version = %q, want v1", env.SchemaVersion)
	}
	// diagnostics decodes as a present empty array (not null).
	if string(env.Diagnostics) != "[]" {
		t.Errorf("diagnostics raw = %q, want []", string(env.Diagnostics))
	}
	// All four coverage_loss keys must be PRESENT (pointers stay non-nil only
	// if the key appeared). distinct_dropped and high may be zero/false on a
	// clean run, so presence — not value — is the shape contract here.
	cl := env.CoverageLoss
	if cl.TotalParagraphs == nil {
		t.Errorf("coverage_loss.total_paragraphs key absent")
	}
	if cl.DistinctDropped == nil {
		t.Errorf("coverage_loss.distinct_dropped key absent")
	}
	if cl.Threshold == nil {
		t.Errorf("coverage_loss.threshold key absent")
	}
	if cl.High == nil {
		t.Fatalf("coverage_loss.high key absent")
	}
	if *cl.High {
		t.Errorf("clean run: coverage_loss.high = true, want false")
	}
	// A clean run drops nothing.
	if cl.DistinctDropped != nil && *cl.DistinctDropped != 0 {
		t.Errorf("clean run: coverage_loss.distinct_dropped = %d, want 0", *cl.DistinctDropped)
	}
	if cl.Threshold != nil && *cl.Threshold != coverageLossThreshold {
		t.Errorf("coverage_loss.threshold = %v, want %v", *cl.Threshold, coverageLossThreshold)
	}
}

// TestRunJSONCoverageLossHighAndExit4 is the high==true / exit 4 half of the
// coverage-loss matrix at the CLI+JSON level: a run that trips the coverage
// gate must carry coverage_loss.high == true in the JSON envelope AND return
// exit code 4 — BOTH, so a JSON consumer learns the partiality fact without
// reading the exit code, and a CI script reading the exit code agrees.
//
// This is the focused high/exit-4 case; TestRunJSON-
// DiagnosticsParity asserts the same equality incidentally while proving the
// diagnostics[] set parity. Here the single behaviour under test is
// high <=> exit 4, on a clean-defect-free run (no defect can mask the gate).
func TestRunJSONCoverageLossHighAndExit4(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	cacheDir := t.TempDir()
	stubDir := t.TempDir()
	specPath := "../../testdata/clean-02.md"
	// Seed only ONE of clean-02.md's five paragraphs; the other four fire
	// llm_error from the stub miss → 4 of 5 (80%) > 50% → coverage loss.
	partial := map[string]liftFixture{
		"The system shall require a password of at least 12 characters.": {
			Constraints: []dsl.Constraint{
				{Kind: dsl.KindObligation, Actor: "system", Action: "require_long_password"},
			},
		},
	}
	seedStubsForSomeParagraphs(t, specPath, stubDir, partial)

	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--format=json", "--cache-dir=" + cacheDir, "--stub-dir=" + stubDir, "--lift-samples=1", specPath}, &stdout, &stderr)

	// The two facts must agree: exit 4 AND high == true.
	if code != exitCoverageLoss {
		t.Fatalf("exit = %d, want %d (coverage loss)\nstderr: %s", code, exitCoverageLoss, stderr.String())
	}
	var env struct {
		CoverageLoss struct {
			TotalParagraphs int     `json:"total_paragraphs"`
			DistinctDropped int     `json:"distinct_dropped"`
			Threshold       float64 `json:"threshold"`
			High            bool    `json:"high"`
		} `json:"coverage_loss"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("stdout not valid JSON: %v\noutput: %s", err, stdout.String())
	}
	if !env.CoverageLoss.High {
		t.Errorf("coverage_loss.high = false, but exit was %d (coverage loss); high must track exit 4", code)
	}
	if env.CoverageLoss.TotalParagraphs != 5 {
		t.Errorf("coverage_loss.total_paragraphs = %d, want 5", env.CoverageLoss.TotalParagraphs)
	}
	if env.CoverageLoss.DistinctDropped != 4 {
		t.Errorf("coverage_loss.distinct_dropped = %d, want 4 (4 of 5 unseeded)", env.CoverageLoss.DistinctDropped)
	}
	if env.CoverageLoss.Threshold != coverageLossThreshold {
		t.Errorf("coverage_loss.threshold = %v, want %v", env.CoverageLoss.Threshold, coverageLossThreshold)
	}
}

// TestRunJSONBackCompatDefectsOnly is the CLI-level back-compat guard: a JSON
// consumer that predates the diagnostics-into-JSON change and reads ONLY the
// "defects" array still works. We decode a real defect-producing run into a
// struct that knows NOTHING about diagnostics/coverage_loss, and assert the
// defects array is present and correctly shaped (kind, paragraph_hashes,
// source_spans with file:line citations). The additive v1 keys must not
// disturb the legacy defects view.
func TestRunJSONBackCompatDefectsOnly(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	cacheDir := t.TempDir()
	stubDir := t.TempDir()
	specPath := "../../testdata/contradiction-deadline.md"
	seedStubsForFile(t, specPath, stubDir, contradictionDeadlineStubs)

	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--format=json", "--cache-dir=" + cacheDir, "--stub-dir=" + stubDir, specPath}, &stdout, &stderr)
	if code != exitDefects {
		t.Fatalf("exit = %d, want %d\nstdout: %s\nstderr: %s", code, exitDefects, stdout.String(), stderr.String())
	}

	// A LEGACY consumer: this struct deliberately omits diagnostics and
	// coverage_loss entirely. It must still decode and see the defects.
	var legacy struct {
		SchemaVersion string `json:"schema_version"`
		Defects       []struct {
			Kind            string   `json:"kind"`
			ParagraphHashes []string `json:"paragraph_hashes"`
			SourceSpans     []struct {
				File      string `json:"file"`
				StartLine int    `json:"start_line"`
				EndLine   int    `json:"end_line"`
			} `json:"source_spans"`
		} `json:"defects"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &legacy); err != nil {
		t.Fatalf("legacy consumer failed to decode envelope: %v\noutput: %s", err, stdout.String())
	}
	if len(legacy.Defects) == 0 {
		t.Fatalf("legacy consumer saw no defects; the additive keys must not disturb the defects array\noutput: %s", stdout.String())
	}
	d := legacy.Defects[0]
	if d.Kind != "contradiction" {
		t.Errorf("defect kind = %q, want contradiction", d.Kind)
	}
	if len(d.ParagraphHashes) < 2 {
		t.Errorf("contradiction should cite >=2 paragraph hashes, got %d: %+v", len(d.ParagraphHashes), d.ParagraphHashes)
	}
	if len(d.SourceSpans) == 0 {
		t.Fatalf("defect missing source_spans; legacy citation view broken: %+v", d)
	}
	for _, s := range d.SourceSpans {
		if s.File == "" || s.StartLine == 0 {
			t.Errorf("source span malformed (file/start_line): %+v", s)
		}
	}
}
