// Command nomos validates the internal consistency of an engineering or
// product specification before any downstream tooling extracts facts from
// it. Given Markdown or plain-text spec files, it reports contradictions,
// gaps, and vacuous requirements as a human-readable defect report (or
// JSON for machine consumers).
//
// Usage:
//
//	nomos check [flags] [paths...]
//
// Flags:
//
//	--format          text (default) or json
//	--no-cache        bypass the on-disk lift cache for this run
//	--cache-dir       cache directory (default ".nomos/lifts")
//	--stub-dir        stub LLM fixture directory (default ".nomos/stub-lifts")
//	--min-confidence  high|medium|low (default low = show all)
//
// Exit codes:
//
//	0 — no defects
//	1 — defects found, or a pipeline error occurred
//	2 — usage error
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"time"

	"github.com/to-lose-letrec/nomos/internal/actionidentity"
	"github.com/to-lose-letrec/nomos/internal/ambiguity"
	"github.com/to-lose-letrec/nomos/internal/answers"
	"github.com/to-lose-letrec/nomos/internal/check"
	"github.com/to-lose-letrec/nomos/internal/completeness"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interpret"
	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/repair"
	"github.com/to-lose-letrec/nomos/internal/report"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

const (
	exitOK           = 0 // no defects, pipeline ran to completion
	exitDefects      = 1 // pipeline ran to completion but found defects
	exitUsage        = 2 // bad CLI invocation (unknown flag, missing path, etc.)
	exitError        = 3 // pipeline-level failure (file read, lift, solve, render) OR cannot verify (z3 absent / solver checks undecided) — a clean verdict would be unverified
	exitCoverageLoss = 4 // ran without defects, but more than coverageLossThreshold of paragraphs contributed a drop diagnostic OR nothing was checkable at all — results may not reflect true spec state
	exitQuestions    = 5 // ran without defects or coverage loss, but open escalation-contract questions remain unresolved and --fail-on-questions is on (blocks the build by default)
)

// coverageLossThreshold is the fraction of paragraphs (strictly
// greater-than) that must contribute a drop diagnostic before
// exitCoverageLoss is returned. It is not configurable.
const coverageLossThreshold = 0.5

// defaultResampleSeed is the fixed seed for the --resample-seed flag. A
// constant default keeps a resampling run reproducible: the same spec,
// sample set, and round count produce the same survival tallies (and thus
// the same graded defects) on every invocation unless the operator
// explicitly varies the seed.
const defaultResampleSeed int64 = 1

// version is the release this binary was built from. A release build sets it
// with -ldflags "-X main.version=<tag>"; otherwise buildVersion falls back to
// what the Go toolchain recorded.
var version = ""

// buildVersion reports the version to print: the one set at link time, else the
// module version recorded by "go install <module>@<version>", else "dev".
func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is the testable body of main. It returns the desired exit code.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: nomos check [flags] [paths...]")
		return exitUsage
	}
	switch args[0] {
	case "check":
		return runCheck(args[1:], stdout, stderr)
	case "corpus":
		return runCorpus(args[1:], stdout, stderr)
	case "lift-fidelity":
		return runLiftFidelity(args[1:], stdout, stderr)
	case "real-score":
		return runRealScore(args[1:], stdout, stderr)
	case "converge":
		return runConverge(args[1:], stdout, stderr)
	case "review":
		return runReview(args[1:], os.Stdin, stdout, stderr)
	case "demo":
		return runDemo(args[1:], stdout, stderr)
	case "serve":
		return runServe(args[1:], stdout, stderr)
	case "mcp":
		return runMCP(args[1:], stdout, stderr)
	case "version", "--version":
		fmt.Fprintln(stdout, "nomos", buildVersion())
		return exitOK
	case "-h", "--help", "help":
		fmt.Fprintln(stderr, "nomos — validate spec self-consistency")
		fmt.Fprintln(stderr, "")
		fmt.Fprintln(stderr, "usage: nomos check [flags] [paths...]")
		fmt.Fprintln(stderr, "")
		fmt.Fprintln(stderr, "flags:")
		fmt.Fprintln(stderr, "  --format        text|json (default text)")
		fmt.Fprintln(stderr, "  --no-cache      bypass the lift cache")
		fmt.Fprintln(stderr, "  --cache-dir     where to store cached lifts (default .nomos/lifts)")
		fmt.Fprintln(stderr, "  --stub-dir      stub LLM fixture directory (default .nomos/stub-lifts)")
		fmt.Fprintln(stderr, "  --llm-backend   stub | anthropic | fireworks (default stub; anthropic needs ANTHROPIC_API_KEY; fireworks needs FIREWORKS_API_KEY)")
		fmt.Fprintln(stderr, "  --base-url      with fireworks: API root of any OpenAI-compatible endpoint, e.g. https://host/v1 (needs --model)")
		fmt.Fprintln(stderr, "  --timeout       time limit for checking one file, e.g. 15m (default 5m)")
		fmt.Fprintln(stderr, "  --request-timeout  time limit for one model request, e.g. 3m (default 1m)")
		fmt.Fprintln(stderr, "  --concurrency   most model requests in flight at once (default 8; 1 = one at a time)")
		fmt.Fprintln(stderr, "  --model         backend-specific model id (anthropic: model name; fireworks: accounts/<acct>/models/<name> or accounts/<acct>/deployments/<id>)")
		fmt.Fprintln(stderr, "  --lift-samples  N samples per paragraph for the agreement gate (0 = default 3; 1 disables)")
		fmt.Fprintln(stderr, "  --lift-agreement  majority (default; a paragraph is kept while most of its samples succeed) | strict (one failed sample drops the paragraph)")
		fmt.Fprintln(stderr, "  --lift-temperature  sampling temperature for the lift (fireworks); 0 = greedy (default). >0 makes samples vary so confidence grading does real work")
		fmt.Fprintln(stderr, "  --min-confidence  high | medium | low (default low = show all); hides defects below the tier and gates exit 1 on a surviving defect")
		fmt.Fprintln(stderr, "  --resample-rounds  N stability-resampling rounds (default 0 = off); >0 grades each defect by its survival across N resampled document variants (needs varying --lift-samples to do real work)")
		fmt.Fprintln(stderr, "  --resample-seed   seed for the deterministic resampling RNG (default 1); a fixed seed keeps a resampling run reproducible")
		fmt.Fprintln(stderr, "  --conflation-check  on (default) | off; advisory: mark contradictions whose lift may have collapsed two distinct prose requirements onto one signature (does not change exit codes or filtering)")
		fmt.Fprintln(stderr, "  --lift-interface  response_format (default) | tool-call; fireworks structured-output interface. tool-call suits models fluent in tool-calling and pairs with --few-shot=off. No effect on the anthropic backend, which uses its own tool-use")
		fmt.Fprintln(stderr, "  --few-shot      on (default) | off; include the worked few-shot example in the lift prompt. Keep it on with response_format: models that are not format-fluent need the example")
		fmt.Fprintln(stderr, "  --lift-mandate-outcome  off (default) | on; append a clause to the lift prompt asking the model to put a named single-valued outcome of an act (an alert, status, error or result code) into a `mandate` {attribute, value} on the obligation instead of into the action text, so two obligations mandating different codes for the same outcome collide. Model-dependent, so opt-in")
		fmt.Fprintln(stderr, "  --normalize-actors  on (default) | off; when a document names exactly one distinct actor, fill blank actors with it after the lift. Multi-actor and all-blank documents are left unchanged. The cached raw lift is untouched")
		fmt.Fprintln(stderr, "  --normative-gate  off (default) | on; actor-grounding gate. When on, suppresses a contradiction whose lift attributed an act to an actor that does not appear in its own source prose while the opposing side is grounded. Each suppression is reported on stderr")
		fmt.Fprintln(stderr, "  --lift-dump     DIR; write one JSON artifact per paragraph to DIR with the constraints at each stage (per-sample, post-agreement merge), the model identity, and whether the lift came from cache. Off when empty; never alters stdout")
		fmt.Fprintln(stderr, "")
		fmt.Fprintln(stderr, "subcommands:")
		fmt.Fprintln(stderr, "  version            print the version of this binary")
		fmt.Fprintln(stderr, "  review             check one spec, then settle each proven contradiction and open question interactively (flags: --llm-backend, --model, --base-url, --timeout, --request-timeout, --concurrency, --stub-dir, --answers)")
		fmt.Fprintln(stderr, "  corpus generate    synthesize a planted-defect corpus, emit (.md,.expected.json) pairs, and score detection (flags: --count, --seed, --out-dir, --z3, --format)")
		fmt.Fprintln(stderr, "  lift-fidelity      measure lift formalization fidelity vs gold stub-lifts (flags: --gold-dir, --pred-dir, --format)")
		fmt.Fprintln(stderr, "  real-score         score captured `nomos check --format=json` outputs vs testdata/real gold, per provenance (flags: --out-dir, --gold-dir)")
		fmt.Fprintln(stderr, "  serve              start the HTTP /check service — the server OWNS the model (flags: --addr, --llm-backend, --model, --base-url, --timeout, --request-timeout, --concurrency, --stub-dir; POST /check, GET /health)")
		fmt.Fprintln(stderr, "  mcp                start the MCP stdio server — one `check` tool over the same core, the server OWNS the model (flags: --llm-backend, --model, --base-url, --timeout, --request-timeout, --concurrency, --stub-dir, --cache-dir; JSON-RPC over stdin/stdout)")
		fmt.Fprintln(stderr, "")
		fmt.Fprintln(stderr, "exit codes:")
		fmt.Fprintln(stderr, "  0  clean — no defects, pipeline ran to completion")
		fmt.Fprintln(stderr, "  1  defects found")
		fmt.Fprintln(stderr, "  2  usage error (bad flag, missing path)")
		fmt.Fprintln(stderr, "  3  pipeline error (read, lift, solve, render) or cannot verify (z3 absent / solver checks undecided)")
		fmt.Fprintln(stderr, "  4  high coverage loss — ran without defects but >50% of paragraphs were dropped — or nothing checkable at all")
		fmt.Fprintln(stderr, "  5  open questions — clean run but unresolved escalation-contract questions remain and --fail-on-questions is on (default); resolve with --answers")
		return exitOK
	default:
		fmt.Fprintf(stderr, "unknown subcommand %q; try `nomos check`, `nomos review`, `nomos serve`, `nomos mcp`, `nomos corpus generate`, `nomos lift-fidelity`, or `nomos real-score`\n", args[0])
		return exitUsage
	}
}

func runCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	format := fs.String("format", "text", "output format: text or json")
	colorFlag := fs.String("color", "auto", "colour the text report: auto (only on a terminal; honours NO_COLOR), always, or never")
	noCache := fs.Bool("no-cache", false, "bypass the lift cache")
	cacheDir := fs.String("cache-dir", lift.DefaultCacheDir, "cache directory")
	stubDir := fs.String("stub-dir", lift.DefaultStubDir, "stub LLM fixture directory")
	llmBackend := fs.String("llm-backend", "stub", "LLM backend: stub, anthropic, or fireworks")
	model := fs.String("model", "", "model identifier (backend-specific; empty = default per backend; ignored by stub)")
	baseURL := fs.String("base-url", "", "API root of an OpenAI-compatible endpoint for the fireworks backend, e.g. https://host/v1 (needs --model; empty = Fireworks)")
	timeout := fs.Duration("timeout", 0, "time limit for checking one file, e.g. 15m (0 = the default, 5m)")
	requestTimeout := fs.Duration("request-timeout", 0, "time limit for one model request, e.g. 3m (0 = the default, 1m)")
	concurrency := fs.Int("concurrency", 0, "most model requests in flight at once (0 = the default, 8; 1 = one at a time)")
	liftSamples := fs.Int("lift-samples", 0, "number of LLM samples per paragraph for the agreement gate (0 = default 3; 1 disables the gate)")
	liftAgreement := fs.String("lift-agreement", "", "what to do when a lift sample fails or is refused: majority (default; a paragraph is kept while at least ceil(N/2) samples succeed) or strict (one failed sample drops the paragraph)")
	liftTemperature := fs.Float64("lift-temperature", 0, "sampling temperature for the lift (fireworks backend); 0 = greedy/deterministic. Must be > 0 for repeated --lift-samples to vary and exercise confidence grading")
	minConfidence := fs.String("min-confidence", "low", "minimum confidence tier to report: high, medium, or low (default low = show all)")
	resampleRounds := fs.Int("resample-rounds", 0, "number of stability-resampling rounds (0 = off, single-pass; >0 grades defects by survival across resampled document variants, requires --lift-samples to have produced multiple per-paragraph samples)")
	resampleSeed := fs.Int64("resample-seed", defaultResampleSeed, "seed for the deterministic resampling RNG; fixed by default so a run is reproducible")
	conflationCheck := fs.String("conflation-check", "on", "conflation advisory: on (default; stamp suspected lift-collapse contradictions) or off")
	liftInterface := fs.String("lift-interface", "response_format", "fireworks structured-output interface: response_format (default) or tool-call; no effect on the anthropic backend, which uses its own tool-use")
	fewShot := fs.String("few-shot", "on", "include the worked few-shot example in the lift prompt: on (default) or off")
	liftMandateOutcome := fs.String("lift-mandate-outcome", "off", "append the single-valued-outcome clause to the lift prompt: off (default) or on. Asks the model to put a named single-valued outcome (alert/status/error/result code) into a `mandate` object instead of the action text, so two obligations mandating different codes for the same outcome collide. Model-dependent, so opt-in")
	normalizeActors := fs.String("normalize-actors", "on", "single-document actor defaulting: on (default; fill blank actors with the document's single named actor) or off")
	normativeGate := fs.String("normative-gate", "off", "actor-grounding contradiction gate: off (default) or on. When on, suppresses a contradiction whose lift attributed an act to an actor absent from its own source prose, reporting each suppression on stderr")
	liftDump := fs.String("lift-dump", "", "write one JSON artifact per paragraph to this directory, capturing the constraints at each stage (per-sample, post-agreement merge). Off when empty; does not affect stdout")
	interpretFlag := fs.String("interpret", "off", "interpretation-question prober: off (default) or on. For each plain conditional obligation/prohibition on a checked paragraph, reads the \"if\" as \"only if\" and, if z3 proves that reading creates a new contradiction, emits a question (never a defect). Read-only: defects[] and paragraph verdicts are unchanged. Adds one solve per conditional")
	actionIdentityFlag := fs.Bool("action-identity", true, "action-identity near-miss prober: on (default) or off. For each obligation/prohibition pair over the same actor whose actions are worded differently but plausibly the same act, unifies them and, if z3 proves that reading creates a contradiction, emits a question (never a defect). Read-only: defects[] and paragraph verdicts are unchanged. Disable with --action-identity=false")
	ambiguityFlag := fs.String("ambiguity", "off", "ambiguity prober: off (default) or on. For each paragraph whose N retained lift samples split into >=2 stable structural readings (each in >= ceil(N/3) samples, N>=3), emits an `ambiguity` question (never a defect). Read-only. Needs varied samples: pass --lift-samples>1 and --lift-temperature>0 (it forces a fresh lift, bypassing the cache). Not z3-gated, so it also runs when z3 is absent")
	completenessFlag := fs.String("completeness", "off", "completeness prober: off (default) or on. For each non-boolean guard variable, emits one `completeness` question (never a defect) per value the spec names somewhere but that no requirement is conditioned on. A clean partition that never names the missing value raises nothing. Read-only; reads the lifted document only (a warm cache serves it); not z3-gated")
	failOnQuestions := fs.Bool("fail-on-questions", true, "CI gate: when on (default), any open question not resolved by --answers fails the run with exit 5. When off, questions are advisory and do not affect the exit code")
	answersFile := fs.String("answers", "", "path to a JSON answers file keyed by question id (q_<hash>, as printed in the report), each mapping to confirm | distinguish | reword. distinguish clears the question; confirm re-proves the contradiction and reports it as a defect (exit 1), and a confirm that does not re-prove stays open (exit 5); reword and unanswered stay open (exit 5 under --fail-on-questions)")
	triage := fs.Bool("triage", false, "triage report: print a document-level rollup (percent checkable, proven defects with verified repair menus, unverifiable paragraphs with reasons, open questions) instead of the plain defect report. Forces --interpret on. Rendering only; no extra analysis beyond the repair menus")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	paths := fs.Args()
	if len(paths) == 0 {
		fmt.Fprintln(stderr, "nomos check: no input paths supplied")
		return exitUsage
	}

	switch *format {
	case "text", "json":
		// ok
	default:
		fmt.Fprintf(stderr, "unknown --format %q; want text or json\n", *format)
		return exitUsage
	}

	switch *liftAgreement {
	case "", lift.AgreementStrict, lift.AgreementMajority:
		// ok
	default:
		fmt.Fprintf(stderr, "unknown --lift-agreement %q; want strict or majority\n", *liftAgreement)
		return exitUsage
	}

	// Colour applies to the text report only, and only when asked for or when
	// the report is going to a terminal. JSON is never painted.
	colorOn, colorOK := useColor(*colorFlag, stdout)
	if !colorOK {
		fmt.Fprintf(stderr, "unknown --color %q; want auto, always, or never\n", *colorFlag)
		return exitUsage
	}
	colorOn = colorOn && *format == "text"

	minTier, ok := parseMinConfidence(*minConfidence)
	if !ok {
		fmt.Fprintf(stderr, "unknown --min-confidence %q; want high, medium, or low\n", *minConfidence)
		return exitUsage
	}

	if *resampleRounds < 0 {
		fmt.Fprintf(stderr, "invalid --resample-rounds %d; must be >= 0\n", *resampleRounds)
		return exitUsage
	}

	switch *conflationCheck {
	case "on", "off":
		// ok
	default:
		fmt.Fprintf(stderr, "unknown --conflation-check %q; want on or off\n", *conflationCheck)
		return exitUsage
	}

	switch *liftInterface {
	case "response_format", "tool-call":
		// ok
	default:
		fmt.Fprintf(stderr, "unknown --lift-interface %q; want response_format or tool-call\n", *liftInterface)
		return exitUsage
	}

	switch *fewShot {
	case "on", "off":
		// ok
	default:
		fmt.Fprintf(stderr, "unknown --few-shot %q; want on or off\n", *fewShot)
		return exitUsage
	}

	switch *liftMandateOutcome {
	case "on", "off":
		// ok
	default:
		fmt.Fprintf(stderr, "unknown --lift-mandate-outcome %q; want on or off\n", *liftMandateOutcome)
		return exitUsage
	}

	switch *normalizeActors {
	case "on", "off":
		// ok
	default:
		fmt.Fprintf(stderr, "unknown --normalize-actors %q; want on or off\n", *normalizeActors)
		return exitUsage
	}

	switch *normativeGate {
	case "on", "off":
		// ok
	default:
		fmt.Fprintf(stderr, "unknown --normative-gate %q; want on or off\n", *normativeGate)
		return exitUsage
	}

	switch *interpretFlag {
	case "on", "off":
		// ok
	default:
		fmt.Fprintf(stderr, "unknown --interpret %q; want on or off\n", *interpretFlag)
		return exitUsage
	}

	switch *ambiguityFlag {
	case "on", "off":
		// ok
	default:
		fmt.Fprintf(stderr, "unknown --ambiguity %q; want on or off\n", *ambiguityFlag)
		return exitUsage
	}

	switch *completenessFlag {
	case "on", "off":
		// ok
	default:
		fmt.Fprintf(stderr, "unknown --completeness %q; want on or off\n", *completenessFlag)
		return exitUsage
	}

	// Resampling needs the in-memory per-paragraph sample set, which lift.Lift
	// only captures on a cache *miss*. A warm cache returns just the plurality
	// paragraph, so RetainSamples comes back empty and the stability pass builds
	// zero variants — silently reporting NO defects (a false "clean"). Force a
	// fresh lift whenever resampling is requested so the samples are real,
	// regardless of the --no-cache flag. Announce the override once when the
	// operator did not already pass --no-cache, so the cache bypass is visible.
	// The ambiguity prober is the OTHER consumer of the in-memory per-paragraph
	// sample set lift.Lift only captures on a cache MISS: a warm cache returns just
	// the plurality paragraph (samples == nil), starving the prober → silently zero
	// ambiguity questions, a false "unambiguous". Force a fresh lift whenever
	// --ambiguity is on, exactly as --resample-rounds does (the same trap, the same
	// fix — bypass, not a fingerprint key, since samples are never persisted to the
	// cache entry). Announce the override once when the operator did not already
	// pass --no-cache, so the bypass is visible.
	ambiguityOn := *ambiguityFlag == "on"
	// Completeness reads the LIFTED DOC only (no per-paragraph samples), so unlike
	// --ambiguity it does NOT force a fresh lift / cache bypass: it never joins the
	// effectiveNoCache disjunction. A warm cache serves the prober fine.
	completenessOn := *completenessFlag == "on"
	effectiveNoCache := *noCache || *resampleRounds > 0 || ambiguityOn
	if effectiveNoCache && !*noCache {
		if *resampleRounds > 0 {
			fmt.Fprintln(stderr, "nomos check: --resample-rounds>0 forces a fresh lift (bypassing the cache)")
		} else {
			fmt.Fprintln(stderr, "nomos check: --ambiguity forces a fresh lift (bypassing the cache)")
		}
	}

	llm, code := buildLLMClient(*llmBackend, *stubDir, *model, *liftTemperature, *liftInterface == "tool-call", *fewShot == "off", *liftMandateOutcome == "on", stderr)
	if llm == nil {
		return code
	}
	if code := setBaseURL(llm, *baseURL, *model, stderr); code != 0 {
		return code
	}
	if code := setTimeLimits(llm, *timeout, *requestTimeout, stderr); code != 0 {
		return code
	}
	if code := setConcurrency(*concurrency, stderr); code != 0 {
		return code
	}

	files, err := discoverSpecFiles(paths)
	if err != nil {
		fmt.Fprintf(stderr, "nomos check: discover: %v\n", err)
		return exitError
	}
	if len(files) == 0 {
		fmt.Fprintln(stderr, "nomos check: no .md or .txt files under the supplied paths")
		return exitUsage
	}
	sort.Strings(files)

	// --triage is a MODE that FORCES the interpretation prober on (so the
	// triage report's Q is populated); otherwise the prober follows --interpret.
	// When --triage is off this is exactly *interpretFlag == "on", so the plain
	// paths are unchanged.
	interpretOn := *interpretFlag == "on" || *triage

	allDefects, mergedDoc, allDrops, allQuestions, allActionIdentity, allActionIdentityPreviews, allAmbiguity, allCompleteness, allDecided, anyErr := processFiles(context.Background(), files, llm, *cacheDir, effectiveNoCache, *liftSamples, *liftAgreement, *resampleRounds, *resampleSeed, *conflationCheck == "on", *normalizeActors == "on", *normativeGate == "on", interpretOn, *actionIdentityFlag, ambiguityOn, completenessOn, *liftDump, stderr)

	// Filter out defects whose confidence tier is below the requested
	// threshold before rendering. With the default (low) this is a no-op
	// and every defect surfaces.
	//
	// EXCEPTION: triage shows EVERY detected defect with its menu — so the headline defect_count
	// equals the defects listed. We capture the UNFILTERED set for triage before
	// applying the presentation filter the plain report uses.
	allDefectsUnfiltered := append([]defect.Defect(nil), allDefects...)
	allDefects = filterByConfidence(allDefects, minTier)

	// CI gate: resolve the open escalation-contract
	// questions against the --answers file BEFORE rendering, so a "confirm"-
	// materialized contradiction flows through the SAME report + defect exit as
	// any other defect. A "distinguish" clears; "reword" and unanswered pend
	// (block under --fail-on-questions). The action-identity prober is default-on
	// but READ-ONLY: defects[],
	// paragraphs[] verdicts, and coverage are byte-identical with or without it
	// (internal/check/check.go:87-96, the 0-FP contract). So a CLEAN spec surfaces
	// 0 questions ⇒ pendingQuestions stays 0 ⇒ exit 0, unchanged. A NEAR-MISS spec
	// gains a question ⇒ exit 5 under --fail-on-questions by design. (--interpret
	// is still default-off, and --action-identity=false restores the silent path.)
	var ans answers.Answers
	if *answersFile != "" {
		var err error
		ans, err = answers.Load(*answersFile)
		if err != nil {
			// A bad path/parse is a CLI input error, not a silent pass — surface it
			// on stderr and fail like other bad-flag invocations.
			fmt.Fprintf(stderr, "nomos check: %v\n", err)
			return exitUsage
		}
	}

	pendingQuestions, confirmed, confirmedInterpret := resolveQuestions(ans, allQuestions, allActionIdentity, allAmbiguity, allCompleteness, mergedDoc)

	// A confirmed action-identity question is the human's "yes, real conflict":
	// materialize it via the ProveClash-gated affirm, then re-classify so the
	// newly proven contradictions become REAL defects flowing through the normal
	// defect exit (exit 1) and the report below. The CLI uses the default z3
	// lookup ("" = the same solver path threaded everywhere else). A non-provable
	// confirm materializes nothing (the proof, not the answer, is the authority).
	if len(confirmed) > 0 {
		materialized, err := actionidentity.MaterializeConfirmed(context.Background(), mergedDoc, confirmed, "")
		if err != nil {
			fmt.Fprintf(stderr, "nomos check: materialize confirmed questions: %v\n", err)
			return exitError
		}
		newDefects := newContradictionDefects(context.Background(), materialized, allDefectsUnfiltered, "")
		mergedDoc = materialized
		allDefects = append(allDefects, newDefects...)
		allDefectsUnfiltered = append(allDefectsUnfiltered, newDefects...)

		// Materialize-or-block: a confirm that did NOT re-prove a contradiction
		// citing BOTH of its sides was already removed from pending by the answer, but
		// must keep blocking — re-add it so an unproven author-affirmed clash cannot
		// reach exit 0. (z3-absent is caught upstream by MaterializeConfirmed's
		// propagated ErrZ3NotFound → exit 3; this closes the z3-present-but-non-
		// re-colliding hole where ProveClash returns proven=false, err=nil.)
		for _, qa := range confirmed {
			if !materializedAction(qa, newDefects) {
				pendingQuestions++
			}
		}
	}

	// A confirmed interpret question flows through the SAME materialize → re-classify
	// → defect-exit path. Apply each confirmed only-if rewrite onto one evolving
	// clone (ApplyRewrite returns a fresh deep copy each call), then collect the
	// newly-proven contradictions and append them to the defect slices exactly as the
	// action path does. The "" z3 is the default lookup; newContradictionDefects
	// diffs against allDefectsUnfiltered (which now already holds any
	// action-materialized defects), so a contradiction is never double-counted.
	if len(confirmedInterpret) > 0 {
		materialized := mergedDoc
		for _, q := range confirmedInterpret {
			materialized = interpret.ApplyRewrite(materialized, q.Rewrite)
		}
		newDefects := newContradictionDefects(context.Background(), materialized, allDefectsUnfiltered, "")
		mergedDoc = materialized
		allDefects = append(allDefects, newDefects...)
		allDefectsUnfiltered = append(allDefectsUnfiltered, newDefects...)

		// Materialize-or-block (the load-bearing soundness rule): a confirmed
		// interpret question only retires from the pending count once it has PROOF it
		// materialized (a new contradiction citing the flipped paragraph plus a
		// would-yield partner, or the paragraph alone for a self-contradictory
		// reading). Any confirm that did not materialize is re-added to pending so it
		// keeps blocking (exit 5) — never silently clears to exit 0. z3-absent reaches
		// here via newContradictionDefects' deliberate error-swallow to an Unknown
		// solve (empty contradiction set → re-pend), which is exactly the intended
		// path on this channel.
		for _, q := range confirmedInterpret {
			if !materializedInterpret(q, newDefects) {
				pendingQuestions++
			}
		}
	}

	// Build the JSON-only signals from the SAME in-memory family slice and
	// coverage inputs the stderr/exit-code paths use, so the envelope
	// reaches parity with what a human sees on stderr. The text path
	// ignores both; only --format json carries them. (allDefects now includes
	// any just-materialized confirms, so coverageLoss.High stays false when a
	// confirm produced a real defect.)
	totalParagraphs := len(mergedDoc.Paragraphs)
	distinctDropped := countDistinctDroppedParagraphs(allDrops)
	coverageLoss := coverageLossSummary(totalParagraphs, distinctDropped, len(allDefects), anyErr)

	if colorOn {
		cw := &colorWriter{w: stdout, width: terminalWidth(stdout)}
		defer func() { _ = cw.Flush() }()
		stdout = cw
	}

	// The text report lists the questions still in front of the reader. One the
	// answers file has settled as "distinguish" is closed, so it is counted in a
	// single line instead of being printed again in full. The JSON report keeps
	// every question, so a consumer can match recorded answers against it.
	textQuestions, textActionIdentity, textActionIdentityPreviews := allQuestions, allActionIdentity, allActionIdentityPreviews
	if *format == "text" && len(ans) > 0 {
		var settled int
		textQuestions, textActionIdentity, textActionIdentityPreviews, settled = dropSettledQuestions(ans, allQuestions, allActionIdentity, allActionIdentityPreviews, mergedDoc)
		if settled > 0 && !*triage {
			defer fmt.Fprintf(stdout, "%d question(s) settled by %s\n", settled, *answersFile)
		}
	}

	if *triage {
		// Triage MODE: render the document-level rollup instead of
		// the plain defect report. It is PURE AGGREGATION of paragraph verdicts + interpret
		// questions + repair menus. Every detected defect is shown with its verified
		// menu — so we render the UNFILTERED defect set, and the
		// headline defect_count equals the defects listed. z3 availability is the
		// CLI's own (runCheck passes the default `z3` lookup to every solve), so
		// solve.Available() is exactly the soundness gate / banner trigger the
		// pipeline used.
		//
		// Triage is the documented ADVISORY surface in its report BODY (it leads
		// with its own z3-absent banner), but it SHARES runCheck's exit contract:
		// there is no early return here, so the zero-checkable and undecided gates
		// below apply to triage too — a z3-absent triage exits 3 rather than
		// certifying by exit code.
		if err := emitTriage(stdout, *format, allDefectsUnfiltered, mergedDoc, jsonDiagnostics(allDrops), allQuestions, solve.Available(), allDecided); err != nil {
			fmt.Fprintf(stderr, "nomos check: emit triage: %v\n", err)
			return exitError
		}
	} else if anyErr && *format == "text" {
		// A file that could not be processed is not an undecided solver check.
		// Print what was proven in the files that were read, then say which
		// kind of failure this was; the cause is already on stderr.
		if err := report.Text(stdout, allDefects, mergedDoc); err != nil {
			fmt.Fprintf(stderr, "nomos check: emit report: %v\n", err)
			return exitError
		}
		fmt.Fprintln(stdout, "cannot verify: a file could not be processed; see the error above")
	} else if err := emitReport(stdout, *format, allDefects, mergedDoc, jsonDiagnostics(allDrops), coverageLoss, textQuestions, textActionIdentity, textActionIdentityPreviews, allAmbiguity, allCompleteness, solve.Available(), allDecided); err != nil {
		fmt.Fprintf(stderr, "nomos check: emit report: %v\n", err)
		return exitError
	}

	// Pipeline failure dominates defects: if a file failed to process,
	// the defect list is partial and CI consumers need to know.
	if anyErr {
		return exitError
	}
	// Defects (including any just-materialized confirms) dominate questions.
	if len(allDefects) > 0 {
		return exitDefects
	}
	// Open (pending) questions block the build under --fail-on-questions, ahead
	// of coverage loss in the locked precedence.
	if pendingQuestions > 0 && *failOnQuestions {
		fmt.Fprintf(stderr,
			"nomos check: %d unresolved question(s) block the build; record decisions in an --answers file (confirm|distinguish|reword) to resolve them\n",
			pendingQuestions)
		return exitQuestions
	}

	// No defects, no pipeline error, no blocking questions. Check coverage loss:
	// if more than coverageLossThreshold of distinct paragraphs contributed any
	// drop diagnostic, surface a high_coverage_loss line and exit 4 so
	// CI scripts can distinguish "clean spec" from "we couldn't see
	// most of the spec". coverageLoss.High is this exact predicate (it
	// already folded in !anyErr && no-defects above), so a JSON consumer
	// learns the same fact without reading the exit code.
	if coverageLoss.High {
		fmt.Fprintf(stderr,
			"nomos check: high coverage loss: %d of %d paragraphs contributed a drop diagnostic; results may not reflect true spec state\n",
			distinctDropped, totalParagraphs)
		return exitCoverageLoss
	}

	// THE CARDINAL SIN GUARD (zero-checkable): never exit 0 when nomos verified
	// NOTHING. If no distinct paragraph reached a checked/defective verdict
	// (checked includes clean-empty descriptive lifts, so this is CheckableCount,
	// not a constraint tally), a clean verdict is vacuous — exit 4, matching
	// `nomos converge`'s guard (converge.go: rep.InitialTriage.CheckableCount == 0).
	// The count is the SAME helper both triage surfaces use (report.CountVerdicts
	// over the SAME buildJSONParagraphs roster the envelope carries), never
	// re-derived here.
	counts := report.CountVerdicts(mergedDoc, allDefects, jsonDiagnostics(allDrops))
	if counts.DistinctChecked+counts.DistinctDefective == 0 && totalParagraphs > 0 {
		fmt.Fprintf(stderr,
			"nomos check: nothing checkable: 0 of %d paragraphs were checkable; a clean verdict would be vacuous\n",
			totalParagraphs)
		return exitCoverageLoss
	}

	// UNDECIDED GUARD: a would-be exit 0 is only a verified clean if z3 was
	// present AND every solver check decided. A contradictory spec on a z3-less
	// host must never exit 0. The CLI has no custom-binary path (every solve in
	// runCheck uses the default "" lookup), so solve.Available() is exactly the
	// availability the pipeline used (the z3PresentFor(opts.SolveBinary) twin on
	// the serve/mcp surfaces).
	if !solve.Available() || !allDecided {
		fmt.Fprintln(stderr,
			"nomos check: cannot verify: z3 absent or solver checks undecided; a clean verdict would be unverified")
		return exitError
	}
	return exitOK
}

// dropSettledQuestions removes the interpret and action-identity questions the
// answers file settled as "distinguish", for the text report. It returns the
// remaining questions (previews kept in step with their questions) and how many
// were removed. Ids are computed by the report renderers, the same way
// resolveQuestions does.
func dropSettledQuestions(ans answers.Answers, interpretQs []interpret.Question, actionQs []actionidentity.Question, previews [][]report.LabeledChange, doc dsl.Document) ([]interpret.Question, []actionidentity.Question, [][]report.LabeledChange, int) {
	settled := 0
	var keptInterpret []interpret.Question
	for i, rq := range report.RenderJSONQuestions(interpretQs, doc) {
		if ans.Decision(rq.ID) == "distinguish" {
			settled++
			continue
		}
		keptInterpret = append(keptInterpret, interpretQs[i])
	}
	var keptAction []actionidentity.Question
	var keptPreviews [][]report.LabeledChange
	for i, rq := range report.RenderActionIdentityQuestions(actionQs, doc, nil) {
		if ans.Decision(rq.ID) == "distinguish" {
			settled++
			continue
		}
		keptAction = append(keptAction, actionQs[i])
		if i < len(previews) {
			keptPreviews = append(keptPreviews, previews[i])
		}
	}
	return keptInterpret, keptAction, keptPreviews, settled
}

// resolveQuestions runs the answers file over every open question across all
// THREE channels — action_identity (--action-identity), interpret only-if
// (--interpret), and ambiguity (--ambiguity) — keyed by the SAME stable q_<hash>
// id the report emits. It reuses the report renderers (RenderActionIdentityQuestions
// / RenderJSONQuestions / RenderAmbiguityQuestions) so the id a decision matches
// against is computed exactly one way (stableQuestionID), never reinvented here.
//
// It returns the count of PENDING questions (reword or unanswered — these block
// under --fail-on-questions) and the CONFIRMED questions on the TWO materializing
// channels (to be materialized into real defects by the caller): action-identity
// confirms and interpret confirms. A "distinguish" decision clears a question
// (neither pending nor confirmed). A "confirm" on those two channels is threaded
// out here but is NOT retired from the pending count by the answer alone: the
// caller materializes it and, per the materialize-or-block rule, re-adds any
// confirm that did not re-prove a contradiction back to the pending count (so an
// author-affirmed conflict that cannot be proven keeps blocking, never silently
// clears to exit 0).
//
// The ambiguity channel is the load-bearing DIVERGENCE: it never materializes anything. confirm (pick-a-reading) means
// "yes it's ambiguous and I am telling you which reading is intended" — there is
// nothing to prove (a chosen reading is one consistent structure, not a
// contradiction), so confirm CLEARS, advisory-only, contributing to NO confirmed
// slice and NEVER to defects[]. distinguish ("unambiguous") also clears.
// reword/unanswered block (pending++). So ambiguity contributes ONLY to pending,
// keeping the materialization blocks at the caller untouched.
func resolveQuestions(ans answers.Answers, interpretQs []interpret.Question, actionQs []actionidentity.Question, ambiguityQs []ambiguity.Question, completenessQs []completeness.Question, doc dsl.Document) (pending int, confirmed []actionidentity.Question, confirmedInterpret []interpret.Question) {
	// Action-identity channel: the rendered slice is in lockstep with actionQs
	// (RenderActionIdentityQuestions iterates qs in order), so index i of the
	// rendered ids maps back to actionQs[i] for materialization.
	renderedAction := report.RenderActionIdentityQuestions(actionQs, doc, nil)
	for i, rq := range renderedAction {
		switch ans.Decision(rq.ID) {
		case "distinguish":
			// distinct acts: cleared, no block.
		case "confirm":
			confirmed = append(confirmed, actionQs[i])
		default:
			// "reword" or unanswered ("") → pending (blocks under the gate).
			pending++
		}
	}

	// Interpret channel: same gate, and now the same confirm→materialize path. The
	// rendered slice is in lockstep with interpretQs (RenderJSONQuestions iterates
	// in order), so index i of the rendered ids maps back to interpretQs[i] for
	// materialization. "distinguish" clears (the author asserts the readings are
	// distinct — no conflict). "confirm" threads the question out to the caller's
	// materialize step; it is NOT retired from pending here — the caller re-adds it
	// to the pending count if it fails to re-prove a contradiction (materialize-or-block), so an author-affirmed conflict that cannot materialize
	// keeps blocking rather than silently clearing to exit 0. "reword"/unanswered
	// pend as before.
	renderedInterpret := report.RenderJSONQuestions(interpretQs, doc)
	for i, rq := range renderedInterpret {
		switch ans.Decision(rq.ID) {
		case "distinguish":
			// distinct readings: cleared, no block.
		case "confirm":
			confirmedInterpret = append(confirmedInterpret, interpretQs[i])
		default:
			// "reword" or unanswered ("") → pending (blocks under the gate).
			pending++
		}
	}

	// Ambiguity channel: the rendered slice is in lockstep with ambiguityQs
	// (RenderAmbiguityQuestions iterates qs in order). Both "confirm"
	// (pick-a-reading — advisory, materializes NOTHING) and "distinguish"
	// (unambiguous) CLEAR; neither feeds a confirmed slice, so the caller's
	// materialization blocks never see ambiguity. "reword"/unanswered pend.
	renderedAmbiguity := report.RenderAmbiguityQuestions(ambiguityQs, doc)
	for _, rq := range renderedAmbiguity {
		switch ans.Decision(rq.ID) {
		case "confirm", "distinguish":
			// confirm: author picked a reading (advisory, clears, no defect).
			// distinguish: author asserts the prose is unambiguous (clears).
		default:
			// "reword" or unanswered ("") → pending (blocks under the gate).
			pending++
		}
	}

	// Completeness channel: the rendered slice is in lockstep with completenessQs
	// (RenderCompletenessQuestions iterates qs in order). The LOAD-BEARING
	// DIVERGENCE: confirm NEVER materializes anything — an uncovered
	// value is a MISSING rule, not a clash z3 can prove — so both "confirm"
	// (author affirms the gap, advisory) and "distinguish" (X is exhaustive as
	// covered) CLEAR; neither feeds a confirmed slice, so the caller's
	// materialization blocks never see completeness. "reword"/unanswered pend
	// (blocking under --fail-on-questions).
	renderedCompleteness := report.RenderCompletenessQuestions(completenessQs, doc)
	for _, rq := range renderedCompleteness {
		switch ans.Decision(rq.ID) {
		case "confirm", "distinguish":
			// confirm: author affirms the gap (advisory, clears, materializes NOTHING).
			// distinguish: author asserts X is exhaustive as covered (clears).
		default:
			// "reword" or unanswered ("") → pending (blocks under the gate).
			pending++
		}
	}
	return pending, confirmed, confirmedInterpret
}

// newContradictionDefects re-classifies the post-materialization document and
// returns only the contradiction defects that are NEW relative to prior — the
// ones the confirmed affirms introduced. It reuses the production
// lower→solve→defect.Classify chain (the same path recheckDocument runs) and
// diffs by report.DefectID, the stable identity, so an already-detected
// contradiction is not double-counted. z3 is the solver path ("" = the default
// `z3` lookup), matching the rest of the CLI.
func newContradictionDefects(ctx context.Context, doc dsl.Document, prior []defect.Defect, z3 string) []defect.Defect {
	script := lower.Lower(doc.Paragraphs)
	result, err := solve.Check(ctx, script, solve.Options{Binary: z3})
	if err != nil {
		// z3 absent / under-decided: classify on an Unknown solve (gaps only). A
		// confirm cannot materialize a contradiction without a deciding solver —
		// MaterializeConfirmed already required ProveClash to pass, so this branch
		// only adds gap-like findings the diff below filters out (KindContradiction).
		result = solve.Result{Status: solve.StatusUnknown}
	}
	reclassified := defect.Classify(doc, result, script)

	seen := make(map[string]bool, len(prior))
	for _, d := range prior {
		seen[report.DefectID(d)] = true
	}
	var out []defect.Defect
	for _, d := range reclassified {
		if d.Kind != defect.KindContradiction {
			continue
		}
		if seen[report.DefectID(d)] {
			continue
		}
		out = append(out, d)
	}
	return out
}

// materializedInterpret reports whether a confirmed interpret question was turned
// into a real, newly-proven contradiction (the attribution predicate). It is the
// load-bearing test that distinguishes "the affirmed only-if reading actually
// re-collided" from "the answer was confirm but nothing proved" — only the former
// may retire the question from the pending count. newDefects is the just-collected
// NEW contradiction set (not the whole defect set), so a contradiction that already
// existed under the plain reading cannot satisfy this by coincidence. q is
// materialized iff some new contradiction cites the flipped paragraph PLUS at least
// one declared would-yield partner (or, for a self-contradictory only-if reading
// with no partners, simply cites the flipped paragraph).
func materializedInterpret(q interpret.Question, newDefects []defect.Defect) bool {
	for _, d := range newDefects {
		if d.Kind != defect.KindContradiction {
			continue
		}
		if !containsHash(d.ParagraphHashes, q.ParagraphHash) {
			continue
		}
		if len(q.WouldYieldHashes) == 0 {
			return true
		}
		for _, h := range q.WouldYieldHashes {
			if containsHash(d.ParagraphHashes, h) {
				return true
			}
		}
	}
	return false
}

// materializedAction reports whether a confirmed action-identity question was turned
// into a real, newly-proven contradiction (the attribution predicate). A near-miss is
// inherently a two-side clash, so q is materialized iff some new contradiction cites
// BOTH of its sides' paragraph hashes — there is no self-contradiction arm here.
func materializedAction(q actionidentity.Question, newDefects []defect.Defect) bool {
	for _, d := range newDefects {
		if d.Kind != defect.KindContradiction {
			continue
		}
		if containsHash(d.ParagraphHashes, q.Sides[0].ParagraphHash) &&
			containsHash(d.ParagraphHashes, q.Sides[1].ParagraphHash) {
			return true
		}
	}
	return false
}

// containsHash reports whether hash is in hashes.
func containsHash(hashes []string, hash string) bool {
	for _, h := range hashes {
		if h == hash {
			return true
		}
	}
	return false
}

// confidenceRank orders the tiers low < medium < high so a defect can be
// compared against a threshold. An empty/unrecognised tier is treated as
// "low": defensively, an unset Confidence (which Classify should never
// produce now that it always scores) is surfaced under the default
// threshold rather than crashing or being silently dropped. It is only
// suppressed by an explicit medium/high threshold.
func confidenceRank(t defect.Tier) int {
	switch t {
	case defect.TierHigh:
		return 3
	case defect.TierMedium:
		return 2
	case defect.TierLow:
		return 1
	default:
		// Empty/unknown tier: treat as the lowest real tier (low) so the
		// default --min-confidence=low still shows it.
		return 1
	}
}

// parseMinConfidence maps the --min-confidence flag value to its tier and
// reports whether it was a recognised value. The default "low" admits
// every defect (show all).
func parseMinConfidence(s string) (defect.Tier, bool) {
	switch s {
	case "high":
		return defect.TierHigh, true
	case "medium":
		return defect.TierMedium, true
	case "low":
		return defect.TierLow, true
	default:
		return "", false
	}
}

// filterByConfidence drops defects whose confidence tier ranks below the
// threshold. A defect at or above the threshold is retained. With a "low"
// threshold (the default) every defect is kept — including any with an
// empty/unset Confidence, which ranks below "low" and so would be dropped
// by a higher threshold but is surfaced by the default.
func filterByConfidence(defects []defect.Defect, min defect.Tier) []defect.Defect {
	threshold := confidenceRank(min)
	kept := defects[:0]
	for _, d := range defects {
		if confidenceRank(d.Confidence) >= threshold {
			kept = append(kept, d)
		}
	}
	return kept
}

// countDistinctDroppedParagraphs returns the count of unique
// ParagraphHash values across the GENUINE-DROP diagnostics. A paragraph
// that fired multiple diagnostics counts once. Advisory entries
// (lift_incomplete) are skipped: the paragraph was lifted, not dropped, so
// it must not count toward coverage loss or the exit-4 gate — preserving
// exit codes against pre-parity behaviour.
func countDistinctDroppedParagraphs(drops []dropDiagnostic) int {
	seen := make(map[string]bool, len(drops))
	for _, d := range drops {
		if d.Advisory || d.ParagraphHash == "" {
			continue
		}
		seen[d.ParagraphHash] = true
	}
	return len(seen)
}

// jsonDiagnostics converts the unified in-memory diagnostic-family slice
// into the report envelope's diagnostics[]. It is a 1:1 field projection —
// every family entry (drops AND advisory lift_incomplete) maps to exactly
// one JSONDiagnostic, so the JSON channel mirrors the stderr lines emitted
// from the SAME slice (the stderr/JSON parity invariant). The order is the
// slice's collection order, matching the stderr emission order.
func jsonDiagnostics(drops []dropDiagnostic) []report.JSONDiagnostic {
	out := make([]report.JSONDiagnostic, 0, len(drops))
	for _, d := range drops {
		out = append(out, report.JSONDiagnostic{
			Reason:        d.Reason,
			SourceFile:    d.SourceFile,
			StartLine:     d.StartLine,
			EndLine:       d.EndLine,
			Detail:        d.Detail,
			ParagraphHash: d.ParagraphHash,
			Advisory:      d.Advisory,
		})
	}
	return out
}

// coverageLossSummary builds the envelope's coverage-loss summary from the
// same inputs the exit-4 gate uses. High is the EXACT exit-4 predicate: a
// JSON consumer reading High==true learns precisely what an exit code 4
// would tell a shell — the run produced no defects, no pipeline error, and
// more than the threshold fraction of distinct paragraphs were dropped. It
// folds in anyErr and the (already confidence-filtered) defect count so
// High cannot be true on a run that exits 1 or 3 instead.
func coverageLossSummary(totalParagraphs, distinctDropped, defectCount int, anyErr bool) report.JSONCoverageLoss {
	high := !anyErr && defectCount == 0 && totalParagraphs > 0 &&
		float64(distinctDropped)/float64(totalParagraphs) > coverageLossThreshold
	return report.JSONCoverageLoss{
		TotalParagraphs: totalParagraphs,
		DistinctDropped: distinctDropped,
		Threshold:       coverageLossThreshold,
		High:            high,
	}
}

// buildLLMClient instantiates the LLMClient implied by --llm-backend.
// Returns (nil, exitCode) when the backend cannot be constructed — the
// caller forwards that exit code. Returns (client, 0) on success.
//
// The model arg is backend-specific: ignored by stub, optional override
// of the backend's default Model field for anthropic and fireworks.
//
// forceToolCall, noFewShot, and mandateOutcome map the --lift-interface,
// --few-shot, and --lift-mandate-outcome flags onto the lift clients.
// forceToolCall is fireworks-specific (it selects the forced tool-call
// structured-output path over the default response_format); the anthropic backend
// uses its own tool-use and ignores it. noFewShot omits the worked few-shot
// example and mandateOutcome appends the single-valued-outcome clause to the
// lift prompt; both apply to both API-backed backends.
func buildLLMClient(backend, stubDir, model string, temperature float64, forceToolCall, noFewShot, mandateOutcome bool, stderr io.Writer) (lift.LLMClient, int) {
	switch backend {
	case "stub":
		return &lift.StubClient{StubDir: stubDir}, 0
	case "client":
		// BYOM: the agent driving the session is the lifter. No model, no key,
		// no fixture dir — lifts arrive per session via submit_lifts and ride the
		// request context (lift.WithClientLifts). See cmd/nomos/sessions_client.go.
		return &lift.ClientClient{}, 0
	case "anthropic":
		if os.Getenv("ANTHROPIC_API_KEY") == "" {
			fmt.Fprintln(stderr, "nomos check: --llm-backend=anthropic requires ANTHROPIC_API_KEY in the environment")
			return nil, exitUsage
		}
		// --lift-interface has no effect here: anthropic uses its own tool-use.
		c := &lift.AnthropicClient{NoFewShot: noFewShot, MandateOutcome: mandateOutcome}
		if model != "" {
			c.Model = model
		}
		return c, 0
	case "fireworks":
		if os.Getenv("FIREWORKS_API_KEY") == "" {
			fmt.Fprintln(stderr, "nomos check: --llm-backend=fireworks requires FIREWORKS_API_KEY in the environment")
			return nil, exitUsage
		}
		c := &lift.FireworksClient{Temperature: temperature, ForceToolCall: forceToolCall, NoFewShot: noFewShot, MandateOutcome: mandateOutcome}
		if model != "" {
			c.Model = model
		}
		return c, 0
	default:
		fmt.Fprintf(stderr, "unknown --llm-backend %q; want stub, client, anthropic, or fireworks\n", backend)
		return nil, exitUsage
	}
}

// setTimeLimits applies --timeout and --request-timeout. --timeout becomes the
// ceiling on one whole check (check.SetDefaultTimeout); --request-timeout
// becomes the ceiling on one request to a hosted model. Zero keeps the built-in
// default of either, so no value leaves a run unbounded; a negative value is a
// usage error. The stub and client backends make no requests, so
// --request-timeout has nothing to bound there.
func setTimeLimits(llm lift.LLMClient, timeout, requestTimeout time.Duration, stderr io.Writer) int {
	if timeout < 0 || requestTimeout < 0 {
		fmt.Fprintln(stderr, "--timeout and --request-timeout take a positive duration such as 15m or 90s; 0 keeps the default")
		return exitUsage
	}
	check.SetDefaultTimeout(timeout)
	if requestTimeout > 0 {
		switch c := llm.(type) {
		case *lift.FireworksClient:
			c.HTTPClient = &http.Client{Timeout: requestTimeout}
		case *lift.AnthropicClient:
			c.HTTPClient = &http.Client{Timeout: requestTimeout}
		}
	}
	return 0
}

// setConcurrency applies --concurrency: the most model requests one check
// keeps in flight. Zero keeps the built-in default; one reads the spec one
// request at a time. The report is the same at any value.
func setConcurrency(n int, stderr io.Writer) int {
	if n < 0 {
		fmt.Fprintln(stderr, "--concurrency takes a number of requests, 1 or more; 0 keeps the default")
		return exitUsage
	}
	lift.SetDefaultConcurrency(n)
	return 0
}

// setBaseURL points an OpenAI-compatible backend at the endpoint named by
// --base-url. An empty value leaves the backend's own endpoint in place. The
// flag is refused on a backend that would not use it, and it needs --model,
// because the default model id belongs to Fireworks and means nothing to
// another provider.
func setBaseURL(llm lift.LLMClient, baseURL, model string, stderr io.Writer) int {
	if baseURL == "" {
		return 0
	}
	c, ok := llm.(*lift.FireworksClient)
	if !ok {
		fmt.Fprintln(stderr, "--base-url applies only to --llm-backend=fireworks, which speaks the OpenAI-compatible chat-completions API")
		return exitUsage
	}
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		fmt.Fprintln(stderr, "--base-url is not an http or https URL with a host, such as https://host/v1")
		return exitUsage
	}
	// The value is kept in the cache key and in lift dumps, and the key travels
	// in a header, so a URL that carries credentials or anything after the path
	// is refused rather than stored or silently dropped.
	if u.User != nil {
		fmt.Fprintln(stderr, "--base-url must not carry credentials; the API key is read from FIREWORKS_API_KEY")
		return exitUsage
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.HasSuffix(baseURL, "#") {
		fmt.Fprintln(stderr, "--base-url must be the API root alone, with no query string or fragment")
		return exitUsage
	}
	if strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/chat/completions") {
		fmt.Fprintln(stderr, "--base-url must be the API root, such as https://host/v1; /chat/completions is appended to it")
		return exitUsage
	}
	if model == "" {
		fmt.Fprintln(stderr, "--base-url needs --model: name a model the endpoint serves")
		return exitUsage
	}
	c.BaseURL = strings.TrimRight(baseURL, "/")
	return 0
}

// dropDiagnostic carries the fields cmd/nomos needs from any lift or
// canon diagnostic. It is the UNIFIED per-paragraph diagnostic-family
// carrier: a single in-memory slice of these feeds BOTH the stderr lines
// and the JSON envelope's diagnostics[], so the two channels cannot
// diverge (the stderr/JSON parity invariant). We collect these across the
// run so the coverage-loss check can count distinct dropped paragraphs.
//
// Advisory distinguishes the genuine drops (needs_classification,
// confidence_gate_*, llm_error — paragraph was DROPPED, advisory=false)
// from lift_incomplete (the paragraph WAS lifted, just possibly
// under-lifted — advisory=true). Only the genuine drops feed coverage-loss
// accounting; an advisory entry must NOT count toward DistinctDropped or
// the exit-4 gate (see countDistinctDroppedParagraphs).
type dropDiagnostic struct {
	ParagraphHash string
	StartLine     int
	EndLine       int
	Reason        string
	Detail        string
	SourceFile    string
	Advisory      bool
}

// processFiles runs the per-file pipeline and aggregates results into a
// single defect list, a single merged Document, and the list of drop
// diagnostics across files. anyErr signals that at least one file ran
// into a pipeline-level error (not a defect — a real failure).
//
// Per-paragraph SourceFile (set by the lift package from parse.Chunk)
// is what reports cite. The merged Document's SourceFile is left empty
// and acts only as a soft fallback when a paragraph somehow lacks its
// own attribution. No hash-prefix gymnastics, no "(multiple)" sentinel.
func processFiles(ctx context.Context, files []string, llm lift.LLMClient, cacheDir string, noCache bool, sampleCount int, agreementMode string, resampleRounds int, resampleSeed int64, conflationCheck bool, normalizeActors bool, normativeGate bool, interpretProbe bool, actionIdentityProbe bool, ambiguityProbe bool, completenessProbe bool, dumpDir string, stderr io.Writer) ([]defect.Defect, dsl.Document, []dropDiagnostic, []interpret.Question, []actionidentity.Question, [][]report.LabeledChange, []ambiguity.Question, []completeness.Question, bool, bool) {
	var allDefects []defect.Defect
	var allDrops []dropDiagnostic
	var allQuestions []interpret.Question
	var allActionIdentity []actionidentity.Question
	var allActionIdentityPreviews [][]report.LabeledChange
	var allAmbiguity []ambiguity.Question
	var allCompleteness []completeness.Question
	merged := dsl.Document{SchemaVersion: dsl.SchemaVersion}
	anyErr := false
	// allDecided is the merged-run counterpart of check.Result.AllDecided: the
	// AND across the per-file results (a multi-file run is only fully decided
	// when EVERY file's solve was), exactly mirroring how defects/drops merge by
	// concatenation. A file that errored out never produced a decided solve, so
	// it forces false alongside anyErr.
	allDecided := true

	for _, path := range files {
		defects, doc, drops, questions, actionIdentity, previews, ambiguityQs, completenessQs, fileDecided, err := processFile(ctx, path, llm, cacheDir, noCache, sampleCount, agreementMode, resampleRounds, resampleSeed, conflationCheck, normalizeActors, normativeGate, interpretProbe, actionIdentityProbe, ambiguityProbe, completenessProbe, dumpDir, stderr)
		if err != nil {
			fmt.Fprintf(stderr, "nomos check: %s: %v\n", path, err)
			anyErr = true
			allDecided = false
			continue
		}
		allDecided = allDecided && fileDecided
		merged.Paragraphs = append(merged.Paragraphs, doc.Paragraphs...)
		allDefects = append(allDefects, defects...)
		allDrops = append(allDrops, drops...)
		// Questions are per-document; the merged envelope lists every document's
		// questions, exactly as it concatenates each document's defects. The prober
		// is read-only, so this never affects defects/paragraphs accounting.
		allQuestions = append(allQuestions, questions...)
		// Action-identity near-misses ride the SAME merge as the interpret questions
		// (a SIBLING read-only channel), concatenated per document.
		allActionIdentity = append(allActionIdentity, actionIdentity...)
		// The per-question confirm previews concatenate in lockstep with
		// allActionIdentity, so the i-th preview slice still lines up with the i-th
		// merged near-miss the report layer renders.
		allActionIdentityPreviews = append(allActionIdentityPreviews, previews...)
		// Ambiguity questions ride the SAME merge (a SIBLING read-only channel),
		// concatenated per document. Read-only, so this never affects defects.
		allAmbiguity = append(allAmbiguity, ambiguityQs...)
		// Completeness questions ride the SAME merge (a SIBLING read-only channel),
		// concatenated per document. Read-only, so this never affects defects.
		allCompleteness = append(allCompleteness, completenessQs...)
	}
	return allDefects, merged, allDrops, allQuestions, allActionIdentity, allActionIdentityPreviews, allAmbiguity, allCompleteness, allDecided, anyErr
}

// processFile runs the pipeline on a single file and returns the
// per-file defects + lifted document + per-paragraph drop diagnostics.
//
// The pipeline body now lives in internal/check.Check (the reusable core). processFile is the CLI adapter: it
// reads the file, calls check.Check with stderr as the single ordered diagnostic
// sink (so every operational and per-paragraph line is emitted byte-identically
// in execution order), then maps the returned check.Diagnostic family back to
// cmd's dropDiagnostic carrier (which feeds both the coverage-loss accounting and
// the JSON envelope's diagnostics[]). Behaviour is byte-identical to the
// pre-extraction inlined pipeline.
func processFile(ctx context.Context, path string, llm lift.LLMClient, cacheDir string, noCache bool, sampleCount int, agreementMode string, resampleRounds int, resampleSeed int64, conflationCheck bool, normalizeActors bool, normativeGate bool, interpretProbe bool, actionIdentityProbe bool, ambiguityProbe bool, completenessProbe bool, dumpDir string, stderr io.Writer) ([]defect.Defect, dsl.Document, []dropDiagnostic, []interpret.Question, []actionidentity.Question, [][]report.LabeledChange, []ambiguity.Question, []completeness.Question, bool, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, dsl.Document{}, nil, nil, nil, nil, nil, nil, false, fmt.Errorf("read: %w", err)
	}

	res, err := check.Check(ctx, path, src, check.Options{
		CacheDir:        cacheDir,
		NoCache:         noCache,
		SampleCount:     sampleCount,
		AgreementMode:   agreementMode,
		ResampleRounds:  resampleRounds,
		ResampleSeed:    resampleSeed,
		ConflationCheck: conflationCheck,
		NormalizeActors: normalizeActors,
		NormativeGate:   normativeGate,
		Interpret:       interpretProbe,
		ActionIdentity:  actionIdentityProbe,
		Ambiguity:       ambiguityProbe,
		Completeness:    completenessProbe,
		LiftDump:        dumpDir,
	}, llm, stderr)
	// check.Check returns the partial drop family on a mid-pipeline error
	// (parse/lift/solve) just as the inlined pipeline did, so map it through
	// regardless of err.
	drops := mapDrops(res.Drops)
	if err != nil {
		return nil, res.Document, drops, nil, nil, nil, nil, nil, false, err
	}
	// Compute the would-be confirm previews here, parallel to
	// res.ActionIdentityQuestions, using the SAME solver this check used (the CLI
	// leaves SolveBinary empty → the default `z3` lookup). Empty when the prober
	// is off, so a default run is unchanged.
	previews := actionIdentityConfirmPreviews(ctx, res, "")
	// res.AllDecided rides alongside the per-file result (check.go documents it:
	// every solver check over the final document returned a definitive verdict;
	// z3 absent / under-decided → false). processFiles ANDs it across files for
	// the merged envelope's all_decided.
	return res.Defects, res.Document, drops, res.Questions, res.ActionIdentityQuestions, previews, res.AmbiguityQuestions, res.CompletenessQuestions, res.AllDecided, nil
}

// mapDrops projects the check package's per-paragraph diagnostic family onto
// cmd's dropDiagnostic carrier. It is a 1:1 field copy preserving order, so the
// coverage-loss accounting (countDistinctDroppedParagraphs) and the JSON
// envelope's diagnostics[] (jsonDiagnostics) see exactly what check emitted to
// stderr, in the same order.
func mapDrops(family []check.Diagnostic) []dropDiagnostic {
	if family == nil {
		return nil
	}
	out := make([]dropDiagnostic, 0, len(family))
	for _, d := range family {
		out = append(out, dropDiagnostic{
			ParagraphHash: d.ParagraphHash,
			StartLine:     d.StartLine,
			EndLine:       d.EndLine,
			Reason:        d.Reason,
			Detail:        d.Detail,
			SourceFile:    d.SourceFile,
			Advisory:      d.Advisory,
		})
	}
	return out
}

// discoverSpecFiles walks each input path: if it is a regular file, it
// joins the result list directly; if it is a directory, it recursively
// collects `.md` and `.txt` children. Symlinks are not followed.
func discoverSpecFiles(paths []string) ([]string, error) {
	var out []string
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, fmt.Errorf("stat %s: %w", p, err)
		}
		if !info.IsDir() {
			out = append(out, p)
			continue
		}
		err = filepath.WalkDir(p, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			ext := strings.ToLower(filepath.Ext(path))
			if ext == ".md" || ext == ".markdown" || ext == ".txt" {
				out = append(out, path)
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("walk %s: %w", p, err)
		}
	}
	return out, nil
}

// actionIdentityConfirmPreviews computes the would-be confirm previews for each
// action-identity near-miss in res, parallel to res.ActionIdentityQuestions (same
// order). For each question it runs repair.WouldBeRepairs over the two opposing
// sides (the unification the "confirm" answer would assert) and renders each
// returned Repair into a report.LabeledChange via repair.PreviewChange — the
// adjudication-time preview the report layer threads onto the question's "confirm"
// option. It
// uses the SAME solver the check used (z3 == opts.SolveBinary; "" = the default z3
// lookup), so the previews are proven against the same backend.
//
// When res.ActionIdentityQuestions is empty (the prober is off or found nothing)
// the result is nil and the envelope's questions[] is unchanged —
// the additive invariant.
func actionIdentityConfirmPreviews(ctx context.Context, res check.Result, z3 string) [][]report.LabeledChange {
	if len(res.ActionIdentityQuestions) == 0 {
		return nil
	}
	out := make([][]report.LabeledChange, 0, len(res.ActionIdentityQuestions))
	for _, q := range res.ActionIdentityQuestions {
		repairs := repair.WouldBeRepairs(ctx, res.Document,
			q.Sides[0].ParagraphHash, q.Sides[0].ConstraintID,
			q.Sides[1].ParagraphHash, q.Sides[1].ConstraintID,
			q.UnifiedAction, z3)
		var changes []report.LabeledChange
		for _, r := range repairs {
			ch := repair.PreviewChange(r, res.Document)
			changes = append(changes, report.LabeledChange{
				Label:         r.Description,
				File:          ch.File,
				StartLine:     ch.StartLine,
				EndLine:       ch.EndLine,
				ChangeKind:    ch.ChangeKind,
				Before:        ch.Before,
				After:         ch.After,
				AfterRendered: ch.AfterRendered,
			})
		}
		out = append(out, changes)
	}
	return out
}

// emitReport dispatches to the requested renderer. The diagnostics and
// coverageLoss summary are carried only by the JSON envelope (the text
// path already prints the same signals to stderr); they are accepted here
// so the JSON renderer reaches parity with what a human sees on stderr.
func emitReport(w io.Writer, format string, defects []defect.Defect, doc dsl.Document, diagnostics []report.JSONDiagnostic, coverageLoss report.JSONCoverageLoss, questions []interpret.Question, actionIdentityQuestions []actionidentity.Question, actionIdentityConfirmPreviews [][]report.LabeledChange, ambiguityQuestions []ambiguity.Question, completenessQuestions []completeness.Question, z3Present bool, allDecided bool) error {
	switch format {
	case "text":
		// Defect blocks first (detail), then the three-verdict summary line
		// (the honesty roll-up). The summary is TEXT-ONLY and never affects
		// exit-code selection — coverageLoss.High remains the sole coverage
		// gate in runCheck.
		if err := report.Text(w, defects, doc); err != nil {
			return err
		}
		// z3Present gates the consistency claim (certified-unification): a z3-absent
		// run never says "consistent as lifted" (it skipped contradiction checking).
		// allDecided gates it the same way: an under-decided solve (timeout /
		// truncation) reads "cannot verify", never "consistent" — the exit-3
		// undecided guard's text twin.
		if err := report.TextSummary(w, defects, doc, diagnostics, z3Present, allDecided); err != nil {
			return err
		}
		// Questions are a SEPARATE channel: when the prober found any, list them
		// after the defect/summary blocks so a human reading the text report sees
		// the would-be conflicts to adjudicate. Empty → no section (output is unchanged
		// when --interpret is off or found nothing).
		return report.TextQuestions(w, questions, doc)
	case "json":
		// z3Present/allDecided ride into the envelope's z3_present/all_decided —
		// JSON-only (the text path already carries z3Present into the summary
		// banner) and data-plumbing only: neither gates any exit code here.
		return report.JSON(w, defects, doc, nil, diagnostics, coverageLoss, questions, actionIdentityQuestions, actionIdentityConfirmPreviews, ambiguityQuestions, completenessQuestions, z3Present, allDecided)
	default:
		return fmt.Errorf("unknown format %q", format)
	}
}
