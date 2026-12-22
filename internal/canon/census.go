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
	"strings"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// Census is a document-level signature vocabulary offered to every pass-2
// paragraph lift. Each axis table is evidence-gated: an entry appears only if >=2 distinct pass-1 paragraphs independently
// named it.
type Census struct {
	// Actors: canonical names for the document's distinct acting systems.
	Actors []CensusActor `json:"actors"`
	// Acts: canonical surfaces for cross-paragraph repeated acts, each carrying
	// its distinguishing-token set so distinct acts that share a head are kept
	// separate.
	Acts []CensusAct `json:"acts"`
	// Quantities: canonical names for numeric quantities.
	Quantities []CensusQuantity `json:"quantities"`
}

// CensusActor is one canonical actor and the surfaces that alias to it.
type CensusActor struct {
	Canonical string   `json:"canonical"`
	Aliases   []string `json:"aliases"`
	Support   int      `json:"support"`
}

// CensusAct is one canonical act. Distinguish lists tokens that, if present,
// mark a DIFFERENT act — the structural form of the distinctness safeguard;
// it round-trips through the cache intact.
type CensusAct struct {
	Canonical   string   `json:"canonical"`
	Aliases     []string `json:"aliases"`
	Distinguish []string `json:"distinguish"`
	Support     int      `json:"support"`
}

// CensusQuantity is one canonical numeric quantity.
type CensusQuantity struct {
	Canonical string   `json:"canonical"`
	Aliases   []string `json:"aliases"`
	Support   int      `json:"support"`
}

// minSupport is the evidence gate: a census entry must be named by at
// least two distinct paragraphs to be a cross-paragraph anchor. A single-
// paragraph surface is not a shared signature.
const minSupport = 2

// Validate enforces the structural evidence gate: every Actor, Act, and
// Quantity must carry Support >= minSupport. A census deserialized from any
// source with an under-supported entry is a schema violation, rejected here
// rather than offered as a false anchor downstream. Validate is the gate the
// cache read runs before serving an entry.
func (c Census) Validate() error {
	for i, a := range c.Actors {
		if a.Support < minSupport {
			return fmt.Errorf("canon: census actor %d (%q) support %d < %d", i, a.Canonical, a.Support, minSupport)
		}
	}
	for i, a := range c.Acts {
		if a.Support < minSupport {
			return fmt.Errorf("canon: census act %d (%q) support %d < %d", i, a.Canonical, a.Support, minSupport)
		}
	}
	for i, q := range c.Quantities {
		if q.Support < minSupport {
			return fmt.Errorf("canon: census quantity %d (%q) support %d < %d", i, q.Canonical, q.Support, minSupport)
		}
	}
	return nil
}

// cachedCensus is the on-disk envelope, stamped with dsl.SchemaVersion so a
// schema bump invalidates the cache uniformly — mirrors cachedVocab.
type cachedCensus struct {
	SchemaVersion string `json:"schema_version"`
	Census        Census `json:"census"`
}

// censusCacheKey returns the SHA-256 hex over (a) the builder's identity and
// (b) the sorted-and-joined paragraph hashes — the same two determinants the
// vocab cache key folds (cacheKey), for the same reasons. The builder IS the
// LLM, so a census built by one model must never be served to a run using
// another; the identity is folded via NormalizerIdentifier exactly as the
// vocab cache does. A builder that doesn't implement it contributes "" (one
// deterministic bucket). Sorting makes the key insensitive to chunk-order
// shuffling. The dsl schema version is NOT in the filename — it lives inside
// the cached entry and is checked on read, invalidating every bucket uniformly
// without widening the filename (matches the vocab cache).
func censusCacheKey(chunks []parse.Chunk, builder Normalizer) string {
	identity := ""
	if id, ok := builder.(NormalizerIdentifier); ok {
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

// readCensusCache loads a census from disk if present, the schema version
// matches, AND it passes Validate. Missing file or schema mismatch returns
// (zero, false, nil) to force a re-build; an old hash-only/pre-fix entry keyed
// without the identity prefix simply isn't found at the identity-folded path,
// so it misses cleanly. A decoded entry that fails the structural Support gate
// is surfaced as an error rather than silently served — a corrupt/hand-edited
// cache must not bypass the evidence gate.
func readCensusCache(path string) (Census, bool, error) {
	bs, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Census{}, false, nil
		}
		return Census{}, false, fmt.Errorf("canon: read census cache: %w", err)
	}
	var entry cachedCensus
	if err := json.Unmarshal(bs, &entry); err != nil {
		return Census{}, false, fmt.Errorf("canon: decode census cache %s: %w", path, err)
	}
	if entry.SchemaVersion != dsl.SchemaVersion {
		return Census{}, false, nil
	}
	if err := entry.Census.Validate(); err != nil {
		return Census{}, false, fmt.Errorf("canon: cached census failed validation: %w", err)
	}
	return entry.Census, true, nil
}

// writeCensusCache persists the census to <path> with atomic temp+rename
// semantics so a Ctrl-C mid-write doesn't leave a half-baked entry — mirrors
// writeVocabCache. The census must pass Validate before it is written: an
// under-supported census is never persisted.
func writeCensusCache(dir, path string, census Census) error {
	if err := census.Validate(); err != nil {
		return fmt.Errorf("canon: refusing to cache invalid census: %w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	entry := cachedCensus{SchemaVersion: dsl.SchemaVersion, Census: census}
	bs, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "census-*.json")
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

// censusCachePath returns the on-disk path for a document's census entry,
// alongside the vocab cache at <cacheDir>/census-<key>.json.
func censusCachePath(cacheDir, key string) string {
	return filepath.Join(cacheDir, "census-"+key+".json")
}

// CacheCensus stores a freshly-built census for a (chunks, builder) pair, and
// LoadCensus reads it back, keyed identically to the vocab cache. noCache, when
// true, bypasses BOTH the read and the write — every call re-builds and persists
// nothing, mirroring BuildCached's NoCache semantics so a single --no-cache run
// bypasses every cache in the pipeline uniformly. These are the cache primitives
// the BuildCensus pass-1 call drives.
//
// LoadCensus returns (census, hit, error). A miss (no entry, schema mismatch,
// old hash-only entry, or noCache) returns hit=false with a zero Census.
func LoadCensus(chunks []parse.Chunk, builder Normalizer, cacheDir string, noCache bool) (Census, bool, error) {
	if noCache {
		return Census{}, false, nil
	}
	key := censusCacheKey(chunks, builder)
	return readCensusCache(censusCachePath(cacheDir, key))
}

// CacheCensus persists census for the (chunks, builder) pair unless noCache is
// set, in which case it is a no-op (write bypass).
func CacheCensus(chunks []parse.Chunk, builder Normalizer, cacheDir string, noCache bool, census Census) error {
	if noCache {
		return nil
	}
	key := censusCacheKey(chunks, builder)
	return writeCensusCache(cacheDir, censusCachePath(cacheDir, key), census)
}

// CensusBuilder is the contract for the pass-1 document-level census build.
// Given every normative paragraph of one document (the joined paragraph
// texts) and the bound CensusSchema, the builder returns a JSON document
// conforming to that schema — one LLM call per file. It mirrors the
// Normalizer contract pattern (the When-vocab build) but on the wider census
// schema.
//
// The production builders are the Fireworks and Anthropic lift clients (they
// also implement LLMClient and Normalizer); a builder that does not implement
// CensusBuilder yields no census and the lift runs unchanged (the
// do-no-harm empty-census floor). The builder IS the LLM, so a census
// it produces is keyed by its NormalizerIdentifier identity in the cache,
// exactly as the vocab cache keys the Normalizer.
type CensusBuilder interface {
	BuildCensus(ctx context.Context, paragraphs []string, schema string) (string, error)
}

// CensusSchema is the JSON Schema (Draft 2020-12) bounding a CensusBuilder's
// pass-1 response. It mirrors NormalizerSchema, widened to the three census
// axis tables (actors, acts, quantities). `support` is the count of distinct
// paragraphs naming the entry; `distinguish` carries the tokens that mark a
// DIFFERENT act. Hand-written; if you add a field, also update the
// parsing in BuildCensus so it is consumed.
const CensusSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "nomos.canon.Census",
  "type": "object",
  "additionalProperties": false,
  "required": ["actors", "acts", "quantities"],
  "properties": {
    "actors": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["canonical", "aliases", "support"],
        "properties": {
          "canonical": {"type": "string"},
          "aliases": {"type": "array", "items": {"type": "string"}},
          "support": {"type": "integer"}
        }
      }
    },
    "acts": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["canonical", "aliases", "distinguish", "support"],
        "properties": {
          "canonical": {"type": "string"},
          "aliases": {"type": "array", "items": {"type": "string"}},
          "distinguish": {"type": "array", "items": {"type": "string"}},
          "support": {"type": "integer"}
        }
      }
    },
    "quantities": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["canonical", "aliases", "support"],
        "properties": {
          "canonical": {"type": "string"},
          "aliases": {"type": "array", "items": {"type": "string"}},
          "support": {"type": "integer"}
        }
      }
    }
  }
}`

// censusResponse is the in-memory shape of CensusSchema. The field tags match
// the Census json tags so the model's output maps straight onto the wire
// census; the build then re-applies the evidence gate structurally rather than
// trusting the model's self-reported support counts.
type censusResponse struct {
	Actors []struct {
		Canonical string   `json:"canonical"`
		Aliases   []string `json:"aliases"`
		Support   int      `json:"support"`
	} `json:"actors"`
	Acts []struct {
		Canonical   string   `json:"canonical"`
		Aliases     []string `json:"aliases"`
		Distinguish []string `json:"distinguish"`
		Support     int      `json:"support"`
	} `json:"acts"`
	Quantities []struct {
		Canonical string   `json:"canonical"`
		Aliases   []string `json:"aliases"`
		Support   int      `json:"support"`
	} `json:"quantities"`
}

// BuildCensusPrompt assembles the pass-1 instruction: the model is
// shown every normative paragraph and asked, ACROSS paragraphs, for the
// distinct actors, repeated acts, and numeric quantities — each with one
// canonical surface and its aliases. The two load-bearing instructions are
// the MERGE-DRIFT rule (the same entity named with different surfaces
// across paragraphs is ONE entry: canonical plus aliases, support counted on
// the merged entity), the DISTINCTNESS rule (two surfaces are the
// SAME act only if same action on same object; else two acts plus the
// distinguishing token under `distinguish`), and the >=2-paragraph evidence
// gate (only entities named in two distinct paragraphs). The gate is
// also enforced structurally at build (BuildCensus drops Support<2), but the
// prompt asks the model to honour all three so it self-reports support and
// distinguish boundaries.
//
// Exported, symmetric with BuildVocabPrompt.
func BuildCensusPrompt(paragraphs []string) string {
	var b strings.Builder
	b.WriteString(`You will be shown every normative paragraph of one specification document.
Identify, ACROSS paragraphs, the distinct acting systems (actors), the
repeated acts, and the numeric quantities. For each, give one canonical
surface and the alias surfaces that denote the same entity.

CRITICAL — merge surface drift: the SAME actor, object, or act is often
named with DIFFERENT surfaces in different paragraphs. Group those surfaces
into one entry EVEN WHEN THE WORDING DIFFERS, as canonical plus aliases. For
example, if paragraph 1 says "the CA" and paragraph 2 says "the certificate
authority", that is ONE actor named in two paragraphs: canonical
"certificate_authority", aliases ["the CA", "the certificate authority"],
support 2. The point of aliases is to reunite drifted surfaces of one entity.

CRITICAL — distinctness: merge ONLY when the referent is genuinely the same
(same actor, or the same action on the same object). If two surfaces differ
in WHAT they act on, they are TWO entries, not aliases — even if they share a
verb. A Content-Length header and a Content-Type header are TWO acts; alert
code X and alert code Y are TWO acts. Keep them separate and list the
distinguishing token (e.g. "Content-Type", "code Y") under "distinguish".
Never merge a distinction that is itself the subject of the document. Surface
drift of ONE entity merges; genuinely different objects never do.

Only emit an actor/act/quantity named in at least TWO distinct paragraphs.
Set "support" to the number of distinct paragraphs that name the MERGED
entity — a drifted pair spread across two paragraphs has support 2.

Paragraphs:
`)
	for i, p := range paragraphs {
		fmt.Fprintf(&b, "[%d] %s\n", i+1, p)
	}
	return b.String()
}

// BuildCensus is the pass-1 builder: a single document-level LLM call (one per
// file) that takes all the file's paragraph texts and emits the document-level
// signature census. It is cache-first — LoadCensus serves a prior census for
// the (chunks, builder-identity) pair on a hit, and CacheCensus persists a
// freshly-built one on a miss — and honours noCache (which bypasses BOTH the
// read and the write, mirroring BuildCached). The single LLM call is made only
// on a cache miss.
//
// EVIDENCE GATE AT BUILD (complementing the load-time Validate gate):
// every entry the model returns with Support < minSupport is DROPPED here, at
// build time, before the census is cached or offered — so a singleton never
// becomes a false anchor even if the model mis-reports it. Distinguish tokens
// are carried through verbatim. The returned census always satisfies
// Validate (every surviving entry has Support >= minSupport), so CacheCensus
// never refuses it.
//
// BuildCensus returns (census, error). On any builder/parse error it returns a
// zero census and the error; the caller (main.go) degrades best-effort to an
// empty census so the lift proceeds unchanged (the do-no-harm floor).
func BuildCensus(ctx context.Context, chunks []parse.Chunk, builder CensusBuilder, cacheDir string, noCache bool) (Census, error) {
	// Cache read. The builder must also be a Normalizer to key the cache by
	// identity (the production clients are both); a non-Normalizer builder
	// keys into the empty-identity bucket via LoadCensus's nil-safe path.
	normalizer, _ := builder.(Normalizer)
	if cached, ok, err := LoadCensus(chunks, normalizer, cacheDir, noCache); err != nil {
		return Census{}, err
	} else if ok {
		return cached, nil
	}

	paragraphs := make([]string, len(chunks))
	for i, c := range chunks {
		paragraphs[i] = c.Text
	}
	raw, err := builder.BuildCensus(ctx, paragraphs, CensusSchema)
	if err != nil {
		return Census{}, fmt.Errorf("canon: build census: %w", err)
	}
	var resp censusResponse
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		return Census{}, fmt.Errorf("canon: parse census response: %w", err)
	}
	census := censusFromResponse(resp)

	if err := CacheCensus(chunks, normalizer, cacheDir, noCache, census); err != nil {
		return Census{}, fmt.Errorf("canon: cache census: %w", err)
	}
	return census, nil
}

// censusFromResponse maps the model's pass-1 response onto a Census, applying
// the build-time evidence gate: any entry with Support < minSupport is dropped
// so a singleton never reaches the cache or the prompt. Distinguish tokens are
// preserved on acts. The result satisfies Census.Validate by construction.
func censusFromResponse(resp censusResponse) Census {
	var c Census
	for _, a := range resp.Actors {
		if a.Support < minSupport {
			continue
		}
		c.Actors = append(c.Actors, CensusActor{Canonical: a.Canonical, Aliases: a.Aliases, Support: a.Support})
	}
	for _, a := range resp.Acts {
		if a.Support < minSupport {
			continue
		}
		c.Acts = append(c.Acts, CensusAct{Canonical: a.Canonical, Aliases: a.Aliases, Distinguish: a.Distinguish, Support: a.Support})
	}
	for _, q := range resp.Quantities {
		if q.Support < minSupport {
			continue
		}
		c.Quantities = append(c.Quantities, CensusQuantity{Canonical: q.Canonical, Aliases: q.Aliases, Support: q.Support})
	}
	return c
}
