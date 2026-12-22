// Package lift turns parsed paragraph chunks into a lifted dsl.Document by
// running each unique paragraph through an LLM, caching the result by
// content hash, and gating each lift through the solver for internal
// consistency.
//
// The content-hash cache is what gives Nomos its determinism guarantee:
// for any paragraph whose normalized text is unchanged, the cached lift
// is reused, so two CI runs on the same spec text produce byte-identical
// downstream output. The LLM is invoked once per unique paragraph, not
// once per Nomos invocation.
//
// The confidence gate is what protects callers from confident-but-wrong
// LLM output: every lifted paragraph is itself lowered to SMT-LIB and
// run through the solver in isolation. If the per-paragraph encoding is
// already UNSAT (the LLM lifted a paragraph into internally contradictory
// constraints — almost certainly a mis-interpretation), the lift is
// dropped from the document and a diagnostic is recorded in its place.
// The downstream pipeline then sees no constraints from that paragraph
// rather than spurious ones.
package lift

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/parse"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// LLMClient is the contract Lift requires from a language-model backend.
// Implementations may call a remote API, run a local model, or — in
// tests — replay fixture responses keyed by hash.
//
// The chunk argument carries the source paragraph, its hash (the cache
// key), and its provenance. The vocab argument, when non-empty, lists
// canonical (variable, value) names the backend should use when
// emitting `when` clauses for known antecedent phrases — see the canon
// package. The schema argument is informational: backends with native
// structured-output support should constrain their generation against
// it.
//
// Implementations return a string of JSON conforming to dsl.JSONSchema()
// (a single dsl.Paragraph, not the full Document).
type LLMClient interface {
	Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error)
}

// Options tunes a single Lift call.
type Options struct {
	// CacheDir is where cached lifts are persisted. Empty means
	// ".nomos/lifts" relative to the working directory.
	CacheDir string
	// NoCache disables both reading and writing the cache. Cache hits
	// still drive determinism, so NoCache is for one-off invocations
	// (smoke tests, lift-quality probes, "what would the LLM say
	// fresh?") rather than production CI.
	NoCache bool
	// LLMClient does the actual extraction. Required; Lift returns an
	// error if nil.
	LLMClient LLMClient
	// ConfidenceGate, when true (default), runs the per-paragraph
	// solver round-trip. Disabling is occasionally useful in
	// integration tests that pre-seed deliberately-broken stub lifts.
	ConfidenceGate bool
	// Z3Binary, if non-empty, is passed through to solve.Options.Binary
	// during the confidence-gate round-trip. Empty defers to solve's
	// PATH lookup.
	Z3Binary string
	// SampleCount controls the N-sample agreement gate. 0 → use
	// DefaultSampleCount (3); 1 → gate disabled (single call); ≥2 → require strict agreement across that many calls.
	// See agreement.go.
	SampleCount int
	// Vocab is the canonical antecedent vocabulary the lift prompt
	// will instruct the model to prefer. Empty means no guidance — the
	// model freelances variable names. See the canon package.
	Vocab canon.Vocab
	// Census is the document-level signature census (canon.Census) offered
	// to every pass-2 paragraph lift as a canonical vocabulary on the
	// actor/act/quantity axes — the axes the When-vocab does not cover. It
	// is OFFERED, never folded: BuildPrompt renders it as offer-blocks the
	// model MAY use to keep signatures consistent across paragraphs, with
	// the source prose in hand; no gate-side fold is ever performed (the
	// over-merge trap discipline). An
	// empty/zero census renders nothing, so the assembled prompt is
	// byte-identical to the base prompt (do no harm).
	// liftFingerprint folds the same field into the cache key.
	Census canon.Census
	// AgreementMode selects how the N-sample gate handles per-sample
	// failures and disagreements. Empty string defaults to
	// AgreementStrict. AgreementMajority tolerates up to ⌊N/2⌋
	// per-sample errors and requires the remaining ⌈N/2⌉ successful
	// samples to canonical-agree; designed for small/medium models
	// where occasional per-sample noise is expected. Frontier-model
	// users should keep strict.
	AgreementMode string
	// RetainSamples, when true, makes Lift return the full set of
	// SUCCESSFUL per-paragraph samples (the third return value) in
	// addition to the plurality-selected Document. This is purely
	// additive: it never changes which paragraph or diagnostic the
	// agreement gate produces. Off by default; when false the retained
	// map is nil. Samples are captured only on a cache miss (the path
	// that actually invokes the LLM); a cache hit contributes no
	// retained samples because no sampling occurred.
	RetainSamples bool
	// Concurrency is the most model requests (and per-paragraph solver runs)
	// this Lift keeps in flight at once. Zero means DefaultConcurrency(); one
	// reads the document strictly in order, one request at a time. The result
	// does not depend on the value: paragraphs are read independently of each
	// other and assembled in document order.
	Concurrency int
	// slots enforces Concurrency across paragraphs and their samples. Lift
	// sets it; it is nil for a sequential run.
	slots slots
	// DumpDir, when non-empty, turns on lift-content instrumentation: one
	// JSON artifact per paragraph is written to this directory, capturing the
	// paragraph identity, the client's LiftIdentity, and the constraints at
	// every visible stage (per-sample and post-agreement merge). It is orthogonal to
	// caching — a cache-served paragraph is dumped with served_from_cache=true
	// and no fabricated per-sample stage — and writes regardless of NoCache.
	// Dump-write failures are non-fatal (the caller logs a stderr warning):
	// instrumentation must never kill a run. Stdout is byte-identical with and
	// without this field set; artifacts go ONLY to the directory.
	DumpDir string
}

// Agreement-mode constants for lift.Options.AgreementMode.
const (
	AgreementStrict   = "strict"
	AgreementMajority = "majority"
)

// Diagnostic is a per-paragraph note explaining why a particular lift was
// dropped or downgraded. The lift package never panics or fails the whole
// run on a single bad paragraph; it surfaces the issue here so the
// caller can decide whether to abort or proceed with partial coverage.
type Diagnostic struct {
	ParagraphHash string `json:"paragraph_hash"`
	StartLine     int    `json:"start_line"`
	EndLine       int    `json:"end_line"`
	Reason        string `json:"reason"`
	Detail        string `json:"detail,omitempty"`
}

const (
	// DefaultCacheDir is the on-disk path used when Options.CacheDir is
	// empty. Relative to the working directory; CI is expected to commit
	// (or .gitignore) this folder per project convention.
	DefaultCacheDir = ".nomos/lifts"

	// cachedEntry stores a single paragraph's lifted state on disk. The
	// schema version is duplicated alongside the payload so cache
	// invalidation is local to a single file.
	cacheFileExt = ".json"
)

// cachedEntry is the on-disk shape of a single lift cache file. We store
// the full dsl.Paragraph plus a schema version stamp; if the version no
// longer matches dsl.SchemaVersion, the cache entry is discarded on
// read and the LLM is re-invoked.
type cachedEntry struct {
	SchemaVersion string        `json:"schema_version"`
	Paragraph     dsl.Paragraph `json:"paragraph"`
}

// ErrNoLLMClient is returned when Options.LLMClient is nil.
var ErrNoLLMClient = errors.New("lift: Options.LLMClient is nil")

// LiftResult bundles the outputs of a Lift call. It collapses what were
// previously four separate return values into one struct so callers wire
// the pieces by name rather than by position.
//
// Document is the lifted document. Its SourceFile is the SourceFile of the
// first chunk; we assume all chunks come from the same file (callers
// should invoke Lift once per file). Multi-file aggregation is the cmd/nomos
// layer's job.
//
// Diagnostics describe paragraphs whose lift failed the confidence gate or
// whose LLM response was unparseable.
//
// Samples maps a paragraph's content hash to the full set of SUCCESSFUL
// samples the agreement gate observed for it — including the disagreeing
// samples, not just the plurality representative that landed in the
// Document. Each retained sample carries normalised provenance
// (Hash/SourceFile/StartLine/EndLine/Text) identical to the plurality
// paragraph, so a resampled document is well-formed. The map is populated
// only when Options.RetainSamples is true and is nil otherwise; the
// Document/Diagnostics it accompanies are byte-for-byte identical
// regardless of the flag.
type LiftResult struct {
	Document    dsl.Document
	Diagnostics []Diagnostic
	Samples     map[string][]dsl.Paragraph // retained per-paragraph samples; nil unless RetainSamples

	// CacheHits is the number of paragraphs in this run that were served
	// from the lift cache (the served_from_cache path) rather than re-lifted
	// by sampling/agreement. It is purely a per-run instrumentation counter:
	// it never changes the Document, Diagnostics, or Samples, and is
	// not persisted to the cache or the serialised document. The total
	// paragraph count is len(chunks) (== len(Document.Paragraphs)); a caller
	// derives the lifted count as Total - CacheHits.
	CacheHits int
}

// Lift turns the parsed chunks into a LiftResult. See LiftResult for the
// meaning of each field.
func Lift(ctx context.Context, chunks []parse.Chunk, opts Options) (LiftResult, error) {
	if opts.LLMClient == nil {
		return LiftResult{}, ErrNoLLMClient
	}
	if opts.CacheDir == "" {
		opts.CacheDir = DefaultCacheDir
	}
	// ConfidenceGate defaults to true. To allow callers to opt out
	// explicitly, we treat the zero value (false in Go) as "use the
	// default, which is on": the gate is always on.
	_ = opts.ConfidenceGate

	doc := dsl.Document{SchemaVersion: dsl.SchemaVersion}
	if len(chunks) > 0 {
		doc.SourceFile = chunks[0].SourceFile
	}

	workers := opts.Concurrency
	if workers <= 0 {
		workers = DefaultConcurrency()
	}
	opts.Concurrency = workers
	if workers > 1 {
		opts.slots = make(slots, workers)
	}

	// A failure that ends the run (the backend refusing the key or the model,
	// or the cache being unusable) cancels the paragraphs still in flight, so
	// a refused key costs a handful of requests, not one per paragraph.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var aborted atomic.Bool

	// Each paragraph's outcome goes into its own slot. Nothing below reads the
	// slots until every worker has returned, and then only in document order,
	// so the result is the one a sequential run produces.
	outcomes := make([]paragraphOutcome, len(chunks))

	// A paragraph that repeats earlier text waits for the first copy to
	// finish. A sequential run reads the first copy and serves the rest from
	// the cache it just wrote; reading the copies side by side would ask the
	// model for the same paragraph several times and could get different
	// readings of one text. The first copy always has a lower index, so it
	// has been handed to a worker before any copy that waits on it.
	firstCopy := make(map[string]int, len(chunks))
	finished := make(map[int]chan struct{})
	waitsOn := make([]int, len(chunks))
	for i, chunk := range chunks {
		first, repeated := firstCopy[chunk.Hash]
		if !repeated {
			firstCopy[chunk.Hash] = i
			waitsOn[i] = -1
			continue
		}
		waitsOn[i] = first
		if finished[first] == nil {
			finished[first] = make(chan struct{})
		}
	}

	forEachInOrder(len(chunks), workers, func(i int) bool {
		if first := waitsOn[i]; first >= 0 {
			<-finished[first]
		}
		if done := finished[i]; done != nil {
			defer close(done)
		}
		o := &outcomes[i]
		o.para, o.diag, o.samples, o.cacheHit, o.err = liftChunk(ctx, chunks[i], opts)
		// A paragraph that finishes after the run was aborted may have been
		// cut short by the cancellation, so its outcome says nothing about
		// the paragraph.
		o.afterAbort = aborted.Load()
		o.done = true
		if o.err != nil {
			aborted.Store(true)
			cancel()
			return true
		}
		return false
	})

	var diagnostics []Diagnostic
	var retained map[string][]dsl.Paragraph
	var cacheHits int
	for i, chunk := range chunks {
		o := outcomes[i]
		if !o.done || (o.afterAbort && o.err == nil) {
			// Only reachable once the run was aborted: this paragraph was
			// never read, or was cut short. The failure that aborted the
			// run is at a later index; report it.
			return LiftResult{
				Document:    doc,
				Diagnostics: diagnostics,
				Samples:     retained,
				CacheHits:   cacheHits,
			}, abortError(chunks, outcomes)
		}
		if o.err != nil {
			return LiftResult{
				Document:    doc,
				Diagnostics: diagnostics,
				Samples:     retained,
				CacheHits:   cacheHits,
			}, liftChunkError(chunk, o.err)
		}
		if o.cacheHit {
			cacheHits++
		}
		if o.diag != nil {
			diagnostics = append(diagnostics, *o.diag)
		}
		if opts.RetainSamples && len(o.samples) > 0 {
			if retained == nil {
				retained = make(map[string][]dsl.Paragraph)
			}
			retained[chunk.Hash] = o.samples
		}
		doc.Paragraphs = append(doc.Paragraphs, o.para)
	}

	return LiftResult{
		Document:    doc,
		Diagnostics: diagnostics,
		Samples:     retained,
		CacheHits:   cacheHits,
	}, nil
}

// paragraphOutcome is what one worker records for one paragraph: liftChunk's
// return values, plus whether the paragraph was reached at all and whether it
// finished after the run had been aborted.
type paragraphOutcome struct {
	para       dsl.Paragraph
	diag       *Diagnostic
	samples    []dsl.Paragraph
	cacheHit   bool
	err        error
	done       bool
	afterAbort bool
}

// abortError returns the failure that aborted the run. When more than one
// paragraph failed before the cancellation took effect it is the one at the
// lowest index. That is not always the failure a sequential run reports: if
// two paragraphs would fail in different ways, a concurrent run reports
// whichever of them had answered by the time the run stopped.
func abortError(chunks []parse.Chunk, outcomes []paragraphOutcome) error {
	for i, o := range outcomes {
		if o.done && o.err != nil {
			return liftChunkError(chunks[i], o.err)
		}
	}
	// Unreachable: a paragraph is skipped or cut short only after some
	// paragraph has recorded an error.
	return errors.New("lift: run aborted")
}

// liftChunkError names the paragraph a failure belongs to, unless the failure
// is not about any one paragraph.
func liftChunkError(chunk parse.Chunk, err error) error {
	if IsPermanentBackendError(err) {
		return err
	}
	return fmt.Errorf("lift chunk %s: %w", chunk.Hash, err)
}

// liftChunk is the per-paragraph workflow: cache lookup → LLM call →
// confidence gate → cache write. It always returns a dsl.Paragraph
// (possibly with an empty Constraints slice when the gate dropped the
// lift) so the downstream Document still records the paragraph existed.
//
// The third return value is the set of SUCCESSFUL samples the agreement
// gate observed (nil on a cache hit, where no sampling occurs). Callers
// only consult it when Options.RetainSamples is set.
//
// The fourth return value reports whether this paragraph was served from the
// cache (the served_from_cache path) rather than re-lifted by the sampling/
// agreement gate. It is true ONLY on the cache-read hit below; every path that
// runs sampling (fresh lift, gate drop, confidence-gate drop) returns false.
// The caller sums these into LiftResult.CacheHits.
func liftChunk(ctx context.Context, chunk parse.Chunk, opts Options) (dsl.Paragraph, *Diagnostic, []dsl.Paragraph, bool, error) {
	// Lift-identity fingerprint: folds every parameter that can change
	// what a cached lift CONTAINS for this paragraph (model/backend/
	// interface/prompt options via the client, plus vocab, the census, and
	// the sample/agreement merge config) into the cache key. See
	// liftFingerprint. Computed once per chunk and reused for read+write.
	fingerprint := liftFingerprint(opts.LLMClient, opts.Vocab, opts.Census, opts.SampleCount, opts.AgreementMode)

	// Cache read. readCache degrades EVERY non-hit outcome — including a
	// corrupt or unreadable entry — to a clean miss, and never returns an
	// error (it warns + self-heals at the skip site instead). The err branch
	// below is a thin defensive belt against a future readCache that does
	// surface an error; today it is unreachable, so corruption costs a re-lift
	// rather than crashing the run.
	if !opts.NoCache {
		if cached, ok, err := readCache(opts.CacheDir, fingerprint, chunk.Hash); err != nil {
			return dsl.Paragraph{}, nil, nil, false, fmt.Errorf("read cache: %w", err)
		} else if ok {
			// Instrumentation: a cache-served paragraph has no per-sample
			// stage this run, so record served_from_cache without fabricating
			// samples. Non-fatal — a dump-write failure must not kill a run.
			if opts.DumpDir != "" {
				if err := writeDumpArtifact(opts.DumpDir, dumpArtifactFromCache(opts, chunk, cached)); err != nil {
					fmt.Fprintf(os.Stderr, "nomos: lift-dump: %v\n", err)
				}
			}
			// The cache is keyed by the paragraph's normalized text, so a hit
			// may come from another file or another position in this one.
			// The constraints are the cached ones; the location is always the
			// current chunk's, so a finding cites the file and lines the
			// author is looking at now.
			cached.SourceFile = chunk.SourceFile
			cached.StartLine = chunk.StartLine
			cached.EndLine = chunk.EndLine
			cached.Text = chunk.Text
			return cached, nil, nil, true, nil
		}
	}

	// N-sample agreement gate. Calls the LLM N times and requires all
	// samples to lift to structurally-equal constraint sets. On
	// disagreement, the paragraph is dropped with a diagnostic.
	// SampleCount = 1 disables this gate. See agreement.go.
	lifted, diag, samples, err := sampleAndAgree(ctx, opts, chunk)
	if err != nil {
		return dsl.Paragraph{}, nil, nil, false, err
	}

	// Instrumentation: capture the fresh lift at every visible stage —
	// per-sample (the live samples slice, not reconstructed) and the merge
	// representative. This
	// fires before the confidence gate so the artifact records what the lift
	// ACTUALLY emitted at the merge stage even when a paragraph is later
	// dropped. Non-fatal — a dump-write failure must not kill a run.
	if opts.DumpDir != "" {
		if derr := writeDumpArtifact(opts.DumpDir, dumpArtifactFor(opts, chunk, lifted, samples)); derr != nil {
			fmt.Fprintf(os.Stderr, "nomos: lift-dump: %v\n", derr)
		}
	}
	if diag != nil {
		// Do NOT cache a DROPPED lift. The cache entry carries no diagnostic, and the
		// cache-read path returns a nil diag (see the "Cache read" branch above), so a
		// cache hit would serve this empty/shell paragraph as a CLEAN lift — losing the
		// drop and falsely counting the paragraph "checked" (the cardinal sin: a 0%-
		// checkable spec reads as consistent/100%-checkable on a warm cache). A dropped
		// paragraph simply re-lifts next run and re-drops, the honest, sound outcome.
		return lifted, diag, samples, false, nil
	}

	// Solver round-trip confidence gate: lower this paragraph alone and
	// check internal satisfiability. Anything other than SAT means the
	// LLM produced an internally-contradictory or otherwise unsolvable
	// encoding for a single paragraph — almost certainly a
	// misinterpretation.
	opts.slots.acquire()
	drop, reason, detail := failsConfidenceGate(ctx, lifted, opts)
	opts.slots.release()
	if drop {
		para := paragraphShellFor(chunk)
		// Do NOT cache the gate-dropped shell (see the diag != nil path above): a cache
		// hit would serve it as a clean empty lift, losing the drop and falsely counting
		// the paragraph "checked" — the cardinal sin. The paragraph re-lifts and re-drops
		// next run instead.
		return para, &Diagnostic{
			ParagraphHash: chunk.Hash,
			StartLine:     chunk.StartLine,
			EndLine:       chunk.EndLine,
			Reason:        reason,
			Detail:        detail,
		}, samples, false, nil
	}

	// A context that ended while this paragraph was being read may have cost
	// it a sample, or stopped the solver part-way through the gate, and
	// neither shows in what came back: two samples out of three still form a
	// majority, and a solver killed after its first answer reports only that
	// answer. Such a reading is not the paragraph's reading, so it is neither
	// cached (the next run would serve it as one) nor reported as read.
	if cause := ctx.Err(); cause != nil {
		return paragraphShellFor(chunk), &Diagnostic{
			ParagraphHash: chunk.Hash,
			StartLine:     chunk.StartLine,
			EndLine:       chunk.EndLine,
			Reason:        "llm_error",
			Detail:        "stopped before the paragraph was fully read: " + cause.Error(),
		}, samples, false, nil
	}

	if !opts.NoCache {
		if err := writeCache(opts.CacheDir, fingerprint, lifted); err != nil {
			return lifted, nil, samples, false, fmt.Errorf("write cache: %w", err)
		}
	}
	return lifted, nil, samples, false, nil
}

// failsConfidenceGate runs the per-paragraph solver round-trip. Returns
// (true, reason, detail) when the paragraph fails the gate.
func failsConfidenceGate(ctx context.Context, para dsl.Paragraph, opts Options) (bool, string, string) {
	if len(para.Constraints) == 0 {
		// No constraints lifted from this paragraph — nothing to check,
		// and definitely no internal contradiction. Pass.
		return false, "", ""
	}
	script := lower.Lower([]dsl.Paragraph{para})
	res, err := solve.Check(ctx, script, solve.Options{Binary: opts.Z3Binary})
	if err != nil {
		if errors.Is(err, solve.ErrZ3NotFound) {
			// No solver available → cannot gate. Pass the lift through
			// rather than refuse to function entirely. The caller may
			// still spot the contradiction at document level.
			return false, "", ""
		}
		return true, "confidence_gate_solver_error", err.Error()
	}
	switch res.Status {
	case solve.StatusSat:
		return false, "", ""
	case solve.StatusUnsat:
		return true, "confidence_gate_unsat", "single-paragraph encoding is internally contradictory"
	default:
		return true, "confidence_gate_unknown", "solver returned " + string(res.Status)
	}
}

// paragraphShellFor returns a dsl.Paragraph carrying only provenance — no
// constraints. Used when a lift is dropped or fails so the document
// still records the paragraph existed.
func paragraphShellFor(chunk parse.Chunk) dsl.Paragraph {
	return dsl.Paragraph{
		Hash:       chunk.Hash,
		SourceFile: chunk.SourceFile,
		StartLine:  chunk.StartLine,
		EndLine:    chunk.EndLine,
		Text:       chunk.Text,
	}
}

// fewShotExamples is one worked lift shown to the model before the target
// paragraph. It demonstrates the EXACT return shape: a single JSON object (the
// paragraph wrapper) whose "constraints" array holds one entry per normative
// clause — NOT a bare array of constraints, and NOT wrapped in markdown fences.
// The example covers an obligation, a conditional prohibition, a conditional
// timing constraint, a permission, and a value-domain bound so the model sees
// the `when`/`timing` shapes, the `permission` kind, and the `domain` kind's
// `bound` object. The JSON mirrors the dsl schema. Kept terse and deterministic.
//
// The full-object shape is load-bearing: an earlier version showed bare
// constraint objects, which led a prompt-driven model (a deployment that
// does not enforce response_format) to emit a bare, markdown-fenced constraints
// array that the response parser rejected. The example now shows the wrapper and
// explicitly forbids both failure modes.
// unusedFieldsClause tells the model what to do with the fields a clause does
// not call for. The default Fireworks interface constrains the response to a
// strict schema in which every field of every constraint must be present, as
// a value or as null. A model that is not told so fills the fields it has no
// use for with the only values it has seen for them: the worked example's.
const unusedFieldsClause = `Every constraint has the fields id, kind, actor, action, when, when_all, only_if,
timing, excludes, bound and mandate. Most constraints use only a few of them. For
each field the clause does not call for, leave it out or set it to null. Never
fill a field just because it exists. A plain "X shall do Y" has no when,
when_all, timing, excludes, bound or mandate.

`

const fewShotExamples = `Example — the lift returns ONE JSON object (the paragraph), whose "constraints" array holds one entry per normative clause. Do NOT return a bare array; do NOT wrap the JSON in markdown fences. Fields a clause does not call for are null.

Paragraph (hash "EXAMPLEHASH0", lines 1-1):
"The system shall log every request. The client must not retry after a fatal error. When a deploy starts, the agent shall report status within 30 seconds. The client may compress the payload. The serial number must be positive. The gateway shall forward a packet only if the link is up. A cache shall store a response when it is smaller than 1 MiB and not marked no-store."

Lifts to this single object:
{"hash": "EXAMPLEHASH0", "start_line": 1, "end_line": 1, "text": "The system shall log every request. The client must not retry after a fatal error. When a deploy starts, the agent shall report status within 30 seconds. The client may compress the payload. The serial number must be positive. The gateway shall forward a packet only if the link is up. A cache shall store a response when it is smaller than 1 MiB and not marked no-store.", "constraints": [
  {"id": "EXAMPLEHASH0:0", "kind": "obligation", "actor": "system", "action": "log every request", "when": null, "when_all": null, "only_if": false, "timing": null, "excludes": null, "bound": null, "mandate": null},
  {"id": "EXAMPLEHASH0:1", "kind": "prohibition", "actor": "client", "action": "retry", "when": {"variable": "error_class", "op": "==", "value": "fatal"}, "when_all": null, "only_if": false, "timing": null, "excludes": null, "bound": null, "mandate": null},
  {"id": "EXAMPLEHASH0:2", "kind": "timing", "actor": "agent", "action": "report status", "when": {"variable": "deploy_state", "op": "==", "value": "started"}, "when_all": null, "only_if": false, "timing": {"bound": "within", "min_sec": null, "max_sec": 30, "trigger": "deploy starts"}, "excludes": null, "bound": null, "mandate": null},
  {"id": "EXAMPLEHASH0:3", "kind": "permission", "actor": "client", "action": "compress the payload", "when": null, "when_all": null, "only_if": false, "timing": null, "excludes": null, "bound": null, "mandate": null},
  {"id": "EXAMPLEHASH0:4", "kind": "domain", "actor": null, "action": null, "when": null, "when_all": null, "only_if": false, "timing": null, "excludes": null, "bound": {"var": "serialNumber", "op": ">=", "value": "1"}, "mandate": null},
  {"id": "EXAMPLEHASH0:5", "kind": "obligation", "actor": "gateway", "action": "forward a packet", "when": {"variable": "link_state", "op": "==", "value": "up"}, "when_all": null, "only_if": true, "timing": null, "excludes": null, "bound": null, "mandate": null},
  {"id": "EXAMPLEHASH0:6", "kind": "obligation", "actor": "cache", "action": "store a response", "when": null, "when_all": [{"variable": "smaller_than_1mib", "op": "==", "value": "true"}, {"variable": "cache_control", "op": "!=", "value": "no_store"}], "only_if": false, "timing": null, "excludes": null, "bound": null, "mandate": null}
]}

The example's variable names, values, timing trigger and bound belong to the example paragraph alone. Use none of them unless the actual paragraph states the same thing in its own words.

Now lift the actual paragraph below, returning one such JSON object using the real hash. Return ONLY the JSON object — no markdown fences, no prose.

`

// mandateOutcomeClause is a single lift-recognition instruction appended to the
// shared lift prompt when --lift-mandate-outcome is on. It targets the value-in-
// action lift miss: the model bakes a
// single-valued categorical outcome (an alert/status/error/result code) into the
// action surface, so two requirements mandating DIFFERENT codes for the SAME
// outcome never collide and a real contradiction is certified clean. The clause
// instructs the model to peel the outcome+value into a `mandate` object instead.
//
// Precision discipline (read adversarially): the clause widens recognition only
// for a named result that can hold exactly ONE value at a time AND that a sibling
// requirement could set differently — NOT for incidental scope/manner qualifiers.
// It carries the explicit floor "do not manufacture a mandate for an incidental
// qualifier". Correctness rides the detector (same actor + same attribute +
// distinct values + co-satisfiable guards), so over-splitting at most adds
// harmless non-clashing mandates on a clean spec.
//
// It lives in the shared BuildPrompt, so both interface
// modes (Tools and response_format) receive byte-identical text — model-agnostic
// by construction. Leading/trailing blank lines fence it off.
const mandateOutcomeClause = `
Single-valued outcomes (apply when an obligation mandates a categorical result code):
- When an obligation requires a named single-valued OUTCOME of the act — an alert code, a status, an error code, a result code: a result that can hold exactly ONE value at a time — to equal a specific value, emit a "mandate" object {"attribute": "<outcome name>", "value": "<code>"} on that obligation and put ONLY the verb in "action" (e.g. action "abort the handshake" + mandate {"attribute": "alert", "value": "illegal_parameter"}). Do NOT bake the value into the action surface (NOT action "abort with an illegal_parameter alert"): two obligations mandating DIFFERENT values for the SAME outcome (same actor, same attribute) collide only if both expose the attribute and value separately.
- This is NOT licence to split incidental qualifiers: emit a mandate only for a named result a sibling requirement could set to a different value, never for scope/manner/context words that are part of the act itself. "mandate" is valid only on an obligation; "when" keeps its normal antecedent meaning.
`

// BuildPrompt assembles the canonical LLM instruction text. Real backends
// (Anthropic, local model) construct their prompts from the chunk via
// this helper so different clients see a consistent surface; the stub
// does not need it because it indexes fixtures by hash directly.
//
// When vocab is non-empty, the prompt appends a canonical-vocabulary
// section instructing the model to prefer the listed variable names
// and values when emitting `when` clauses for matching antecedent
// phrases.
//
// includeFewShot controls whether the worked few-shot example precedes the
// target paragraph. Production callers pass it from a client field (few-shot
// on by default); it is the switch for A/B-ing whether the examples help or
// hurt a given model (a model tuned without in-context examples can be
// confused by them).
//
// includeMandateOutcome controls whether the single-valued-outcome
// lift-recognition clause (see mandateOutcomeClause) is appended. It is off by
// default and capability-dependent; false leaves the prompt without it.
//
// Exported so out-of-package real-LLM client implementations can use
// it without re-deriving the template.
func BuildPrompt(chunk parse.Chunk, vocab canon.Vocab, includeFewShot bool, includeMandateOutcome bool) string {
	return BuildPromptCensus(chunk, vocab, canon.Census{}, includeFewShot, includeMandateOutcome)
}

// BuildPromptCensus is BuildPrompt with the document-level signature census
// (canon.Census) folded in as pass-2 OFFER-BLOCKS (the census conditioning). It renders the census's actors, acts,
// and quantities as a canonical vocabulary the model MAY use to keep
// signatures consistent across paragraphs, surfacing each act's Distinguish
// boundaries so the model is warned away from over-merging genuinely-distinct
// objects. The wording is OFFER, NEVER COMMAND: the model decides,
// with the source prose in hand — no gate-side fold is ever performed (the
// over-merge trap discipline).
//
// DO NO HARM (load-bearing): an empty/zero census renders NOTHING, so
// BuildPromptCensus(chunk, vocab, canon.Census{}, …) is BYTE-IDENTICAL to
// BuildPrompt(chunk, vocab, …). Non-census and census-absent runs are
// completely unaffected. BuildPrompt is the byte-identical wrapper proving it.
//
// Like the vocab, the census lives in this
// shared assembler, so both interface modes (Tools and response_format) that
// route through it receive byte-identical census text — model-agnostic by
// construction. Exported so the client-wiring slice can thread opts.Census
// here mirroring how opts.Vocab already reaches the prompt.
func BuildPromptCensus(chunk parse.Chunk, vocab canon.Vocab, census canon.Census, includeFewShot bool, includeMandateOutcome bool) string {
	examples := ""
	if includeFewShot {
		examples = fewShotExamples
	}
	mandateOutcome := ""
	if includeMandateOutcome {
		mandateOutcome = mandateOutcomeClause
	}
	base := fmt.Sprintf(`You are a structured-output extractor for a spec-validation tool.

Given the paragraph below (from %s lines %d-%d), produce a JSON object that
matches the supplied schema, encoding each obligation, prohibition, mutual
exclusion, timing, permission, or domain constraint the paragraph asserts (a
permission is RFC 2119 may/MAY/OPTIONAL — the actor is allowed, not required,
to act; a domain constraint is a numeric bound on a named quantity — e.g. "MUST
be positive" or "MUST NOT exceed N" — encoded as a "bound" object {var, op,
value}, not as a "when" clause). Each constraint must
have a stable id of the form "<paragraph-hash>:<index>"; use the hash %q.

Set "only_if": true on an obligation or prohibition ONLY when the prose makes the
condition NECESSARY via explicit exclusivity wording — "only if", "only when", or
"… only if/when <C>" (meaning the act happens ONLY under <C>, so it must NOT happen
otherwise). Put the condition in "when" as usual and add "only_if": true. Do NOT set
it for a plain "if/when <C>" (which states the act under <C> but says nothing about
not-<C>); a plain conditional omits "only_if" entirely.
When the exclusivity modifies a COMPOUND action you split into several constraints
(e.g. "respond with X or Y only if <C>" → two constraints, one per act), carry the
SAME "when" AND "only_if": true onto EVERY resulting constraint — the "only if" governs
each split act, so none of them may be left with a plain conditional.

When the trigger is a CONJUNCTION of conditions — "A and B", "X that is not Y",
"when A and B both hold", "only stored responses smaller than 1 MiB and not marked
no-store" — emit the array field "when_all" with ONE atomic condition object per
conjunct (same shape as "when": {variable, op, value}), instead of fusing the whole
trigger into a single synthetic variable like "small_and_not_no_store". Each atom
must name the SAME variable another constraint would use for that fact, so the
solver can relate them. Use "when" for a single-condition trigger and "when_all"
(2+ atoms) for a conjunction; do NOT set both on one constraint. Example:
"A cache MAY store a response only if it is smaller than 1 MiB and not marked
no-store" → "when_all": [{"variable": "smaller_than_1mib", "op": "==", "value": "true"},
{"variable": "cache_control", "op": "!=", "value": "no_store"}].

%sDo not invent constraints the paragraph does not state. If the paragraph
contains no constraints, return an empty constraints array.
%s%s
Paragraph:
%s
`, chunk.SourceFile, chunk.StartLine, chunk.EndLine, chunk.Hash, unusedFieldsClause, mandateOutcome, examples, chunk.Text)

	out := base
	if len(vocab) != 0 {
		// Sort phrases for stable prompt output.
		phrases := make([]string, 0, len(vocab))
		for p := range vocab {
			phrases = append(phrases, p)
		}
		sort.Strings(phrases)

		var b strings.Builder
		b.WriteString(base)
		b.WriteString("\nCanonical antecedent vocabulary (use these when emitting `when` clauses):\n")
		for _, p := range phrases {
			ref := vocab[p]
			fmt.Fprintf(&b, "- %q → variable=%s, value=%s\n", p, ref.Variable, ref.Value)
		}
		b.WriteString(`
If the paragraph's antecedent matches one of the phrases above (case-
insensitive, whitespace-flexible), use the listed variable name and
value verbatim in the emitted constraint's ` + "`when`" + ` field. Otherwise
choose your own naming, but prefer terse snake_case variable names.
`)
		out = b.String()
	}

	// Census offer-blocks last, so an empty census is a strict no-op on the
	// vocab-or-base prefix (the byte-identity guarantee). renderCensusBlocks
	// returns "" for an empty census.
	return out + renderCensusBlocks(census)
}

// renderCensusBlocks renders the census as pass-2 OFFER-BLOCKS, or "" for an
// empty census (the do-no-harm no-op). The wording offers canonical
// surfaces the model MAY use to keep signatures consistent across paragraphs
// and surfaces each act's Distinguish boundary so the model does NOT over-merge
// genuinely-distinct objects — it is told the boundary, never asked to fold.
func renderCensusBlocks(census canon.Census) string {
	if len(census.Actors) == 0 && len(census.Acts) == 0 && len(census.Quantities) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nDocument-level canonical vocabulary (you MAY use these canonical surfaces to keep signatures consistent across paragraphs; use one ONLY if your paragraph genuinely matches, otherwise name your own — do not merge genuinely distinct objects):\n")
	if len(census.Actors) > 0 {
		b.WriteString("Actors (use the canonical name when this actor acts):\n")
		for _, a := range census.Actors {
			if len(a.Aliases) > 0 {
				fmt.Fprintf(&b, "- %q (aka: %s)\n", a.Canonical, strings.Join(a.Aliases, ", "))
			} else {
				fmt.Fprintf(&b, "- %q\n", a.Canonical)
			}
		}
	}
	if len(census.Acts) > 0 {
		b.WriteString("Acts (use the canonical surface ONLY if your paragraph's act genuinely matches; otherwise name your own act — do NOT force a match):\n")
		for _, a := range census.Acts {
			if len(a.Aliases) > 0 {
				fmt.Fprintf(&b, "- %q (aka: %s)\n", a.Canonical, strings.Join(a.Aliases, ", "))
			} else {
				fmt.Fprintf(&b, "- %q\n", a.Canonical)
			}
			if len(a.Distinguish) > 0 {
				fmt.Fprintf(&b, "  (distinct from acts mentioning: %s)\n", strings.Join(a.Distinguish, ", "))
			}
		}
	}
	if len(census.Quantities) > 0 {
		b.WriteString("Quantities (use the canonical variable name when referring to this quantity):\n")
		for _, q := range census.Quantities {
			if len(q.Aliases) > 0 {
				fmt.Fprintf(&b, "- %q (aka: %s)\n", q.Canonical, strings.Join(q.Aliases, ", "))
			} else {
				fmt.Fprintf(&b, "- %q\n", q.Canonical)
			}
		}
	}
	return b.String()
}

// cachePath joins the cache directory and the per-lift filename. The
// filename is <fingerprint>-<hash>.json: the lift-identity fingerprint
// (model/backend/interface/prompt/sampling config — see liftFingerprint)
// followed by the paragraph content hash. The fingerprint prefix keeps
// lifts from different model identities in separate buckets, so a
// cross-model run cannot silently serve another model's cached lift.
// Old flat <hash>.json entries (no fingerprint prefix) never collide with
// this path and so miss cleanly. The prefix-tagged-flat-file layout
// matches the canon vocab cache idiom (canon-<hash>.json).
func cachePath(dir, fingerprint, hash string) string {
	return filepath.Join(dir, fingerprint+"-"+hash+cacheFileExt)
}

// dirExistsOrMkdir ensures dir is present. Returns nil if the directory
// existed or was created; an error only if creation failed.
func dirExistsOrMkdir(dir string) error {
	if _, err := os.Stat(dir); err == nil {
		return nil
	}
	return os.MkdirAll(dir, 0o755)
}
