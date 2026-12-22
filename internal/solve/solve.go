// Package solve drives a Z3 subprocess against an SMT-LIB v2 script and
// parses the result. The script is expected to terminate in `(check-sat)`
// followed by `(get-unsat-core)`; both responses are captured.
//
// Z3 is invoked once per Check call as a short-lived subprocess. The
// alternative — a long-lived REPL with push/pop — saves spawn overhead but
// complicates lifecycle (broken state, partial assertions across checks,
// crash recovery). For Nomos's check sizes the spawn overhead is below 100ms
// and the script-per-call model is what Z3 was designed for at the
// command-line surface. We can revisit if profiling shows a real cost.
//
// Z3 is not required to be on the host that builds Nomos: solve.Check
// returns ErrZ3NotFound (wrapped) when the binary cannot be resolved.
// Tests that need a live solver should skip on ErrZ3NotFound rather than
// fail.
package solve

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/to-lose-letrec/nomos/internal/lower"
)

// ErrZ3NotFound is returned (wrapped) when the z3 binary cannot be located
// on PATH. Callers — notably tests — use errors.Is to decide whether to
// skip gracefully versus fail hard.
var ErrZ3NotFound = errors.New("z3 not found on PATH")

// defaultBinary is the executable name looked up on PATH when Check is
// invoked with no explicit Binary override.
const defaultBinary = "z3"

// pairLabelPrefix is the leading marker of a multi-antecedent pair-probe
// block's label (lower.PairLabel output). parseResult routes blocks with this
// prefix into Result.PairProbes instead of the Status/CoreBlocks aggregation.
const pairLabelPrefix = lower.CheckLabelPairPrefix + "|"

// domainLabelPrefix is the leading marker of a value-domain ratio collision
// probe block (lower.DomainLabel output). parseResult routes blocks with this
// prefix into Result.DomainProbes instead of the Status/CoreBlocks aggregation.
const domainLabelPrefix = lower.CheckLabelDomainPrefix + "|"

// mandateLabelPrefix is the leading marker of a value-distinctness mandate
// collision probe sub-check block (lower.MandateLabel output). parseResult routes
// blocks with this prefix into Result.MandateProbes (folding the two sub-checks
// per pair into one MandateProbe by their shared constraint-name key) instead of
// the Status/CoreBlocks aggregation.
const mandateLabelPrefix = lower.CheckLabelMandatePrefix + "|"

// defaultTimeout bounds how long a single Check call may wait for Z3 before
// the caller's context is cancelled (assuming the caller has not already
// imposed a tighter deadline).
const defaultTimeout = 30 * time.Second

// Status enumerates the three SMT outcomes.
type Status string

const (
	StatusSat     Status = "sat"
	StatusUnsat   Status = "unsat"
	StatusUnknown Status = "unknown"
)

// Result is what Check returns.
type Result struct {
	// Status is the outcome of (check-sat).
	Status Status
	// UnsatCore, when Status is StatusUnsat, is the list of named assertions
	// Z3 returned from (get-unsat-core). Each entry matches a key in
	// lower.Script.ConstraintByName. Cores from multiple per-antecedent
	// check-sat blocks are unioned into this single list,
	// deduplicated. Prefer CoreBlocks when distinguishing independent
	// contradictions; UnsatCore flattens them.
	UnsatCore []string
	// CoreBlocks holds the per-check-block unsat cores, one entry per
	// check-sat block that reported UNSAT, in stream order. Each block is
	// an independent satisfiability question (the unconditional check, or
	// one antecedent's push/pop block), so each UNSAT block is a distinct
	// contradiction — collapsing them loses that distinction. Defect
	// classification groups contradictions by block, not by the flattened
	// UnsatCore.
	CoreBlocks []CoreBlock
	// PairProbes holds the verdict of each multi-antecedent pair-probe block
	// (label prefix lower.CheckLabelPairPrefix), in stream order. A pair
	// probe inverts the usual polarity: it tests whether two DIFFERENT
	// antecedents can hold at once, so SAT means the conflicting world is
	// REACHABLE — a genuine contradiction — while UNSAT means the antecedents
	// are mutually exclusive (no contradiction). Defect consults these
	// regardless of the overall Status, because a genuine multi-antecedent
	// contradiction may leave every ordinary block SAT (the conflict surfaces
	// only in the probe's SAT verdict, not in any unsat core).
	PairProbes []PairProbe
	// DomainProbes holds the verdict of each value-domain ratio collision probe
	// (label prefix lower.CheckLabelDomainPrefix), keyed by the pair's ceiling
	// and assignment constraint names, in first-seen order. Each probe is a
	// SINGLE check (the cleared-ratio question): Sat is its verdict. A
	// genuine ratio contradiction is !Sat (UNSAT — the assignment provably
	// violates the ceiling in the reachable range) — defect reads
	// DomainProbes to decide; solve only carries the verdict. Like PairProbes,
	// these are recorded out-of-band and never alter the overall Status (a probe
	// UNSAT is the EXPECTED genuine-contradiction outcome).
	DomainProbes []DomainProbe
	// MandateProbes holds the verdict of each value-distinctness mandate collision
	// probe (label prefix lower.CheckLabelMandatePrefix), keyed by the pair's two
	// mandate constraint names, in first-seen order. Each probe is a TWO-CHECK
	// shape: Check1Sat is the trigger reachability verdict, Check2Sat is the
	// value-clash verdict. A genuine value-distinctness contradiction is
	// Check1Sat && !Check2Sat — defect reads MandateProbes to decide; solve
	// only carries the two verdicts. Like the other probes, these are recorded
	// out-of-band and never alter the overall Status.
	MandateProbes []MandateProbe
	// Raw is the full Z3 stdout for debugging. Production code paths should
	// not need to read this; tests and diagnostics may.
	Raw string
	// VersionWarning, when non-empty, carries a single advisory line emitted
	// when the resolved z3 binary's version is below minTestedZ3 (the floor
	// Nomos's output parsing is tested against) or could not be parsed from
	// `z3 --version`. It is purely informational — Check still runs the solve
	// and returns its result; an untested z3 is warned about, not rejected
	// (failing on a client's newer/older z3 would be hostile). Callers and
	// diagnostics surface this line; detection ignores it.
	VersionWarning string
	// AllDecided reports whether the solve left NOTHING undecided: the repair
	// engine's verification foundation. It is
	// true IFF ALL of:
	//   (a) z3 exited CLEANLY — no parse error, and no run error EXCEPT z3's
	//       benign `(get-unsat-core)`-after-`sat` diagnostic (see
	//       isBenignUnsatCoreExit); a genuine crash, OOM, or killed process forces
	//       false even when a partial result is returned;
	//   (b) the number of sub-solve verdicts OBSERVED equals the number EXPECTED
	//       (lower.Script.ExpectedDecisions) — a truncated stream where an echo
	//       never arrived leaves observed < expected and so reads as NOT decided;
	//   (c) every observed verdict is DEFINITIVE sat/unsat — none unknown, none a
	//       label with a missing or (error …) verdict.
	// AllDecided is set in Check (it needs the run/parse-error and expected-count
	// inputs parseResult alone cannot see). DETECTION NEVER READS IT: the Status
	// fold, the probe Sat folding, and CoreBlocks are unchanged, and classification
	// keeps its precision-safe unknown→not-a-contradiction posture. ONLY the repair
	// verifier consults AllDecided to refuse offering a repair on an under-decided
	// or under-observed solve.
	AllDecided bool

	// observedDecisions is the number of labeled <<CHECK:...>> blocks parseResult
	// actually saw a delimiter for (regardless of whether a verdict followed).
	// allDefinitive is true iff EVERY such observed block carried a definitive
	// sat/unsat verdict (an unknown, or a label with a missing/empty/error verdict,
	// clears it). Both feed Check's AllDecided reconciliation; neither is consulted
	// by detection. Unexported: an internal hand-off from parseResult to Check.
	observedDecisions int
	allDefinitive     bool
}

// CoreBlock is the unsat core from a single check-sat block.
type CoreBlock struct {
	// Label is the <<CHECK:...>> marker (e.g. "unconditional" or an
	// antecedent label). Informational; defect grouping keys on Names.
	Label string
	// Names are the constraint-assertion names in this block's core.
	Names []string
}

// PairProbe is the verdict of one multi-antecedent pair-probe block. Sat is
// true when the two antecedents are jointly satisfiable — which, for a probe
// (whose conflicting pair was established structurally during lowering), means
// the contradiction is reachable. Label is the full pair label
// (lower.PairLabel output); defect parses it to recover the two constraint
// names to cite.
type PairProbe struct {
	Label string
	Sat   bool
}

// DomainProbe is the verdict of one value-domain ratio collision probe.
// CeilingName and AssignName are the two constraint-assertion names
// defect must cite. Sat is the probe's single check-sat verdict. A contradiction
// is !Sat: the cleared ratio, the assignment, and the reachable-range guard are
// jointly UNSAT, i.e. the assignment provably violates the ceiling.
//
// Decided reports whether the verdict was DEFINITIVE sat/unsat. An `unknown`
// verdict, or a check whose block never arrived (z3 killed mid-stream), leaves
// it false — while Sat sits at its zero value false, the same value an observed
// UNSAT produces. Downstream classification must gate the !Sat report on
// Decided, so "z3 failed to decide" can never classify as "z3 proved a
// violation".
type DomainProbe struct {
	CeilingName string
	AssignName  string
	Sat         bool
	Decided     bool
}

// MandateProbe is the folded verdict of one value-distinctness mandate collision
// probe (its two sub-check blocks, lower.MandateLabel check 1 and 2). Name1 and
// Name2 are the two mandate constraint-assertion names defect must cite.
// Check1Sat is the trigger reachability verdict (sub-check 1); Check2Sat is the
// value-clash verdict (sub-check 2). A contradiction is Check1Sat && !Check2Sat.
//
// Check1Decided/Check2Decided report whether the corresponding sub-check's
// verdict was DEFINITIVE sat/unsat. An `unknown` verdict, or a sub-check whose
// block never arrived (z3 killed mid-stream), leaves the flag false — while the
// Sat field sits at its zero value false, which for Check2 is the same value an
// observed UNSAT (the genuine-clash half of the gate) produces. Downstream
// classification must gate the Check1Sat && !Check2Sat report on both Decided
// flags, so "z3 failed to decide" can never classify as "z3 proved a
// violation".
type MandateProbe struct {
	Name1         string
	Name2         string
	Check1Sat     bool
	Check2Sat     bool
	Check1Decided bool
	Check2Decided bool
}

// Options tunes a single Check call.
type Options struct {
	// Binary, if non-empty, overrides the default `z3` lookup.
	Binary string
	// Timeout overrides defaultTimeout when non-zero. The caller's context
	// deadline still wins if it is tighter.
	Timeout time.Duration
}

// Check runs the SMT-LIB v2 script through Z3 and returns the parsed result.
// The script's source is fed to Z3 on stdin followed by `(exit)`; stdout is
// captured and parsed for the (check-sat) verdict and (get-unsat-core)
// response.
func Check(ctx context.Context, script lower.Script, opts Options) (Result, error) {
	binary := opts.Binary
	if binary == "" {
		binary = defaultBinary
	}
	path, err := exec.LookPath(binary)
	if err != nil {
		return Result{}, fmt.Errorf("solve: %w", ErrZ3NotFound)
	}

	timeout := opts.Timeout
	if timeout == 0 {
		timeout = defaultTimeout
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	// `-smt2` selects the SMT-LIB v2 input dialect; `-in` reads from stdin.
	cmd := exec.CommandContext(ctx, path, "-smt2", "-in")
	cmd.Stdin = strings.NewReader(script.Source + "\n(exit)\n")

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	runErr := cmd.Run()
	raw := stdout.String()
	result, parseErr := parseResult(raw)
	result.Raw = raw
	// Surface, but do not enforce, a z3-version advisory. Detection ignores
	// VersionWarning; it exists so callers/diagnostics can note that the
	// resolved binary is below the tested floor (or unparseable). Keyed on the
	// resolved path so the underlying `z3 --version` probe runs at most once per
	// distinct binary (see Version's cache).
	result.VersionWarning = versionWarning(path)

	// Solve-soundness reconciliation for the repair engine (additive; detection
	// never reads AllDecided). Compute it from the CLEAN-EXIT inputs BEFORE the
	// run-error swallow below: even when Check goes on to return (result, nil)
	// with a partial Status, a non-nil runErr or parseErr means z3 crashed / was
	// killed / produced malformed output and the solve must NOT be treated as
	// fully decided (clause a). Clause (b): every block lower emitted must have
	// been observed (observedDecisions == script.ExpectedDecisions) — a truncated
	// stream where an echo never arrived leaves observed < expected. Clause (c):
	// every observed verdict must be definitive sat/unsat (result.allDefinitive).
	//
	// Benign-exit carve-out (clause a): z3 exits NON-ZERO when a script calls
	// `(get-unsat-core)` after a `sat` check — which lower's unconditional and
	// per-antecedent blocks do unconditionally, so this fires on essentially every
	// real solve whose unconditional check is SAT (the common case: the
	// contradiction is conditional). z3 emits an `(error "... unsat core is not
	// available")` DIAGNOSTIC on stdout, continues the script, answers every
	// remaining check-sat, and only the exit code reflects the nit. This is NOT a
	// crash/OOM/truncation: nothing is left undecided. We recognise that specific
	// diagnostic and let the non-zero exit pass for AllDecided — but ONLY when the
	// stream is otherwise complete and definitive (clauses b+c still hold), so a
	// GENUINE crash (which truncates the stream or corrupts a verdict) is still
	// rejected by those clauses. A non-zero exit with NO such diagnostic (a real
	// kill/crash) still clears AllDecided via cleanExit.
	cleanExit := runErr == nil || isBenignUnsatCoreExit(runErr, raw)
	result.AllDecided = cleanExit &&
		parseErr == nil &&
		script.ExpectedDecisions > 0 &&
		result.observedDecisions == script.ExpectedDecisions &&
		result.allDefinitive

	if runErr != nil {
		// Z3 sometimes exits non-zero even when it produced valid output
		// (e.g. a syntax error after a successful check-sat). Surface both
		// the run error and the parse outcome rather than choosing one.
		errMsg := stderr.String()
		if errMsg == "" {
			errMsg = runErr.Error()
		}
		// If parseResult recovered a usable status, treat the run error as
		// non-fatal informational context rather than failing the call.
		if result.Status == "" {
			return result, fmt.Errorf("solve: z3 exited %v; stderr=%q", runErr, errMsg)
		}
	}
	if parseErr != nil {
		return result, fmt.Errorf("solve: parse z3 output: %w", parseErr)
	}
	return result, nil
}

// parseResult walks Z3's textual output looking for one or more check-sat
// verdicts and their corresponding unsat-core lists. The lower package
// emits `(echo "<<CHECK:label>>")` before each `(check-sat) (get-unsat-core)`
// pair, so we split the stream on those markers and aggregate per-block
// results.
//
// Aggregation rule:
//   - Overall Status is UNSAT if any block is UNSAT.
//   - Else UNKNOWN if any block is UNKNOWN.
//   - Else SAT.
//   - UnsatCore is the union of cores from all UNSAT blocks, deduped,
//     in first-seen order.
func parseResult(raw string) (Result, error) {
	var result Result
	// allDefinitive starts true and is cleared the moment any observed block is
	// non-definitive; an output with zero blocks stays true here (Check's
	// expected-vs-observed count is what catches a wholly truncated stream).
	result.allDefinitive = true
	scanner := bufio.NewScanner(strings.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	// blockStatus is the status of the block we're currently parsing.
	// It resets at each <<CHECK:...>> delimiter (or stays unset for output
	// produced before any delimiter — e.g. a single-block script that
	// the lower package's older callers built).
	var blockStatus Status
	var blockLabel string
	var blockCore []string
	seenCore := map[string]bool{}
	// mandateIndex folds the two sub-check blocks of one value-distinctness
	// mandate probe (keyed by "<name1>|<name2>") into a single
	// Result.MandateProbes entry, preserving first-seen order via the index.
	mandateIndex := map[string]int{}

	commitBlock := func() {
		// Solve-soundness accounting (repair engine only — detection ignores it).
		// Every block lower emits is preceded by a <<CHECK:...>> label, so a
		// non-empty blockLabel marks a genuine observed sub-solve (the leading
		// pre-first-delimiter segment has neither label nor status and is skipped).
		// Count it once, and clear allDefinitive unless it carried a definitive
		// sat/unsat verdict — an unknown, or a label whose verdict never arrived
		// (blockStatus == ""), is NOT decided. This runs BEFORE the probe
		// early-returns so probe blocks are counted identically to ordinary blocks;
		// it reads only the soundness fields and never touches Status/CoreBlocks.
		if blockLabel != "" {
			result.observedDecisions++
			if blockStatus != StatusSat && blockStatus != StatusUnsat {
				result.allDefinitive = false
			}
		}
		// Multi-antecedent pair-probe blocks are recorded separately and are
		// EXCLUDED from the overall Status / CoreBlocks aggregation. A probe
		// inverts the usual polarity (SAT == contradiction reachable), so
		// folding its verdict into Status would misreport a mutually-exclusive
		// pair (probe UNSAT, no contradiction) as an overall UNSAT and a
		// genuine pair (probe SAT) as just another SAT block. defect reads
		// PairProbes directly.
		if strings.HasPrefix(blockLabel, pairLabelPrefix) {
			if blockStatus != "" {
				result.PairProbes = append(result.PairProbes, PairProbe{
					Label: blockLabel,
					Sat:   blockStatus == StatusSat,
				})
			}
			blockStatus = ""
			blockLabel = ""
			blockCore = nil
			return
		}
		// Value-distinctness mandate collision probe sub-check. Fold the two
		// sub-checks of one pair into a single MandateProbe by their shared
		// <name1>|<name2> key. Like the pair probe, the verdict is recorded
		// out-of-band and never alters the overall Status (a Check2 UNSAT is the
		// EXPECTED genuine-clash outcome, not an overall contradiction).
		if strings.HasPrefix(blockLabel, mandateLabelPrefix) {
			if blockStatus != "" {
				if name1, name2, check, ok := lower.ParseMandateLabel(blockLabel); ok {
					key := name1 + "|" + name2
					idx, seen := mandateIndex[key]
					if !seen {
						idx = len(result.MandateProbes)
						mandateIndex[key] = idx
						result.MandateProbes = append(result.MandateProbes, MandateProbe{Name1: name1, Name2: name2})
					}
					sat := blockStatus == StatusSat
					// Decided only on a definitive sat/unsat: an `unknown` (or a
					// sub-check whose block never arrives) must stay indistinguishable
					// from "not decided", never launder into an observed UNSAT.
					decided := blockStatus == StatusSat || blockStatus == StatusUnsat
					if check == 1 {
						result.MandateProbes[idx].Check1Sat = sat
						result.MandateProbes[idx].Check1Decided = decided
					} else {
						result.MandateProbes[idx].Check2Sat = sat
						result.MandateProbes[idx].Check2Decided = decided
					}
				}
			}
			blockStatus = ""
			blockLabel = ""
			blockCore = nil
			return
		}
		// Value-domain ratio collision probe. A single check per pair, recorded
		// out-of-band (like the pair probe, a probe UNSAT is the EXPECTED
		// genuine-collision outcome, not an overall contradiction). defect
		// reports iff !Sat.
		if strings.HasPrefix(blockLabel, domainLabelPrefix) {
			if blockStatus != "" {
				if ceilingName, assignName, ok := lower.ParseDomainLabel(blockLabel); ok {
					result.DomainProbes = append(result.DomainProbes, DomainProbe{
						CeilingName: ceilingName,
						AssignName:  assignName,
						Sat:         blockStatus == StatusSat,
						// Decided only on a definitive sat/unsat: an `unknown` (or a
						// check whose block never arrives) must stay indistinguishable
						// from "not decided", never launder into an observed UNSAT.
						Decided: blockStatus == StatusSat || blockStatus == StatusUnsat,
					})
				}
			}
			blockStatus = ""
			blockLabel = ""
			blockCore = nil
			return
		}
		switch blockStatus {
		case StatusUnsat:
			result.Status = StatusUnsat
		case StatusUnknown:
			if result.Status != StatusUnsat {
				result.Status = StatusUnknown
			}
		case StatusSat:
			if result.Status == "" {
				result.Status = StatusSat
			}
		}
		if blockStatus == StatusUnsat && len(blockCore) > 0 {
			result.CoreBlocks = append(result.CoreBlocks, CoreBlock{Label: blockLabel, Names: blockCore})
		}
		blockStatus = ""
		blockLabel = ""
		blockCore = nil
	}

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ";") {
			continue
		}
		// New-block delimiter: <<CHECK:label>>. The echo strips quotes,
		// so we see the literal sentinel content.
		if strings.HasPrefix(line, "<<CHECK:") {
			commitBlock()
			blockLabel = strings.TrimSuffix(strings.TrimPrefix(line, "<<CHECK:"), ">>")
			continue
		}
		switch line {
		case "sat":
			blockStatus = StatusSat
			continue
		case "unsat":
			blockStatus = StatusUnsat
			continue
		case "unknown":
			blockStatus = StatusUnknown
			continue
		case "success":
			continue
		}
		// Unsat-core response shape: "(name1 name2 ...)" or "()". Only
		// merge into the result when this block reported UNSAT — a
		// core line after SAT is just the empty `()` Z3 returns when
		// produce-unsat-cores is on but the goal is satisfiable.
		if strings.HasPrefix(line, "(") && strings.HasSuffix(line, ")") {
			if blockStatus != StatusUnsat {
				continue
			}
			inner := strings.TrimSpace(line[1 : len(line)-1])
			if inner == "" {
				continue
			}
			for _, name := range strings.Fields(inner) {
				blockCore = append(blockCore, name)
				if seenCore[name] {
					continue
				}
				seenCore[name] = true
				result.UnsatCore = append(result.UnsatCore, name)
			}
			continue
		}
	}
	// Commit the final block (no trailing delimiter).
	commitBlock()

	if err := scanner.Err(); err != nil {
		return result, err
	}
	return result, nil
}

// unsatCoreUnavailableMarker is z3's stdout diagnostic when `(get-unsat-core)`
// is called after a `sat` check-sat. It is a benign protocol nit, not a failure:
// z3 continues the script and answers every remaining check. lower emits
// `(get-unsat-core)` after each unconditional / per-antecedent block, so this
// fires whenever such a block is SAT.
const unsatCoreUnavailableMarker = "unsat core is not available"

// isBenignUnsatCoreExit reports whether a non-nil run error is caused SOLELY by
// z3's `(get-unsat-core)`-after-`sat` diagnostic — recognised by the marker on
// stdout. Such an exit leaves nothing undecided (z3 answered every check), so it
// must not, on its own, clear AllDecided. A genuine crash/kill/truncation does
// not emit this marker (and is independently caught by the observed-vs-expected
// and all-definitive clauses), so the carve-out cannot launder a real failure.
func isBenignUnsatCoreExit(runErr error, raw string) bool {
	if runErr == nil {
		return false
	}
	return strings.Contains(raw, unsatCoreUnavailableMarker)
}

// Available reports whether a usable z3 binary is on PATH. Used by tests to
// decide whether to skip vs. run live-solver assertions.
func Available() bool {
	_, err := exec.LookPath(defaultBinary)
	return err == nil
}

// minTestedZ3 is the lowest z3 version Nomos's output parsing (the
// <<CHECK:...>> echo protocol, the StatusSat/Unsat verdict shapes, and the
// (get-unsat-core) handling in parseResult) is tested against. A z3 below this
// floor still runs — solve does not fail-closed on an untested version, only
// warns — but its output shape is unverified and results may vary.
const minTestedZ3 = "4.8.0"

// z3Version is a parsed, comparable major.minor.patch triple. A missing minor
// or patch component parses as zero (e.g. "4.8" -> {4, 8, 0}).
type z3Version struct {
	major, minor, patch int
}

// less reports whether v sorts strictly before other in major-then-minor-then-
// patch order.
func (v z3Version) less(other z3Version) bool {
	if v.major != other.major {
		return v.major < other.major
	}
	if v.minor != other.minor {
		return v.minor < other.minor
	}
	return v.patch < other.patch
}

// parseZ3Version extracts the version triple from a `z3 --version` line. z3
// prints e.g. "Z3 version 4.8.12 - 64 bit"; we locate the token following
// "version", split it on '.', and parse up to three integer components. It
// returns ok=false when no "Z3 version <num>" shape is present or the leading
// component is non-numeric. A trailing " - 64 bit" (or any suffix after the
// version token) is ignored. We parse by hand rather than pull a semver
// dependency: z3's scheme is a plain dotted integer triple.
func parseZ3Version(s string) (z3Version, bool) {
	fields := strings.Fields(s)
	// Find the "version" keyword and take the next field as the dotted triple.
	var token string
	for i, f := range fields {
		if strings.EqualFold(f, "version") && i+1 < len(fields) {
			token = fields[i+1]
			break
		}
	}
	if token == "" {
		return z3Version{}, false
	}
	parts := strings.Split(token, ".")
	var v z3Version
	dst := []*int{&v.major, &v.minor, &v.patch}
	for i := 0; i < len(dst) && i < len(parts); i++ {
		n, err := strconv.Atoi(parts[i])
		if err != nil {
			// The major component must be numeric for the token to be a version;
			// a non-numeric tail component just truncates parsing.
			if i == 0 {
				return z3Version{}, false
			}
			break
		}
		*dst[i] = n
	}
	return v, true
}

// versionCacheEntry is the memoized outcome of probing one binary's version.
// raw is the trimmed `Z3 version X.Y.Z` string ("" when the probe failed or the
// output was unparseable); ok mirrors the public Version bool.
type versionCacheEntry struct {
	raw string
	ok  bool
}

// versionCache memoizes detectVersion per resolved binary path so the
// `<binary> --version` subprocess runs at most once per distinct binary across
// the process lifetime, not on every Check call. sync.Map fits the
// read-mostly, write-once-per-key access pattern.
var versionCache sync.Map // map[string]versionCacheEntry

// Version returns the detected z3 version string (e.g. "4.8.12") for the given
// binary and whether detection succeeded. binary may be a bare name resolved on
// PATH or an absolute path; an empty binary resolves the default `z3`. The
// result is cached per binary, so repeated calls do not re-spawn `--version`.
func Version(binary string) (string, bool) {
	if binary == "" {
		binary = defaultBinary
	}
	if cached, found := versionCache.Load(binary); found {
		entry := cached.(versionCacheEntry)
		return entry.raw, entry.ok
	}
	raw, ok := detectVersion(binary)
	versionCache.Store(binary, versionCacheEntry{raw: raw, ok: ok})
	return raw, ok
}

// detectVersion runs `<binary> --version` and parses the version triple back
// into its canonical "major.minor.patch" string. It returns ok=false when the
// binary cannot be run or its output does not contain a parseable z3 version.
func detectVersion(binary string) (string, bool) {
	out, err := exec.Command(binary, "--version").CombinedOutput()
	if err != nil {
		return "", false
	}
	v, ok := parseZ3Version(string(out))
	if !ok {
		return "", false
	}
	return fmt.Sprintf("%d.%d.%d", v.major, v.minor, v.patch), true
}

// versionWarning returns the single advisory line to record on Result when the
// resolved binary's z3 version is below minTestedZ3 or could not be determined,
// and "" when the version is at or above the floor. It NEVER blocks the solve —
// an untested version is warned about, not rejected. The probe is cached via
// Version, so this adds no per-call subprocess cost after the first solve
// against a given binary.
func versionWarning(binary string) string {
	detected, ok := Version(binary)
	if !ok {
		return fmt.Sprintf("warning: could not determine z3 version; minimum tested is %s, results may vary", minTestedZ3)
	}
	// minTestedZ3 is a trusted constant, so its parse is assumed to succeed.
	floor, _ := parseZ3Version("version " + minTestedZ3)
	got, parsed := parseZ3Version("version " + detected)
	if !parsed {
		return fmt.Sprintf("warning: could not parse z3 version %q; minimum tested is %s, results may vary", detected, minTestedZ3)
	}
	if got.less(floor) {
		return fmt.Sprintf("warning: z3 version %s is below the minimum tested %s; results may vary", detected, minTestedZ3)
	}
	return ""
}
