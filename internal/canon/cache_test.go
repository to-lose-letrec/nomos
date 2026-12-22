package canon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/ears"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// idNormalizer is a fakeNormalizer that also implements
// NormalizerIdentifier, so the cache-key tests can vary the normalizer's
// identity the way distinct lift clients (different models) would.
type idNormalizer struct {
	calls    int
	response string
	identity string
}

func (n *idNormalizer) Normalize(ctx context.Context, phrases []string, schema string) (string, error) {
	n.calls++
	return n.response, nil
}

func (n *idNormalizer) LiftIdentity() string { return n.identity }

const cacheTestResp = `{"aliases":[{"phrase":"the cache is full","variable":"cache","value":"full"}]}`

func cacheTestChunks() []parse.Chunk {
	return []parse.Chunk{
		chunkFromText("h1", "When the cache is full, the system shall evict the LRU entry."),
	}
}

// TestCacheKeyDistinctNormalizersDistinctPaths is the regression pin for the
// W4 cross-model contamination defect (sibling of the lift-cache fix): two
// normalizers with DIFFERENT identities over the SAME chunks must produce
// DIFFERENT cache keys, so one model's vocab can never be served for another.
// Before the fix the key was the paragraph-hash set alone and both collided.
func TestCacheKeyDistinctNormalizersDistinctPaths(t *testing.T) {
	chunks := cacheTestChunks()
	a := &idNormalizer{identity: "fireworks\x00model=qwen3-8b"}
	b := &idNormalizer{identity: "fireworks\x00model=kimi-k3"}

	if cacheKey(chunks, a) == cacheKey(chunks, b) {
		t.Fatalf("distinct normalizer identities produced identical cache key %q", cacheKey(chunks, a))
	}
}

// TestCacheKeyIdenticalIdentityHits pins the positive path: the same
// normalizer identity over the same chunks yields the same key (a hit), and
// chunk-order shuffling does not change it (the sort guarantee is preserved).
func TestCacheKeyIdenticalIdentityHits(t *testing.T) {
	a := &idNormalizer{identity: "fireworks\x00model=qwen3-8b"}
	b := &idNormalizer{identity: "fireworks\x00model=qwen3-8b"}
	c1 := []parse.Chunk{chunkFromText("h1", "x"), chunkFromText("h2", "y")}
	c2 := []parse.Chunk{chunkFromText("h2", "y"), chunkFromText("h1", "x")}

	if cacheKey(c1, a) != cacheKey(c1, b) {
		t.Errorf("identical identity+chunks produced differing keys")
	}
	if cacheKey(c1, a) != cacheKey(c2, a) {
		t.Errorf("chunk order changed the cache key; sort guarantee regressed")
	}
}

// TestCacheKeyNonIdentifierEmptyBucket pins that a normalizer NOT
// implementing NormalizerIdentifier (the plain fakeNormalizer) contributes
// the empty identity, landing in one deterministic bucket — mirrors the lift
// StubClient's empty-identity handling and keeps identity-less test
// normalizers hitting their own cache.
func TestCacheKeyNonIdentifierEmptyBucket(t *testing.T) {
	chunks := cacheTestChunks()
	plain := &fakeNormalizer{response: cacheTestResp}
	empty := &idNormalizer{identity: ""}

	// The plain (non-identifier) normalizer and an explicit empty-identity
	// normalizer must share a key: both contribute "".
	if cacheKey(chunks, plain) != cacheKey(chunks, empty) {
		t.Errorf("non-identifier normalizer did not land in the empty-identity bucket")
	}
}

// TestBuildCachedDistinctNormalizersDoNotShareEntry exercises the defect
// end-to-end through BuildCached: model A builds and caches its vocab; model
// B over the same chunks must MISS (re-invoke its own Normalize) rather than
// be served A's cached vocab.
func TestBuildCachedDistinctNormalizersDoNotShareEntry(t *testing.T) {
	dir := t.TempDir()
	chunks := cacheTestChunks()
	a := &idNormalizer{identity: "model=A", response: cacheTestResp}
	b := &idNormalizer{identity: "model=B", response: cacheTestResp}

	if _, _, err := BuildCached(context.Background(), chunks, ears.Default, a, dir, false); err != nil {
		t.Fatalf("BuildCached(A): %v", err)
	}
	if a.calls != 1 {
		t.Fatalf("A should have invoked Normalize once, got %d", a.calls)
	}
	if _, _, err := BuildCached(context.Background(), chunks, ears.Default, b, dir, false); err != nil {
		t.Fatalf("BuildCached(B): %v", err)
	}
	if b.calls != 1 {
		t.Errorf("B was served A's cached vocab (cross-model contamination); expected B to miss and invoke its own Normalize once, got %d calls", b.calls)
	}
}

// TestBuildCachedOldFlatEntryMissesCleanly pins that a legacy entry keyed by
// the OLD paragraph-hash-only scheme (no identity folded in) misses under the
// new identity-folded key rather than being served — the harmless-migration
// guarantee. A stale pre-fix entry is ignored, not mistaken for the current
// model's vocab.
func TestBuildCachedOldFlatEntryMissesCleanly(t *testing.T) {
	dir := t.TempDir()
	chunks := cacheTestChunks()

	// Reconstruct the OLD key: SHA-256 over the sorted joined hashes ONLY,
	// no identity prefix. Plant a vocab there as the pre-fix cache would have.
	hashes := []string{"h1"}
	oldKey := hashOnly(hashes)
	oldPath := filepath.Join(dir, "canon-"+oldKey+".json")
	entry := cachedVocab{SchemaVersion: dsl.SchemaVersion, Vocab: Vocab{"stale": {Variable: "x", Value: "y"}}}
	bs, _ := json.Marshal(entry)
	if err := os.WriteFile(oldPath, bs, 0o644); err != nil {
		t.Fatalf("seed old entry: %v", err)
	}

	n := &idNormalizer{identity: "model=current", response: cacheTestResp}
	if _, _, err := BuildCached(context.Background(), chunks, ears.Default, n, dir, false); err != nil {
		t.Fatalf("BuildCached: %v", err)
	}
	if n.calls != 1 {
		t.Errorf("old flat entry was served under the identity-folded key; expected clean miss and a fresh Normalize, got %d calls", n.calls)
	}
}

// hashOnly reproduces the earlier cache key (sorted joined hashes, no
// identity prefix) so the migration test can plant a legacy entry exactly
// where the old code would have written it.
func hashOnly(hashes []string) string {
	sorted := append([]string(nil), hashes...)
	sort.Strings(sorted)
	sum := sha256.Sum256([]byte(joined(sorted)))
	return hex.EncodeToString(sum[:])
}

// TestBuildCachedNoCacheBypassesReadAndWrite pins the threaded no-cache flag:
// with noCache=true, BuildCached re-invokes the Normalizer on every call (read
// bypass) AND writes nothing to disk (write bypass) — the gap the --no-cache
// flag previously never closed for the canon path.
func TestBuildCachedNoCacheBypassesReadAndWrite(t *testing.T) {
	dir := t.TempDir()
	chunks := cacheTestChunks()
	n := &idNormalizer{identity: "model=A", response: cacheTestResp}

	if _, _, err := BuildCached(context.Background(), chunks, ears.Default, n, dir, true); err != nil {
		t.Fatalf("first BuildCached(noCache): %v", err)
	}
	if _, _, err := BuildCached(context.Background(), chunks, ears.Default, n, dir, true); err != nil {
		t.Fatalf("second BuildCached(noCache): %v", err)
	}
	// Read bypass: every call re-invokes the Normalizer.
	if n.calls != 2 {
		t.Errorf("noCache did not bypass the read; expected 2 Normalize calls, got %d", n.calls)
	}
	// Write bypass: nothing persisted.
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(files) != 0 {
		t.Errorf("noCache wrote %d cache file(s); expected the write to be bypassed", len(files))
	}
}
