// Synthetic-corpus generation CLI driver. Separate file from main.go to keep
// the validator's hot path uncluttered by offline tooling, mirroring the
// fidelity.go split.
//
// `nomos corpus generate` synthesizes a corpus of spec documents with PLANTED,
// KNOWN defects (internal/corpusgen), writes the (.md, .expected.json) pairs to
// disk, then scores Nomos's OWN detection against the planted gold and prints a
// confusion-matrix report. The gold is CONSTRUCTED by the generator, never
// derived from detection (see internal/corpusgen/corpusgen.go), so a missed
// plant surfaces as a false negative and a flagged clean spec as a false
// positive — which is the whole point of the corpus.
//
// Exit codes follow main.go's constants: exitOK(0) success, exitUsage(2) on a
// missing/invalid flag or unknown subcommand, exitError(3) on an emit (disk
// write) failure. z3 absence is NOT an error: Score leaves the affected specs
// unscored and the printed report makes that visible.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/to-lose-letrec/nomos/internal/corpusgen"
)

// runCorpus dispatches the `nomos corpus <subcommand>` group. There is currently one
// subcommand (`generate`); future versions may add `inspect`, `score`, etc.
func runCorpus(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: nomos corpus <subcommand> [flags]")
		fmt.Fprintln(stderr, "subcommands:")
		fmt.Fprintln(stderr, "  generate    synthesize a planted-defect corpus, emit (.md,.expected.json) pairs, and score detection")
		fmt.Fprintln(stderr, "  matrix      score pure detection per contradiction flavor and print the per-flavor confusion matrix")
		return exitUsage
	}
	switch args[0] {
	case "generate":
		return runCorpusGenerate(args[1:], stdout, stderr)
	case "matrix":
		return runCorpusMatrix(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown corpus subcommand %q; try `nomos corpus generate` or `nomos corpus matrix`\n", args[0])
		return exitUsage
	}
}

// runCorpusGenerate implements `nomos corpus generate`. It generates count
// Specs deterministically from seed, emits them under --out-dir as the
// (.md, .expected.json) pairs the corpus consumes, then scores Nomos's
// detection against the planted gold and prints a confusion-matrix report.
func runCorpusGenerate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("corpus generate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	count := fs.Int("count", 200, "number of specs to synthesize")
	seed := fs.Int64("seed", 1, "seed for the deterministic generator (same seed+count ⇒ same corpus)")
	outDir := fs.String("out-dir", "", "directory to write the (.md, .expected.json) pairs into (required)")
	goldLiftDir := fs.String("gold-lift-dir", "", "if set, also write the GOLD LIFT (per-paragraph dsl.Paragraph keyed by hash) here, for `nomos lift-fidelity --gold-dir` to score a model's predicted lift against")
	flavors := fs.String("flavors", "", "comma-separated contradiction flavors to restrict to (default: all eligible); names as in `nomos corpus matrix` (e.g. modal,mutex,conjunctive_antecedent)")
	messy := fs.Bool("messy", false, "render surface-divergent NATURAL prose (deterministic, gold preserved by construction) instead of clean dsl.Pretty; the --gold-lift-dir is re-keyed to the messy-prose hashes")
	z3 := fs.String("z3", "", "z3 binary path passed to the scorer (empty = default `z3` lookup); absent z3 leaves specs unscored, not failed")
	format := fs.String("format", "text", "score-report format: text or json")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}

	if *outDir == "" {
		fmt.Fprintln(stderr, "nomos corpus generate: --out-dir is required")
		return exitUsage
	}
	if *count < 0 {
		fmt.Fprintf(stderr, "nomos corpus generate: invalid --count %d; must be >= 0\n", *count)
		return exitUsage
	}
	switch *format {
	case "text", "json":
		// ok
	default:
		fmt.Fprintf(stderr, "unknown --format %q; want text or json\n", *format)
		return exitUsage
	}

	// Restrict to specific contradiction flavors if asked, validating each name
	// against the scorable set so a typo is a usage error, not a silent empty
	// restriction (which Generate would read as "all flavors").
	var flavorList []string
	if strings.TrimSpace(*flavors) != "" {
		valid := make(map[string]bool, len(corpusgen.AllScorableFlavors))
		for _, f := range corpusgen.AllScorableFlavors {
			valid[f] = true
		}
		for _, f := range strings.Split(*flavors, ",") {
			f = strings.TrimSpace(f)
			if f == "" {
				continue
			}
			if !valid[f] {
				fmt.Fprintf(stderr, "nomos corpus generate: unknown flavor %q; valid: %s\n", f, strings.Join(corpusgen.AllScorableFlavors, ", "))
				return exitUsage
			}
			flavorList = append(flavorList, f)
		}
	}

	// Generate is pure and deterministic; the gold is constructed here, never
	// detected. Options{} takes corpusgen's balanced 1:1:1 defaults; an empty
	// ContradictionFlavors means all flavors are eligible.
	specs := corpusgen.Generate(*seed, *count, corpusgen.Options{ContradictionFlavors: flavorList})

	// Emit the corpus to disk. A write failure is a pipeline error (exit 3).
	// In --messy mode, EmitMessy writes the naturalized .md, the unchanged.
	// expected.json, AND (when --gold-lift-dir is set) the gold lifts re-keyed
	// to the messy-prose hashes — replacing the clean Emit + EmitGoldLifts pair.
	if *messy {
		if err := corpusgen.EmitMessy(specs, *seed, *outDir, *goldLiftDir); err != nil {
			fmt.Fprintf(stderr, "nomos corpus generate: emit messy: %v\n", err)
			return exitError
		}
	} else {
		if err := corpusgen.Emit(specs, *outDir); err != nil {
			fmt.Fprintf(stderr, "nomos corpus generate: emit: %v\n", err)
			return exitError
		}

		// Optionally emit the gold LIFT dir (per-paragraph gold dsl.Paragraph) so a
		// model's predicted lift can be scored against it with `nomos lift-fidelity`.
		if *goldLiftDir != "" {
			if err := corpusgen.EmitGoldLifts(specs, *goldLiftDir); err != nil {
				fmt.Fprintf(stderr, "nomos corpus generate: emit gold lifts: %v\n", err)
				return exitError
			}
		}
	}

	// Score Nomos's own detection against the planted gold. z3 absence is not
	// fatal: Score leaves those specs unscored and sets SkippedZ3, which the
	// report surfaces. We print an explicit note as well so the caller is not
	// misled by an all-zero or partial confusion matrix.
	report := corpusgen.Score(specs, *z3)

	switch *format {
	case "json":
		if err := emitCorpusScoreJSON(stdout, report); err != nil {
			fmt.Fprintf(stderr, "nomos corpus generate: emit json: %v\n", err)
			return exitError
		}
	default:
		fmt.Fprintf(stdout, "emitted %d spec(s) to %s\n", len(specs), *outDir)
		fmt.Fprint(stdout, report.String())
		if report.SkippedZ3 {
			fmt.Fprintln(stdout, "note: z3 unavailable — some specs were left unscored; detection scores are partial")
		}
	}
	return exitOK
}

// corpusScoreJSON is the snake_case marshal view of a corpusgen.ScoreReport,
// matching the JSON conventions used elsewhere in cmd/nomos. Per-kind precision
// and recall are included as derived convenience fields.
type corpusScoreJSON struct {
	Specs     int                       `json:"specs"`
	Unscored  int                       `json:"unscored"`
	SkippedZ3 bool                      `json:"skipped_z3"`
	Overall   corpusKindJSON            `json:"overall"`
	ByKind    map[string]corpusKindJSON `json:"by_kind"`
}

// corpusKindJSON is one kind's confusion matrix plus its derived rates.
type corpusKindJSON struct {
	TP        int     `json:"tp"`
	FP        int     `json:"fp"`
	FN        int     `json:"fn"`
	Precision float64 `json:"precision"`
	Recall    float64 `json:"recall"`
}

func toCorpusKindJSON(c corpusgen.KindCounts) corpusKindJSON {
	return corpusKindJSON{
		TP:        c.TP,
		FP:        c.FP,
		FN:        c.FN,
		Precision: c.Precision(),
		Recall:    c.Recall(),
	}
}

func emitCorpusScoreJSON(w io.Writer, r corpusgen.ScoreReport) error {
	v := corpusScoreJSON{
		Specs:     r.Specs,
		Unscored:  r.Unscored,
		SkippedZ3: r.SkippedZ3,
		Overall:   toCorpusKindJSON(r.Overall),
		ByKind:    make(map[string]corpusKindJSON, len(r.ByKind)),
	}
	for k, c := range r.ByKind {
		v.ByKind[k] = toCorpusKindJSON(c)
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// runCorpusMatrix implements `nomos corpus matrix`. It scores Nomos's PURE
// detection path (no LLM) once per contradiction flavor and prints the
// per-flavor confusion matrix, mirroring runCorpusGenerate's flag, format, and
// exit-code conventions. It is offline tooling — it never touches the validator
// hot path and reuses corpusgen.FlavorMatrix wholesale.
//
// Methodology guardrail (load-bearing):
// the matrix uses DEFAULT clean specs only; clean controls are never stacked.
// Stacking them manufactures cross-control spurious contradictions (a harness
// artifact, not a detector FP), so the honest matrix is 0 FP on clean specs.
func runCorpusMatrix(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("corpus matrix", flag.ContinueOnError)
	fs.SetOutput(stderr)
	count := fs.Int("count", 200, "per-flavor batch size (specs synthesized for each flavor)")
	seed := fs.Int64("seed", 1, "seed for the deterministic generator (seed+flavorIndex per batch; same seed+count+flavors ⇒ same report)")
	flavorsArg := fs.String("flavors", "", "comma-separated contradiction flavors to score (empty = all of corpusgen.AllScorableFlavors)")
	format := fs.String("format", "text", "report format: text or json")
	// --z3 is accepted for parity with `corpus generate`, but FlavorMatrix
	// scores via Score(specs, "") — the default `z3` lookup — so a non-default
	// path is NOT threaded through. z3 absence is surfaced (SkippedZ3), never
	// silently read as a 0/0 matrix.
	z3 := fs.String("z3", "", "accepted for parity; matrix uses the default `z3` lookup (this path is not threaded). z3 absence is surfaced, not failed")
	gate := fs.Bool("gate", false, "release gate: exit non-zero (1) unless detection is PERFECTLY sound — every flavor scored (specs>0, solver present) with 0 false positives AND 0 false negatives. For CI/release scripts to assert the soundness invariant by exit code (the report is still printed). A missing solver FAILS the gate (an unscored matrix cannot certify soundness).")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}

	if *count < 0 {
		fmt.Fprintf(stderr, "nomos corpus matrix: invalid --count %d; must be >= 0\n", *count)
		return exitUsage
	}
	switch *format {
	case "text", "json":
		// ok
	default:
		fmt.Fprintf(stderr, "unknown --format %q; want text or json\n", *format)
		return exitUsage
	}
	if *z3 != "" {
		fmt.Fprintln(stderr, "note: --z3 is accepted for parity but ignored; matrix scores with the default `z3` lookup")
	}

	flavors, err := resolveMatrixFlavors(*flavorsArg)
	if err != nil {
		fmt.Fprintf(stderr, "nomos corpus matrix: %v\n", err)
		return exitUsage
	}

	// FlavorMatrix is pure and deterministic: it runs Generate+Score per flavor
	// on a distinct deterministic stream (seed+flavorIndex), with NO LLM.
	matrix := corpusgen.FlavorMatrix(*seed, *count, flavors)

	switch *format {
	case "json":
		if err := emitCorpusMatrixJSON(stdout, matrix, flavors); err != nil {
			fmt.Fprintf(stderr, "nomos corpus matrix: emit json: %v\n", err)
			return exitError
		}
	default:
		fmt.Fprint(stdout, formatCorpusMatrixText(matrix, flavors))
	}

	if *gate {
		return corpusMatrixGate(matrix, flavors, stderr)
	}
	return exitOK
}

// corpusMatrixGate enforces the detection-soundness invariant by exit code: every
// scored flavor must have 0 false positives AND 0 false negatives, on a fully
// scored batch (specs>0) with the solver present (no SkippedZ3). Any violation —
// or a missing solver, which leaves the matrix unscored and so UNABLE to certify
// soundness — fails the gate. Returns exitOK when perfectly sound, else exitDefects
// (a soundness regression is a hard failure, distinct from a usage/IO error).
func corpusMatrixGate(matrix map[string]corpusgen.ScoreReport, flavors []string, stderr io.Writer) int {
	var problems []string
	for _, flavor := range flavors {
		r, ok := matrix[flavor]
		if !ok {
			problems = append(problems, fmt.Sprintf("%s: no score (flavor absent from matrix)", flavor))
			continue
		}
		if r.SkippedZ3 || r.Specs == 0 {
			problems = append(problems, fmt.Sprintf("%s: unscored (solver absent or 0 specs) — cannot certify soundness", flavor))
			continue
		}
		if r.Overall.FP != 0 {
			problems = append(problems, fmt.Sprintf("%s: %d false positive(s) — cry-wolf", flavor, r.Overall.FP))
		}
		if r.Overall.FN != 0 {
			problems = append(problems, fmt.Sprintf("%s: %d false negative(s) — missed defect", flavor, r.Overall.FN))
		}
	}
	if len(problems) > 0 {
		fmt.Fprintf(stderr, "nomos corpus matrix: SOUNDNESS GATE FAILED (%d issue(s)):\n", len(problems))
		for _, p := range problems {
			fmt.Fprintf(stderr, "  - %s\n", p)
		}
		return exitDefects
	}
	fmt.Fprintln(stderr, "nomos corpus matrix: soundness gate PASSED (0 FP, 0 FN across all flavors)")
	return exitOK
}

// resolveMatrixFlavors parses the --flavors comma list. An empty arg means "all
// scorable flavors" (in AllScorableFlavors' stable order). Any entry not in
// AllScorableFlavors is a usage error so a typo never silently scores nothing.
func resolveMatrixFlavors(arg string) ([]string, error) {
	if strings.TrimSpace(arg) == "" {
		// Return a copy so callers can't mutate the package-level slice.
		out := make([]string, len(corpusgen.AllScorableFlavors))
		copy(out, corpusgen.AllScorableFlavors)
		return out, nil
	}
	valid := make(map[string]bool, len(corpusgen.AllScorableFlavors))
	for _, f := range corpusgen.AllScorableFlavors {
		valid[f] = true
	}
	var flavors []string
	for _, raw := range strings.Split(arg, ",") {
		f := strings.TrimSpace(raw)
		if f == "" {
			continue
		}
		if !valid[f] {
			return nil, fmt.Errorf("unknown --flavors entry %q; valid flavors: %s", f, strings.Join(corpusgen.AllScorableFlavors, ", "))
		}
		flavors = append(flavors, f)
	}
	if len(flavors) == 0 {
		return nil, fmt.Errorf("--flavors listed no valid flavors")
	}
	return flavors, nil
}

// formatCorpusMatrixText renders the per-flavor confusion table: one row per
// flavor (contradiction TP/FP/FN + precision/recall, then gap TP/FP/FN),
// followed by an OVERALL line summing every flavor's report. If any flavor's
// batch was left unscored because z3 was unavailable, an explicit note is
// printed so an all-zero matrix is never misread as a real 0/0.
func formatCorpusMatrixText(matrix map[string]corpusgen.ScoreReport, flavors []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%-26s %6s %4s %4s %4s %9s %9s %5s %5s %5s\n",
		"flavor", "specs", "cTP", "cFP", "cFN", "precision", "recall", "gTP", "gFP", "gFN")

	var (
		overall      corpusgen.ScoreReport
		overallCon   corpusgen.KindCounts
		overallGap   corpusgen.KindCounts
		anySkippedZ3 bool
	)
	overall.ByKind = map[string]corpusgen.KindCounts{}

	for _, flavor := range flavors {
		rep := matrix[flavor]
		con := rep.ByKind[corpusgen.KindContradiction]
		gap := rep.ByKind[corpusgen.KindGap]
		writeMatrixRow(&b, flavor, rep.Specs, con, gap)

		overall.Specs += rep.Specs
		overall.Unscored += rep.Unscored
		addKind(&overallCon, con)
		addKind(&overallGap, gap)
		if rep.SkippedZ3 {
			anySkippedZ3 = true
		}
	}

	writeMatrixRow(&b, "OVERALL", overall.Specs, overallCon, overallGap)
	if anySkippedZ3 {
		fmt.Fprintln(&b, "note: z3 unavailable — scores partial; some flavor batches were left unscored (do not read this matrix as 0/0)")
	}
	return b.String()
}

func writeMatrixRow(b *strings.Builder, label string, specs int, con, gap corpusgen.KindCounts) {
	fmt.Fprintf(b, "%-26s %6d %4d %4d %4d %9.3f %9.3f %5d %5d %5d\n",
		label, specs,
		con.TP, con.FP, con.FN, con.Precision(), con.Recall(),
		gap.TP, gap.FP, gap.FN)
}

// addKind folds o into c (KindCounts.add is unexported in corpusgen).
func addKind(c *corpusgen.KindCounts, o corpusgen.KindCounts) {
	c.TP += o.TP
	c.FP += o.FP
	c.FN += o.FN
}

// corpusMatrixJSON is the snake_case marshal view of a per-flavor matrix,
// matching the JSON conventions of corpusScoreJSON. Flavors maps a flavor name
// to its scored detail; Overall sums every flavor's report.
type corpusMatrixJSON struct {
	Flavors map[string]corpusMatrixFlavorJSON `json:"flavors"`
	Overall corpusMatrixFlavorJSON            `json:"overall"`
}

// corpusMatrixFlavorJSON is one flavor's (or the overall) detail: spec count,
// the contradiction and gap confusion matrices (each with derived rates), and
// whether z3 was unavailable for that batch.
type corpusMatrixFlavorJSON struct {
	Specs         int            `json:"specs"`
	Contradiction corpusKindJSON `json:"contradiction"`
	Gap           corpusKindJSON `json:"gap"`
	SkippedZ3     bool           `json:"skipped_z3"`
}

func emitCorpusMatrixJSON(w io.Writer, matrix map[string]corpusgen.ScoreReport, flavors []string) error {
	v := corpusMatrixJSON{
		Flavors: make(map[string]corpusMatrixFlavorJSON, len(flavors)),
	}
	var (
		overallCon   corpusgen.KindCounts
		overallGap   corpusgen.KindCounts
		anySkippedZ3 bool
	)
	for _, flavor := range flavors {
		rep := matrix[flavor]
		con := rep.ByKind[corpusgen.KindContradiction]
		gap := rep.ByKind[corpusgen.KindGap]
		v.Flavors[flavor] = corpusMatrixFlavorJSON{
			Specs:         rep.Specs,
			Contradiction: toCorpusKindJSON(con),
			Gap:           toCorpusKindJSON(gap),
			SkippedZ3:     rep.SkippedZ3,
		}
		v.Overall.Specs += rep.Specs
		addKind(&overallCon, con)
		addKind(&overallGap, gap)
		if rep.SkippedZ3 {
			anySkippedZ3 = true
		}
	}
	v.Overall.Contradiction = toCorpusKindJSON(overallCon)
	v.Overall.Gap = toCorpusKindJSON(overallGap)
	v.Overall.SkippedZ3 = anySkippedZ3

	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
