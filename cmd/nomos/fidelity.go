// Lift-fidelity scoring CLI driver. Separate file from main.go to keep
// the validator's hot path uncluttered by offline evaluation tooling.
//
// `nomos lift-fidelity` answers one question: how faithfully does a *predicted*
// lift (e.g. a model's output, or a cached real run) reproduce a
// *gold* lift over the same spec? The decomposition is:
//
//  1. parse.Paragraphs(spec) — recover the spec's paragraph hashes. The spec
//     file(s) are the source of truth for *which* paragraphs are in scope; we
//     restrict both lift directories to exactly these hashes so a gold/pred dir
//     that happens to carry extra paragraphs (other specs, stale entries) does
//     not pollute the score.
//  2. fidelity.LoadDir(--gold-dir) and LoadDir(--pred-dir) — load each side's
//     lifted paragraphs keyed by hash. --pred-dir may point straight at a real
//     run's .nomos/lifts/ cache: LoadDir transparently accepts the cache-wrapped
//     on-disk shape ({"schema_version":...,"paragraph":{...}}) as well as the
//     bare dsl.Paragraph shape, so no unwrapping is needed here.
//  3. restrict both maps to the in-scope hashes, then fidelity.Score(gold, pred)
//     per spec, accumulating one Report across all specs.
//  4. render the Report as text (a readable block) or json (snake_case view).
//
// Exit codes follow main.go's constants: exitOK(0) success, exitUsage(2) on a
// missing/invalid flag or missing spec arg, exitError(3) on a load/parse
// failure.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/fidelity"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// runLiftFidelity implements `nomos lift-fidelity`. It scores one or more spec
// files' predicted lifts against their gold lifts and emits a single aggregate
// Report. See the file doc comment for the decomposition.
func runLiftFidelity(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("lift-fidelity", flag.ContinueOnError)
	fs.SetOutput(stderr)
	goldDir := fs.String("gold-dir", "", "directory of gold (reference) lift JSON, keyed by paragraph hash (required)")
	predDir := fs.String("pred-dir", "", "directory of predicted lift JSON; may be a real run's .nomos/lifts cache (cache-wrapped shape is handled) (required)")
	format := fs.String("format", "text", "output format: text or json")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}

	if *goldDir == "" {
		fmt.Fprintln(stderr, "nomos lift-fidelity: --gold-dir is required")
		return exitUsage
	}
	if *predDir == "" {
		fmt.Fprintln(stderr, "nomos lift-fidelity: --pred-dir is required")
		return exitUsage
	}
	switch *format {
	case "text", "json":
		// ok
	default:
		fmt.Fprintf(stderr, "unknown --format %q; want text or json\n", *format)
		return exitUsage
	}

	specs := fs.Args()
	if len(specs) == 0 {
		fmt.Fprintln(stderr, "nomos lift-fidelity: at least one spec .md path is required")
		return exitUsage
	}

	// Load both lift directories once; they are reused (and re-restricted) for
	// every spec.
	gold, err := fidelity.LoadDir(*goldDir)
	if err != nil {
		fmt.Fprintf(stderr, "nomos lift-fidelity: gold: %v\n", err)
		return exitError
	}
	pred, err := fidelity.LoadDir(*predDir)
	if err != nil {
		fmt.Fprintf(stderr, "nomos lift-fidelity: pred: %v\n", err)
		return exitError
	}

	var total fidelity.Report
	for _, spec := range specs {
		src, err := os.ReadFile(spec)
		if err != nil {
			fmt.Fprintf(stderr, "nomos lift-fidelity: %s: read: %v\n", spec, err)
			return exitError
		}
		chunks, err := parse.Paragraphs(spec, src)
		if err != nil {
			fmt.Fprintf(stderr, "nomos lift-fidelity: %s: parse: %v\n", spec, err)
			return exitError
		}

		hashes := make(map[string]struct{}, len(chunks))
		for _, c := range chunks {
			hashes[c.Hash] = struct{}{}
		}

		r := fidelity.Score(restrict(gold, hashes), restrict(pred, hashes))
		total = addReports(total, r)
	}

	switch *format {
	case "json":
		if err := emitFidelityJSON(stdout, total); err != nil {
			fmt.Fprintf(stderr, "nomos lift-fidelity: emit json: %v\n", err)
			return exitError
		}
	default:
		emitFidelityText(stdout, total)
	}
	return exitOK
}

// restrict returns the subset of m whose keys are in keep. The spec's paragraph
// hashes (keep) define scope, so gold/pred entries for unrelated paragraphs are
// dropped before scoring.
func restrict(m map[string]dsl.Paragraph, keep map[string]struct{}) map[string]dsl.Paragraph {
	out := make(map[string]dsl.Paragraph, len(keep))
	for h := range keep {
		if p, ok := m[h]; ok {
			out[h] = p
		}
	}
	return out
}

// addReports sums two Reports field-by-field. fidelity.Report carries no
// combine method, so we fold per-spec scores into one aggregate here. All fields
// are additive counts (the precision/recall ratios are derived from them at
// render time), so a plain sum is correct.
func addReports(a, b fidelity.Report) fidelity.Report {
	a.ExactMatches += b.ExactMatches
	a.PredTotal += b.PredTotal
	a.GoldTotal += b.GoldTotal
	a.FP += b.FP
	a.FN += b.FN
	a.Kind = addFieldCount(a.Kind, b.Kind)
	a.Actor = addFieldCount(a.Actor, b.Actor)
	a.Action = addFieldCount(a.Action, b.Action)
	a.When = addFieldCount(a.When, b.When)
	a.Timing = addFieldCount(a.Timing, b.Timing)
	a.Excludes = addFieldCount(a.Excludes, b.Excludes)
	a.ActionNearMiss += b.ActionNearMiss
	a.WhenValueNearMiss += b.WhenValueNearMiss
	return a
}

// addFieldCount is field-count addition. It reads the exported Match/Total via a
// tiny local mirror so we do not need fidelity to expose an adder; the
// schema-drift tests in internal/fidelity guard the field set.
func addFieldCount(a, b struct {
	Match int
	Total int
}) struct {
	Match int
	Total int
} {
	a.Match += b.Match
	a.Total += b.Total
	return a
}

// fidelityJSON is the snake_case marshal view of a fidelity.Report, matching the
// JSON conventions used elsewhere in cmd/nomos (manifest, report.JSON). The
// strict precision/recall ratios are included as derived convenience fields so
// machine consumers do not have to recompute them.
type fidelityJSON struct {
	StrictPrecision float64 `json:"strict_precision"`
	StrictRecall    float64 `json:"strict_recall"`
	ExactMatches    int     `json:"exact_matches"`
	PredTotal       int     `json:"pred_total"`
	GoldTotal       int     `json:"gold_total"`
	FalsePositives  int     `json:"false_positives"`
	FalseNegatives  int     `json:"false_negatives"`

	Fields struct {
		Kind     fieldRate `json:"kind"`
		Actor    fieldRate `json:"actor"`
		Action   fieldRate `json:"action"`
		When     fieldRate `json:"when"`
		Timing   fieldRate `json:"timing"`
		Excludes fieldRate `json:"excludes"`
	} `json:"field_match_rates"`

	ActionNearMiss    int `json:"action_near_miss"`
	WhenValueNearMiss int `json:"when_value_near_miss"`
}

// fieldRate is the per-field match/total tally plus its derived rate, for JSON.
type fieldRate struct {
	Match int     `json:"match"`
	Total int     `json:"total"`
	Rate  float64 `json:"rate"`
}

func toFieldRate(match, total int) fieldRate {
	return fieldRate{Match: match, Total: total, Rate: rate(match, total)}
}

// rate is match/total, or 0 when total is 0 (no aligned pairs ⇒ no rate claim).
func rate(match, total int) float64 {
	if total == 0 {
		return 0
	}
	return float64(match) / float64(total)
}

func emitFidelityJSON(w io.Writer, r fidelity.Report) error {
	var v fidelityJSON
	v.StrictPrecision = r.StrictPrecision()
	v.StrictRecall = r.StrictRecall()
	v.ExactMatches = r.ExactMatches
	v.PredTotal = r.PredTotal
	v.GoldTotal = r.GoldTotal
	v.FalsePositives = r.FP
	v.FalseNegatives = r.FN
	v.Fields.Kind = toFieldRate(r.Kind.Match, r.Kind.Total)
	v.Fields.Actor = toFieldRate(r.Actor.Match, r.Actor.Total)
	v.Fields.Action = toFieldRate(r.Action.Match, r.Action.Total)
	v.Fields.When = toFieldRate(r.When.Match, r.When.Total)
	v.Fields.Timing = toFieldRate(r.Timing.Match, r.Timing.Total)
	v.Fields.Excludes = toFieldRate(r.Excludes.Match, r.Excludes.Total)
	v.ActionNearMiss = r.ActionNearMiss
	v.WhenValueNearMiss = r.WhenValueNearMiss

	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func emitFidelityText(w io.Writer, r fidelity.Report) {
	fmt.Fprintln(w, "lift fidelity")
	fmt.Fprintln(w, "=============")
	fmt.Fprintf(w, "strict precision : %.3f  (%d exact / %d predicted)\n", r.StrictPrecision(), r.ExactMatches, r.PredTotal)
	fmt.Fprintf(w, "strict recall    : %.3f  (%d exact / %d gold)\n", r.StrictRecall(), r.ExactMatches, r.GoldTotal)
	fmt.Fprintf(w, "false positives  : %d  (predicted constraints with no gold partner)\n", r.FP)
	fmt.Fprintf(w, "false negatives  : %d  (gold constraints with no predicted partner)\n", r.FN)
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "per-field match rate (over aligned pairs):")
	emitFieldLine(w, "kind", r.Kind.Match, r.Kind.Total)
	emitFieldLine(w, "actor", r.Actor.Match, r.Actor.Total)
	emitFieldLine(w, "action", r.Action.Match, r.Action.Total)
	emitFieldLine(w, "when", r.When.Match, r.When.Total)
	emitFieldLine(w, "timing", r.Timing.Match, r.Timing.Total)
	emitFieldLine(w, "excludes", r.Excludes.Match, r.Excludes.Total)
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "free-text near-misses (exact-unequal but normalize-equal):")
	fmt.Fprintf(w, "  action     : %d\n", r.ActionNearMiss)
	fmt.Fprintf(w, "  when.value : %d\n", r.WhenValueNearMiss)
}

func emitFieldLine(w io.Writer, name string, match, total int) {
	fmt.Fprintf(w, "  %-9s: %.3f  (%d/%d)\n", name, rate(match, total), match, total)
}
