package lift

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// LiftIdentifier is the optional contract an LLMClient implements so the
// lift cache can distinguish lifts produced by DIFFERENT model identities.
// LiftIdentity returns a stable string that uniquely identifies everything
// about the client that can change a lift's OUTPUT for a fixed paragraph:
// the model slug, the backend/endpoint, the structured-output interface,
// the prompt options (few-shot, mandate-outcome), and the sampling temperature.
//
// A client that does NOT implement this interface (the StubClient — its
// fixtures are pre-formed and indexed by hash, so it has exactly one
// identity) contributes the empty string, giving it a single stable
// fingerprint bucket. This is why the stub keeps hitting its own cache
// deterministically across the suite.
//
// This accessor exists BECAUSE LLMClient is an interface: Lift only sees
// opts.LLMClient, so the only way to fold the model's identity into the
// cache key is to ask the client for it.
type LiftIdentifier interface {
	LiftIdentity() string
}

// liftFingerprint is the stable hash of every parameter that can change
// what a cached lift CONTAINS for a fixed paragraph hash. The cache sits
// at the per-paragraph-MERGED level (after the N-sample agreement gate,
// see liftChunk's writeCache call sites), so the fingerprint must cover
// both the per-sample lift inputs AND the merge inputs:
//
//   - client identity (model/backend/interface/prompt options/
//     temperature) — via LiftIdentifier; the PRIMARY defect. Without it a
//     cross-model eval silently serves another model's lifts. The stub and
//     any client not implementing LiftIdentifier contribute "" (one bucket).
//   - vocab — the canonical antecedent vocabulary is injected into the lift
//     prompt (BuildPrompt), so it changes the emitted `when` clauses. Two
//     runs with different vocab produce different lifts for the same text.
//   - sampleCount / agreementMode — these operate
//     ABOVE the per-sample lift, but they select WHICH merged artifact is
//     cached: strict vs. majority
//     drop, single-call vs. agreement-gated. The cache stores the merged
//     result, so a change here changes the cached contents.
//   - census — the document-level signature census (canon.Census) is
//     offered to every pass-2 paragraph lift via BuildPrompt's offer-blocks,
//     so a paragraph lifted under one
//     census renders different `actor`/`act`/`quantity` surfaces than under
//     another. A census-conditioned pass-2 that did NOT fold the census into
//     the key would re-introduce the cross-model contamination defect on a
//     new axis: the HEAD hash would collide and serve a lift produced
//     under a DIFFERENT census. A nil/empty census (the common case on a
//     short natural fixture, and every non-census run) folds to NOTHING, so
//     its fingerprint is byte-identical to the pre-census key — the
//     census-absent path is completely unaffected.
//
// Schema version is NOT folded in: it already lives inside the cached
// entry and is checked on read (readCache), so a schema bump invalidates
// every fingerprint bucket uniformly without widening the key.
//
// The canonical form is a newline-joined, field-tagged record hashed with
// SHA-256 (the package idiom — see parse.go and canon/cache.go); the hex
// digest is the fingerprint folded into the cache path.
func liftFingerprint(client LLMClient, vocab canon.Vocab, census canon.Census, sampleCount int, agreementMode string) string {
	identity := ""
	if id, ok := client.(LiftIdentifier); ok {
		identity = id.LiftIdentity()
	}
	// canon.Vocab is a map; serialise it order-independently so a vocab's
	// fingerprint depends on its CONTENT, not Go map iteration order.
	phrases := make([]string, 0, len(vocab))
	for p := range vocab {
		phrases = append(phrases, p)
	}
	sort.Strings(phrases)
	rec := "identity\x00" + identity + "\n"
	for _, p := range phrases {
		ref := vocab[p]
		rec += "vocab\x00" + p + "\x00" + ref.Variable + "\x00" + ref.Value + "\n"
	}
	rec += "samples\x00" + strconv.Itoa(sampleCount) + "\n"
	rec += "mode\x00" + agreementMode + "\n"
	rec += censusFingerprintRecord(census)
	sum := sha256.Sum256([]byte(rec))
	return hex.EncodeToString(sum[:])
}

// censusFingerprintRecord serialises a canon.Census into the fingerprint's
// canonical-record form, order-independently so the key tracks CONTENT not
// slice order: each axis table is sorted by canonical name, and each entry's
// alias/distinguish lists are sorted in place. Support is folded in too — a
// census whose evidence count changed offered a different anchor.
//
// LOAD-BEARING: a nil/empty census (no actors, acts, or quantities) returns
// the empty string, so the appended record is zero bytes and the overall
// fingerprint is byte-identical to the pre-census key. Non-census runs and
// the census-absent path are therefore completely unaffected; this is pinned
// by TestFingerprintNilCensusIdenticalToPreCensusKey in cache_test.go.
func censusFingerprintRecord(census canon.Census) string {
	if len(census.Actors) == 0 && len(census.Acts) == 0 && len(census.Quantities) == 0 {
		return ""
	}
	actors := append([]canon.CensusActor(nil), census.Actors...)
	sort.Slice(actors, func(i, j int) bool { return actors[i].Canonical < actors[j].Canonical })
	acts := append([]canon.CensusAct(nil), census.Acts...)
	sort.Slice(acts, func(i, j int) bool { return acts[i].Canonical < acts[j].Canonical })
	quantities := append([]canon.CensusQuantity(nil), census.Quantities...)
	sort.Slice(quantities, func(i, j int) bool { return quantities[i].Canonical < quantities[j].Canonical })

	rec := ""
	for _, a := range actors {
		rec += "census-actor\x00" + a.Canonical + "\x00" + joinSorted(a.Aliases) +
			"\x00" + strconv.Itoa(a.Support) + "\n"
	}
	for _, a := range acts {
		rec += "census-act\x00" + a.Canonical + "\x00" + joinSorted(a.Aliases) +
			"\x00" + joinSorted(a.Distinguish) + "\x00" + strconv.Itoa(a.Support) + "\n"
	}
	for _, q := range quantities {
		rec += "census-quantity\x00" + q.Canonical + "\x00" + joinSorted(q.Aliases) +
			"\x00" + strconv.Itoa(q.Support) + "\n"
	}
	return rec
}

// joinSorted returns the elements of ss sorted and unit-separated, so a list's
// contribution to the fingerprint depends on its content, not its order. A nil
// or empty slice contributes the empty string.
func joinSorted(ss []string) string {
	sorted := append([]string(nil), ss...)
	sort.Strings(sorted)
	return strings.Join(sorted, "\x1f")
}

// readCache returns (paragraph, true, nil) when a usable cache entry
// exists at <dir>/<fingerprint>-<hash>.json and its schema version
// matches the current dsl.SchemaVersion. EVERY non-hit outcome is a clean
// cache MISS (zero, false, nil): a missing file, a version-mismatched
// entry, a stored-hash mismatch, AND a corrupt/unreadable entry — a
// non-NotExist read error (permission denied, the path is a directory) or
// a JSON decode failure (truncated or garbage bytes). readCache NEVER
// returns an error.
//
// A corrupt entry degrades to a re-lift rather than failing the run: a
// re-lift is always sound (it just re-invokes the LLM and re-derives the
// paragraph), so one bad file in the cache directory can never yield a
// wrong verdict — it can only cost a re-lift. The alternative, surfacing
// the error to the caller (which treats it as fatal), let a single
// corrupt file crash the whole run.
//
// A skipped corrupt entry emits ONE operator warning to os.Stderr (so the
// skip is visible, not silent) and is best-effort removed so the next run
// is a clean miss instead of re-warning. The remove error is ignored: if
// the bad file cannot be deleted (a directory at the path, a read-only
// dir) the worst case is the warning recurs, which is harmless.
//
// The fingerprint prefix is what fixes the cross-model contamination
// defect: a paragraph lifted by a different model identity (or vocab, or
// sampling config) lands at a different path, so it MISSES rather than
// silently serving another model's lift. Old flat <hash>.json entries (no
// fingerprint prefix) can never match the new path, so they miss cleanly
// and harmlessly.
func readCache(dir, fingerprint, hash string) (dsl.Paragraph, bool, error) {
	path := cachePath(dir, fingerprint, hash)
	bs, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return dsl.Paragraph{}, false, nil
		}
		// Unreadable entry (permission denied, path is a directory, …):
		// degrade to a miss so the paragraph re-lifts. Sound — a re-lift
		// can never produce a wrong verdict.
		skipCorruptEntry(path, err.Error())
		return dsl.Paragraph{}, false, nil
	}
	var entry cachedEntry
	if err := json.Unmarshal(bs, &entry); err != nil {
		// Corrupt entry (truncated, garbage, empty): degrade to a miss.
		skipCorruptEntry(path, err.Error())
		return dsl.Paragraph{}, false, nil
	}
	if entry.SchemaVersion != dsl.SchemaVersion {
		return dsl.Paragraph{}, false, nil
	}
	if entry.Paragraph.Hash != hash {
		// Hash mismatch is a corruption signal; the cache file claims to
		// hold a different paragraph than its filename suggests.
		// Disregard it (force a re-lift) rather than trust either side.
		return dsl.Paragraph{}, false, nil
	}
	return entry.Paragraph, true, nil
}

// skipCorruptEntry logs the one-line operator warning for a corrupt or
// unreadable cache entry that readCache is degrading to a miss, then makes a
// best-effort attempt to delete the bad file so the next run is a clean miss
// rather than another warning. The warning matches the stderr convention the
// lift package already uses for non-fatal dump failures (see liftChunk). The
// remove error is deliberately ignored: a self-heal failure is harmless (the
// warning simply recurs), and a path that cannot be read may also not be
// removable (e.g. a directory at the cache path).
func skipCorruptEntry(path, reason string) {
	fmt.Fprintf(os.Stderr, "nomos: cache: skipping corrupt entry %s: %s; re-lifting\n", path, reason)
	_ = os.Remove(path)
}

// writeCache persists the lifted paragraph to
// <dir>/<fingerprint>-<hash>.json. The cache directory is created if it
// does not already exist.
func writeCache(dir, fingerprint string, para dsl.Paragraph) error {
	if err := dirExistsOrMkdir(dir); err != nil {
		return fmt.Errorf("mkdir cache %s: %w", dir, err)
	}
	entry := cachedEntry{
		SchemaVersion: dsl.SchemaVersion,
		Paragraph:     para,
	}
	bs, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return fmt.Errorf("encode cache entry: %w", err)
	}
	// Write to a temp file then rename for atomicity — partial writes
	// (interrupted CI runs) should never leave a half-baked cache entry
	// behind.
	tmp, err := os.CreateTemp(dir, "lift-*.json")
	if err != nil {
		return fmt.Errorf("create temp: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(bs); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("write temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("close temp: %w", err)
	}
	if err := os.Rename(tmpName, cachePath(dir, fingerprint, para.Hash)); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("rename: %w", err)
	}
	return nil
}
