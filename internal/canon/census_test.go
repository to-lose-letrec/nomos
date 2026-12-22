package canon

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// validCensus is a census with every entry meeting the Support>=2 gate, used
// as the baseline the round-trip and cache tests build on.
func validCensus() Census {
	return Census{
		Actors: []CensusActor{
			{Canonical: "certificate_authority", Aliases: []string{"CA", "the CA"}, Support: 3},
		},
		Acts: []CensusAct{
			{
				Canonical:   "send Content-Length on a 204 response",
				Aliases:     []string{"set Content-Length to 0"},
				Distinguish: []string{"Content-Type"},
				Support:     2,
			},
		},
		Quantities: []CensusQuantity{
			{Canonical: "serialNumber", Aliases: []string{"serial number", "serial"}, Support: 2},
		},
	}
}

// TestCensusJSONRoundTrip pins that a census serializes and deserializes intact
// across all three axes — including the Distinguish token set (the distinctness
// safeguard) and the Support counts (the evidence gate) — so the cache
// envelope preserves every field the pass-2 prompt and the load-time gate rely on.
func TestCensusJSONRoundTrip(t *testing.T) {
	in := validCensus()
	bs, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out Census
	if err := json.Unmarshal(bs, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(out.Acts) != 1 {
		t.Fatalf("act count changed: got %d", len(out.Acts))
	}
	got := out.Acts[0]
	if got.Canonical != "send Content-Length on a 204 response" {
		t.Errorf("act canonical lost: %q", got.Canonical)
	}
	if len(got.Distinguish) != 1 || got.Distinguish[0] != "Content-Type" {
		t.Errorf("Distinguish did not round-trip: %v", got.Distinguish)
	}
	if got.Support != 2 {
		t.Errorf("act support lost: got %d", got.Support)
	}
	if len(out.Actors) != 1 || out.Actors[0].Support != 3 {
		t.Errorf("actor support lost: %+v", out.Actors)
	}
	if len(out.Quantities) != 1 || out.Quantities[0].Canonical != "serialNumber" {
		t.Errorf("quantity lost: %+v", out.Quantities)
	}
}

// TestCensusValidateRejectsUnderSupport is the structural evidence gate.
// Each axis with a Support<2 entry must be rejected by Validate. The
// test is non-vacuous: it asserts the valid baseline PASSES and each
// under-supported mutation FAILS, so neutralizing the gate (e.g. dropping the
// `< minSupport` check) breaks at least one subtest.
func TestCensusValidateRejectsUnderSupport(t *testing.T) {
	if err := validCensus().Validate(); err != nil {
		t.Fatalf("valid census rejected: %v", err)
	}

	t.Run("actor", func(t *testing.T) {
		c := validCensus()
		c.Actors[0].Support = 1
		if err := c.Validate(); err == nil {
			t.Error("Support<2 actor accepted; the evidence gate is neutralized")
		}
	})
	t.Run("act", func(t *testing.T) {
		c := validCensus()
		c.Acts[0].Support = 1
		if err := c.Validate(); err == nil {
			t.Error("Support<2 act accepted; the evidence gate is neutralized")
		}
	})
	t.Run("quantity", func(t *testing.T) {
		c := validCensus()
		c.Quantities[0].Support = 0
		if err := c.Validate(); err == nil {
			t.Error("Support<2 quantity accepted; the evidence gate is neutralized")
		}
	})
}

// TestReadCensusCacheRejectsUnderSupportEntry pins the gate at the deserialize
// boundary (the Load/Validate path): a census written to disk with a Support<2
// entry must NOT be served as a hit — readCensusCache surfaces an error rather
// than handing a false anchor downstream. Planted by writing the raw envelope
// directly, bypassing writeCensusCache's own Validate guard.
func TestReadCensusCacheRejectsUnderSupportEntry(t *testing.T) {
	dir := t.TempDir()
	bad := validCensus()
	bad.Acts[0].Support = 1
	entry := cachedCensus{SchemaVersion: dsl.SchemaVersion, Census: bad}
	bs, _ := json.Marshal(entry)
	path := filepath.Join(dir, "census-bad.json")
	if err := os.WriteFile(path, bs, 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, ok, err := readCensusCache(path); err == nil || ok {
		t.Errorf("under-supported cached census was served (ok=%v, err=%v); the structural gate must reject it on load", ok, err)
	}
}

func censusChunks() []parse.Chunk {
	return []parse.Chunk{
		chunkFromText("h1", "When the cache is full, the system shall evict the LRU entry."),
		chunkFromText("h2", "The server shall send Content-Length on a 204 response."),
	}
}

// TestCensusCacheKeyDistinctBuildersDistinctPaths mirrors the vocab pin:
// two builders with DIFFERENT identities over the SAME chunks must key to
// DIFFERENT census cache entries, so one model's census can never be served to
// a run using another.
func TestCensusCacheKeyDistinctBuildersDistinctPaths(t *testing.T) {
	chunks := censusChunks()
	a := &idNormalizer{identity: "fireworks\x00model=qwen3-8b"}
	b := &idNormalizer{identity: "fireworks\x00model=kimi-k3"}
	if censusCacheKey(chunks, a) == censusCacheKey(chunks, b) {
		t.Fatalf("distinct builder identities produced identical census key %q", censusCacheKey(chunks, a))
	}
}

// TestCensusCacheKeyIdenticalIdentityHits pins the positive path: identical
// identity + chunks yields one key (a hit), and chunk-order shuffling does not
// change it (the sort guarantee).
func TestCensusCacheKeyIdenticalIdentityHits(t *testing.T) {
	a := &idNormalizer{identity: "fireworks\x00model=qwen3-8b"}
	b := &idNormalizer{identity: "fireworks\x00model=qwen3-8b"}
	c1 := []parse.Chunk{chunkFromText("h1", "x"), chunkFromText("h2", "y")}
	c2 := []parse.Chunk{chunkFromText("h2", "y"), chunkFromText("h1", "x")}
	if censusCacheKey(c1, a) != censusCacheKey(c1, b) {
		t.Errorf("identical identity+chunks produced differing census keys")
	}
	if censusCacheKey(c1, a) != censusCacheKey(c2, a) {
		t.Errorf("chunk order changed the census key; sort guarantee regressed")
	}
}

// TestCensusCacheRoundTripsThroughDisk exercises LoadCensus/CacheCensus
// end-to-end: a census cached under builder A is served back as a hit for the
// same (chunks, builder), with every axis (incl. Distinguish) intact.
func TestCensusCacheRoundTripsThroughDisk(t *testing.T) {
	dir := t.TempDir()
	chunks := censusChunks()
	a := &idNormalizer{identity: "model=A"}
	in := validCensus()

	if err := CacheCensus(chunks, a, dir, false, in); err != nil {
		t.Fatalf("CacheCensus: %v", err)
	}
	out, ok, err := LoadCensus(chunks, a, dir, false)
	if err != nil {
		t.Fatalf("LoadCensus: %v", err)
	}
	if !ok {
		t.Fatal("census cached by A missed on read for the same (chunks, builder)")
	}
	if len(out.Acts) != 1 || len(out.Acts[0].Distinguish) != 1 || out.Acts[0].Distinguish[0] != "Content-Type" {
		t.Errorf("Distinguish did not survive the disk round-trip: %+v", out.Acts)
	}
}

// TestCensusCacheDistinctBuildersDoNotShareEntry is the end-to-end
// contamination guard: builder A caches its census; builder B over the same
// chunks must MISS rather than be served A's census.
func TestCensusCacheDistinctBuildersDoNotShareEntry(t *testing.T) {
	dir := t.TempDir()
	chunks := censusChunks()
	a := &idNormalizer{identity: "model=A"}
	b := &idNormalizer{identity: "model=B"}

	if err := CacheCensus(chunks, a, dir, false, validCensus()); err != nil {
		t.Fatalf("CacheCensus(A): %v", err)
	}
	if _, ok, err := LoadCensus(chunks, b, dir, false); err != nil {
		t.Fatalf("LoadCensus(B): %v", err)
	} else if ok {
		t.Error("builder B was served A's cached census (cross-model contamination); expected a clean miss")
	}
}

// TestCensusCacheOldHashOnlyEntryMissesCleanly pins the harmless-migration
// guarantee: a legacy entry keyed by the OLD paragraph-hash-only scheme (no
// identity folded in) misses under the identity-folded key rather than being
// served as the current model's census.
func TestCensusCacheOldHashOnlyEntryMissesCleanly(t *testing.T) {
	dir := t.TempDir()
	chunks := censusChunks()

	hashes := []string{"h1", "h2"}
	sort.Strings(hashes)
	sum := sha256.Sum256([]byte(joined(hashes)))
	oldKey := hex.EncodeToString(sum[:])
	oldPath := filepath.Join(dir, "census-"+oldKey+".json")
	entry := cachedCensus{SchemaVersion: dsl.SchemaVersion, Census: validCensus()}
	bs, _ := json.Marshal(entry)
	if err := os.WriteFile(oldPath, bs, 0o644); err != nil {
		t.Fatalf("seed old entry: %v", err)
	}

	n := &idNormalizer{identity: "model=current"}
	if _, ok, err := LoadCensus(chunks, n, dir, false); err != nil {
		t.Fatalf("LoadCensus: %v", err)
	} else if ok {
		t.Error("old hash-only census entry was served under the identity-folded key; expected a clean miss")
	}
}

// TestCensusCacheNoCacheBypassesReadAndWrite pins the noCache flag on both
// sides: a write with noCache persists nothing, and a read with noCache misses
// even when a valid entry exists on disk.
func TestCensusCacheNoCacheBypassesReadAndWrite(t *testing.T) {
	dir := t.TempDir()
	chunks := censusChunks()
	n := &idNormalizer{identity: "model=A"}

	// Write bypass: noCache write persists nothing.
	if err := CacheCensus(chunks, n, dir, true, validCensus()); err != nil {
		t.Fatalf("CacheCensus(noCache): %v", err)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(files) != 0 {
		t.Errorf("noCache wrote %d census file(s); expected the write to be bypassed", len(files))
	}

	// Read bypass: plant a valid entry, then a noCache read must still miss.
	if err := CacheCensus(chunks, n, dir, false, validCensus()); err != nil {
		t.Fatalf("seed entry: %v", err)
	}
	if _, ok, err := LoadCensus(chunks, n, dir, true); err != nil {
		t.Fatalf("LoadCensus(noCache): %v", err)
	} else if ok {
		t.Error("noCache read returned a hit; expected the read to be bypassed")
	}
}
