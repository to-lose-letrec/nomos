package lift

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// sequentialClient returns successive responses from `responses` on
// successive Lift calls, regardless of the chunk hash. This is the
// natural test fixture for N-sample agreement: the same chunk yields
// different lifts across calls.
type sequentialClient struct {
	responses []string
	failOn    int // 1-indexed; if 0, never fail
	err       error
	calls     int
}

func (s *sequentialClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	_ = vocab
	s.calls++
	if s.failOn != 0 && s.calls == s.failOn {
		if s.err == nil {
			return "", errors.New("forced sample failure")
		}
		return "", s.err
	}
	idx := s.calls - 1
	if idx >= len(s.responses) {
		idx = len(s.responses) - 1
	}
	return s.responses[idx], nil
}

func paragraphJSON(hash string, constraints []dsl.Constraint) string {
	p := dsl.Paragraph{
		Hash: hash, StartLine: 1, EndLine: 1, Text: "x",
		Constraints: constraints,
	}
	bs, err := json.Marshal(p)
	if err != nil {
		panic(err)
	}
	return string(bs)
}

func cHash(action string) string {
	return "p1hash:" + action
}

func obligationOn(action string) dsl.Constraint {
	return dsl.Constraint{
		ID:     cHash(action),
		Kind:   dsl.KindObligation,
		Actor:  "system",
		Action: action,
	}
}

func chunkOne() parse.Chunk {
	return parse.Chunk{
		SourceFile: "spec.md",
		Hash:       "p1hash00000000000000000000000000000000000000000000000000000000",
		StartLine:  1, EndLine: 1, Text: "The system shall log.",
	}
}

func TestAgreementAllSame(t *testing.T) {
	resp := paragraphJSON("p1", []dsl.Constraint{obligationOn("log")})
	fc := &sequentialClient{responses: []string{resp, resp, resp}}
	opts := Options{
		CacheDir:  t.TempDir(),
		LLMClient: fc,
	}
	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	doc := res.Document
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics, got %+v", diags)
	}
	if fc.calls != 3 {
		t.Errorf("expected 3 LLM calls (one per sample), got %d", fc.calls)
	}
	if len(doc.Paragraphs) != 1 || len(doc.Paragraphs[0].Constraints) != 1 {
		t.Fatalf("unexpected document shape: %+v", doc)
	}
	if doc.Paragraphs[0].Constraints[0].Action != "log" {
		t.Errorf("expected action=log, got %q", doc.Paragraphs[0].Constraints[0].Action)
	}
	ag := doc.Paragraphs[0].Agreement
	if ag == nil {
		t.Fatalf("expected Agreement set on a graded (n>1) unanimous lift")
	}
	if ag.Ratio != 1.0 || ag.Agreed != 3 || ag.Samples != 3 {
		t.Errorf("expected Ratio=1.0 Agreed=3 Samples=3, got %+v", ag)
	}
}

func TestAgreementOrderInvariant(t *testing.T) {
	a := obligationOn("a")
	b := obligationOn("b")
	r1 := paragraphJSON("p1", []dsl.Constraint{a, b})
	r2 := paragraphJSON("p1", []dsl.Constraint{b, a}) // swapped order
	r3 := paragraphJSON("p1", []dsl.Constraint{a, b})
	fc := &sequentialClient{responses: []string{r1, r2, r3}}
	opts := Options{CacheDir: t.TempDir(), LLMClient: fc}
	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 0 {
		t.Errorf("constraint order should not count as disagreement; diagnostics: %+v", diags)
	}
}

// TestAgreementConstraintCountDiffers: a 2/1 split on constraint count.
// Grade-don't-gate means the paragraph is emitted (not dropped) carrying
// the plurality group's representative and a sub-1.0 agreement ratio.
func TestAgreementConstraintCountDiffers(t *testing.T) {
	r1 := paragraphJSON("p1", []dsl.Constraint{obligationOn("log")})
	r2 := paragraphJSON("p1", []dsl.Constraint{obligationOn("log"), obligationOn("audit")})
	r3 := paragraphJSON("p1", []dsl.Constraint{obligationOn("log")})
	fc := &sequentialClient{responses: []string{r1, r2, r3}}
	opts := Options{CacheDir: t.TempDir(), LLMClient: fc}
	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	doc := res.Document
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 0 {
		t.Fatalf("disagreement should no longer drop; expected no diagnostics, got %+v", diags)
	}
	p := doc.Paragraphs[0]
	// Plurality is the 2-vote single-"log" group.
	if len(p.Constraints) != 1 || p.Constraints[0].Action != "log" {
		t.Errorf("expected plurality (single log constraint), got %+v", p.Constraints)
	}
	if p.Agreement == nil {
		t.Fatalf("expected Agreement to be set on a graded lift")
	}
	if p.Agreement.Agreed != 2 || p.Agreement.Samples != 3 {
		t.Errorf("expected Agreed=2 Samples=3, got %+v", p.Agreement)
	}
	if p.Agreement.Ratio < 0.66 || p.Agreement.Ratio > 0.67 {
		t.Errorf("expected ratio ~0.667, got %v", p.Agreement.Ratio)
	}
}

func TestAgreementActionStringDiffers(t *testing.T) {
	// A failure mode seen in practice: same concept lifted with and
	// without the object phrase. Grade-don't-gate: the 2-vote "respond"
	// group wins the plurality and is emitted with a sub-1.0 ratio.
	r1 := paragraphJSON("p1", []dsl.Constraint{obligationOn("respond")})
	r2 := paragraphJSON("p1", []dsl.Constraint{obligationOn("respond to a request")})
	r3 := paragraphJSON("p1", []dsl.Constraint{obligationOn("respond")})
	fc := &sequentialClient{responses: []string{r1, r2, r3}}
	opts := Options{CacheDir: t.TempDir(), LLMClient: fc}
	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	doc := res.Document
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 0 {
		t.Fatalf("disagreement should no longer drop; got %+v", diags)
	}
	p := doc.Paragraphs[0]
	if len(p.Constraints) != 1 || p.Constraints[0].Action != "respond" {
		t.Errorf("expected plurality action=respond, got %+v", p.Constraints)
	}
	if p.Agreement == nil || p.Agreement.Agreed != 2 || p.Agreement.Samples != 3 {
		t.Errorf("expected Agreed=2 Samples=3, got %+v", p.Agreement)
	}
}

func TestAgreementKindDiffers(t *testing.T) {
	obligation := obligationOn("log")
	prohibition := dsl.Constraint{
		ID:     "p1:0",
		Kind:   dsl.KindProhibition,
		Actor:  "system",
		Action: "log",
	}
	r1 := paragraphJSON("p1", []dsl.Constraint{obligation})
	r2 := paragraphJSON("p1", []dsl.Constraint{prohibition})
	r3 := paragraphJSON("p1", []dsl.Constraint{obligation})
	fc := &sequentialClient{responses: []string{r1, r2, r3}}
	opts := Options{CacheDir: t.TempDir(), LLMClient: fc}
	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	doc := res.Document
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 0 {
		t.Fatalf("disagreement should no longer drop; got %+v", diags)
	}
	p := doc.Paragraphs[0]
	// Plurality is the 2-vote obligation group.
	if len(p.Constraints) != 1 || p.Constraints[0].Kind != dsl.KindObligation {
		t.Errorf("expected plurality kind=obligation, got %+v", p.Constraints)
	}
	if p.Agreement == nil || p.Agreement.Agreed != 2 || p.Agreement.Samples != 3 {
		t.Errorf("expected Agreed=2 Samples=3, got %+v", p.Agreement)
	}
}

func TestAgreementSampleCountOne(t *testing.T) {
	// SampleCount=1 disables the gate; a single sample is accepted
	// unconditionally and only one LLM call is made.
	resp := paragraphJSON("p1", []dsl.Constraint{obligationOn("log")})
	fc := &sequentialClient{responses: []string{resp}}
	opts := Options{
		CacheDir:    t.TempDir(),
		LLMClient:   fc,
		SampleCount: 1,
	}
	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	doc := res.Document
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if fc.calls != 1 {
		t.Errorf("expected exactly 1 LLM call with SampleCount=1, got %d", fc.calls)
	}
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics, got %+v", diags)
	}
	if len(doc.Paragraphs[0].Constraints) != 1 {
		t.Errorf("expected the single sample to be accepted; got %+v", doc.Paragraphs)
	}
	if doc.Paragraphs[0].Agreement != nil {
		t.Errorf("n==1 disables the gate; Agreement should stay nil (ungraded), got %+v", doc.Paragraphs[0].Agreement)
	}
}

// TestAgreementStrictOneSampleFails: strict mode, when asked for, still drops
// the paragraph on the first failed sample.
func TestAgreementStrictOneSampleFails(t *testing.T) {
	resp := paragraphJSON("p1", []dsl.Constraint{obligationOn("log")})
	fc := &sequentialClient{
		responses: []string{resp, resp, resp},
		failOn:    2, // second sample errors
	}
	opts := Options{CacheDir: t.TempDir(), LLMClient: fc, AgreementMode: AgreementStrict}
	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	doc := res.Document
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 1 || diags[0].Reason != "llm_error" {
		t.Fatalf("expected llm_error diagnostic when a sample errors, got %+v", diags)
	}
	if !strings.Contains(diags[0].Detail, "sample 2") {
		t.Errorf("expected detail to cite the failing sample number, got %q", diags[0].Detail)
	}
	// A genuine sample error still drops: shell carries no constraints
	// and is not graded.
	p := doc.Paragraphs[0]
	if len(p.Constraints) != 0 {
		t.Errorf("dropped lift should carry no constraints, got %+v", p.Constraints)
	}
	if p.Agreement != nil {
		t.Errorf("a dropped (errored) lift should not be graded, got %+v", p.Agreement)
	}
}

// TestAgreementEvenSplitPicksDeterministically: a 1/1/1 split where no
// group has a plurality. The tie-break must pick exactly one group
// deterministically (the signature that sorts first), emit it, and record
// the low 1/3 ratio. Running with the three responses in different arrival
// orders must select the same representative.
func TestAgreementEvenSplitPicksDeterministically(t *testing.T) {
	a := paragraphJSON("p1", []dsl.Constraint{obligationOn("alpha")})
	b := paragraphJSON("p1", []dsl.Constraint{obligationOn("bravo")})
	c := paragraphJSON("p1", []dsl.Constraint{obligationOn("charlie")})

	// CanonicalConstraintKey is "kind|actor|action|..."; with identical
	// kind/actor the action governs sort order, so "alpha" sorts first.
	want := "alpha"

	orders := [][]string{
		{a, b, c},
		{c, b, a},
		{b, c, a},
	}
	for i, order := range orders {
		fc := &sequentialClient{responses: order}
		opts := Options{CacheDir: t.TempDir(), LLMClient: fc}
		res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
		doc := res.Document
		diags := res.Diagnostics
		if err != nil {
			t.Fatalf("order %d: Lift: %v", i, err)
		}
		if len(diags) != 0 {
			t.Fatalf("order %d: even split should grade, not drop; got %+v", i, diags)
		}
		p := doc.Paragraphs[0]
		if len(p.Constraints) != 1 || p.Constraints[0].Action != want {
			t.Errorf("order %d: expected deterministic pick action=%q, got %+v", i, want, p.Constraints)
		}
		if p.Agreement == nil {
			t.Fatalf("order %d: expected Agreement set", i)
		}
		if p.Agreement.Agreed != 1 || p.Agreement.Samples != 3 {
			t.Errorf("order %d: expected Agreed=1 Samples=3, got %+v", i, p.Agreement)
		}
		if p.Agreement.Ratio < 0.33 || p.Agreement.Ratio > 0.34 {
			t.Errorf("order %d: expected ratio ~0.333, got %v", i, p.Agreement.Ratio)
		}
	}
}

func TestAgreementTimingDisagreementShowsIntegers(t *testing.T) {
	// Three samples with the same Bound but different MaxSec values. The
	// disagreement *summary* (produced by ConstraintsAgree) must show integer values, not Go pointer
	// addresses. Locks renderTiming in place. Driven against
	// ConstraintsAgree directly now that the lift gate grades rather than
	// dropping on disagreement.
	thirty := 30
	sixty := 60
	ninety := 90
	mk := func(maxSec *int) dsl.Paragraph {
		return dsl.Paragraph{Constraints: []dsl.Constraint{{
			ID:     "p1:0",
			Kind:   dsl.KindObligation,
			Actor:  "system",
			Action: "respond",
			Timing: &dsl.Timing{Bound: dsl.BoundWithin, MaxSec: maxSec},
		}}}
	}
	agree, detail := ConstraintsAgree([]dsl.Paragraph{mk(&thirty), mk(&sixty), mk(&ninety)})
	if agree {
		t.Fatalf("expected ConstraintsAgree to report disagreement")
	}
	if strings.Contains(detail, "0x") {
		t.Errorf("detail leaks pointer addresses (0x...): %s", detail)
	}
	for _, want := range []string{"Max:30", "Max:60", "Max:90"} {
		if !strings.Contains(detail, want) {
			t.Errorf("detail missing %q; got: %s", want, detail)
		}
	}
}

// majority-mode tests. Locks in (CB): tolerate up to floor(N/2)
// per-sample errors, require ceil(N/2) successful samples to
// canonical-agree.

func TestAgreementMajorityAllSame(t *testing.T) {
	resp := paragraphJSON("p1", []dsl.Constraint{obligationOn("log")})
	fc := &sequentialClient{responses: []string{resp, resp, resp}}
	opts := Options{
		CacheDir:      t.TempDir(),
		LLMClient:     fc,
		AgreementMode: AgreementMajority,
	}
	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	doc := res.Document
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics on clean majority lift, got %+v", diags)
	}
	if fc.calls != 3 {
		t.Errorf("expected 3 LLM calls, got %d", fc.calls)
	}
	ag := doc.Paragraphs[0].Agreement
	if ag == nil || ag.Ratio != 1.0 || ag.Agreed != 3 || ag.Samples != 3 {
		t.Errorf("expected unanimous Agreement Ratio=1.0 Agreed=3 Samples=3, got %+v", ag)
	}
}

// TestAgreementMajorityOneSampleErrors is the core relaxation: with
// 1 of 3 samples failing the LLM call, strict mode would drop the
// paragraph. Majority mode accepts as long as the other 2 succeed
// and agree.
func TestAgreementMajorityOneSampleErrors(t *testing.T) {
	resp := paragraphJSON("p1", []dsl.Constraint{obligationOn("log")})
	fc := &sequentialClient{
		responses: []string{resp, resp, resp},
		failOn:    2,
	}
	opts := Options{
		CacheDir:      t.TempDir(),
		LLMClient:     fc,
		AgreementMode: AgreementMajority,
	}
	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	doc := res.Document
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics — 2 of 3 succeeded and agreed, got %+v", diags)
	}
	if fc.calls != 3 {
		t.Errorf("expected all 3 calls attempted (no short-circuit on first error), got %d", fc.calls)
	}
	if len(doc.Paragraphs) != 1 || len(doc.Paragraphs[0].Constraints) != 1 {
		t.Fatalf("expected accepted lift with constraints; got %+v", doc)
	}
	// Only 2 of 3 samples succeeded. They agreed, but the failed sample
	// agreed with nothing, so the grade is taken over the 3 attempted.
	ag := doc.Paragraphs[0].Agreement
	if ag == nil || ag.Agreed != 2 || ag.Samples != 3 || ag.Ratio >= 1.0 {
		t.Errorf("expected Agreement over attempted samples Agreed=2 Samples=3 Ratio<1, got %+v", ag)
	}
}

// TestAgreementMajorityOneSampleDisagrees: with 3 successes but 1
// disagreeing on action, grade-don't-gate emits the plurality "log"
// group (2 votes) rather than dropping. The error-tolerance relaxation
// and the disagreement-grading both keep the paragraph; neither drops it.
func TestAgreementMajorityOneSampleDisagrees(t *testing.T) {
	r1 := paragraphJSON("p1", []dsl.Constraint{obligationOn("log")})
	r2 := paragraphJSON("p1", []dsl.Constraint{obligationOn("log_event")}) // drift
	r3 := paragraphJSON("p1", []dsl.Constraint{obligationOn("log")})
	fc := &sequentialClient{responses: []string{r1, r2, r3}}
	opts := Options{
		CacheDir:      t.TempDir(),
		LLMClient:     fc,
		AgreementMode: AgreementMajority,
	}
	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	doc := res.Document
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 0 {
		t.Fatalf("disagreement should grade, not drop, in majority mode; got %+v", diags)
	}
	p := doc.Paragraphs[0]
	if len(p.Constraints) != 1 || p.Constraints[0].Action != "log" {
		t.Errorf("expected plurality action=log, got %+v", p.Constraints)
	}
	if p.Agreement == nil || p.Agreement.Agreed != 2 || p.Agreement.Samples != 3 {
		t.Errorf("expected Agreed=2 Samples=3, got %+v", p.Agreement)
	}
}

// TestAgreementMajorityErrorsExceed: 2 of 3 errors means only 1
// successful sample. Drop with llm_error citing the count, since
// ceil(3/2)=2 successful samples are required.
func TestAgreementMajorityErrorsExceed(t *testing.T) {
	resp := paragraphJSON("p1", []dsl.Constraint{obligationOn("log")})
	// Custom client: fail on sample 1 AND sample 2; succeed only on
	// sample 3.
	fc := &sequentialClient{
		responses: []string{resp, resp, resp},
		failOn:    1, // only one failure-on
	}
	// Use a multi-failure client instead.
	mfc := &multiFailClient{responses: []string{resp, resp, resp}, failOn: map[int]bool{1: true, 2: true}}
	opts := Options{
		CacheDir:      t.TempDir(),
		LLMClient:     mfc,
		AgreementMode: AgreementMajority,
	}
	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 1 || diags[0].Reason != "llm_error" {
		t.Fatalf("expected llm_error diagnostic when too few succeed, got %+v", diags)
	}
	if !strings.Contains(diags[0].Detail, "only 1 succeeded") && !strings.Contains(diags[0].Detail, "majority requires") {
		t.Errorf("expected majority-threshold detail in diagnostic, got %q", diags[0].Detail)
	}
	_ = fc // not used; placate the linter
}

// TestAgreementStrictPreserved verifies that explicit AgreementStrict
// behaves exactly like the default — any per-sample failure drops.
func TestAgreementStrictPreserved(t *testing.T) {
	resp := paragraphJSON("p1", []dsl.Constraint{obligationOn("log")})
	fc := &sequentialClient{
		responses: []string{resp, resp, resp},
		failOn:    2,
	}
	opts := Options{
		CacheDir:      t.TempDir(),
		LLMClient:     fc,
		AgreementMode: AgreementStrict,
	}
	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 1 || diags[0].Reason != "llm_error" {
		t.Errorf("strict mode should drop on any per-sample error, got %+v", diags)
	}
	// strict mode short-circuits on first error → only 2 calls made
	if fc.calls != 2 {
		t.Errorf("strict mode should short-circuit on first error; got %d calls", fc.calls)
	}
}

// multiFailClient supports failing on multiple specific sample numbers,
// for tests that need >1 per-sample error among N calls.
type multiFailClient struct {
	responses []string
	failOn    map[int]bool // 1-indexed sample numbers that should error
	calls     int
}

func (m *multiFailClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	m.calls++
	if m.failOn[m.calls] {
		return "", errors.New("forced sample failure")
	}
	idx := m.calls - 1
	if idx >= len(m.responses) {
		idx = len(m.responses) - 1
	}
	return m.responses[idx], nil
}

// TestRetainSamplesKeepsDisagreeingSamples: with RetainSamples=true and a
// 2/1 split, the retained map must carry ALL successful samples — the
// plurality "log" pair AND the disagreeing "audit" sample — not just the
// plurality representative that landed in the Document. Each retained
// sample must carry the chunk's normalised provenance so a resampled
// document is well-formed.
func TestRetainSamplesKeepsDisagreeingSamples(t *testing.T) {
	r1 := paragraphJSON("p1", []dsl.Constraint{obligationOn("log")})
	r2 := paragraphJSON("p1", []dsl.Constraint{obligationOn("audit")}) // disagrees
	r3 := paragraphJSON("p1", []dsl.Constraint{obligationOn("log")})
	fc := &sequentialClient{responses: []string{r1, r2, r3}}
	chunk := chunkOne()
	opts := Options{CacheDir: t.TempDir(), LLMClient: fc, RetainSamples: true}

	res, err := Lift(context.Background(), []parse.Chunk{chunk}, opts)
	doc := res.Document
	diags := res.Diagnostics
	retained := res.Samples
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 0 {
		t.Fatalf("grade-don't-gate: expected no diagnostics, got %+v", diags)
	}
	// The Document still carries only the plurality representative.
	if len(doc.Paragraphs[0].Constraints) != 1 || doc.Paragraphs[0].Constraints[0].Action != "log" {
		t.Errorf("expected plurality (log) in document, got %+v", doc.Paragraphs[0].Constraints)
	}

	samples, ok := retained[chunk.Hash]
	if !ok {
		t.Fatalf("expected retained samples keyed by chunk hash %q; got keys %v", chunk.Hash, keysOf(retained))
	}
	if len(samples) != 3 {
		t.Fatalf("expected all 3 successful samples retained, got %d", len(samples))
	}
	// The disagreeing "audit" sample must be present, not just the plurality.
	actions := map[string]int{}
	for _, s := range samples {
		if len(s.Constraints) != 1 {
			t.Fatalf("each retained sample should have 1 constraint, got %+v", s.Constraints)
		}
		actions[s.Constraints[0].Action]++
		// Each retained sample must carry normalised provenance identical
		// to the plurality paragraph.
		if s.Hash != chunk.Hash || s.SourceFile != chunk.SourceFile ||
			s.StartLine != chunk.StartLine || s.EndLine != chunk.EndLine || s.Text != chunk.Text {
			t.Errorf("retained sample provenance not normalised from chunk: got Hash=%q SourceFile=%q Start=%d End=%d Text=%q",
				s.Hash, s.SourceFile, s.StartLine, s.EndLine, s.Text)
		}
	}
	if actions["log"] != 2 || actions["audit"] != 1 {
		t.Errorf("expected 2 log + 1 audit among retained samples, got %v", actions)
	}
}

// TestRetainSamplesOffReturnsNil: the default (RetainSamples=false) must
// return a nil/empty retained map while producing an otherwise-identical
// Document and diagnostics.
func TestRetainSamplesOffReturnsNil(t *testing.T) {
	resp := paragraphJSON("p1", []dsl.Constraint{obligationOn("log")})
	fc := &sequentialClient{responses: []string{resp, resp, resp}}
	opts := Options{CacheDir: t.TempDir(), LLMClient: fc} // RetainSamples zero/false

	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	diags := res.Diagnostics
	retained := res.Samples
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics, got %+v", diags)
	}
	if len(retained) != 0 {
		t.Errorf("RetainSamples=false should yield nil/empty retained map, got %+v", retained)
	}
}

// TestRetainSamplesExcludesErroredSamples: in majority mode one sample
// errors (failOn=2) while the other two succeed and agree. The retained
// set must contain only the 2 SUCCESSFUL samples — the errored one is
// excluded.
func TestRetainSamplesExcludesErroredSamples(t *testing.T) {
	resp := paragraphJSON("p1", []dsl.Constraint{obligationOn("log")})
	fc := &sequentialClient{
		responses: []string{resp, resp, resp},
		failOn:    2, // second sample errors
	}
	chunk := chunkOne()
	opts := Options{
		CacheDir:      t.TempDir(),
		LLMClient:     fc,
		AgreementMode: AgreementMajority,
		RetainSamples: true,
	}
	res, err := Lift(context.Background(), []parse.Chunk{chunk}, opts)
	diags := res.Diagnostics
	retained := res.Samples
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 0 {
		t.Fatalf("2 of 3 succeeded and agreed; expected no diagnostics, got %+v", diags)
	}
	samples := retained[chunk.Hash]
	if len(samples) != 2 {
		t.Fatalf("expected only the 2 successful samples retained (errored one excluded), got %d", len(samples))
	}
	for _, s := range samples {
		if len(s.Constraints) != 1 || s.Constraints[0].Action != "log" {
			t.Errorf("expected each retained sample to be the successful log lift, got %+v", s.Constraints)
		}
	}
}

func keysOf(m map[string][]dsl.Paragraph) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// --- Layer 3: bounded retry-with-feedback (repairLifter) ---

// repairClient implements both LLMClient and the unexported repairLifter
// capability. Each Lift returns badJSON; each LiftRepair returns repairJSON
// (unless repairBad is set, in which case it also returns invalid JSON).
// liftCalls / repairCalls count invocations for assertions.
type repairClient struct {
	badJSON     string
	repairJSON  string
	repairBad   bool
	liftCalls   int
	repairCalls int
}

func (r *repairClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	r.liftCalls++
	return r.badJSON, nil
}

func (r *repairClient) LiftRepair(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string, priorOutput string, validationErr string) (string, error) {
	r.repairCalls++
	if r.repairBad {
		return r.badJSON, nil
	}
	return r.repairJSON, nil
}

// noRepairClient implements ONLY LLMClient (no LiftRepair); every Lift
// returns invalid JSON. Used to prove the repair path is skipped for clients
// that don't implement repairLifter.
type noRepairClient struct {
	badJSON   string
	liftCalls int
}

func (n *noRepairClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	n.liftCalls++
	return n.badJSON, nil
}

// TestRepairRetryThenSucceeds: every Lift emits unparseable JSON, but the
// client implements repairLifter and LiftRepair returns valid JSON. The
// paragraph must lift successfully with no diagnostics.
func TestRepairRetryThenSucceeds(t *testing.T) {
	valid := paragraphJSON("p1", []dsl.Constraint{obligationOn("log")})
	rc := &repairClient{badJSON: "{not json", repairJSON: valid}
	opts := Options{CacheDir: t.TempDir(), LLMClient: rc}

	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	doc := res.Document
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 0 {
		t.Fatalf("repair-then-succeed should yield no diagnostics, got %+v", diags)
	}
	p := doc.Paragraphs[0]
	if len(p.Constraints) != 1 || p.Constraints[0].Action != "log" {
		t.Errorf("expected the repaired sample to be used (action=log), got %+v", p.Constraints)
	}
	// Default N=3 strict: every sample needs one repair.
	if rc.liftCalls != 3 || rc.repairCalls != 3 {
		t.Errorf("expected 3 Lift + 3 LiftRepair calls, got Lift=%d Repair=%d", rc.liftCalls, rc.repairCalls)
	}
}

// TestRepairAbsentStillDrops: a client that does NOT implement repairLifter
// drops with the unchanged llm_response_unparseable diagnostic.
func TestRepairAbsentStillDrops(t *testing.T) {
	nc := &noRepairClient{badJSON: "{not json"}
	opts := Options{CacheDir: t.TempDir(), LLMClient: nc, AgreementMode: AgreementStrict}

	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 1 || diags[0].Reason != "llm_response_unparseable" {
		t.Fatalf("expected unchanged llm_response_unparseable diagnostic, got %+v", diags)
	}
	// Strict short-circuits on the first unparseable sample → one Lift call.
	if nc.liftCalls != 1 {
		t.Errorf("strict should short-circuit on first unparseable sample, got %d Lift calls", nc.liftCalls)
	}
}

// TestRepairBoundedToOneAttempt: when LiftRepair ALSO returns invalid JSON,
// the sample still drops with the diagnostic, and LiftRepair is called
// exactly once for that sample (no internal retry loop). Uses SampleCount=1
// to isolate a single sample.
func TestRepairBoundedToOneAttempt(t *testing.T) {
	rc := &repairClient{badJSON: "{not json", repairBad: true}
	opts := Options{CacheDir: t.TempDir(), LLMClient: rc, SampleCount: 1}

	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 1 || diags[0].Reason != "llm_response_unparseable" {
		t.Fatalf("expected llm_response_unparseable diagnostic when repair also fails, got %+v", diags)
	}
	if rc.liftCalls != 1 {
		t.Errorf("expected exactly 1 Lift call (SampleCount=1), got %d", rc.liftCalls)
	}
	if rc.repairCalls != 1 {
		t.Errorf("repair must be bounded to exactly one attempt per sample, got %d", rc.repairCalls)
	}
}

func TestAgreementCacheHitSkipsSampling(t *testing.T) {
	// First run populates the cache (3 calls). Second run hits the cache
	// (0 calls). This locks in the determinacy property: the agreement
	// gate runs only on cache miss.
	resp := paragraphJSON("p1", []dsl.Constraint{obligationOn("log")})
	cacheDir := t.TempDir()
	fc := &sequentialClient{responses: []string{resp, resp, resp, resp, resp, resp}}
	opts := Options{CacheDir: cacheDir, LLMClient: fc}

	if _, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts); err != nil {
		t.Fatalf("first Lift: %v", err)
	}
	firstCalls := fc.calls
	if firstCalls != 3 {
		t.Errorf("expected 3 calls on first run, got %d", firstCalls)
	}

	if _, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts); err != nil {
		t.Fatalf("second Lift: %v", err)
	}
	if fc.calls != firstCalls {
		t.Errorf("expected cache hit (no additional calls) on second run, got %d additional", fc.calls-firstCalls)
	}
}

// TestAgreementDefaultToleratesOneFailedSample: with no mode set, one failed
// sample out of three does not cost the paragraph. The two that succeeded and
// agreed carry it, at a grade below unanimous.
func TestAgreementDefaultToleratesOneFailedSample(t *testing.T) {
	resp := paragraphJSON("p1", []dsl.Constraint{obligationOn("log")})
	fc := &sequentialClient{
		responses: []string{resp, resp, resp},
		failOn:    2,
	}
	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, Options{CacheDir: t.TempDir(), LLMClient: fc})
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(res.Diagnostics) != 0 {
		t.Fatalf("one failed sample of three must not drop the paragraph, got %+v", res.Diagnostics)
	}
	p := res.Document.Paragraphs[0]
	if len(p.Constraints) != 1 {
		t.Fatalf("expected the agreed reading, got %+v", p)
	}
	if p.Agreement == nil || p.Agreement.Agreed != 2 || p.Agreement.Samples != 3 {
		t.Errorf("expected 2 of 3, got %+v", p.Agreement)
	}
}

// TestAgreementDefaultDropsWhenMostSamplesFail: two failed samples of three
// leave too few to vote, so the paragraph is reported, never passed.
func TestAgreementDefaultDropsWhenMostSamplesFail(t *testing.T) {
	nc := &noRepairClient{badJSON: "{not json"}
	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, Options{CacheDir: t.TempDir(), LLMClient: nc})
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(res.Diagnostics) != 1 || res.Diagnostics[0].Reason != "llm_response_unparseable" {
		t.Fatalf("expected one llm_response_unparseable diagnostic, got %+v", res.Diagnostics)
	}
	if len(res.Document.Paragraphs[0].Constraints) != 0 {
		t.Errorf("a dropped paragraph carries no constraints, got %+v", res.Document.Paragraphs[0])
	}
}
