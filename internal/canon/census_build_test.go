package canon

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/parse"
)

// stubCensusBuilder is a CensusBuilder that returns a canned pass-1 JSON
// response (or an error), and records how many times it was called so the
// cache-hit / --no-cache behaviour is observable. It does NOT implement
// Normalizer, so it keys into the empty-identity cache bucket — sufficient for
// the build/gate tests, which don't vary the builder identity.
type stubCensusBuilder struct {
	raw   string
	err   error
	calls int
}

func (s *stubCensusBuilder) BuildCensus(_ context.Context, _ []string, _ string) (string, error) {
	s.calls++
	if s.err != nil {
		return "", s.err
	}
	return s.raw, nil
}

func censusBuildChunks() []parse.Chunk {
	return []parse.Chunk{
		{Hash: "h1", SourceFile: "spec.md", StartLine: 1, EndLine: 1, Text: "The CA shall send Content-Length on a 204 response."},
		{Hash: "h2", SourceFile: "spec.md", StartLine: 2, EndLine: 2, Text: "The certificate authority shall not send Content-Length on a 204 response."},
		{Hash: "h3", SourceFile: "spec.md", StartLine: 3, EndLine: 3, Text: "The server shall set Content-Type to application/json."},
	}
}

// TestBuildCensusEmitsSupportedCensus proves a multi-paragraph stub yields a
// census whose every entry has Support >= minSupport (so it passes Validate)
// and whose canonical surfaces survive the build intact.
func TestBuildCensusEmitsSupportedCensus(t *testing.T) {
	raw := `{
      "actors": [
        {"canonical": "certificate_authority", "aliases": ["CA", "certificate authority"], "support": 2}
      ],
      "acts": [
        {"canonical": "send Content-Length on a 204 response", "aliases": [], "distinguish": ["Content-Type"], "support": 2}
      ],
      "quantities": []
    }`
	b := &stubCensusBuilder{raw: raw}
	c, err := BuildCensus(context.Background(), censusBuildChunks(), b, t.TempDir(), true)
	if err != nil {
		t.Fatalf("BuildCensus: %v", err)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("built census fails Validate: %v", err)
	}
	if len(c.Actors) != 1 || c.Actors[0].Canonical != "certificate_authority" {
		t.Fatalf("actors = %+v", c.Actors)
	}
	if len(c.Acts) != 1 || c.Acts[0].Canonical != "send Content-Length on a 204 response" {
		t.Fatalf("acts = %+v", c.Acts)
	}
}

// TestBuildCensusDropsSingletons is the build-time evidence gate: any
// entry the model returns with Support < 2 is dropped at build, complementing
// the load-time structural Validate gate. A census that the model padded with
// singletons still passes Validate after the build, because the build removed
// them.
func TestBuildCensusDropsSingletons(t *testing.T) {
	raw := `{
      "actors": [
        {"canonical": "kept_actor", "aliases": [], "support": 2},
        {"canonical": "singleton_actor", "aliases": [], "support": 1}
      ],
      "acts": [
        {"canonical": "kept act", "aliases": [], "distinguish": [], "support": 3},
        {"canonical": "singleton act", "aliases": [], "distinguish": [], "support": 1}
      ],
      "quantities": [
        {"canonical": "kept_qty", "aliases": [], "support": 2},
        {"canonical": "singleton_qty", "aliases": [], "support": 1}
      ]
    }`
	b := &stubCensusBuilder{raw: raw}
	c, err := BuildCensus(context.Background(), censusBuildChunks(), b, t.TempDir(), true)
	if err != nil {
		t.Fatalf("BuildCensus: %v", err)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("post-build census still has a singleton (Validate failed): %v", err)
	}
	if len(c.Actors) != 1 || c.Actors[0].Canonical != "kept_actor" {
		t.Errorf("actor singleton not dropped: %+v", c.Actors)
	}
	if len(c.Acts) != 1 || c.Acts[0].Canonical != "kept act" {
		t.Errorf("act singleton not dropped: %+v", c.Acts)
	}
	if len(c.Quantities) != 1 || c.Quantities[0].Canonical != "kept_qty" {
		t.Errorf("quantity singleton not dropped: %+v", c.Quantities)
	}
}

// TestBuildCensusPopulatesDistinguish proves the distinctness safeguard
// survives the build on a shared-head-different-object case: two acts share the
// verb "send"/"set" but act on different headers, and the kept act carries its
// distinguishing token so the census records the boundary rather than erasing
// it.
func TestBuildCensusPopulatesDistinguish(t *testing.T) {
	raw := `{
      "actors": [],
      "acts": [
        {"canonical": "send Content-Length on a 204 response", "aliases": ["set Content-Length"], "distinguish": ["Content-Type", "Content-Encoding"], "support": 2}
      ],
      "quantities": []
    }`
	b := &stubCensusBuilder{raw: raw}
	c, err := BuildCensus(context.Background(), censusBuildChunks(), b, t.TempDir(), true)
	if err != nil {
		t.Fatalf("BuildCensus: %v", err)
	}
	if len(c.Acts) != 1 {
		t.Fatalf("acts = %+v", c.Acts)
	}
	got := strings.Join(c.Acts[0].Distinguish, ",")
	if got != "Content-Type,Content-Encoding" {
		t.Errorf("Distinguish = %q, want the shared-head distinguishing tokens preserved", got)
	}
}

// TestBuildCensusNoCacheBypassesCache proves --no-cache (noCache=true) bypasses
// BOTH the census-build cache read and write: every call re-invokes the
// builder and persists nothing, so a second call still hits the LLM (calls==2)
// — the contamination-safe semantic that lets a --no-cache measurement rebuild
// the census live.
func TestBuildCensusNoCacheBypassesCache(t *testing.T) {
	raw := `{"actors": [{"canonical": "a", "aliases": [], "support": 2}], "acts": [], "quantities": []}`
	b := &stubCensusBuilder{raw: raw}
	dir := t.TempDir()

	if _, err := BuildCensus(context.Background(), censusBuildChunks(), b, dir, true); err != nil {
		t.Fatalf("first BuildCensus: %v", err)
	}
	if _, err := BuildCensus(context.Background(), censusBuildChunks(), b, dir, true); err != nil {
		t.Fatalf("second BuildCensus: %v", err)
	}
	if b.calls != 2 {
		t.Errorf("--no-cache must re-build every call: builder calls = %d, want 2", b.calls)
	}
}

// TestBuildCensusCachesWhenEnabled is the positive control for the bypass test:
// with caching ON, the second build is served from disk and the builder is
// called exactly once. This pins that the bypass test is measuring the bypass,
// not a builder that never caches.
func TestBuildCensusCachesWhenEnabled(t *testing.T) {
	raw := `{"actors": [{"canonical": "a", "aliases": [], "support": 2}], "acts": [], "quantities": []}`
	b := &stubCensusBuilder{raw: raw}
	dir := t.TempDir()

	if _, err := BuildCensus(context.Background(), censusBuildChunks(), b, dir, false); err != nil {
		t.Fatalf("first BuildCensus: %v", err)
	}
	if _, err := BuildCensus(context.Background(), censusBuildChunks(), b, dir, false); err != nil {
		t.Fatalf("second BuildCensus: %v", err)
	}
	if b.calls != 1 {
		t.Errorf("cache hit expected on second build: builder calls = %d, want 1", b.calls)
	}
}

// TestBuildCensusBuilderErrorPropagates proves a pass-1 builder error is
// returned (not swallowed) so the main.go caller can log it and degrade to an
// empty census. The build-time degrade-to-empty is asserted at the cmd layer;
// here we pin that BuildCensus surfaces the error rather than returning a
// half-built census.
func TestBuildCensusBuilderErrorPropagates(t *testing.T) {
	b := &stubCensusBuilder{err: errors.New("boom")}
	c, err := BuildCensus(context.Background(), censusBuildChunks(), b, t.TempDir(), true)
	if err == nil {
		t.Fatal("expected an error from a failing builder")
	}
	if len(c.Actors) != 0 || len(c.Acts) != 0 || len(c.Quantities) != 0 {
		t.Errorf("error path must return a zero census, got %+v", c)
	}
}

// TestBuildCensusParseErrorPropagates proves an unparseable pass-1 response is
// surfaced as an error (again, so main.go degrades to empty rather than
// proceeding on garbage).
func TestBuildCensusParseErrorPropagates(t *testing.T) {
	b := &stubCensusBuilder{raw: "not json"}
	if _, err := BuildCensus(context.Background(), censusBuildChunks(), b, t.TempDir(), true); err == nil {
		t.Fatal("expected a parse error from an unparseable response")
	}
}

// TestBuildCensusPromptCarriesGates proves the pass-1 prompt carries the three
// load-bearing instructions in balance: the merge-surface-drift rule
// (merge the same entity across paragraphs EVEN WHEN THE SURFACE DIFFERS), the
// distinctness rule (genuinely different objects stay two acts with a
// distinguish token), and the >=2-paragraph evidence gate, plus the
// actual paragraph texts. It also pins the OLD over-omit instruction GONE: the
// "surface used once — omit it" wording made the model omit drifted pairs
// (different surfaces in their two paragraphs) and emptied the census.
func TestBuildCensusPromptCarriesGates(t *testing.T) {
	p := BuildCensusPrompt([]string{"The CA shall send Content-Length.", "The CA shall not send Content-Length."})
	for _, marker := range []string{
		"merge surface drift",              // merge instruction present...
		"EVEN WHEN THE WORDING DIFFERS",    // ...and concrete about drift
		"the certificate authority",        // the drift worked example
		"distinctness",                     // distinctness instruction present...
		"distinguish",                      // ...with the Distinguish token
		"TWO acts",                         // distinctness kept concrete (balance)
		"at least TWO distinct paragraphs", // evidence gate, on the merged entity
		"send Content-Length",              // paragraph texts carried through
	} {
		if !strings.Contains(p, marker) {
			t.Errorf("pass-1 prompt missing %q:\n%s", marker, p)
		}
	}
	// The drift-killing instruction must be GONE — it defeated the census.
	if strings.Contains(p, "used once") {
		t.Errorf("pass-1 prompt still carries the over-omit instruction:\n%s", p)
	}
}

// TestCensusSchemaIsValidJSON guards the hand-written schema constant.
func TestCensusSchemaIsValidJSON(t *testing.T) {
	var obj map[string]any
	if err := json.Unmarshal([]byte(CensusSchema), &obj); err != nil {
		t.Fatalf("CensusSchema is not valid JSON: %v", err)
	}
}
