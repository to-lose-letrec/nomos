package lift

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// fakeClient is an in-process LLMClient that returns a fixed response per
// hash. Used by unit tests; for fixture-driven testing, StubClient with
// .nomos/stub-lifts/ is the production-shaped path.
type fakeClient struct {
	responses map[string]string
	calls     int
	err       error
}

func (f *fakeClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	_ = vocab
	f.calls++
	if f.err != nil {
		return "", f.err
	}
	if r, ok := f.responses[chunk.Hash]; ok {
		return r, nil
	}
	return `{"hash":"unknown","start_line":1,"end_line":1,"text":"","constraints":[]}`, nil
}

func TestLiftCacheHitProducesDeterministicOutput(t *testing.T) {
	dir := t.TempDir()
	chunk := parse.Chunk{
		SourceFile: "spec.md",
		Hash:       "deadbeef000000000000000000000000000000000000000000000000deadbeef",
		StartLine:  1,
		EndLine:    1,
		Text:       "The system shall log.",
	}
	resp := mustJSON(dsl.Paragraph{
		Hash: chunk.Hash, StartLine: 1, EndLine: 1, Text: chunk.Text,
		Constraints: []dsl.Constraint{
			{ID: chunk.Hash + ":0", Kind: dsl.KindObligation, Actor: "system", Action: "log"},
		},
	})
	fc := &fakeClient{responses: map[string]string{chunk.Hash: resp}}
	// SampleCount=1 disables the agreement gate so this test exercises
	// cache behaviour, not gate behaviour. (Agreement is covered by
	// TestAgreementCacheHitSkipsSampling in agreement_test.go.)
	opts := Options{CacheDir: dir, LLMClient: fc, SampleCount: 1}

	res, err := Lift(context.Background(), []parse.Chunk{chunk}, opts)
	doc1 := res.Document
	diags1 := res.Diagnostics
	if err != nil {
		t.Fatalf("first Lift: %v", err)
	}
	if len(diags1) != 0 {
		t.Errorf("expected no diagnostics on clean lift, got %+v", diags1)
	}
	if fc.calls != 1 {
		t.Errorf("expected 1 LLM call on first run (SampleCount=1), got %d", fc.calls)
	}

	// Second run should be a cache hit; LLM must not be invoked again.
	res, err = Lift(context.Background(), []parse.Chunk{chunk}, opts)
	doc2 := res.Document
	if err != nil {
		t.Fatalf("second Lift: %v", err)
	}
	if fc.calls != 1 {
		t.Errorf("expected cache hit on second run; got %d total LLM calls", fc.calls)
	}

	// Byte-identical output across runs.
	b1, _ := json.Marshal(doc1)
	b2, _ := json.Marshal(doc2)
	if string(b1) != string(b2) {
		t.Errorf("documents differ across runs:\nrun1=%s\nrun2=%s", b1, b2)
	}
}

func TestLiftCacheInvalidatesOnSchemaMismatch(t *testing.T) {
	dir := t.TempDir()
	hash := "cafef00d00000000000000000000000000000000000000000000000000000000"
	// Plant a cache file with an old schema version.
	stale := cachedEntry{
		SchemaVersion: "vNOPE",
		Paragraph:     dsl.Paragraph{Hash: hash, Text: "old"},
	}
	bs, _ := json.Marshal(stale)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	chunk := parse.Chunk{
		SourceFile: "spec.md", Hash: hash, StartLine: 1, EndLine: 1, Text: "fresh prose",
	}
	resp := mustJSON(dsl.Paragraph{Hash: hash, StartLine: 1, EndLine: 1, Text: chunk.Text})
	fc := &fakeClient{responses: map[string]string{hash: resp}}
	// Seed the stale entry at the SAME fingerprint+hash path the Lift call
	// below will read (identity from fc, SampleCount=1, default mode),
	// so the test exercises schema-version invalidation, not a fingerprint
	// miss.
	fp := liftFingerprint(fc, nil, canon.Census{}, 1, "")
	if err := os.WriteFile(cachePath(dir, fp, hash), bs, 0o644); err != nil {
		t.Fatalf("seed cache: %v", err)
	}
	// SampleCount=1 isolates the schema-mismatch behaviour from the
	// agreement gate's call-count multiplier.
	if _, err := Lift(context.Background(), []parse.Chunk{chunk}, Options{CacheDir: dir, LLMClient: fc, SampleCount: 1}); err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if fc.calls != 1 {
		t.Errorf("expected LLM to be called when cached schema version mismatches; got %d calls", fc.calls)
	}
}

func TestLiftDropsLiftWithUnparseableJSON(t *testing.T) {
	dir := t.TempDir()
	chunk := parse.Chunk{
		SourceFile: "spec.md",
		Hash:       "f00f00f000000000000000000000000000000000000000000000000000000000",
		StartLine:  1, EndLine: 1, Text: "noise",
	}
	fc := &fakeClient{responses: map[string]string{chunk.Hash: "this is not json"}}
	res, err := Lift(context.Background(), []parse.Chunk{chunk}, Options{CacheDir: dir, LLMClient: fc})
	doc := res.Document
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(doc.Paragraphs) != 1 {
		t.Fatalf("expected 1 shell paragraph, got %d", len(doc.Paragraphs))
	}
	if len(doc.Paragraphs[0].Constraints) != 0 {
		t.Errorf("expected zero constraints on unparseable lift, got %+v", doc.Paragraphs[0].Constraints)
	}
	if len(diags) != 1 || diags[0].Reason != "llm_response_unparseable" {
		t.Errorf("expected one llm_response_unparseable diagnostic, got %+v", diags)
	}
}

func TestLiftPropagatesLLMError(t *testing.T) {
	dir := t.TempDir()
	chunk := parse.Chunk{
		SourceFile: "spec.md",
		Hash:       "abc1230000000000000000000000000000000000000000000000000000000000",
		StartLine:  1, EndLine: 1, Text: "noise",
	}
	fc := &fakeClient{err: errFake}
	res, err := Lift(context.Background(), []parse.Chunk{chunk}, Options{CacheDir: dir, LLMClient: fc})
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift should not abort on per-paragraph LLM error: %v", err)
	}
	if len(diags) != 1 || diags[0].Reason != "llm_error" {
		t.Errorf("expected llm_error diagnostic, got %+v", diags)
	}
}

// TestDroppedLiftNotCachedAsClean pins the cache cardinal-sin fix: a DROPPED lift must
// NOT be cached, because the cache entry carries no diagnostic — a cache hit would serve
// the empty shell as a CLEAN lift, losing the drop and falsely counting the paragraph
// "checked" (a 0%-checkable spec then reads as consistent/100%-checkable on a warm cache).
// So a re-run must RE-LIFT the dropped paragraph and RE-DROP it, not serve it clean.
func TestDroppedLiftNotCachedAsClean(t *testing.T) {
	dir := t.TempDir()
	chunk := parse.Chunk{SourceFile: "spec.md", Hash: "abc1230000000000000000000000000000000000000000000000000000000000", StartLine: 1, EndLine: 1, Text: "noise"}
	fc := &fakeClient{err: errFake}

	res1, err := Lift(context.Background(), []parse.Chunk{chunk}, Options{CacheDir: dir, LLMClient: fc})
	if err != nil {
		t.Fatalf("run 1: %v", err)
	}
	if len(res1.Diagnostics) != 1 {
		t.Fatalf("run 1: a failed lift must drop, got %+v", res1.Diagnostics)
	}
	calls1 := fc.calls

	res2, err := Lift(context.Background(), []parse.Chunk{chunk}, Options{CacheDir: dir, LLMClient: fc})
	if err != nil {
		t.Fatalf("run 2: %v", err)
	}
	if len(res2.Diagnostics) != 1 {
		t.Fatal("THE CACHE CARDINAL SIN: run 2 served the dropped lift as a CLEAN empty paragraph from cache — the drop was lost")
	}
	if fc.calls <= calls1 {
		t.Errorf("run 2 must RE-LIFT the dropped paragraph (a drop is not cached), got calls %d→%d", calls1, fc.calls)
	}
}

func TestLiftRequiresLLMClient(t *testing.T) {
	if _, err := Lift(context.Background(), nil, Options{}); err != ErrNoLLMClient {
		t.Errorf("expected ErrNoLLMClient, got %v", err)
	}
}

func TestStubClientReadsFixture(t *testing.T) {
	stubDir := t.TempDir()
	hash := "1111111111111111111111111111111111111111111111111111111111111111"
	payload := `{"hash":"` + hash + `","start_line":1,"end_line":1,"text":"x","constraints":[]}`
	if err := os.WriteFile(filepath.Join(stubDir, hash+".json"), []byte(payload), 0o644); err != nil {
		t.Fatalf("seed stub: %v", err)
	}
	stub := &StubClient{StubDir: stubDir}
	chunk := parse.Chunk{Hash: hash}
	out, err := stub.Lift(context.Background(), chunk, nil, "schema")
	if err != nil {
		t.Fatalf("StubClient.Lift: %v", err)
	}
	if out != payload {
		t.Errorf("stub returned %q, want %q", out, payload)
	}
}

func TestStubClientMissReportsPath(t *testing.T) {
	stub := &StubClient{StubDir: t.TempDir()}
	hash := "2222222222222222222222222222222222222222222222222222222222222222"
	_, err := stub.Lift(context.Background(), parse.Chunk{Hash: hash}, nil, "schema")
	if err == nil {
		t.Fatalf("expected ErrStubMiss, got nil")
	}
}

func mustJSON(v any) string {
	bs, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(bs)
}

// TestLiftCacheHitsCounter pins the additive LiftResult.CacheHits counter: a
// fresh-cache run lifts every paragraph (CacheHits==0), and an identical second
// run over the same warm cache serves every paragraph from cache
// (CacheHits==len(chunks)). The counter must never change the Document.
func TestLiftCacheHitsCounter(t *testing.T) {
	dir := t.TempDir()
	chunks := []parse.Chunk{
		{SourceFile: "spec.md", Hash: "aa00000000000000000000000000000000000000000000000000000000000000", StartLine: 1, EndLine: 1, Text: "The system shall log."},
		{SourceFile: "spec.md", Hash: "bb00000000000000000000000000000000000000000000000000000000000000", StartLine: 2, EndLine: 2, Text: "The client must not retry."},
	}
	responses := map[string]string{}
	for i, c := range chunks {
		responses[c.Hash] = mustJSON(dsl.Paragraph{
			Hash: c.Hash, StartLine: c.StartLine, EndLine: c.EndLine, Text: c.Text,
			Constraints: []dsl.Constraint{
				{ID: c.Hash + ":0", Kind: dsl.KindObligation, Actor: "system", Action: "act" + string(rune('a'+i))},
			},
		})
	}
	fc := &fakeClient{responses: responses}
	opts := Options{CacheDir: dir, LLMClient: fc, SampleCount: 1}

	// Fresh cache: every paragraph is lifted, none served from cache.
	res1, err := Lift(context.Background(), chunks, opts)
	if err != nil {
		t.Fatalf("first Lift: %v", err)
	}
	if res1.CacheHits != 0 {
		t.Errorf("fresh-cache CacheHits = %d, want 0", res1.CacheHits)
	}

	// Warm cache: identical run, every paragraph served from cache.
	res2, err := Lift(context.Background(), chunks, opts)
	if err != nil {
		t.Fatalf("second Lift: %v", err)
	}
	if res2.CacheHits != len(chunks) {
		t.Errorf("warm-cache CacheHits = %d, want %d", res2.CacheHits, len(chunks))
	}

	// The counter is instrumentation only: the document is byte-identical.
	b1, _ := json.Marshal(res1.Document)
	b2, _ := json.Marshal(res2.Document)
	if string(b1) != string(b2) {
		t.Errorf("documents differ across runs:\nrun1=%s\nrun2=%s", b1, b2)
	}
}

// TestLiftParsesWhenAll is the B5 parse-level guard: a constraint emitted by
// the model carrying the conjunctive antecedent field "when_all" (an array of
// {variable, op, value} condition objects — the same shape as the single-
// condition "when") must round-trip through the lift's JSON parse path
// (unmarshalLiftedParagraph) into a dsl.Constraint whose WhenAll slice holds the
// expected atoms, in order. This exercises the model-facing structured-output
// schema (dsl.JSONSchema(), including "when_all") end-to-end at the
// parse boundary WITHOUT a live LLM. The worked example added to the lift prompt
// (lift.go fewShotExamples) uses exactly this shape, so the schema, the prompt
// example, and the parser are mutually consistent here.
func TestLiftParsesWhenAll(t *testing.T) {
	const hash = "abc1230000000000000000000000000000000000000000000000000000abc123"
	raw := []byte(`{
  "hash": "` + hash + `",
  "start_line": 1,
  "end_line": 1,
  "text": "A cache shall store a response when it is smaller than 1 MiB and not marked no-store.",
  "constraints": [
    {"id": "` + hash + `:0", "kind": "obligation", "actor": "cache", "action": "store a response",
     "when_all": [
       {"variable": "size_lt_1mib", "op": "==", "value": "true"},
       {"variable": "cache_control", "op": "!=", "value": "no_store"}
     ]}
  ]
}`)

	var p dsl.Paragraph
	if err := unmarshalLiftedParagraph(raw, &p); err != nil {
		t.Fatalf("unmarshalLiftedParagraph(when_all): %v", err)
	}
	if len(p.Constraints) != 1 {
		t.Fatalf("expected 1 constraint, got %d", len(p.Constraints))
	}
	c := p.Constraints[0]
	if c.When != nil {
		t.Errorf("single When must be nil when only when_all is set, got %+v", c.When)
	}
	want := []dsl.Condition{
		{Variable: "size_lt_1mib", Op: dsl.Op("=="), Value: "true"},
		{Variable: "cache_control", Op: dsl.Op("!="), Value: "no_store"},
	}
	if len(c.WhenAll) != len(want) {
		t.Fatalf("expected %d when_all atoms, got %d (%+v)", len(want), len(c.WhenAll), c.WhenAll)
	}
	for i, w := range want {
		got := c.WhenAll[i]
		if got.Variable != w.Variable || got.Op != w.Op || got.Value != w.Value {
			t.Errorf("when_all[%d] = %+v, want %+v", i, got, w)
		}
	}
}

var errFake = stringErr("fake llm error")

type stringErr string

func (s stringErr) Error() string { return string(s) }
