package canon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/ears"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// cachedVocab is the on-disk envelope for a built vocabulary, stamped
// with the dsl.SchemaVersion so a schema bump invalidates the cache
// just like it does for lift entries.
type cachedVocab struct {
	SchemaVersion string `json:"schema_version"`
	Vocab         Vocab  `json:"vocab"`
}

// BuildCached is the production caller — runs Build once per unique
// (spec content, normalizer identity) pair, caches the result, and
// returns the cached vocab on subsequent calls. The cache key is the
// SHA-256 over the normalizer's identity plus the canonically-ordered
// concatenation of paragraph hashes; a single changed paragraph — or a
// change of normalizing model — invalidates the entry and triggers a
// re-Normalize.
//
// cacheDir is the same directory the lift cache uses. Stored at
// `<cacheDir>/canon-<key>.json`.
//
// noCache, when true, bypasses BOTH the cache read and the cache write —
// every call re-invokes the Normalizer and persists nothing. This mirrors
// the lift path's NoCache semantics (and the sibling lift-cache fix); before this
// the canon cache had no bypass at all, so --no-cache silently served
// stale vocab. The flag is threaded from the same effectiveNoCache the
// lift pass uses, so a single --no-cache (or a resample run) bypasses
// every cache in the pipeline uniformly.
//
// BuildCached returns Vocab, diagnostics, error. Diagnostics are
// always regenerated from chunks (they're cheap and depend only on
// the EARS classifier, not on the LLM); they are NOT persisted in the
// vocab cache so a future EARS extension immediately shows fewer
// needs_classification diagnostics without forcing a cache bust.
func BuildCached(ctx context.Context, chunks []parse.Chunk, classifier *ears.Registry, normalizer Normalizer, cacheDir string, noCache bool) (Vocab, []Diagnostic, error) {
	// Diagnostics regenerated unconditionally — see comment above.
	_, diags := collectAntecedentsAndDiagnostics(chunks, classifier)

	key := cacheKey(chunks, normalizer)
	path := filepath.Join(cacheDir, "canon-"+key+".json")
	if !noCache {
		if v, ok, err := readVocabCache(path); err != nil {
			return nil, diags, err
		} else if ok {
			return v, diags, nil
		}
	}
	vocab, _, err := Build(ctx, chunks, classifier, normalizer)
	if err != nil {
		return nil, diags, err
	}
	if noCache {
		return vocab, diags, nil
	}
	if err := writeVocabCache(cacheDir, path, vocab); err != nil {
		return vocab, diags, fmt.Errorf("canon: cache write: %w", err)
	}
	return vocab, diags, nil
}

// cacheKey returns the SHA-256 hex over (a) the normalizer's identity and
// (b) the sorted-and-joined paragraph hashes. Two inputs determine a
// cached vocab's CONTENT and so must both key it:
//
//   - normalizer identity — the Normalizer IS the LLM, so a vocab built by
//     one model must never be served to a run using another. Folded in via
//     NormalizerIdentifier (the lift clients' LiftIdentity()); a normalizer
//     that doesn't implement it contributes "" (one deterministic bucket).
//     This is the primary defect: pre-fix the key was paragraph hashes
//     ONLY, so a cross-model run silently served another model's vocab.
//   - paragraph hashes — the phrase set fed to the Normalizer is derived
//     deterministically from the chunks (collectAntecedentsAndDiagnostics over chunk
//     text), so the paragraph-hash set already fully captures the phrase
//     input; hashing the phrases directly would be redundant. Sorting
//     makes the key insensitive to chunk-order shuffling that could
//     otherwise change the key without changing the spec.
//
// NormalizerSchema is NOT folded in: it is a compile-time package constant
// (one value per binary), so it cannot vary between two runs of the same
// binary and a schema-shape change ships as a new binary. The dsl schema
// version IS still guarded — it lives inside the cached entry and is
// checked on read (readVocabCache), invalidating every key bucket
// uniformly without widening the filename, exactly as the lift
// schema guard.
func cacheKey(chunks []parse.Chunk, normalizer Normalizer) string {
	identity := ""
	if id, ok := normalizer.(NormalizerIdentifier); ok {
		identity = id.LiftIdentity()
	}
	hashes := make([]string, len(chunks))
	for i, c := range chunks {
		hashes[i] = c.Hash
	}
	sort.Strings(hashes)
	rec := "identity\x00" + identity + "\n" + joined(hashes)
	sum := sha256.Sum256([]byte(rec))
	return hex.EncodeToString(sum[:])
}

func joined(xs []string) string {
	out := ""
	for _, x := range xs {
		out += x + "\n"
	}
	return out
}

// readVocabCache loads a vocab from disk if present and schema-version
// matches. Missing file returns (zero, false, nil). Decode errors are
// surfaced. Schema mismatch returns (zero, false, nil) to force a
// re-build.
func readVocabCache(path string) (Vocab, bool, error) {
	bs, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("canon: read cache: %w", err)
	}
	var entry cachedVocab
	if err := json.Unmarshal(bs, &entry); err != nil {
		return nil, false, fmt.Errorf("canon: decode cache %s: %w", path, err)
	}
	if entry.SchemaVersion != dsl.SchemaVersion {
		return nil, false, nil
	}
	return entry.Vocab, true, nil
}

// writeVocabCache persists the vocab to <path> with atomic temp+rename
// semantics so a Ctrl-C mid-write doesn't leave a half-baked entry.
func writeVocabCache(dir, path string, vocab Vocab) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	entry := cachedVocab{
		SchemaVersion: dsl.SchemaVersion,
		Vocab:         vocab,
	}
	bs, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "canon-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(bs); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}
