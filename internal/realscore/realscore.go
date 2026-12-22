// Package realscore is the reusable scorer for nomos's real-spec
// external-validity set (testdata/real/). It scores `nomos check --format=json`
// outputs against the per-fixture *.expected.json gold, per provenance arm,
// so the external check is re-runnable and CI-able instead of ad-hoc bash.
//
// The set has three arms over real prose nomos never authored (see
// testdata/real/README.md):
//
//   - precision   — internally-consistent real prose; gold defects are empty,
//     so every predicted defect is a candidate FALSE POSITIVE.
//   - mutant      — real base + one injected DSL-expressible conflict; measures
//     detection RECALL (predicted defect matching a gold by (kind, start-line
//     set) is a TP; an unmatched gold is an FN).
//   - expressiveness ledger (dsl_expressible == false) — a real conflict the
//     DSL cannot represent; a miss here is the expected coverage ceiling, NOT a
//     detection bug, so it is reported (caught vs missed) but not penalized.
//
// Orthogonally, each fixture's stderr is scanned for the "high coverage loss"
// EARS-fix signal and the rate is reported.
//
// The package depends only on dsl/defect/report (+ stdlib); it deliberately
// pulls in nothing from lift/solve/z3 so it stays a leaf usable from CI.
package realscore

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/to-lose-letrec/nomos/internal/report"
)

// coverageLossMarker is the substring nomos's stderr carries when a run tripped
// the EARS coverage-loss exit (cmd/nomos prints "high coverage loss: ..."). A
// fixture's <fixture>.err is scanned for it; the marker is the EARS-fix signal.
const coverageLossMarker = "high coverage loss"

// goldDefect is the on-disk gold defect: a kind plus the source spans whose
// start_line set forms the match key. It mirrors the defect shape in
// testdata/real/*.expected.json (and cmd/nomos/real_validity_test.go's
// realGold), restricted to the fields the (kind, start-line set) key needs.
type goldDefect struct {
	Kind        string `json:"kind"`
	SourceSpans []struct {
		StartLine int `json:"start_line"`
	} `json:"source_spans"`
}

// gold is the subset of a *.expected.json fixture the scorer reads. The full
// well-formedness shape (source, verification, …) lives with realGold in
// cmd/nomos/real_validity_test.go; here we only need provenance, the
// dsl_expressible ledger flag, and the gold defects.
//
// dsl_expressible is json.RawMessage because the fixtures encode it two ways: a
// bool (true/false) on the mutant arms, and the string "n/a (precision check)"
// on the precision arm. dslExpressible() decodes the bool form and reports
// whether it was a real bool at all.
//
// frontend_reachable is the reachability ledger flag, mirroring dsl_expressible:
// false marks a gold conflict the deterministic EARS front-end can never reach
// (formal LDAP DDL, a table row). Such a
// fixture is unreachable-by-frontend-BY-DESIGN, so a miss is the expected
// reachability ceiling (NOT an FN) and it is excluded from the recall
// denominator VISIBLY. It is json.RawMessage / decoded by frontendReachable()
// for the same reason dsl_expressible is: the field is optional, so we must tell
// "absent" from a real bool.
type gold struct {
	Provenance        string          `json:"provenance"`
	DSLExpressible    json.RawMessage `json:"dsl_expressible"`
	FrontendReachable json.RawMessage `json:"frontend_reachable"`
	Defects           []goldDefect    `json:"defects"`
}

// dslExpressible decodes the dsl_expressible flag. ok is false when the field
// is absent or not a JSON bool (e.g. the precision arm's "n/a" string), in
// which case the expressiveness-ledger arm does not apply.
func (g gold) dslExpressible() (val bool, ok bool) {
	if len(g.DSLExpressible) == 0 {
		return false, false
	}
	if err := json.Unmarshal(g.DSLExpressible, &val); err != nil {
		return false, false
	}
	return val, true
}

// frontendReachable decodes the frontend_reachable flag. ok is false when the
// field is absent or not a JSON bool, in which case the fixture is treated as
// reachable (the default) and the reachability-ledger arm does not apply. The
// excluded arm fires only on an explicit frontend_reachable: false. Mirrors
// dslExpressible().
func (g gold) frontendReachable() (val bool, ok bool) {
	if len(g.FrontendReachable) == 0 {
		return false, false
	}
	if err := json.Unmarshal(g.FrontendReachable, &val); err != nil {
		return false, false
	}
	return val, true
}

// The predicted side is decoded straight into report.JSONEnvelope /
// report.JSONDefect — the very types `nomos check --format=json` emits — so the
// scorer reads the producer's own shape with no parallel struct to drift. The
// match key (kind, source start-line set) is recovered from JSONDefect.Kind and
// JSONDefect.SourceSpans[].StartLine, exactly the fields cmd/nomos/ood_test.go
// keys on, so the two agree by construction.

// defectKey renders a defect as "kind@l1,l2,..." — its kind plus the sorted set
// of source start-lines. Two defects match iff their keys are equal. This is the
// SAME granularity cmd/nomos/ood_test.go keys on (mirrored here verbatim so the
// scorer and the OOD harness agree); it keeps two independent contradictions
// distinct from one merged mutex.
func defectKey(kind string, startLines []int) string {
	lines := append([]int(nil), startLines...)
	sort.Ints(lines)
	parts := make([]string, len(lines))
	for i, l := range lines {
		parts[i] = strconv.Itoa(l)
	}
	return kind + "@" + strings.Join(parts, ",")
}

func goldKey(d goldDefect) string {
	lines := make([]int, 0, len(d.SourceSpans))
	for _, s := range d.SourceSpans {
		lines = append(lines, s.StartLine)
	}
	return defectKey(d.Kind, lines)
}

func predKey(d report.JSONDefect) string {
	lines := make([]int, 0, len(d.SourceSpans))
	for _, s := range d.SourceSpans {
		lines = append(lines, s.StartLine)
	}
	return defectKey(d.Kind, lines)
}

// keyCounts tallies defect keys into a multiset so duplicate (kind, line-set)
// defects are compared by count, not silently collapsed. Mirrors the helper of
// the same name in cmd/nomos/ood_test.go.
func keyCounts(keys []string) map[string]int {
	m := make(map[string]int, len(keys))
	for _, k := range keys {
		m[k]++
	}
	return m
}

// FixtureFP names a precision-arm fixture and the spurious defects it produced.
type FixtureFP struct {
	Fixture string
	Keys    []string // (kind, start-line set) keys of the false positives
}

// LedgerEntry records, for one dsl_expressible==false fixture, whether nomos
// caught (surprising) or missed (expected) the gold conflict. A miss is NOT an
// FN — it is the expressiveness ceiling.
type LedgerEntry struct {
	Fixture string
	Caught  bool
}

// ReachLedgerEntry records, for one frontend_reachable==false fixture, whether
// nomos caught (surprising) or missed (expected) the gold conflict. The fixture
// is unreachable-by-frontend-by-design, so a miss is the expected reachability
// ceiling — NOT an FN — and the fixture is excluded from the recall denominator.
// Mirrors LedgerEntry.
type ReachLedgerEntry struct {
	Fixture string
	Caught  bool
}

// SynthLedgerEntry records a synthetic-provenance fixture — a probe
// fixture hand-authored for a probe experiment, NOT drawn from real prose. It
// is excluded from BOTH the natural/recall numerator AND denominator so the
// headline real-spec recall is computed over real prose only and is unperturbed
// by the probe set's existence. Reported on its own ledger line for visibility;
// neither a catch nor a miss is scored. Mirrors ReachLedgerEntry, but carries no
// Caught flag: a synthetic fixture's detection outcome is measured by its own
// probe harness (e.g. internal/lift/prompt_test.go), not by this external-set
// scorer, so recording catch/miss here would imply a recall claim the arm does
// not make.
type SynthLedgerEntry struct {
	Fixture string
}

// Report is the aggregate score across the real-spec set. All counts are plain
// sums so callers can fold per-set runs if they ever need to; the human summary
// is rendered by String(), modelled on internal/report's text rendering.
type Report struct {
	// Precision arm: every predicted defect is a false positive.
	PrecisionFixtures int
	FalsePositives    int
	FPByFixture       []FixtureFP

	// Mutant recall arm (dsl_expressible == true).
	MutantFixtures int
	MutantGold     int // total gold defects across recall-arm fixtures
	TP             int // gold matched by a prediction (kind, line-set)
	FN             int // gold with no matching prediction
	FNKeys         []string

	// Expressiveness ledger (dsl_expressible == false): caught vs missed,
	// neither penalized.
	LedgerCaught  int
	LedgerMissed  int
	LedgerEntries []LedgerEntry

	// Reachability ledger (frontend_reachable == false): unreachable-by-frontend
	// -by-design fixtures, excluded from the recall denominator. A miss is the
	// expected reachability ceiling; a catch is surprising. Neither penalized.
	ReachLedgerCaught  int
	ReachLedgerMissed  int
	ReachLedgerEntries []ReachLedgerEntry

	// Synthetic ledger (provenance == "synthetic"): probe fixtures
	// hand-authored for probe experiments, NOT real prose. Excluded from the
	// recall arm's numerator AND denominator entirely (neither TP/FN nor
	// MutantFixtures/MutantGold) so the headline recall stays a real-prose-only
	// claim, unperturbed by the probe set joining the gold-dir glob.
	SynthExcluded int
	SynthEntries  []SynthLedgerEntry

	// Coverage-loss arm: fixtures whose <fixture>.err carried the
	// "high coverage loss" marker.
	CoverageFixtures int // fixtures scored (denominator)
	CoverageLossHits int // fixtures whose .err carried the marker
	CoverageLossList []string
}

// Recall is TP / (TP + FN) over the mutant recall arm, or 0 when the arm is
// empty (no gold ⇒ no recall claim).
func (r Report) Recall() float64 {
	denom := r.TP + r.FN
	if denom == 0 {
		return 0
	}
	return float64(r.TP) / float64(denom)
}

// CoverageLossRate is the fraction of scored fixtures whose stderr carried the
// coverage-loss marker, or 0 when no fixtures were scored.
func (r Report) CoverageLossRate() float64 {
	if r.CoverageFixtures == 0 {
		return 0
	}
	return float64(r.CoverageLossHits) / float64(r.CoverageFixtures)
}

// String renders a stable, human-readable summary. The block format mirrors the
// labelled style of internal/report (and cmd/nomos's fidelity text view) so a
// human triaging the external check reads it the same way as a defect report.
func (r Report) String() string {
	var b strings.Builder
	fmt.Fprintln(&b, "real-spec external validity")
	fmt.Fprintln(&b, "===========================")

	fmt.Fprintf(&b, "precision arm    : %d false positive(s) over %d fixture(s)\n", r.FalsePositives, r.PrecisionFixtures)
	for _, fp := range r.FPByFixture {
		fmt.Fprintf(&b, "  FP %s: %s\n", fp.Fixture, strings.Join(fp.Keys, " "))
	}

	fmt.Fprintf(&b, "mutant recall    : %.3f  (%d TP / %d gold; %d FN) over %d fixture(s)\n",
		r.Recall(), r.TP, r.MutantGold, r.FN, r.MutantFixtures)
	for _, k := range r.FNKeys {
		fmt.Fprintf(&b, "  FN (missed): %s\n", k)
	}

	fmt.Fprintf(&b, "expressiveness   : %d caught (surprising) / %d missed (expected ceiling)\n",
		r.LedgerCaught, r.LedgerMissed)
	for _, e := range r.LedgerEntries {
		state := "missed (expected)"
		if e.Caught {
			state = "caught (surprising)"
		}
		fmt.Fprintf(&b, "  ledger %s: %s\n", e.Fixture, state)
	}

	fmt.Fprintf(&b, "reachability     : %d caught (surprising) / %d unreachable-by-frontend (excluded)\n",
		r.ReachLedgerCaught, r.ReachLedgerMissed)
	for _, e := range r.ReachLedgerEntries {
		state := "unreachable-by-frontend (excluded)"
		if e.Caught {
			state = "caught (surprising)"
		}
		fmt.Fprintf(&b, "  ledger %s: %s\n", e.Fixture, state)
	}

	fmt.Fprintf(&b, "synthetic        : %d excluded (probe fixtures)\n", r.SynthExcluded)
	for _, e := range r.SynthEntries {
		fmt.Fprintf(&b, "  synthetic %s: excluded (not real prose)\n", e.Fixture)
	}

	fmt.Fprintf(&b, "coverage loss    : %.3f  (%d of %d fixtures tripped %q)\n",
		r.CoverageLossRate(), r.CoverageLossHits, r.CoverageFixtures, coverageLossMarker)
	for _, f := range r.CoverageLossList {
		fmt.Fprintf(&b, "  coverage-loss: %s\n", f)
	}
	return b.String()
}

// Score scores every <fixture>.expected.json in goldDir against the matching
// <fixture>.json (the nomos JSON output) in outDir, plus the optional
// <fixture>.err (stderr) in outDir. It returns the aggregate Report.
//
// A missing <fixture>.json is an error: the gold exists, so the operator was
// expected to run nomos for it. A missing <fixture>.err is fine — it is treated
// as "no coverage-loss line".
func Score(outDir, goldDir string) (Report, error) {
	var r Report

	goldPaths, err := filepath.Glob(filepath.Join(goldDir, "*.expected.json"))
	if err != nil {
		return r, fmt.Errorf("glob gold: %w", err)
	}
	if len(goldPaths) == 0 {
		return r, fmt.Errorf("no *.expected.json fixtures found under %s", goldDir)
	}
	sort.Strings(goldPaths)

	for _, gp := range goldPaths {
		fixture := strings.TrimSuffix(filepath.Base(gp), ".expected.json")

		rawGold, err := os.ReadFile(gp)
		if err != nil {
			return r, fmt.Errorf("%s: read gold: %w", fixture, err)
		}
		var g gold
		if err := json.Unmarshal(rawGold, &g); err != nil {
			return r, fmt.Errorf("%s: gold is not valid JSON: %w", fixture, err)
		}

		outPath := filepath.Join(outDir, fixture+".json")
		rawOut, err := os.ReadFile(outPath)
		if err != nil {
			return r, fmt.Errorf("%s: read nomos output %s: %w", fixture, outPath, err)
		}
		var env report.JSONEnvelope
		if err := json.Unmarshal(rawOut, &env); err != nil {
			return r, fmt.Errorf("%s: nomos output is not valid JSON: %w", fixture, err)
		}

		predCounts := keyCounts(predKeysOf(env.Defects))
		goldCounts := keyCounts(goldKeysOf(g.Defects))

		dslExpr, dslOK := g.dslExpressible()
		reachable, reachOK := g.frontendReachable()
		switch {
		case g.Provenance == "precision":
			// Gold defects are empty by construction: every predicted defect is
			// a false positive.
			r.PrecisionFixtures++
			fpKeys := sortedMultiset(predCounts)
			if len(fpKeys) > 0 {
				r.FalsePositives += len(fpKeys)
				r.FPByFixture = append(r.FPByFixture, FixtureFP{Fixture: fixture, Keys: fpKeys})
			}

		case g.Provenance == "synthetic":
			// Synthetic ledger: a probe fixture, hand-authored for a
			// probe experiment and NOT real prose. It is excluded from the recall
			// arm's numerator AND denominator entirely — never an FN, never a TP,
			// and not counted in MutantFixtures/MutantGold — so the headline
			// real-spec recall stays a real-prose-only claim, unperturbed by the
			// probe set joining the gold-dir glob. Checked before the recall/default
			// arms (like the reachability arm) so it leaves the denominator
			// regardless of dsl_expressible. Its detection outcome is measured by
			// its own probe harness, not here, so neither catch nor miss is scored.
			r.SynthExcluded++
			r.SynthEntries = append(r.SynthEntries, SynthLedgerEntry{Fixture: fixture})

		case reachOK && !reachable:
			// Reachability ledger: the gold conflict's surface is
			// unreachable-by-frontend-by-design (formal DDL, a table row). It is excluded from the
			// recall denominator VISIBLY — never silently dropped — so a miss is
			// the expected reachability ceiling, not an FN. A fixture counts as
			// "caught (surprising)" iff at least one gold key was matched by a
			// prediction. Checked before the recall/default arms so it leaves the
			// denominator regardless of provenance or dsl_expressible.
			caught := false
			for k, n := range goldCounts {
				if predCounts[k] >= n {
					caught = true
					break
				}
			}
			if caught {
				r.ReachLedgerCaught++
			} else {
				r.ReachLedgerMissed++
			}
			r.ReachLedgerEntries = append(r.ReachLedgerEntries, ReachLedgerEntry{Fixture: fixture, Caught: caught})

		case dslOK && !dslExpr:
			// Expressiveness ledger: a miss is the expected ceiling, not an FN.
			// A fixture counts as "caught" iff at least one gold key was matched
			// by a prediction.
			caught := false
			for k, n := range goldCounts {
				if predCounts[k] >= n {
					caught = true
					break
				}
			}
			if caught {
				r.LedgerCaught++
			} else {
				r.LedgerMissed++
			}
			r.LedgerEntries = append(r.LedgerEntries, LedgerEntry{Fixture: fixture, Caught: caught})

		case g.Provenance == "mutant":
			// Recall arm (dsl_expressible true, or absent — treat as a normal
			// recall fixture). Each gold key is a TP if a prediction matches it,
			// else an FN.
			r.MutantFixtures++
			r.MutantGold += len(g.Defects)
			for k, n := range goldCounts {
				matched := predCounts[k]
				if matched > n {
					matched = n
				}
				r.TP += matched
				missing := n - matched
				r.FN += missing
				for i := 0; i < missing; i++ {
					r.FNKeys = append(r.FNKeys, k)
				}
			}

		default:
			// natural arm (or any other provenance with gold): score it as a
			// recall arm too — a gold defect either matched or it didn't.
			r.MutantFixtures++
			r.MutantGold += len(g.Defects)
			for k, n := range goldCounts {
				matched := predCounts[k]
				if matched > n {
					matched = n
				}
				r.TP += matched
				missing := n - matched
				r.FN += missing
				for i := 0; i < missing; i++ {
					r.FNKeys = append(r.FNKeys, k)
				}
			}
		}

		// Coverage-loss arm: scan the optional stderr capture. Every fixture is
		// part of the denominator; a missing .err file is "no coverage loss".
		r.CoverageFixtures++
		errPath := filepath.Join(outDir, fixture+".err")
		errBytes, readErr := os.ReadFile(errPath)
		switch {
		case readErr == nil:
			if strings.Contains(string(errBytes), coverageLossMarker) {
				r.CoverageLossHits++
				r.CoverageLossList = append(r.CoverageLossList, fixture)
			}
		case os.IsNotExist(readErr):
			// No stderr capture: treat as no coverage-loss line.
		default:
			return r, fmt.Errorf("%s: read stderr %s: %w", fixture, errPath, readErr)
		}
	}

	sort.Strings(r.FNKeys)
	sort.Strings(r.CoverageLossList)
	return r, nil
}

func goldKeysOf(ds []goldDefect) []string {
	out := make([]string, 0, len(ds))
	for _, d := range ds {
		out = append(out, goldKey(d))
	}
	return out
}

func predKeysOf(ds []report.JSONDefect) []string {
	out := make([]string, 0, len(ds))
	for _, d := range ds {
		out = append(out, predKey(d))
	}
	return out
}

// sortedMultiset flattens a key→count multiset into a sorted slice, repeating
// each key by its count so duplicate false positives are all named.
func sortedMultiset(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k, n := range m {
		for i := 0; i < n; i++ {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}
