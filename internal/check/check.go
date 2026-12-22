// Package check is the reusable single-document validation pipeline — the
// "nomos core stays the library" foundation. It is the extraction of cmd/nomos/processFile's body, lifted out
// of the CLI so the same pipeline can be served over HTTP and MCP without
// duplicating the lift→lower→solve→classify→grade chain.
//
// Check has ZERO exit-code coupling and ZERO presentation policy. The caller
// owns confidence filtering, the coverage-loss High decision, report
// rendering, and exit codes. Check returns the full graded defect set, the
// lifted document, the per-paragraph diagnostic family, and the coverage-loss
// inputs.
//
// SINGLE ORDERED SINK: every operational and per-paragraph diagnostic line the
// pipeline emits is written to the `diag` writer inline, in execution order —
// exactly as cmd/nomos/processFile wrote them to stderr before this extraction.
// The CLI passes os.Stderr (→ byte-identical stderr); a server passes
// io.Discard. The per-paragraph diagnostic family (canon/EARS drops, lift
// drops, completeness advisory) is BOTH written to `diag` at its emission site
// AND collected into Result.Drops at the same point (write-and-collect), so
// report.JSON gets the family without changing the stderr order.
package check

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/to-lose-letrec/nomos/internal/actionidentity"
	"github.com/to-lose-letrec/nomos/internal/ambiguity"
	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/completeness"
	"github.com/to-lose-letrec/nomos/internal/conflation"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/ears"
	"github.com/to-lose-letrec/nomos/internal/interpret"
	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/normative"
	"github.com/to-lose-letrec/nomos/internal/parse"
	"github.com/to-lose-letrec/nomos/internal/solve"
	"github.com/to-lose-letrec/nomos/internal/stability"
)

// Options carries the pipeline tunables. It deliberately excludes presentation
// concerns: MinConfidence filtering, the coverage-loss High threshold decision,
// report format, and exit codes stay in the caller. Backend/model selection
// lives on the lift.LLMClient passed to Check, not here.
type Options struct {
	CacheDir        string
	NoCache         bool
	SampleCount     int
	AgreementMode   string
	ResampleRounds  int
	ResampleSeed    int64
	ConflationCheck bool
	NormalizeActors bool
	NormativeGate   bool
	LiftDump        string

	// PinnedVocab, when non-nil, is the canonical antecedent vocabulary the
	// session layer froze at create time.
	// When set, Check SKIPS the canon.BuildCached build and feeds *PinnedVocab to
	// the lift instead, so the lift fingerprint (which folds vocab BY VALUE) stays
	// stable across revisions and unchanged paragraphs hit the cache — the session
	// latency-cliff fix. nil = build the vocab fresh, BYTE-IDENTICAL to
	// the stateless /check path (the parity invariant). Only the VOCAB is pinnable:
	// the document-level census is ALWAYS rebuilt fresh (canon.BuildCensus every
	// run), because a stale census can invite a FALSE cross-paragraph collision the
	// prose never asserts — and it is one cache-hit call
	// on an unchanged paragraph set anyway, so there is no PinnedCensus.
	PinnedVocab *canon.Vocab

	// Interpret turns on the read-only interpretation-question prober. DEFAULT OFF. When on, AFTER the
	// normal detection pass, interpret.Probe runs over the lifted document and the
	// result's Questions are populated. It NEVER touches Result.Defects or the
	// paragraphs[] verdicts (the 0-FP invariant): questions are a separate,
	// adjudicated channel. It adds one solve per plain conditional, so it is opt-in.
	// Off → Result.Questions nil → an empty questions[] in the envelope (additive).
	Interpret bool

	// ActionIdentity turns on the read-only action-identity near-miss prober
	// (a SIBLING to Interpret). DEFAULT OFF.
	// When on, AFTER the normal detection pass, actionidentity.Probe runs over the
	// lifted document and the result's ActionIdentityQuestions are populated. Like
	// Interpret it NEVER touches Result.Defects or the paragraphs[] verdicts (the
	// 0-FP invariant): near-misses are a separate, adjudicated question channel.
	// It is solver-gated exactly like Interpret (z3 absent → no questions), so it
	// is opt-in. Off → ActionIdentityQuestions nil → an empty contribution to the
	// envelope's questions[] (additive).
	ActionIdentity bool

	// Ambiguity turns on the read-only general-ambiguity-via-sampling prober (a
	// SIBLING to Interpret / ActionIdentity).
	// DEFAULT OFF. When on, AFTER the normal detection pass, ambiguity.Probe
	// clusters each paragraph's RETAINED lift samples by whole-set structural
	// signature and the result's AmbiguityQuestions are populated for every
	// paragraph whose samples disperse into >=2 stable readings (each in >=
	// ceil(N/3) of N>=3 samples). Like the siblings it NEVER touches
	// Result.Defects or the paragraphs[] verdicts (the 0-FP invariant): dispersion
	// is a separate, adjudicated question channel. Unlike the siblings it is NOT
	// z3-gated — dispersion is empirical, not solver-proven, so it surfaces
	// questions even on a z3-absent run. It requires retained samples: when on it
	// forces RetainSamples below, and the CLI forces a fresh lift so the samples
	// are live (a cache hit carries no samples). Off → AmbiguityQuestions nil → an
	// empty contribution to the envelope's questions[] (additive).
	Ambiguity bool

	// Completeness turns on the read-only completeness prober (a SIBLING to
	// Interpret / ActionIdentity / Ambiguity).
	// DEFAULT OFF. When on, AFTER the normal detection pass, completeness.Probe
	// walks the FINAL LIFTED document and, per canonical guard variable X, emits one
	// `completeness` QUESTION for each value X is NAMED with (via == in a guard,
	// domain bound, or mandate) that NO requirement gates on (MENTIONED \ COVERED),
	// excluding binary/boolean variables. Like the siblings it NEVER touches
	// Result.Defects or the paragraphs[] verdicts (the 0-FP invariant): a coverage
	// gap is a separate, adjudicated question channel. Unlike interpret/action-identity
	// it is NOT z3-gated (an open-world gap is a structural observation, not a solver
	// claim), and unlike Ambiguity it reads the LIFTED DOC ONLY — no RetainSamples, no
	// fresh-lift forcing. Off → CompletenessQuestions nil → an empty contribution to
	// the envelope's questions[] (additive).
	Completeness bool

	// SolveBinary, if non-empty, overrides the default `z3` lookup for every
	// solve.Check call this pipeline makes. Empty = production default (`z3` on
	// PATH). It exists to let a test force the z3-absent path deterministically
	// (point it at a non-existent binary) regardless of whether z3 is installed
	// on the host. It does not change behavior when empty.
	SolveBinary string
}

// Diagnostic is the per-paragraph diagnostic-family carrier: the unified shape
// for every canon/EARS drop, lift drop, and the lift_incomplete advisory. A
// single slice of these is BOTH written to the diag sink (in order) and
// returned in Result.Drops, so the stderr and JSON channels cannot diverge.
//
// Advisory distinguishes a genuine drop (the paragraph was DROPPED:
// needs_classification, confidence_gate_*, llm_error — Advisory=false) from
// lift_incomplete (the paragraph WAS lifted, just possibly under-lifted —
// Advisory=true). Only genuine drops feed coverage-loss accounting; an advisory
// entry must not count toward DistinctDropped (see Result.DistinctDropped).
type Diagnostic struct {
	ParagraphHash string
	StartLine     int
	EndLine       int
	Reason        string
	Detail        string
	SourceFile    string
	Advisory      bool
}

// CoverageLoss carries the inputs the caller needs to make the coverage-loss
// High decision (and the exit-4 gate). The High decision itself stays in the
// caller, because it depends on the post-confidence-filter defect count and the
// anyErr aggregate across files — both of which are caller concerns. Check
// supplies the per-document counts: TotalParagraphs and DistinctDropped (the
// distinct dropped-paragraph count, EXCLUDING advisory entries).
type CoverageLoss struct {
	TotalParagraphs int
	DistinctDropped int
	Threshold       float64
}

// Result is the output of one Check call. Defects are GRADED (resample /
// agreement tiers applied) but NOT confidence-filtered — the caller
// filters. Drops is the per-paragraph diagnostic family (drops + advisory) in
// emission order. CoverageLoss carries the per-document counts; the caller
// owns the High decision.
type Result struct {
	Defects      []defect.Defect
	Document     dsl.Document
	Drops        []Diagnostic
	CoverageLoss CoverageLoss
	LiftStats    LiftStats

	// Vocab is the canonical antecedent vocabulary this run actually fed to the
	// lift — the pinned vocab when Options.PinnedVocab was set, otherwise the
	// freshly-built one. It is EXPOSED so the session layer can capture it at
	// create time to pin. It is the SAME
	// value handed to lift.Options.Vocab, no rebuild. It is for session capture
	// ONLY: buildEnvelope must NOT serialize it — the schema-v1 envelope and the
	// three-transport parity are untouched.
	Vocab canon.Vocab

	// Questions is the interpretation-question channel, populated only
	// when Options.Interpret is on. It is SEPARATE from Defects by construction —
	// the prober is read-only and adds nothing to the proven defect set, so a
	// consumer that renders Defects + paragraphs[] sees a byte-identical result
	// whether or not the prober ran. nil when the prober is off or found nothing.
	Questions []interpret.Question

	// ActionIdentityQuestions is the action-identity near-miss channel (a SIBLING
	// to Questions), populated only when Options.ActionIdentity is on. Like
	// Questions it is SEPARATE from Defects by construction — the prober is
	// read-only and adds nothing to the proven defect set, so a consumer that
	// renders Defects + paragraphs[] sees a byte-identical result whether or not it
	// ran. nil when the prober is off or found nothing.
	ActionIdentityQuestions []actionidentity.Question

	// AmbiguityQuestions is the general-ambiguity-via-sampling channel (a SIBLING
	// to Questions / ActionIdentityQuestions), populated only when
	// Options.Ambiguity is on. Like its siblings it is SEPARATE from Defects by
	// construction — the prober is read-only and adds nothing to the proven defect
	// set, so a consumer that renders Defects + paragraphs[] sees a byte-identical
	// result whether or not it ran. nil when the prober is off or found no
	// dispersion.
	AmbiguityQuestions []ambiguity.Question

	// CompletenessQuestions is the completeness coverage-gap channel (a SIBLING to
	// Questions / ActionIdentityQuestions / AmbiguityQuestions), populated only when
	// Options.Completeness is on. Like its siblings it is SEPARATE from Defects by
	// construction — the prober is read-only and adds nothing to the proven defect
	// set, so a consumer that renders Defects + paragraphs[] sees a byte-identical
	// result whether or not it ran. nil when the prober is off or found no gap.
	CompletenessQuestions []completeness.Question

	// AllDecided reports whether THIS run's solve over the final lifted document
	// left NOTHING undecided (solve.Result.AllDecided over doc.Paragraphs): z3 was
	// present, exited cleanly, and every expected sub-solve verdict was observed and
	// definitive. It is the repair engine's verification foundation surfaced on the
	// pipeline Result so the agent-loop /apply path can require it: a 0-defect classification on an UNDER-DECIDED or
	// z3-absent solve must NEVER be treated as `certified`. DETECTION never reads it
	// (the schema-v1 envelope and the three-transport parity are untouched —
	// AllDecided rides alongside Result, never into the envelope); it is computed
	// from the SAME final-document solve the classifier consumed on the single-pass
	// path, and from a dedicated AllDecided solve of the final document on the
	// resample path (whose per-variant detect re-solves never expose one Result-wide
	// AllDecided). z3 absent / under-decided → false.
	AllDecided bool

	// LiftElapsed is the wall-clock time spent in the lift phase (the lift.Lift
	// call that turns parsed chunks into the lifted document). It is for
	// OBSERVABILITY ONLY -- the serve layer reads it to expose lift-vs-solve
	// latency histograms -- and does NOT affect any verdict, the defect set, or
	// the schema-v1 envelope. Like LiftStats it rides alongside Result and is
	// never serialized by buildEnvelope.
	LiftElapsed time.Duration

	// SolveElapsed is the wall-clock time spent in the solve/classify phase
	// (lower -> solve -> classify, including the resample path's Resample call).
	// It is for OBSERVABILITY ONLY -- the serve layer reads it to expose
	// lift-vs-solve latency histograms -- and does NOT affect any verdict, the
	// defect set, or the schema-v1 envelope. Like LiftStats it rides alongside
	// Result and is never serialized by buildEnvelope.
	SolveElapsed time.Duration
}

// LiftStats reports how this check's lift pass split between cache-served and
// freshly-lifted paragraphs — the incrementality signal the session wrapper
// surfaces ("1 lifted, 4 cached" vs "5 lifted, 0 cached"). Total is the
// paragraph count of the lifted document, Cached is the number served from the
// lift cache this run (lift.LiftResult.CacheHits), and Lifted is the remainder
// (Total - Cached). It is per-run instrumentation only: it does NOT enter the
// schema-v1 report.JSON envelope (it rides alongside Result for the session
// store), and it never affects defects, drops, or coverage accounting.
type LiftStats struct {
	Total  int
	Cached int
	Lifted int
}

// maxInputBytes caps the size of the document content Check will accept, in
// bytes. It is a resource-exhaustion guard at the front door: an unbounded
// input feeds parse → lift → lower → solve and can blow up memory and
// per-paragraph solve time before the z3 per-solve timeout ever applies. The
// limit is DELIBERATELY GENEROUS — real specs are tens of KiB; the largest
// whole-document RFCs in the corpus are well under 1 MiB — so this only bites
// pathological or hostile input, never a real spec. Exceeding it returns a
// clean typed error before any parse/lift work runs.
const maxInputBytes = 8 << 20 // 8 MiB

// maxParagraphs caps the number of paragraphs Check will process, applied
// AFTER parse (a small input can still split into a huge paragraph count). It
// bounds the per-paragraph lift/lower/solve fan-out independently of byte size.
// Real specs are ~130 paragraphs; whole-document RFCs are a few hundred — so
// this generous ceiling never bites a real spec, only adversarial input that
// slipped under the byte cap as many tiny paragraphs.
const maxParagraphs = 5000

// defaultPipelineTimeout is the whole-pipeline wall-clock ceiling Check applies
// ONLY when the caller's context carries no deadline of its own. z3 has a 30s
// per-solve timeout, but a document with many paragraphs has no overall bound
// across all solves; this caps the total. A caller that sets a tighter deadline
// keeps it (their bound wins — Check never loosens a caller's deadline); a
// caller with no deadline gets this default so an unbounded request cannot run
// forever. It is generous relative to any real spec's runtime on a fast model;
// a slow model or a long document needs more, which SetDefaultTimeout provides.
const defaultPipelineTimeout = 5 * time.Minute

// pipelineTimeout is the process-wide override of defaultPipelineTimeout, in
// nanoseconds; zero means "use defaultPipelineTimeout".
var pipelineTimeout atomic.Int64

// SetDefaultTimeout replaces the ceiling Check applies to a call whose context
// carries no deadline. It is process-wide: a command sets it once at startup
// from its own configuration. Zero or a negative value restores the built-in
// default, so there is no value that leaves a check unbounded. A single call
// that needs its own bound sets a deadline on its context instead, which
// always wins.
func SetDefaultTimeout(d time.Duration) {
	if d < 0 {
		d = 0
	}
	pipelineTimeout.Store(int64(d))
}

// DefaultTimeout reports the ceiling currently in force for calls whose
// context carries no deadline.
func DefaultTimeout() time.Duration {
	if d := time.Duration(pipelineTimeout.Load()); d > 0 {
		return d
	}
	return defaultPipelineTimeout
}

// Check runs the full single-document pipeline on content read from sourceFile.
// content is the file bytes (the caller reads the file so the same pipeline
// serves an in-memory request without a filesystem round-trip). diag is the
// single ordered sink for every diagnostic and operational line (see the
// package doc). It returns the graded result with no exit-code coupling.
func Check(ctx context.Context, sourceFile string, content []byte, opts Options, llm lift.LLMClient, diag io.Writer) (Result, error) {
	// diag is an embeddability boundary: Check is a library entrypoint, and a
	// caller (or an embedder) may pass a nil writer. The shipped transports pass
	// io.Discard, but a nil writer must degrade to discard, not panic — every
	// diagnostic line below writes via fmt.Fprintf(diag, …) (found by fuzzing:
	// the spec "0" produces a diagnostic, and fmt.Fprintf(nil, …) segfaults).
	if diag == nil {
		diag = io.Discard
	}

	// Input byte cap: reject an oversized document BEFORE any parse/lift work,
	// so a hostile or pathological input never reaches the pipeline. The typed
	// error lets each transport map it to its own error path (HTTP 4xx/5xx, CLI
	// exit 3). The limit is generous (see maxInputBytes) — a real spec never
	// trips it.
	if len(content) > maxInputBytes {
		return Result{}, fmt.Errorf("input too large: %d bytes exceeds limit %d", len(content), maxInputBytes)
	}

	// Whole-pipeline time budget: when the caller's context has NO deadline,
	// apply a default overall ceiling so the total wall-clock across every
	// per-paragraph solve is bounded (z3's 30s timeout is per-solve only). A
	// caller that already set a deadline keeps it — we never override a tighter
	// caller bound. cancel is deferred so the timer is always released.
	var limit time.Duration
	if _, ok := ctx.Deadline(); !ok {
		limit = DefaultTimeout()
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}

	res, err := runPipeline(ctx, sourceFile, content, opts, llm, diag)

	// A context that has ended means some step was cut short, and not every
	// step reports that: the question probers treat a solver call that did not
	// finish as "no question". A result assembled that way could read as a
	// clean verdict, so an ended context is always an error, whatever the
	// pipeline returned. It also names the limit, which the errors it causes
	// downstream ("context deadline exceeded" from a model request or from z3)
	// do not.
	if cause := ctx.Err(); cause != nil {
		res.AllDecided = false
		if limit > 0 && errors.Is(cause, context.DeadlineExceeded) {
			return res, fmt.Errorf("reached the %s time limit before the check finished: %w", limit, cause)
		}
		return res, fmt.Errorf("stopped before the check finished: %w", cause)
	}
	return res, err
}

// runPipeline is Check without its bounds: the caller has already capped the
// input size and put a deadline on ctx.
func runPipeline(ctx context.Context, sourceFile string, content []byte, opts Options, llm lift.LLMClient, diag io.Writer) (Result, error) {
	chunks, err := parse.Paragraphs(sourceFile, content)
	if err != nil {
		return Result{}, fmt.Errorf("parse: %w", err)
	}

	// Paragraph count cap: a small input can still split into a huge paragraph
	// count, and each paragraph drives a lift/lower/solve cycle. Reject an
	// over-count document here, after parse but before any lift work, with the
	// same clean typed error so transports map it to their error path. The
	// limit is generous (see maxParagraphs) — a real spec never trips it.
	if len(chunks) > maxParagraphs {
		return Result{}, fmt.Errorf("too many paragraphs: %d exceeds limit %d", len(chunks), maxParagraphs)
	}

	var drops []Diagnostic

	// Build the canonical antecedent vocabulary once per file when the
	// LLM backend supports it. Gracefully degrades to an empty vocab
	// when the backend (e.g. StubClient) does not implement Normalizer
	// — no cross-paragraph normalisation. Also
	// gracefully degrades on canon errors: an empty
	// vocab is a valid fallback; the lift pass still produces
	// constraints, just without cross-paragraph normalisation.
	// Operators see the canon failure via a stderr line so the
	// leniency is visible, never silent.
	// When the session layer supplies a pinned vocab, skip the fresh
	// canon.BuildCached entirely and use the pin. This is the load-bearing half
	// of the latency-cliff fix: the lift fingerprint folds vocab BY VALUE, so
	// feeding the SAME pinned vocab every revision keeps unchanged paragraphs
	// keyed identically → cache hits. A pinned vocab carries no canon
	// diagnostics (the EARS-coverage signal was already surfaced at the create
	// check that built it). A stale pin (≠ a fresh build) yields a DIFFERENT
	// fingerprint than a fresh-build run would, so it cleanly re-lifts under the
	// pin and never serves a mismatched entry — the invariant holds because the
	// pin enters the SAME lift.Options.Vocab field a fresh build uses (no
	// pin-specific fingerprint path).
	//
	// The vocabulary pass and the census pass below read the same paragraphs
	// and neither uses the other's output, so when both make a model request
	// they run at the same time. Their results are applied in the old order
	// (vocabulary, then census), so the diagnostics come out the same.
	normalizer, buildVocab := llm.(canon.Normalizer)
	buildVocab = buildVocab && opts.PinnedVocab == nil
	censusBuilder, buildCensus := llm.(canon.CensusBuilder)
	var (
		builtVocab  canon.Vocab
		canonDiags  []canon.Diagnostic
		vocabErr    error
		builtCensus canon.Census
		censusErr   error
	)
	runVocab := func() {
		builtVocab, canonDiags, vocabErr = canon.BuildCached(ctx, chunks, ears.Default, normalizer, opts.CacheDir, opts.NoCache)
	}
	runCensus := func() {
		builtCensus, censusErr = canon.BuildCensus(ctx, chunks, censusBuilder, opts.CacheDir, opts.NoCache)
	}
	switch {
	case buildVocab && buildCensus && lift.DefaultConcurrency() > 1:
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			runCensus()
		}()
		runVocab()
		wg.Wait()
	default:
		if buildVocab {
			runVocab()
		}
		if buildCensus {
			runCensus()
		}
	}

	var vocab canon.Vocab
	if opts.PinnedVocab != nil {
		vocab = *opts.PinnedVocab
	} else if buildVocab {
		v, err := builtVocab, vocabErr
		// Always surface canon diagnostics, even on error — the
		// EARS-coverage signal is still useful when normalisation
		// failed.
		for _, d := range canonDiags {
			fmt.Fprintf(diag, "nomos check: %s:%d-%d: %s%s\n",
				sourceFile, d.StartLine, d.EndLine, d.Reason, detailSuffix(d.Detail))
			drops = append(drops, Diagnostic{
				ParagraphHash: d.ParagraphHash, StartLine: d.StartLine, EndLine: d.EndLine,
				Reason: d.Reason, Detail: d.Detail, SourceFile: sourceFile, Advisory: false,
			})
		}
		if err != nil {
			// Non-fatal: emit an informational stderr line and
			// continue with an empty vocab. The lift pass will run
			// without cross-paragraph normalisation, which matches
			// the behaviour of backends that don't implement
			// Normalizer at all.
			if refused, ok := lift.PermanentBackendError(err); ok {
				return Result{Drops: drops}, refused
			}
			fmt.Fprintf(diag, "nomos check: %s: %v; continuing without cross-paragraph vocabulary\n", sourceFile, err)
		} else {
			vocab = v
		}
	}

	// Build the document-level signature census once per file (pass-1),
	// BEFORE the per-paragraph lift loop, when the LLM backend supports the
	// census build. It is OFFER-ONLY: the census conditions the pass-2 lift
	// (canonical actor/act/quantity surfaces) but never folds or detects.
	// Best-effort, mirroring the vocab build above: a backend that doesn't
	// implement canon.CensusBuilder (StubClient) or a pass-1 LLM/parse error
	// DEGRADES to an empty census, so the lift runs unchanged (the
	// do-no-harm floor) — it must never abort the run. noCache bypasses the
	// census-build cache, so a --no-cache run re-builds the census live.
	var census canon.Census
	if buildCensus {
		c, err := builtCensus, censusErr
		if err != nil {
			if refused, ok := lift.PermanentBackendError(err); ok {
				return Result{Drops: drops}, refused
			}
			fmt.Fprintf(diag, "nomos check: %s: %v; continuing without document-level census\n", sourceFile, err)
		} else {
			census = c
		}
	}

	liftOpts := lift.Options{
		CacheDir:      opts.CacheDir,
		NoCache:       opts.NoCache,
		LLMClient:     llm,
		SampleCount:   opts.SampleCount,
		Vocab:         vocab,
		Census:        census,
		AgreementMode: opts.AgreementMode,
		// When resampling is on, retain the full per-paragraph sample set
		// so the stability pass can assemble document variants from it. The
		// ambiguity prober is the OTHER consumer of the retained samples: it
		// clusters them for dispersion, so --ambiguity also forces retention
		// (it reads the SAME sample set the resampler reads; the two are
		// independent consumers, no precedence rule needed).
		RetainSamples: opts.ResampleRounds > 0 || opts.Ambiguity,
		// Lift-content instrumentation: when set, lift writes one JSON
		// artifact per paragraph here. Orthogonal to caching; stdout is
		// byte-identical regardless. Empty = off.
		DumpDir: opts.LiftDump,
	}
	// Per-phase timing (observability only). liftElapsed measures the wall-clock
	// spent in the lift phase; it is surfaced on Result.LiftElapsed at both return
	// sites and never affects any verdict, defect, or the envelope.
	liftStart := time.Now()
	res, err := lift.Lift(ctx, chunks, liftOpts)
	liftElapsed := time.Since(liftStart)
	if err != nil {
		if refused, ok := lift.PermanentBackendError(err); ok {
			return Result{Drops: drops}, refused
		}
		return Result{Drops: drops}, fmt.Errorf("lift: %w", err)
	}
	doc := res.Document
	samplesByHash := res.Samples

	// Per-run incrementality stats, derived from the SAME LiftResult both
	// return paths (resample and single-pass) share. Total is the paragraph
	// count, Cached is the served-from-cache count lift reported, Lifted is the
	// remainder. Computed once here so BOTH return sites populate identical
	// stats — the resample path must NOT return zeroed stats.
	liftStats := LiftStats{
		Total:  len(doc.Paragraphs),
		Cached: res.CacheHits,
		Lifted: len(doc.Paragraphs) - res.CacheHits,
	}

	// Completeness (under-lift) diagnostics are a RECALL safeguard, computed
	// per paragraph after Lift and surfaced alongside the lift/canon drop
	// diagnostics so they print together. A lifted paragraph carries the same
	// Hash as its source chunk (lift sets Paragraph.Hash = chunk.Hash), so we
	// pair them by hash. These are ADVISORY: the paragraph WAS lifted (it was
	// not dropped), it just reads as possibly under-lifted. So unlike the
	// lift/canon drop diagnostics above, they are NOT recorded into `drops`:
	// `drops` feeds countDistinctDroppedParagraphs and the coverage-loss exit
	// code, and counting an under-lift as a dropped paragraph would change
	// exit codes vs. prior behaviour. They print to stderr only.
	chunkByHash := make(map[string]parse.Chunk, len(chunks))
	for _, c := range chunks {
		chunkByHash[c.Hash] = c
	}
	for _, p := range doc.Paragraphs {
		c, ok := chunkByHash[p.Hash]
		if !ok {
			continue
		}
		if cd := lift.CompletenessDiagnostic(c, p); cd != nil {
			fmt.Fprintf(diag, "nomos check: %s:%d-%d: %s%s\n",
				sourceFile, cd.StartLine, cd.EndLine, cd.Reason, detailSuffix(cd.Detail))
			// lift_incomplete joins the unified family slice as ADVISORY so
			// it reaches JSON diagnostics[] in parity with this stderr line.
			// It is NOT a drop: countDistinctDroppedParagraphs skips advisory
			// entries, so the coverage-loss accounting and exit codes are
			// unchanged (the paragraph WAS lifted, not dropped).
			drops = append(drops, Diagnostic{
				ParagraphHash: cd.ParagraphHash, StartLine: cd.StartLine, EndLine: cd.EndLine,
				Reason: cd.Reason, Detail: cd.Detail, SourceFile: sourceFile, Advisory: true,
			})
		}
	}
	for _, d := range res.Diagnostics {
		fmt.Fprintf(diag, "nomos check: %s:%d-%d: %s%s\n",
			sourceFile, d.StartLine, d.EndLine, d.Reason, detailSuffix(d.Detail))
		drops = append(drops, Diagnostic{
			ParagraphHash: d.ParagraphHash, StartLine: d.StartLine, EndLine: d.EndLine,
			Reason: d.Reason, Detail: d.Detail, SourceFile: sourceFile, Advisory: false,
		})
	}
	doc.SourceFile = sourceFile

	// Single-document actor defaulting, applied POST-LIFT and
	// PRE-LOWER. When a document names exactly one distinct actor, blank ("")
	// actors are filled with it. This recovers the dropped-actor mislift
	// where one half of a genuine contradiction lost its actor and so keyed on a
	// distinct lower Bool, masking the conflict.
	//
	// Deliberate design point: unlike the action folds (which fold only the lowering
	// COLLISION KEY and leave the displayed Constraint untouched), this step
	// MUTATES the Actor that lower AND the report see — the inferred single-doc
	// actor is more correct than a blank, so the displayed defect cites a
	// coherent actor. The RAW lift is untouched: NormalizeActors returns a COPY,
	// and it runs after Lift returns (so the cache entry and lift-fidelity grade
	// the model's verbatim output, not the normalized form). Off via
	// --normalize-actors=off.
	if opts.NormalizeActors {
		doc = canon.NormalizeActors(doc)
	}

	// Re-key every constraint to an engine-controlled, globally-unique id
	// (<paragraph-hash>:<within-paragraph-index>) BEFORE any lowering. This is the
	// load-bearing guard against BYOM label collisions: agent-supplied ids (e.g.
	// two paragraphs both using "c0") would otherwise lower to one z3 :named label,
	// z3 would drop one assertion, and a real obligation/prohibition contradiction
	// would silently certify clean.
	// Stamping the shared `doc.Paragraphs` here covers the single-pass lower.Lower
	// below, the allDecided solve, and the interpret/action_identity probers that
	// all read this same in-place slice; the gold/CLI path already produces this
	// scheme, so its displayed ids are unchanged. The resample `detect` closure
	// rebuilds variants from the raw samplesByHash (not from `doc`), so it re-keys
	// independently (the wrapper at its lower.Lower call). Re-keying is idempotent,
	// so the redundant wrappers below are safe.
	reKeyConstraintIDs(doc.Paragraphs)

	// detect mirrors the single-pass lift→lower→solve→Classify chain for one
	// document variant. It reuses the SAME z3-missing handling as the
	// single-pass path below (gaps-only on a missing solver) so a resampled
	// variant is graded identically to how the single pass would classify it.
	detect := func(paras []dsl.Paragraph) []defect.Defect {
		// `paras` is a per-variant slice assembled by stability.Resample from the
		// raw samplesByHash (which carry the lifter's un-stamped ids), NOT from the
		// already-re-keyed doc.Paragraphs — so it must be re-keyed here too, or the
		// c0/c0 collision is reintroduced under --resample.
		script := lower.Lower(reKeyConstraintIDs(paras))
		result, err := solve.Check(ctx, script, solve.Options{Binary: opts.SolveBinary})
		if err != nil {
			if isZ3Missing(err) {
				result = solve.Result{Status: solve.StatusUnknown}
			} else {
				// A non-z3-missing solver error on a variant: treat as no
				// solver verdict so the structural gap pass still runs,
				// matching the single-pass policy of never failing the file
				// on a transient variant solve. The single-pass call below
				// surfaces any genuine, non-z3 solver error as a file error.
				result = solve.Result{Status: solve.StatusUnknown}
			}
		}
		return defect.Classify(dsl.Document{
			SchemaVersion: dsl.SchemaVersion,
			SourceFile:    sourceFile,
			Paragraphs:    paras,
		}, result, script)
	}

	if opts.ResampleRounds > 0 {
		// NOTE: --normalize-actors does NOT propagate into resampled variants.
		// Resample rebuilds documents from the raw per-paragraph samplesByHash
		// (pre-normalization), so cross-paragraph actor-defaulting is a
		// single-pass-only assist. This is precision-safe (defaulting only ever
		// ADDS collisions under the single-actor gate; its absence can only
		// drop recall, never introduce an FP) and consistent with resample
		// already REPLACING the single-pass grading path. Propagating
		// normalization into variant assembly is a deferred follow-up.
		// Paragraph hashes in document order drive variant assembly.
		order := make([]string, 0, len(doc.Paragraphs))
		for _, p := range doc.Paragraphs {
			order = append(order, p.Hash)
		}
		solveStart := time.Now()
		defects := stability.Resample(samplesByHash, order, opts.ResampleRounds, opts.ResampleSeed, detect)
		solveElapsed := time.Since(solveStart)
		// Resample's returned defects are already tier-stamped via
		// TierForStability, so they REPLACE the single-pass classify result.
		// Drops/coverage accounting (above) is untouched.
		//
		// Gate BEFORE conflation (ordering choice):
		// the gate REMOVES spurious actor-hallucination contradictions, so running
		// it first means conflation only stamps the surviving, genuine collisions —
		// it never advises on a contradiction the gate is about to withhold. When
		// off, this is a no-op and behaviour is unchanged.
		if opts.NormativeGate {
			defects = applyNormativeGate(doc, defects, sourceFile, diag)
		}
		if opts.ConflationCheck {
			defects = conflation.Flag(doc, defects)
		}
		return Result{
			Defects:                 defects,
			Document:                doc,
			Drops:                   drops,
			CoverageLoss:            coverageLoss(doc, drops),
			LiftStats:               liftStats,
			Vocab:                   vocab,
			Questions:               probeQuestions(ctx, doc, opts),
			ActionIdentityQuestions: probeActionIdentity(ctx, doc, opts),
			AmbiguityQuestions:      probeAmbiguity(doc, samplesByHash, opts),
			CompletenessQuestions:   probeCompleteness(doc, opts),
			// The resample path's per-variant detect re-solves never surface ONE
			// Result-wide AllDecided, so compute it from a dedicated solve of the
			// FINAL lifted document (the same paragraphs the variants were sampled
			// around). One extra solve on an already multi-solve path; z3-absent /
			// under-decided → false, so a resample run can never be falsely certified.
			AllDecided:   allDecided(ctx, doc, opts.SolveBinary),
			LiftElapsed:  liftElapsed,
			SolveElapsed: solveElapsed,
		}, nil
	}

	// Per-phase timing (observability only): measure the single-pass
	// solve/classify phase (lower -> solve -> classify -> grade). It is surfaced
	// on Result.SolveElapsed and never affects any verdict, defect, or envelope.
	solveStart := time.Now()
	script := lower.Lower(doc.Paragraphs)
	result, err := solve.Check(ctx, script, solve.Options{Binary: opts.SolveBinary})
	if err != nil {
		// Z3 absent is informational rather than fatal — we can still
		// emit gap defects from the structural pass. Other solver errors
		// abort this file's analysis.
		if isZ3Missing(err) {
			fmt.Fprintf(diag, "nomos check: %s: z3 not available; skipping contradiction check (gaps still reported)\n", sourceFile)
			result = solve.Result{Status: solve.StatusUnknown}
		} else {
			return Result{Document: doc, Drops: drops}, fmt.Errorf("solve: %w", err)
		}
	}
	defects := defect.Classify(doc, result, script)
	// The normative gate runs FIRST in the post-detection region (before
	// conflation), gate-first by choice: it
	// SUPPRESSES contradictions whose lift attributed an act to an actor absent
	// from its own source prose (the imap actor-hallucination FP), operating on
	// the final contradiction set. Running it before conflation means conflation
	// only advisory-stamps the surviving, genuine collisions. Each suppression is
	// surfaced on stderr so it is never silent. When off, no call is made and
	// behaviour is unchanged.
	if opts.NormativeGate {
		defects = applyNormativeGate(doc, defects, sourceFile, diag)
	}
	// Conflation is an ADVISORY post-classification stamp on the FINALIZED
	// defect set. It only writes the Conflation/ConflationReason fields of
	// suspected contradiction defects; it never changes exit codes, filtering,
	// or the drops/coverage accounting above.
	if opts.ConflationCheck {
		defects = conflation.Flag(doc, defects)
	}
	solveElapsed := time.Since(solveStart)
	return Result{
		Defects:                 defects,
		Document:                doc,
		Drops:                   drops,
		CoverageLoss:            coverageLoss(doc, drops),
		LiftStats:               liftStats,
		Vocab:                   vocab,
		Questions:               probeQuestions(ctx, doc, opts),
		ActionIdentityQuestions: probeActionIdentity(ctx, doc, opts),
		AmbiguityQuestions:      probeAmbiguity(doc, samplesByHash, opts),
		CompletenessQuestions:   probeCompleteness(doc, opts),
		// AllDecided rides the SAME solve the classifier just consumed (`result`),
		// so it reflects the final lifted document's solve exactly: z3-absent /
		// under-decided runs (where `result` was replaced with a synthetic Unknown,
		// AllDecided false) cannot be mistaken for a decided 0-defect solve. The
		// agent-loop /apply path requires it before declaring `certified`.
		AllDecided:   result.AllDecided,
		LiftElapsed:  liftElapsed,
		SolveElapsed: solveElapsed,
	}, nil
}

// probeQuestions runs the read-only interpretation-question prober over the lifted
// document when Options.Interpret is on, returning the questions. It is a no-op
// (nil) when the prober is off — so a default run is unchanged, and
// the prober never enters Result.Defects (the 0-FP invariant). The prober computes
// its OWN AllDecided baseline (it does NOT diff the production defect set), so it is
// safe to call from either return path with the same final doc. It reuses
// Options.SolveBinary so the z3-absent test path forces no-questions deterministically.
func probeQuestions(ctx context.Context, doc dsl.Document, opts Options) []interpret.Question {
	if !opts.Interpret {
		return nil
	}
	return interpret.Probe(ctx, doc, opts.SolveBinary)
}

// probeActionIdentity runs the read-only action-identity near-miss prober over the
// lifted document when Options.ActionIdentity is on, returning the questions. It is a
// SIBLING to probeQuestions: a no-op (nil) when off — so a default run is
// byte-identical to today, and the prober never enters Result.Defects (the 0-FP
// invariant). It reuses Options.SolveBinary so the z3-absent test path forces
// no-questions deterministically, gating exactly like interpret.Probe.
func probeActionIdentity(ctx context.Context, doc dsl.Document, opts Options) []actionidentity.Question {
	if !opts.ActionIdentity {
		return nil
	}
	return actionidentity.Probe(ctx, doc, opts.SolveBinary)
}

// probeAmbiguity runs the read-only general-ambiguity-via-sampling prober over the
// lifted document when Options.Ambiguity is on, returning the questions. It is a
// SIBLING to probeQuestions / probeActionIdentity: a no-op (nil) when off — so a
// default run is unchanged, and the prober never enters
// Result.Defects (the 0-FP invariant). Unlike the siblings it is NOT solver-gated
// (dispersion is empirical); it reads samplesByHash, the per-paragraph retained
// samples, which RetainSamples forced on alongside this flag. With no retained
// samples (cache hit, or the flag off) there is nothing to cluster → no questions.
func probeAmbiguity(doc dsl.Document, samplesByHash map[string][]dsl.Paragraph, opts Options) []ambiguity.Question {
	if !opts.Ambiguity {
		return nil
	}
	return ambiguity.Probe(doc, samplesByHash)
}

// probeCompleteness runs the read-only completeness coverage-gap prober over the
// lifted document when Options.Completeness is on, returning the questions. It is
// a SIBLING to probeQuestions / probeActionIdentity / probeAmbiguity: a no-op
// (nil) when off — so a default run is unchanged, and the prober
// never enters Result.Defects (the 0-FP invariant). Unlike the solver-gated
// siblings it takes no ctx and no SolveBinary (an open-world coverage gap is a
// structural observation, not a z3 claim); unlike Ambiguity it reads the lifted
// doc only — no samplesByHash, no RetainSamples — so a warm cache serves it fine.
func probeCompleteness(doc dsl.Document, opts Options) []completeness.Question {
	if !opts.Completeness {
		return nil
	}
	return completeness.Probe(doc)
}

// allDecided lowers and solves the document once and reports solve.Result.AllDecided
// — true ONLY when z3 was present, exited cleanly, and every expected sub-solve
// verdict was observed and definitive. A solver error (z3 absent / crashed) yields
// false: an under-decided solve must never read as decided. It mirrors
// repair.solveDecided's gate, used by the resample return path where the per-variant
// detect solves do not surface one Result-wide AllDecided. The single-pass path does
// NOT call this — it reads the classifier's own solve directly.
func allDecided(ctx context.Context, doc dsl.Document, solveBinary string) bool {
	// On the canonical placement doc.Paragraphs is already re-keyed by the time
	// this runs, so this is idempotent — but wrapping it keeps the unique-label
	// invariant local to the function and immune to a future reorder that solves
	// an un-re-keyed doc.
	script := lower.Lower(reKeyConstraintIDs(doc.Paragraphs))
	result, err := solve.Check(ctx, script, solve.Options{Binary: solveBinary})
	if err != nil {
		return false
	}
	return result.AllDecided
}

// reKeyConstraintIDs re-keys every constraint in `paras` to
// <paragraph-hash>:<within-paragraph-index>, discarding any lifter-supplied id,
// and returns the same slice for call-site convenience. This is the load-bearing
// guard against BYOM label collisions: two constraints that share an agent id
// (e.g. both "c0") would otherwise lower to one z3 :named label, z3 would drop
// one assertion, and a real obligation/prohibition contradiction would silently
// certify clean. The gold/CLI path already produces this scheme (demo.go); doing
// it at the lowering boundary makes it an invariant for ALL backends and ALL
// document assemblers (single-pass, resample variants, allDecided). It mutates
// the backing Constraint structs in place, so callers must hold the slice they
// intend the engine to read. Re-keying is idempotent (<hash>:<ci> recomputes to
// the same value), so wrapping every lower.Lower site is harmless.
func reKeyConstraintIDs(paras []dsl.Paragraph) []dsl.Paragraph {
	for pi := range paras {
		for ci := range paras[pi].Constraints {
			paras[pi].Constraints[ci].ID =
				paras[pi].Hash + ":" + strconv.Itoa(ci)
		}
	}
	return paras
}

// coverageLoss builds the per-document CoverageLoss counts: total paragraphs in
// the lifted document and the count of distinct dropped paragraphs (advisory
// entries excluded). The High decision stays in the caller, which folds in the
// post-filter defect count and the cross-file anyErr aggregate.
func coverageLoss(doc dsl.Document, drops []Diagnostic) CoverageLoss {
	return CoverageLoss{
		TotalParagraphs: len(doc.Paragraphs),
		DistinctDropped: distinctDropped(drops),
		Threshold:       CoverageLossThreshold,
	}
}

// CoverageLossThreshold is the fraction of paragraphs (strictly greater-than)
// that must contribute a drop diagnostic before the caller's coverage-loss gate
// fires. It is carried on Result.CoverageLoss.Threshold so a caller and a JSON
// consumer read one source of truth.
const CoverageLossThreshold = 0.5

// distinctDropped returns the count of unique ParagraphHash values across the
// GENUINE-DROP diagnostics. A paragraph that fired multiple diagnostics counts
// once. Advisory entries (lift_incomplete) are skipped: the paragraph was
// lifted, not dropped, so it must not count toward coverage loss.
func distinctDropped(drops []Diagnostic) int {
	seen := make(map[string]bool, len(drops))
	for _, d := range drops {
		if d.Advisory || d.ParagraphHash == "" {
			continue
		}
		seen[d.ParagraphHash] = true
	}
	return len(seen)
}

// applyNormativeGate runs the actor-grounding gate over the finalized
// contradiction set and surfaces every suppression on diag so a withheld
// contradiction is never silent. It returns
// the surviving defects; non-contradiction defects and grounded contradictions
// pass through untouched. Suppressions are advisory diagnostics only — they do
// NOT feed the drop/coverage-loss accounting, because a suppressed spurious
// contradiction is not a dropped paragraph.
func applyNormativeGate(doc dsl.Document, defects []defect.Defect, sourceFile string, diag io.Writer) []defect.Defect {
	gated, suppressions := normative.GateWithAudit(doc, defects)
	for _, s := range suppressions {
		fmt.Fprintf(diag,
			"nomos check: %s: normative-gate suppressed contradiction [%s]: %s\n",
			sourceFile, strings.Join(s.ConstraintIDs, ", "), s.Reason)
	}
	return gated
}

func detailSuffix(s string) string {
	if s == "" {
		return ""
	}
	return " — " + s
}

// isZ3Missing checks the err chain for solve.ErrZ3NotFound. solve.Check
// always wraps the sentinel via fmt.Errorf("%w", ...), so errors.Is is
// the canonical path; any future wrapping change that breaks this would
// also be a real bug in solve, not something to silently paper over.
func isZ3Missing(err error) bool {
	return errors.Is(err, solve.ErrZ3NotFound)
}
