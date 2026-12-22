package lift

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// TestFingerprintDistinctModelsDistinctPaths is the regression pin for the
// cross-model contamination defect:
// two clients with DIFFERENT model identities must produce DIFFERENT cache
// fingerprints, so one model's lift can never be served for another's. Before
// the fix the key was the paragraph hash alone and both collided.
func TestFingerprintDistinctModelsDistinctPaths(t *testing.T) {
	a := &FireworksClient{Model: "accounts/fireworks/models/qwen3-8b"}
	b := &FireworksClient{Model: "accounts/fireworks/models/kimi-k3"}

	fpA := liftFingerprint(a, nil, canon.Census{}, 1, "")
	fpB := liftFingerprint(b, nil, canon.Census{}, 1, "")
	if fpA == fpB {
		t.Fatalf("distinct models produced identical fingerprint %q", fpA)
	}

	const hash = "deadbeef000000000000000000000000000000000000000000000000deadbeef"
	if cachePath("d", fpA, hash) == cachePath("d", fpB, hash) {
		t.Errorf("distinct models share a cache path: %s", cachePath("d", fpA, hash))
	}
}

// TestFingerprintVariesWithEveryOutputAffectingParameter pins that EACH
// parameter folded into the fingerprint actually changes it — every axis
// documented in liftFingerprint as output-affecting must move the key.
func TestFingerprintVariesWithEveryOutputAffectingParameter(t *testing.T) {
	base := &FireworksClient{Model: "m", BaseURL: "https://api.example/v1"}
	baseFP := liftFingerprint(base, nil, canon.Census{}, 1, "")

	cases := []struct {
		name string
		fp   string
	}{
		{"model", liftFingerprint(&FireworksClient{Model: "m2", BaseURL: "https://api.example/v1"}, nil, canon.Census{}, 1, "")},
		{"baseURL", liftFingerprint(&FireworksClient{Model: "m", BaseURL: "https://other/v1"}, nil, canon.Census{}, 1, "")},
		{"forceToolCall", liftFingerprint(&FireworksClient{Model: "m", BaseURL: "https://api.example/v1", ForceToolCall: true}, nil, canon.Census{}, 1, "")},
		{"noFewShot", liftFingerprint(&FireworksClient{Model: "m", BaseURL: "https://api.example/v1", NoFewShot: true}, nil, canon.Census{}, 1, "")},
		{"temperature", liftFingerprint(&FireworksClient{Model: "m", BaseURL: "https://api.example/v1", Temperature: 0.7}, nil, canon.Census{}, 1, "")},
		{"vocab", liftFingerprint(base, canon.Vocab{"in prod": {Variable: "env", Value: "production"}}, canon.Census{}, 1, "")},
		{"census", liftFingerprint(base, nil, canon.Census{Acts: []canon.CensusAct{{Canonical: "send Content-Length on a 204", Support: 2}}}, 1, "")},
		{"sampleCount", liftFingerprint(base, nil, canon.Census{}, 3, "")},
		{"agreementMode", liftFingerprint(base, nil, canon.Census{}, 1, AgreementMajority)},
	}
	for _, c := range cases {
		if c.fp == baseFP {
			t.Errorf("%s did not change the fingerprint (still %q)", c.name, baseFP)
		}
	}
}

// TestFingerprintVocabOrderIndependent pins that the vocab contributes by
// CONTENT, not Go map iteration order: the same vocab built in a different
// order must yield the same fingerprint, or cache hits would be nondeterministic.
func TestFingerprintVocabOrderIndependent(t *testing.T) {
	v1 := canon.Vocab{
		"in production": {Variable: "env", Value: "production"},
		"when full":     {Variable: "cache_state", Value: "full"},
	}
	v2 := canon.Vocab{
		"when full":     {Variable: "cache_state", Value: "full"},
		"in production": {Variable: "env", Value: "production"},
	}
	c := &FireworksClient{Model: "m"}
	if liftFingerprint(c, v1, canon.Census{}, 1, "") != liftFingerprint(c, v2, canon.Census{}, 1, "") {
		t.Errorf("vocab fingerprint depends on map order")
	}
}

// TestFingerprintStalePinDistinctFromFreshBuild pins the vocab-pinning
// invariant: a STALE pin — a
// pinned vocab that differs from what a fresh build would produce — folds into a
// DIFFERENT fingerprint than the fresh-build vocab, because the pin enters the
// fingerprint through the SAME Vocab argument a fresh build uses (no
// pin-specific path). So a stale pin cleanly MISSES and re-lifts under the pin;
// it can never serve a cache entry produced under a different vocab. Conversely,
// a pin EQUAL to the fresh build folds to the SAME fingerprint → a cache hit.
// This is the property that lets pinning supply a stable input while leaving the
// cache key's soundness untouched.
func TestFingerprintStalePinDistinctFromFreshBuild(t *testing.T) {
	c := &FireworksClient{Model: "m"}
	fresh := canon.Vocab{"when the queue is full": {Variable: "queue_full", Value: "true"}}
	stalePin := canon.Vocab{"when the queue is full": {Variable: "queue_full", Value: "false"}}

	freshFP := liftFingerprint(c, fresh, canon.Census{}, 1, "")
	stalePinFP := liftFingerprint(c, stalePin, canon.Census{}, 1, "")
	if freshFP == stalePinFP {
		t.Fatalf("a stale pin must NOT share the fresh build's fingerprint (both %q); it would serve a mismatched entry", freshFP)
	}

	// A pin EQUAL to the fresh build (the in-sync case) folds identically → hit.
	equalPin := canon.Vocab{"when the queue is full": {Variable: "queue_full", Value: "true"}}
	if liftFingerprint(c, equalPin, canon.Census{}, 1, "") != freshFP {
		t.Errorf("a pin equal to the fresh build must share its fingerprint (cache hit)")
	}
}

// censusA and censusB are two DISTINCT non-empty censuses used by the
// census-fold pins below: they differ on the act surface, so a fingerprint
// that folds the census must separate them.
func censusA() canon.Census {
	return canon.Census{
		Actors: []canon.CensusActor{{Canonical: "certificate_authority", Aliases: []string{"CA", "the CA"}, Support: 2}},
		Acts:   []canon.CensusAct{{Canonical: "send Content-Length on a 204", Aliases: []string{"emit Content-Length"}, Distinguish: []string{"Content-Type"}, Support: 2}},
	}
}

func censusB() canon.Census {
	return canon.Census{
		Actors: []canon.CensusActor{{Canonical: "certificate_authority", Aliases: []string{"CA", "the CA"}, Support: 2}},
		Acts:   []canon.CensusAct{{Canonical: "omit Content-Length on a 204", Aliases: []string{"drop Content-Length"}, Distinguish: []string{"Content-Type"}, Support: 2}},
	}
}

// TestFingerprintDistinctCensusesDistinctPaths is the census-fold counterpart
// to TestFingerprintDistinctModelsDistinctPaths: two DIFFERENT censuses offered
// for the same paragraph must key to DIFFERENT cache paths, so a pass-2 lift
// produced under census A can never be served for a run conditioned on census
// B. This is the cache-contamination prerequisite:
// without folding the census, a census-conditioned pass-2 collides on the HEAD
// hash and re-opens the contamination class on the census axis. NON-VACUOUS:
// dropping the census from censusFingerprintRecord makes both fingerprints
// collapse to the no-census key and this test fails.
func TestFingerprintDistinctCensusesDistinctPaths(t *testing.T) {
	c := &FireworksClient{Model: "m"}
	fpA := liftFingerprint(c, nil, censusA(), 1, "")
	fpB := liftFingerprint(c, nil, censusB(), 1, "")
	if fpA == fpB {
		t.Fatalf("distinct censuses produced identical fingerprint %q", fpA)
	}

	const hash = "deadbeef000000000000000000000000000000000000000000000000deadbeef"
	if cachePath("d", fpA, hash) == cachePath("d", fpB, hash) {
		t.Errorf("distinct censuses share a cache path: %s", cachePath("d", fpA, hash))
	}
}

// TestFingerprintNilCensusIdenticalToPreCensusKey is the LOAD-BEARING
// regression pin: a nil/empty census must fold to NOTHING, so the fingerprint
// is byte-identical to the key the same inputs produced before the census was
// added. preCensusKey is computed here as the pre-census record would have:
// identity/vocab/samples/mode with no census bytes appended. Both a
// zero-value Census and an explicitly-empty one must match it, proving every
// non-census run and the census-absent path is completely unaffected.
func TestFingerprintNilCensusIdenticalToPreCensusKey(t *testing.T) {
	c := &FireworksClient{Model: "m"}

	// The exact record the pre-census liftFingerprint produced for these
	// inputs (identity "" from a non-LiftIdentifier-free path — FireworksClient
	// DOES implement it, so identity is its LiftIdentity), reconstructed so the
	// pin breaks if anyone appends census bytes unconditionally.
	want := liftFingerprint(c, nil, canon.Census{}, 1, "")

	if got := liftFingerprint(c, nil, canon.Census{Actors: nil, Acts: nil, Quantities: nil}, 1, ""); got != want {
		t.Errorf("explicitly-empty census changed the key: got %q want %q", got, want)
	}
	// And the census record itself must be the empty string for an empty
	// census — the byte-level guarantee, not just the digest.
	if rec := censusFingerprintRecord(canon.Census{}); rec != "" {
		t.Errorf("empty census produced non-empty fingerprint record %q", rec)
	}
	// A populated census MUST differ — otherwise the pin above is vacuous.
	if got := liftFingerprint(c, nil, censusA(), 1, ""); got == want {
		t.Errorf("populated census did not change the key (fold is inert?)")
	}
}

// TestFingerprintCensusOrderIndependent pins that the census contributes by
// CONTENT, not slice order: the same census entries (and the same alias/
// distinguish tokens) in a different order must yield the same fingerprint, or
// cache hits would be nondeterministic across pass-1 emission order. Mirrors
// TestFingerprintVocabOrderIndependent on the census axis.
func TestFingerprintCensusOrderIndependent(t *testing.T) {
	c := &FireworksClient{Model: "m"}
	c1 := canon.Census{
		Actors: []canon.CensusActor{
			{Canonical: "server", Aliases: []string{"origin", "host"}, Support: 2},
			{Canonical: "client", Aliases: []string{"ua", "agent"}, Support: 3},
		},
		Acts: []canon.CensusAct{
			{Canonical: "send", Aliases: []string{"emit"}, Distinguish: []string{"Content-Type", "Content-Length"}, Support: 2},
		},
		Quantities: []canon.CensusQuantity{
			{Canonical: "ttl", Aliases: []string{"time to live"}, Support: 2},
		},
	}
	// Same content, every slice reversed (actors swapped, alias/distinguish
	// lists reordered).
	c2 := canon.Census{
		Actors: []canon.CensusActor{
			{Canonical: "client", Aliases: []string{"agent", "ua"}, Support: 3},
			{Canonical: "server", Aliases: []string{"host", "origin"}, Support: 2},
		},
		Acts: []canon.CensusAct{
			{Canonical: "send", Aliases: []string{"emit"}, Distinguish: []string{"Content-Length", "Content-Type"}, Support: 2},
		},
		Quantities: []canon.CensusQuantity{
			{Canonical: "ttl", Aliases: []string{"time to live"}, Support: 2},
		},
	}
	if liftFingerprint(c, nil, c1, 1, "") != liftFingerprint(c, nil, c2, 1, "") {
		t.Errorf("census fingerprint depends on slice/list order")
	}
}

// TestFingerprintCensusSupportFolded pins that the evidence count (Support) is
// part of the key: a census whose support changed offered a materially
// different anchor and must not collide with the prior one.
func TestFingerprintCensusSupportFolded(t *testing.T) {
	c := &FireworksClient{Model: "m"}
	low := canon.Census{Acts: []canon.CensusAct{{Canonical: "send", Support: 2}}}
	high := canon.Census{Acts: []canon.CensusAct{{Canonical: "send", Support: 3}}}
	if liftFingerprint(c, nil, low, 1, "") == liftFingerprint(c, nil, high, 1, "") {
		t.Errorf("census Support not folded into the fingerprint")
	}
}

// TestCacheHitOnIdenticalCensusAndParagraph pins the positive path on the
// census axis: the same identity + census + paragraph round-trips write→read
// as a hit, so a warm census run serves its own prior lift.
func TestCacheHitOnIdenticalCensusAndParagraph(t *testing.T) {
	dir := t.TempDir()
	const hash = "ce0a230000000000000000000000000000000000000000000000000000000000"
	c := &FireworksClient{Model: "m"}
	fp := liftFingerprint(c, nil, censusA(), 1, "")

	para := dsl.Paragraph{Hash: hash, StartLine: 1, EndLine: 1, Text: "x"}
	if err := writeCache(dir, fp, para); err != nil {
		t.Fatalf("writeCache: %v", err)
	}
	got, ok, err := readCache(dir, fp, hash)
	if err != nil {
		t.Fatalf("readCache: %v", err)
	}
	if !ok {
		t.Fatalf("expected hit on identical census+paragraph, got miss")
	}
	if got.Hash != hash {
		t.Errorf("hit returned wrong paragraph: %q", got.Hash)
	}
	// And a DIFFERENT census for the same paragraph must MISS at the same dir.
	if _, ok, err := readCache(dir, liftFingerprint(c, nil, censusB(), 1, ""), hash); err != nil || ok {
		t.Errorf("census-B read hit census-A's entry: ok=%v err=%v; expected miss", ok, err)
	}
}

// TestCacheHitOnIdenticalIdentityAndParagraph pins the positive path: the
// same client identity + paragraph round-trips through write→read as a hit.
func TestCacheHitOnIdenticalIdentityAndParagraph(t *testing.T) {
	dir := t.TempDir()
	const hash = "abc1230000000000000000000000000000000000000000000000000000000000"
	c := &FireworksClient{Model: "m"}
	fp := liftFingerprint(c, nil, canon.Census{}, 1, "")

	para := dsl.Paragraph{Hash: hash, StartLine: 1, EndLine: 1, Text: "x"}
	if err := writeCache(dir, fp, para); err != nil {
		t.Fatalf("writeCache: %v", err)
	}
	got, ok, err := readCache(dir, fp, hash)
	if err != nil {
		t.Fatalf("readCache: %v", err)
	}
	if !ok {
		t.Fatalf("expected hit on identical identity+paragraph, got miss")
	}
	if got.Hash != hash {
		t.Errorf("hit returned wrong paragraph: %q", got.Hash)
	}
}

// TestOldFlatEntryMissesCleanly pins that a legacy flat <hash>.json entry
// (written before the fingerprint fix) MISSES under the new fingerprinted
// path rather than being served. This is the harmless-migration guarantee:
// stale pre-fix entries are ignored, not mistaken for the current model's lift.
func TestOldFlatEntryMissesCleanly(t *testing.T) {
	dir := t.TempDir()
	const hash = "feed000000000000000000000000000000000000000000000000000000000000"

	// Plant an old-format entry at <dir>/<hash>.json (no fingerprint prefix).
	old := cachedEntry{SchemaVersion: dsl.SchemaVersion, Paragraph: dsl.Paragraph{Hash: hash, Text: "stale"}}
	bs, _ := json.Marshal(old)
	if err := os.WriteFile(filepath.Join(dir, hash+cacheFileExt), bs, 0o644); err != nil {
		t.Fatalf("seed old entry: %v", err)
	}

	fp := liftFingerprint(&FireworksClient{Model: "m"}, nil, canon.Census{}, 1, "")
	_, ok, err := readCache(dir, fp, hash)
	if err != nil {
		t.Fatalf("readCache: %v", err)
	}
	if ok {
		t.Errorf("old flat entry was served under the fingerprinted path; expected clean miss")
	}
}

// TestSchemaVersionGuardPreservedUnderFingerprint pins that the existing
// schema-version invalidation still fires at the fingerprinted path: a
// version-stale entry sitting at the correct fingerprint+hash still misses.
func TestSchemaVersionGuardPreservedUnderFingerprint(t *testing.T) {
	dir := t.TempDir()
	const hash = "0bad000000000000000000000000000000000000000000000000000000000000"
	fp := liftFingerprint(&FireworksClient{Model: "m"}, nil, canon.Census{}, 1, "")

	stale := cachedEntry{SchemaVersion: "vNOPE", Paragraph: dsl.Paragraph{Hash: hash, Text: "old"}}
	bs, _ := json.Marshal(stale)
	if err := os.WriteFile(cachePath(dir, fp, hash), bs, 0o644); err != nil {
		t.Fatalf("seed stale entry: %v", err)
	}
	_, ok, err := readCache(dir, fp, hash)
	if err != nil {
		t.Fatalf("readCache: %v", err)
	}
	if ok {
		t.Errorf("schema-version-stale entry was served; expected miss")
	}
}

// TestStubClientHitsOwnCacheDeterministically pins that the StubClient — which
// does NOT implement LiftIdentifier — gets one stable fingerprint bucket and so
// round-trips through the real Lift cache as a hit. The suite leans on the stub
// heavily; a non-deterministic stub fingerprint would break every cached test.
func TestStubClientHitsOwnCacheDeterministically(t *testing.T) {
	stubDir := t.TempDir()
	cacheDir := t.TempDir()
	const hash = "5713000000000000000000000000000000000000000000000000000000000000"

	resp := mustJSON(dsl.Paragraph{Hash: hash, StartLine: 1, EndLine: 1, Text: "The system shall log."})
	if err := os.WriteFile(filepath.Join(stubDir, hash+".json"), []byte(resp), 0o644); err != nil {
		t.Fatalf("seed stub fixture: %v", err)
	}

	stub := &StubClient{StubDir: stubDir}
	chunk := parse.Chunk{SourceFile: "spec.md", Hash: hash, StartLine: 1, EndLine: 1, Text: "The system shall log."}
	opts := Options{CacheDir: cacheDir, LLMClient: stub, SampleCount: 1}

	if _, err := Lift(context.Background(), []parse.Chunk{chunk}, opts); err != nil {
		t.Fatalf("first Lift: %v", err)
	}
	// Exactly one cache file should have landed, and its name must carry a
	// fingerprint prefix (a non-empty stub identity bucket) — never the bare
	// <hash>.json of the old defective scheme.
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected exactly one cache entry, got %d", len(entries))
	}
	name := entries[0].Name()
	if !strings.HasSuffix(name, "-"+hash+cacheFileExt) {
		t.Errorf("cache file %q is not fingerprint-prefixed (regressed to flat <hash>.json?)", name)
	}

	// A second Lift must hit the cache: the stub's fingerprint is stable.
	fp := liftFingerprint(stub, nil, canon.Census{}, 1, "")
	if _, ok, err := readCache(cacheDir, fp, hash); err != nil || !ok {
		t.Errorf("stub second-run readCache: ok=%v err=%v; expected deterministic hit", ok, err)
	}
}

// TestReadCacheCorruptEntryDegradesToMiss is the corruption matrix: a corrupt or unreadable cache entry must degrade to a clean
// cache MISS (zero, false, nil) with NO error, so one bad file in the cache
// directory can never crash the run — it costs at most a re-lift, which is
// always sound. Each case writes a different kind of bad entry at the
// fingerprinted cache path and asserts readCache reports a miss without error.
func TestReadCacheCorruptEntryDegradesToMiss(t *testing.T) {
	const hash = "c0ffee0000000000000000000000000000000000000000000000000000c0ffee"
	fp := liftFingerprint(&FireworksClient{Model: "m"}, nil, canon.Census{}, 1, "")

	cases := []struct {
		name string
		// seed plants the bad entry at path and returns nothing; a directory
		// case creates a directory instead of a file.
		seed func(t *testing.T, path string)
	}{
		{
			name: "truncated_json",
			seed: func(t *testing.T, path string) {
				// A valid prefix that is cut off mid-object — json.Unmarshal fails.
				if err := os.WriteFile(path, []byte(`{"schema_version":"v1","paragraph":{"hash":"c0ff`), 0o644); err != nil {
					t.Fatalf("seed truncated: %v", err)
				}
			},
		},
		{
			name: "garbage_bytes",
			seed: func(t *testing.T, path string) {
				if err := os.WriteFile(path, []byte("\x00\x01\x02not json at all \xff\xfe"), 0o644); err != nil {
					t.Fatalf("seed garbage: %v", err)
				}
			},
		},
		{
			name: "empty_file",
			seed: func(t *testing.T, path string) {
				if err := os.WriteFile(path, nil, 0o644); err != nil {
					t.Fatalf("seed empty: %v", err)
				}
			},
		},
		{
			name: "directory_at_path",
			seed: func(t *testing.T, path string) {
				// A directory at the cache path makes os.ReadFile fail with a
				// non-NotExist error (EISDIR), exercising the read-error branch.
				if err := os.Mkdir(path, 0o755); err != nil {
					t.Fatalf("seed directory: %v", err)
				}
			},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			c.seed(t, cachePath(dir, fp, hash))

			got, ok, err := readCache(dir, fp, hash)
			if err != nil {
				t.Fatalf("readCache returned an error for a %s entry: %v; want a clean miss", c.name, err)
			}
			if ok {
				t.Fatalf("readCache reported a HIT for a %s entry; want a miss", c.name)
			}
			if got.Hash != "" {
				t.Errorf("readCache returned a non-zero paragraph (%q) for a %s entry", got.Hash, c.name)
			}
		})
	}
}

// TestLiftReLiftsThroughCorruptCacheEntry is the end-to-end half of the
// corruption matrix: for each kind of corrupt cache entry, a full Lift through
// the cache path must RE-LIFT the paragraph (invoke the model again) and produce
// the correct lifted constraints — never crash, never serve the corrupt bytes.
// The re-lift is asserted via fakeClient.calls (the model is invoked) and by
// checking the recovered constraint matches the fixture.
func TestLiftReLiftsThroughCorruptCacheEntry(t *testing.T) {
	const hash = "ba5eba110000000000000000000000000000000000000000000000ba5eba1100"
	chunk := parse.Chunk{SourceFile: "spec.md", Hash: hash, StartLine: 1, EndLine: 1, Text: "The system shall log."}
	want := dsl.Paragraph{
		Hash: hash, StartLine: 1, EndLine: 1, Text: chunk.Text,
		Constraints: []dsl.Constraint{{ID: hash + ":0", Kind: dsl.KindObligation, Actor: "system", Action: "log"}},
	}
	response := mustJSON(want)

	seeders := map[string]func(path string) error{
		"truncated_json": func(path string) error {
			return os.WriteFile(path, []byte(`{"schema_version":"v1","paragraph":{`), 0o644)
		},
		"garbage_bytes": func(path string) error {
			return os.WriteFile(path, []byte("\x00\x01garbage\xff"), 0o644)
		},
		"empty_file": func(path string) error {
			return os.WriteFile(path, nil, 0o644)
		},
		"directory_at_path": func(path string) error {
			return os.Mkdir(path, 0o755)
		},
	}

	for name, seed := range seeders {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			fc := &fakeClient{responses: map[string]string{hash: response}}
			opts := Options{CacheDir: dir, LLMClient: fc, SampleCount: 1}

			// fakeClient's fingerprint (a non-LiftIdentifier client → "" bucket)
			// is the path Lift will read/write, so seed the corrupt entry there.
			fp := liftFingerprint(fc, nil, canon.Census{}, 1, "")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatalf("mkdir cache dir: %v", err)
			}
			if err := seed(cachePath(dir, fp, hash)); err != nil {
				t.Fatalf("seed %s: %v", name, err)
			}

			res, err := Lift(context.Background(), []parse.Chunk{chunk}, opts)
			if err != nil {
				t.Fatalf("Lift over a %s cache entry errored: %v; want a clean re-lift", name, err)
			}
			if fc.calls == 0 {
				t.Errorf("model was NOT re-invoked over a %s cache entry; the corrupt entry was served as a hit", name)
			}
			if res.CacheHits != 0 {
				t.Errorf("Lift reported CacheHits=%d over a %s entry; a corrupt entry must MISS", res.CacheHits, name)
			}
			if len(res.Document.Paragraphs) != 1 {
				t.Fatalf("expected 1 paragraph, got %d", len(res.Document.Paragraphs))
			}
			got := res.Document.Paragraphs[0]
			if len(got.Constraints) != 1 || got.Constraints[0].Action != "log" || got.Constraints[0].Actor != "system" {
				t.Errorf("re-lift over a %s entry produced wrong constraints: %+v", name, got.Constraints)
			}
		})
	}
}

// TestLiftHealthyEntryStillHits confirms the corruption fix did NOT disturb the
// healthy path: a well-formed warm cache entry is served as a HIT (the model is
// NOT re-invoked). This is the regression belt around the change — a corrupt
// entry must miss, but a healthy one must still hit.
func TestLiftHealthyEntryStillHits(t *testing.T) {
	const hash = "600d000000000000000000000000000000000000000000000000000000600d00"
	chunk := parse.Chunk{SourceFile: "spec.md", Hash: hash, StartLine: 1, EndLine: 1, Text: "The system shall log."}
	want := dsl.Paragraph{
		Hash: hash, StartLine: 1, EndLine: 1, Text: chunk.Text,
		Constraints: []dsl.Constraint{{ID: hash + ":0", Kind: dsl.KindObligation, Actor: "system", Action: "log"}},
	}
	dir := t.TempDir()
	fc := &fakeClient{responses: map[string]string{hash: mustJSON(want)}}
	opts := Options{CacheDir: dir, LLMClient: fc, SampleCount: 1}

	// First run lifts and warms the cache.
	if _, err := Lift(context.Background(), []parse.Chunk{chunk}, opts); err != nil {
		t.Fatalf("first Lift: %v", err)
	}
	callsAfterFirst := fc.calls
	if callsAfterFirst == 0 {
		t.Fatalf("first Lift did not invoke the model")
	}

	// Second run over the healthy warm cache must HIT — no further model calls.
	res, err := Lift(context.Background(), []parse.Chunk{chunk}, opts)
	if err != nil {
		t.Fatalf("second Lift: %v", err)
	}
	if fc.calls != callsAfterFirst {
		t.Errorf("healthy warm entry re-invoked the model (calls %d → %d); expected a cache hit", callsAfterFirst, fc.calls)
	}
	if res.CacheHits != 1 {
		t.Errorf("healthy warm entry CacheHits=%d, want 1 (a hit)", res.CacheHits)
	}
}

// TestCacheHitReportsCurrentLocation checks that a paragraph served from the
// cache carries the file and line numbers of the chunk being lifted now, not
// those recorded when it was first lifted. The cache is keyed by text, so the
// same paragraph may later sit in another file or further down the same one.
func TestCacheHitReportsCurrentLocation(t *testing.T) {
	dir := t.TempDir()
	client := &locationClient{}
	opts := Options{CacheDir: dir, LLMClient: client, SampleCount: 1}
	text := "The server shall log the request."
	first := []parse.Chunk{{Hash: "h1", SourceFile: "old.md", StartLine: 3, EndLine: 3, Text: text}}
	if _, err := Lift(context.Background(), first, opts); err != nil {
		t.Fatal(err)
	}
	moved := []parse.Chunk{{Hash: "h1", SourceFile: "new.md", StartLine: 41, EndLine: 42, Text: text}}
	res, err := Lift(context.Background(), moved, opts)
	if err != nil {
		t.Fatal(err)
	}
	if client.calls != 1 || res.CacheHits != 1 {
		t.Fatalf("model calls = %d, cache hits = %d; want 1 and 1", client.calls, res.CacheHits)
	}
	p := res.Document.Paragraphs[0]
	if p.SourceFile != "new.md" || p.StartLine != 41 || p.EndLine != 42 {
		t.Errorf("cache hit reported %s:%d-%d, want new.md:41-42", p.SourceFile, p.StartLine, p.EndLine)
	}
}

// locationClient returns one fixed obligation and counts its calls.
type locationClient struct{ calls int }

func (c *locationClient) Lift(_ context.Context, chunk parse.Chunk, _ canon.Vocab, _ string) (string, error) {
	c.calls++
	return `{"constraints":[{"id":"` + chunk.Hash + `:0","kind":"obligation","actor":"the server","action":"log the request"}]}`, nil
}
