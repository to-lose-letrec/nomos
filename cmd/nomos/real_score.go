// Real-spec external-validity scoring CLI driver. Separate file from main.go to
// keep the validator's hot path uncluttered by offline evaluation tooling,
// mirroring the fidelity.go split.
//
// `nomos real-score` makes the real-spec external check (testdata/real/) a
// re-runnable, CI-able step instead of ad-hoc bash. The operator first runs
// `nomos check --format=json` over each testdata/real/<name>.md (a paid, real
// lift — see testdata/real/README.md), capturing stdout to <name>.json and
// stderr to <name>.err in an --out-dir; this subcommand then scores those
// outputs against the per-fixture <name>.expected.json gold in --gold-dir,
// per provenance arm, via internal/realscore.
//
// Exit codes follow main.go's constants:
//
//	exitOK(0)      no precision-arm false positives (a clean external check)
//	exitDefects(1) at least one precision-arm false positive (cried wolf on
//	               real out-of-distribution prose) — same convention as a
//	               `nomos check` that found a defect. Mutant-arm false
//	               negatives and expressiveness-ledger misses do NOT change the
//	               exit code: a recall miss is a lift-fidelity issue and a
//	               ledger miss is the expected DSL ceiling, neither a "nomos is
//	               wrong" signal the way a false positive is.
//	exitUsage(2)   missing/invalid flag
//	exitError(3)   a load/parse failure (missing output for a gold, bad JSON)
package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/to-lose-letrec/nomos/internal/realscore"
)

// runRealScore implements `nomos real-score`. It scores the captured
// `nomos check --format=json` outputs in --out-dir against the gold fixtures in
// --gold-dir and prints the aggregate Report. See the file doc comment.
func runRealScore(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("real-score", flag.ContinueOnError)
	fs.SetOutput(stderr)
	outDir := fs.String("out-dir", "", "directory of captured `nomos check --format=json` outputs: one <fixture>.json per gold, plus optional <fixture>.err stderr capture (required)")
	goldDir := fs.String("gold-dir", "testdata/real", "directory of <fixture>.expected.json gold fixtures")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}

	if *outDir == "" {
		fmt.Fprintln(stderr, "nomos real-score: --out-dir is required")
		return exitUsage
	}
	if *goldDir == "" {
		fmt.Fprintln(stderr, "nomos real-score: --gold-dir is required")
		return exitUsage
	}

	rep, err := realscore.Score(*outDir, *goldDir)
	if err != nil {
		fmt.Fprintf(stderr, "nomos real-score: %v\n", err)
		return exitError
	}

	fmt.Fprint(stdout, rep.String())

	// A precision-arm false positive is the one "nomos is wrong" signal in the
	// set (cried wolf on real consistent prose), so it gates the exit code the
	// same way a defect gates `nomos check`. Recall/ledger misses do not.
	if rep.FalsePositives > 0 {
		return exitDefects
	}
	return exitOK
}
