package check

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// goldenClient drives a fully deterministic Check run that exercises THREE
// distinct diagnostic classes in one pipeline pass, so the single-ordered-sink
// byte-identity invariant is machine-checked:
//
//  1. needs_classification (an EARS-drop): a paragraph that matches no EARS
//     pattern. Emitted by canon.BuildCached — which only runs because this
//     client implements canon.Normalizer. The drop is genuine (Advisory=false).
//  2. lift_incomplete (a completeness ADVISORY): a paragraph whose prose carries
//     three normative modals ("shall ... shall ... must ...") but lifts to a
//     single constraint (gap >= 2 → flagged). Advisory=true.
//  3. z3 not available (an OPERATIONAL line): forced deterministically by
//     pointing Options.SolveBinary at a non-existent path, so solve.Check returns
//     ErrZ3NotFound regardless of whether z3 is installed on the host.
//
// The client lifts every paragraph to exactly one bare obligation (no
// cross-paragraph contradiction, no gap), so the only stderr output is the three
// diagnostic lines, in the pipeline's execution order:
//
//	(canon needs_classification) → (completeness lift_incomplete) → (z3 not available)
//
// Lift is keyed off the paragraph text so the two paragraphs lift distinctly.
type goldenClient struct{}

func (goldenClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	p := dsl.Paragraph{
		Hash:       chunk.Hash,
		SourceFile: chunk.SourceFile,
		StartLine:  chunk.StartLine,
		EndLine:    chunk.EndLine,
		Text:       chunk.Text,
		Constraints: []dsl.Constraint{
			{ID: chunk.Hash + ":0", Kind: dsl.KindObligation, Actor: "system", Action: "act_" + chunk.Hash[:4]},
		},
	}
	bs, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return string(bs), nil
}

// Normalize is required so check.Check's type assertion to canon.Normalizer
// succeeds and canon.BuildCached runs (emitting the needs_classification drop).
// The golden fixture's paragraphs carry no antecedent phrases, so canon never
// actually calls Normalize — but the method must exist for the assertion.
func (goldenClient) Normalize(ctx context.Context, phrases []string, schema string) (string, error) {
	return `{"aliases":[]}`, nil
}

// goldenContent is a two-paragraph spec:
//   - P1 is non-EARS prose ("Users occasionally see a spinner.") → needs_classification.
//   - P2 is dense normative prose with three modals but will lift to one
//     constraint → lift_incomplete advisory.
const goldenContent = `Users occasionally see a spinner.

The system shall validate the token and shall persist the session and must emit an audit record.
`

// goldenStderr is the byte-for-byte stderr the golden run must produce. It is
// frozen against the single-ordered-sink invariant: any reordering, dropped
// line, or format-string drift breaks this assertion. The fixture has no
// antecedent phrases and no contradiction, so the three lines below — the
// needs_classification drop, the lift_incomplete advisory, and the z3-absent
// operational line — are the entire output, in execution order.
const goldenStderr = "nomos check: spec.md:1-1: needs_classification — paragraph did not match any EARS pattern\n" +
	"nomos check: spec.md:3-3: lift_incomplete — paragraph has ~3 normative modal(s) but only 1 constraint(s) were lifted; some may be missing\n" +
	"nomos check: spec.md: z3 not available; skipping contradiction check (gaps still reported)\n"

// TestGoldenStderrByteIdentical is a regression guard: it captures Check's
// stderr on a fixture mixing an EARS-drop, a completeness advisory, and a
// z3-absent operational line, and asserts it BYTE-for-byte. z3-absence is forced
// via a non-existent SolveBinary so the assertion holds regardless of host.
func TestGoldenStderrByteIdentical(t *testing.T) {
	var diag bytes.Buffer
	res, err := Check(context.Background(), "spec.md", []byte(goldenContent), Options{
		SampleCount:     1,
		NoCache:         true,
		NormalizeActors: true,
		ConflationCheck: true,
		SolveBinary:     "/nonexistent/z3-force-absent",
	}, goldenClient{}, &diag)
	if err != nil {
		t.Fatalf("Check returned error: %v\nstderr:\n%s", err, diag.String())
	}

	if diag.String() != goldenStderr {
		t.Errorf("stderr not byte-identical to golden:\n got: %q\nwant: %q", diag.String(), goldenStderr)
	}

	// The two genuine-vs-advisory families must both be present and correctly
	// classified in the returned Drops (the write-and-collect half of the sink).
	var sawNeedsClass, sawIncomplete bool
	for _, d := range res.Drops {
		switch d.Reason {
		case canon.ReasonNeedsClassification:
			sawNeedsClass = true
			if d.Advisory {
				t.Errorf("needs_classification must be a genuine drop (Advisory=false), got Advisory=true")
			}
		case "lift_incomplete":
			sawIncomplete = true
			if !d.Advisory {
				t.Errorf("lift_incomplete must be advisory (Advisory=true), got Advisory=false")
			}
		}
	}
	if !sawNeedsClass {
		t.Errorf("expected a needs_classification drop in Result.Drops, got %+v", res.Drops)
	}
	if !sawIncomplete {
		t.Errorf("expected a lift_incomplete advisory in Result.Drops, got %+v", res.Drops)
	}
}

// TestCheckLiftStats pins the additive Result.LiftStats thread: a fresh-cache
// check lifts every paragraph (Cached==0, Lifted==Total), and an identical
// re-check over the same warm cache serves every paragraph from cache
// (Cached==Total, Lifted==0). Total always equals the lifted document's
// paragraph count.
func TestCheckLiftStats(t *testing.T) {
	dir := t.TempDir()
	opts := Options{
		SampleCount: 1,
		CacheDir:    dir,
		NoCache:     false,
		SolveBinary: "/nonexistent/z3-force-absent",
	}

	// Fresh cache: every paragraph lifted, none cached.
	res1, err := Check(context.Background(), "spec.md", []byte(goldenContent), opts, goldenClient{}, io.Discard)
	if err != nil {
		t.Fatalf("fresh Check: %v", err)
	}
	total := len(res1.Document.Paragraphs)
	if total == 0 {
		t.Fatalf("expected a non-empty lifted document")
	}
	if res1.LiftStats.Total != total {
		t.Errorf("fresh LiftStats.Total = %d, want %d", res1.LiftStats.Total, total)
	}
	if res1.LiftStats.Cached != 0 {
		t.Errorf("fresh LiftStats.Cached = %d, want 0", res1.LiftStats.Cached)
	}
	if res1.LiftStats.Lifted != total {
		t.Errorf("fresh LiftStats.Lifted = %d, want %d", res1.LiftStats.Lifted, total)
	}

	// Warm cache: identical re-check, every paragraph served from cache.
	res2, err := Check(context.Background(), "spec.md", []byte(goldenContent), opts, goldenClient{}, io.Discard)
	if err != nil {
		t.Fatalf("warm Check: %v", err)
	}
	if res2.LiftStats.Total != total {
		t.Errorf("warm LiftStats.Total = %d, want %d", res2.LiftStats.Total, total)
	}
	if res2.LiftStats.Cached != total {
		t.Errorf("warm LiftStats.Cached = %d, want %d", res2.LiftStats.Cached, total)
	}
	if res2.LiftStats.Lifted != 0 {
		t.Errorf("warm LiftStats.Lifted = %d, want 0", res2.LiftStats.Lifted)
	}
}

// TestCheckLiftStatsOnResamplePath is a regression guard: the RESAMPLE
// return site (ResampleRounds>0) must populate LiftStats from the same
// LiftResult as the single-pass site — it must NOT return zeroed stats. A fresh
// resample run therefore reports Cached==0, Lifted==Total.
func TestCheckLiftStatsOnResamplePath(t *testing.T) {
	dir := t.TempDir()
	res, err := Check(context.Background(), "spec.md", []byte(goldenContent), Options{
		SampleCount:    1,
		ResampleRounds: 2,
		CacheDir:       dir,
		NoCache:        false,
		SolveBinary:    "/nonexistent/z3-force-absent",
	}, goldenClient{}, io.Discard)
	if err != nil {
		t.Fatalf("resample Check: %v", err)
	}
	total := len(res.Document.Paragraphs)
	if total == 0 {
		t.Fatalf("expected a non-empty lifted document")
	}
	if res.LiftStats.Total != total {
		t.Errorf("resample LiftStats.Total = %d, want %d", res.LiftStats.Total, total)
	}
	// The resample path must carry real stats, not zeros.
	if res.LiftStats.Cached != 0 {
		t.Errorf("resample fresh-cache LiftStats.Cached = %d, want 0", res.LiftStats.Cached)
	}
	if res.LiftStats.Lifted != total {
		t.Errorf("resample LiftStats.Lifted = %d, want %d (must not be zeroed)", res.LiftStats.Lifted, total)
	}
}

// TestDiscardSinkSuppressesAllLinesButDropsSurvive proves the io.Discard path:
// a server passes io.Discard as the sink, so NOTHING reaches stderr, yet
// Result.Drops still carries the per-paragraph diagnostic family for the JSON
// envelope. This is the structural guarantee that the diag sink and Result.Drops
// are not alternatives — the family is BOTH written AND returned.
func TestDiscardSinkSuppressesAllLinesButDropsSurvive(t *testing.T) {
	// Capture with a buffer to know what WOULD have been written.
	var visible bytes.Buffer
	resVisible, err := Check(context.Background(), "spec.md", []byte(goldenContent), Options{
		SampleCount: 1,
		NoCache:     true,
		SolveBinary: "/nonexistent/z3-force-absent",
	}, goldenClient{}, &visible)
	if err != nil {
		t.Fatalf("visible Check error: %v", err)
	}
	if visible.Len() == 0 {
		t.Fatalf("expected the fixture to emit diagnostic lines to a real sink")
	}

	// Now the same run with io.Discard: zero bytes escape, Drops identical.
	resDiscard, err := Check(context.Background(), "spec.md", []byte(goldenContent), Options{
		SampleCount: 1,
		NoCache:     true,
		SolveBinary: "/nonexistent/z3-force-absent",
	}, goldenClient{}, io.Discard)
	if err != nil {
		t.Fatalf("discard Check error: %v", err)
	}

	if len(resDiscard.Drops) != len(resVisible.Drops) {
		t.Fatalf("io.Discard must not change Result.Drops: discard=%d visible=%d", len(resDiscard.Drops), len(resVisible.Drops))
	}
	if len(resDiscard.Drops) == 0 {
		t.Fatalf("expected Result.Drops to carry the family under io.Discard, got none")
	}
	for i := range resDiscard.Drops {
		if resDiscard.Drops[i] != resVisible.Drops[i] {
			t.Errorf("drop[%d] differs between discard and visible sinks:\n discard=%+v\n visible=%+v", i, resDiscard.Drops[i], resVisible.Drops[i])
		}
	}
}

// TestCheckReturnsGradedResult is the focused happy-path proof: a stub-backed
// Check returns the lifted document and the coverage-loss inputs, with no
// confidence filtering applied (that stays in the caller).
func TestCheckReturnsGradedResult(t *testing.T) {
	res, err := Check(context.Background(), "spec.md", []byte(goldenContent), Options{
		SampleCount:     1,
		NoCache:         true,
		NormalizeActors: true,
		SolveBinary:     "/nonexistent/z3-force-absent",
	}, goldenClient{}, io.Discard)
	if err != nil {
		t.Fatalf("Check error: %v", err)
	}
	if len(res.Document.Paragraphs) != 2 {
		t.Fatalf("expected 2 lifted paragraphs, got %d", len(res.Document.Paragraphs))
	}
	if res.Document.SourceFile != "spec.md" {
		t.Errorf("Document.SourceFile = %q, want spec.md", res.Document.SourceFile)
	}
	if res.CoverageLoss.TotalParagraphs != 2 {
		t.Errorf("CoverageLoss.TotalParagraphs = %d, want 2", res.CoverageLoss.TotalParagraphs)
	}
	// P1 (non-EARS) is the single genuine drop; the lift_incomplete advisory on
	// P2 must NOT count toward DistinctDropped.
	if res.CoverageLoss.DistinctDropped != 1 {
		t.Errorf("CoverageLoss.DistinctDropped = %d, want 1 (advisory excluded)", res.CoverageLoss.DistinctDropped)
	}
	if res.CoverageLoss.Threshold != CoverageLossThreshold {
		t.Errorf("CoverageLoss.Threshold = %v, want %v", res.CoverageLoss.Threshold, CoverageLossThreshold)
	}
}
