package canon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/ears"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// TestVocabCloneIsDeepCopy pins the deep-copy contract the session pin relies on:
// Clone returns a vocab with
// equal CONTENT but no shared mutable state, so mutating the clone never touches
// the original (and vice versa). CanonRef is a value type, so copying the map's
// entries is a complete deep copy. A nil receiver clones to nil.
func TestVocabCloneIsDeepCopy(t *testing.T) {
	orig := Vocab{
		"when full":     {Variable: "queue", Value: "full"},
		"in production": {Variable: "env", Value: "prod"},
	}
	cp := orig.Clone()
	if !reflect.DeepEqual(orig, cp) {
		t.Fatalf("clone differs in content: orig=%v clone=%v", orig, cp)
	}

	// Mutating the clone must not touch the original (independent backing map).
	cp["when full"] = CanonRef{Variable: "queue", Value: "empty"}
	cp["new phrase"] = CanonRef{Variable: "x", Value: "y"}
	if orig["when full"].Value != "full" {
		t.Errorf("mutating clone changed the original entry: %v", orig["when full"])
	}
	if _, ok := orig["new phrase"]; ok {
		t.Errorf("adding to clone leaked into the original")
	}

	if Vocab(nil).Clone() != nil {
		t.Errorf("a nil vocab must clone to nil")
	}
}

// fakeNormalizer captures the phrase list it was called with and
// returns a canned response.
type fakeNormalizer struct {
	calls      int
	gotPhrases []string
	response   string
	err        error
}

func (f *fakeNormalizer) Normalize(ctx context.Context, phrases []string, schema string) (string, error) {
	f.calls++
	f.gotPhrases = append([]string(nil), phrases...)
	if f.err != nil {
		return "", f.err
	}
	return f.response, nil
}

func chunkFromText(hash, text string) parse.Chunk {
	return parse.Chunk{
		SourceFile: "spec.md",
		Hash:       hash,
		StartLine:  1, EndLine: 1, Text: text,
	}
}

func TestBuildPipesPhrasesToNormalizer(t *testing.T) {
	resp := `{"aliases":[
		{"phrase":"a user signs in","variable":"signed_in","value":"true"}
	]}`
	fc := &fakeNormalizer{response: resp}
	chunks := []parse.Chunk{
		chunkFromText("h1", "When a user signs in, the system shall issue a token."),
	}
	vocab, _, err := Build(context.Background(), chunks, ears.Default, fc)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if fc.calls != 1 {
		t.Errorf("expected 1 Normalize call, got %d", fc.calls)
	}
	if len(fc.gotPhrases) != 1 || fc.gotPhrases[0] != "a user signs in" {
		t.Errorf("expected the EARS-extracted antecedent, got %v", fc.gotPhrases)
	}
	if got := vocab["a user signs in"]; got.Variable != "signed_in" || got.Value != "true" {
		t.Errorf("vocab entry wrong: %+v", got)
	}
}

func TestBuildDedupesAcrossChunks(t *testing.T) {
	resp := `{"aliases":[{"phrase":"the cache is full","variable":"cache","value":"full"}]}`
	fc := &fakeNormalizer{response: resp}
	chunks := []parse.Chunk{
		chunkFromText("h1", "When the cache is full, the system shall evict the LRU entry."),
		chunkFromText("h2", "When the cache is full, the system shall emit a warning."),
	}
	_, _, err := Build(context.Background(), chunks, ears.Default, fc)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(fc.gotPhrases) != 1 {
		t.Errorf("expected dedup to a single phrase, got %v", fc.gotPhrases)
	}
}

func TestBuildEmptyChunksNoLLMCall(t *testing.T) {
	fc := &fakeNormalizer{}
	chunks := []parse.Chunk{
		// Ubiquitous — no antecedent.
		chunkFromText("h1", "The system shall log every request."),
		// Non-EARS — falls through silently.
		chunkFromText("h2", "Users occasionally see a spinner."),
	}
	vocab, _, err := Build(context.Background(), chunks, ears.Default, fc)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if fc.calls != 0 {
		t.Errorf("expected 0 Normalize calls when no antecedents present, got %d", fc.calls)
	}
	if len(vocab) != 0 {
		t.Errorf("expected empty vocab, got %+v", vocab)
	}
}

func TestBuildCachedRoundtrip(t *testing.T) {
	resp := `{"aliases":[{"phrase":"the cache is full","variable":"cache","value":"full"}]}`
	fc := &fakeNormalizer{response: resp}
	cacheDir := t.TempDir()
	chunks := []parse.Chunk{
		chunkFromText("h1", "When the cache is full, the system shall evict the LRU entry."),
	}
	v1, _, err := BuildCached(context.Background(), chunks, ears.Default, fc, cacheDir, false)
	if err != nil {
		t.Fatalf("first BuildCached: %v", err)
	}
	if fc.calls != 1 {
		t.Errorf("expected 1 call on first run, got %d", fc.calls)
	}
	v2, _, err := BuildCached(context.Background(), chunks, ears.Default, fc, cacheDir, false)
	if err != nil {
		t.Fatalf("second BuildCached: %v", err)
	}
	if fc.calls != 1 {
		t.Errorf("expected cache hit on second run; got %d total calls", fc.calls)
	}
	if !reflect.DeepEqual(v1, v2) {
		t.Errorf("cached vocab differs from rebuilt: %+v vs %+v", v1, v2)
	}
}

func TestStubNormalizerReadsFixture(t *testing.T) {
	dir := t.TempDir()
	phrases := []string{"the cache is full", "a user signs in"}
	key := PhrasesKey(phrases)
	payload := `{"aliases":[{"phrase":"x","variable":"y","value":"z"}]}`
	if err := os.WriteFile(filepath.Join(dir, key+".json"), []byte(payload), 0o644); err != nil {
		t.Fatalf("seed fixture: %v", err)
	}
	stub := &StubNormalizer{Dir: dir}
	out, err := stub.Normalize(context.Background(), phrases, "")
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	if out != payload {
		t.Errorf("stub returned %q, want %q", out, payload)
	}
}

func TestStubNormalizerMiss(t *testing.T) {
	stub := &StubNormalizer{Dir: t.TempDir()}
	_, err := stub.Normalize(context.Background(), []string{"unknown phrase"}, "")
	if err == nil {
		t.Fatalf("expected ErrStubMiss, got nil")
	}
}

func TestNormalizerResponseUnparseable(t *testing.T) {
	fc := &fakeNormalizer{response: "not json"}
	chunks := []parse.Chunk{
		chunkFromText("h1", "When the cache is full, the system shall evict the LRU entry."),
	}
	_, _, err := Build(context.Background(), chunks, ears.Default, fc)
	if err == nil {
		t.Fatalf("expected parse error, got nil")
	}
}

// TestBuildEmitsNeedsClassificationDiagnostic locks (X3) in place: a
// chunk that does not EARS-match yields a Diagnostic with
// ReasonNeedsClassification carrying the chunk's hash and line range.
// Ubiquitous chunks (legitimate empty antecedent) must NOT fire the
// diagnostic.
func TestBuildEmitsNeedsClassificationDiagnostic(t *testing.T) {
	resp := `{"aliases":[]}`
	fc := &fakeNormalizer{response: resp}
	chunks := []parse.Chunk{
		// Non-EARS — should produce a diagnostic.
		{SourceFile: "spec.md", Hash: "nonears", StartLine: 5, EndLine: 5, Text: "Users occasionally see a spinner."},
		// Ubiquitous — successful classification with empty antecedent.
		// Must NOT produce a diagnostic.
		{SourceFile: "spec.md", Hash: "ubiq", StartLine: 7, EndLine: 7, Text: "The system shall log every request."},
		// Event-driven — successful classification with non-empty antecedent.
		// Must NOT produce a diagnostic.
		{SourceFile: "spec.md", Hash: "evt", StartLine: 9, EndLine: 9, Text: "When the cache is full, the system shall evict the LRU entry."},
	}
	_, diags, err := Build(context.Background(), chunks, ears.Default, fc)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(diags) != 1 {
		t.Fatalf("expected 1 needs_classification diagnostic, got %d: %+v", len(diags), diags)
	}
	d := diags[0]
	if d.Reason != ReasonNeedsClassification {
		t.Errorf("reason = %q, want %q", d.Reason, ReasonNeedsClassification)
	}
	if d.ParagraphHash != "nonears" {
		t.Errorf("paragraph hash = %q, want %q", d.ParagraphHash, "nonears")
	}
	if d.StartLine != 5 || d.EndLine != 5 {
		t.Errorf("lines = (%d, %d), want (5, 5)", d.StartLine, d.EndLine)
	}
}

// TestBuildCachedRegeneratesDiagnosticsOnHit verifies that cache hits
// still produce diagnostics — they are NOT persisted in the vocab
// cache, so a future EARS extension immediately shows fewer
// needs_classification reports without forcing a cache bust.
func TestBuildCachedRegeneratesDiagnosticsOnHit(t *testing.T) {
	resp := `{"aliases":[{"phrase":"the cache is full","variable":"cache","value":"full"}]}`
	fc := &fakeNormalizer{response: resp}
	cacheDir := t.TempDir()
	chunks := []parse.Chunk{
		{SourceFile: "spec.md", Hash: "ev", StartLine: 1, EndLine: 1, Text: "When the cache is full, the system shall evict the LRU entry."},
		{SourceFile: "spec.md", Hash: "nx", StartLine: 3, EndLine: 3, Text: "Users occasionally see a spinner."},
	}
	_, diags1, err := BuildCached(context.Background(), chunks, ears.Default, fc, cacheDir, false)
	if err != nil {
		t.Fatalf("first BuildCached: %v", err)
	}
	if len(diags1) != 1 {
		t.Fatalf("first run: expected 1 diagnostic, got %d", len(diags1))
	}
	_, diags2, err := BuildCached(context.Background(), chunks, ears.Default, fc, cacheDir, false)
	if err != nil {
		t.Fatalf("second BuildCached: %v", err)
	}
	if fc.calls != 1 {
		t.Errorf("second run should hit vocab cache; got %d total Normalize calls", fc.calls)
	}
	if len(diags2) != 1 || diags2[0].ParagraphHash != "nx" {
		t.Errorf("second run diagnostics not regenerated: %+v", diags2)
	}
}

// TestNormalizerSchemaIsValidJSON guards against the constant becoming
// malformed by an unintended edit.
func TestNormalizerSchemaIsValidJSON(t *testing.T) {
	var v any
	if err := json.Unmarshal([]byte(NormalizerSchema), &v); err != nil {
		t.Fatalf("NormalizerSchema not valid JSON: %v", err)
	}
}
