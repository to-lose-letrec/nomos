package solve

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
)

func TestCheckSkipsWhenZ3Absent(t *testing.T) {
	if Available() {
		t.Skip("z3 is on PATH; this test only runs in z3-absent environments")
	}
	_, err := Check(context.Background(), lower.Script{Source: "(check-sat)"}, Options{})
	if !errors.Is(err, ErrZ3NotFound) {
		t.Fatalf("expected ErrZ3NotFound when z3 missing, got: %v", err)
	}
}

// TestCheckMissingBinaryWrapsErrZ3NotFound exercises the errors.Is contract
// that isZ3Missing in cmd/nomos relies on. With Options.Binary pointing
// at a path that does not exist, Check returns a wrapped ErrZ3NotFound;
// callers using errors.Is must successfully unwrap it without falling
// back to string matching. Locks in (E).
func TestCheckMissingBinaryWrapsErrZ3NotFound(t *testing.T) {
	_, err := Check(context.Background(), lower.Script{Source: "(check-sat)"}, Options{Binary: "/nonexistent/z3-binary-1c3f9d"})
	if err == nil {
		t.Fatalf("expected an error from Check with bogus binary; got nil")
	}
	if !errors.Is(err, ErrZ3NotFound) {
		t.Fatalf("errors.Is did not unwrap to ErrZ3NotFound: %v", err)
	}
}

func TestParseResultSat(t *testing.T) {
	raw := "sat\n"
	r, err := parseResult(raw)
	if err != nil {
		t.Fatalf("parseResult: %v", err)
	}
	if r.Status != StatusSat {
		t.Errorf("status = %q, want %q", r.Status, StatusSat)
	}
	if len(r.UnsatCore) != 0 {
		t.Errorf("unsat core should be empty for SAT, got %v", r.UnsatCore)
	}
}

func TestParseResultUnsatWithCore(t *testing.T) {
	raw := "unsat\n(C_p1_0 C_p2_0)\n"
	r, err := parseResult(raw)
	if err != nil {
		t.Fatalf("parseResult: %v", err)
	}
	if r.Status != StatusUnsat {
		t.Errorf("status = %q, want %q", r.Status, StatusUnsat)
	}
	if len(r.UnsatCore) != 2 || r.UnsatCore[0] != "C_p1_0" || r.UnsatCore[1] != "C_p2_0" {
		t.Errorf("unsat core = %v, want [C_p1_0 C_p2_0]", r.UnsatCore)
	}
}

func TestParseResultUnsatEmptyCore(t *testing.T) {
	raw := "unsat\n()\n"
	r, err := parseResult(raw)
	if err != nil {
		t.Fatalf("parseResult: %v", err)
	}
	if r.Status != StatusUnsat {
		t.Errorf("status = %q, want %q", r.Status, StatusUnsat)
	}
	if len(r.UnsatCore) != 0 {
		t.Errorf("expected empty core, got %v", r.UnsatCore)
	}
}

func TestParseResultIgnoresChatter(t *testing.T) {
	raw := "; warm-up comment\nsuccess\nsat\n"
	r, err := parseResult(raw)
	if err != nil {
		t.Fatalf("parseResult: %v", err)
	}
	if r.Status != StatusSat {
		t.Errorf("status = %q, want %q", r.Status, StatusSat)
	}
}

// TestParseResultPairProbeSat: a SAT pair-probe block is recorded in PairProbes
// with Sat=true and does NOT alter the overall Status (a SAT probe is recorded
// out-of-band so a genuine multi-antecedent contradiction can surface even when
// every ordinary block is SAT). The unconditional block here is SAT.
func TestParseResultPairProbeSat(t *testing.T) {
	raw := "<<CHECK:unconditional>>\nsat\n()\n<<CHECK:pair|C_p1_0|C_p2_0>>\nsat\n"
	r, err := parseResult(raw)
	if err != nil {
		t.Fatalf("parseResult: %v", err)
	}
	if r.Status != StatusSat {
		t.Errorf("status = %q, want %q (probe must not flip status)", r.Status, StatusSat)
	}
	if len(r.PairProbes) != 1 {
		t.Fatalf("want 1 pair probe, got %d (%+v)", len(r.PairProbes), r.PairProbes)
	}
	if got := r.PairProbes[0]; got.Label != "pair|C_p1_0|C_p2_0" || !got.Sat {
		t.Errorf("pair probe = %+v, want {pair|C_p1_0|C_p2_0 true}", got)
	}
}

// TestParseResultPairProbeUnsat: an UNSAT pair-probe (mutually-exclusive
// antecedents) is recorded with Sat=false and is EXCLUDED from the overall
// Status — the mutually-exclusive control must keep its SAT verdict so it is
// not misreported as a contradiction.
func TestParseResultPairProbeUnsat(t *testing.T) {
	raw := "<<CHECK:unconditional>>\nsat\n()\n<<CHECK:pair|C_p4_0|C_p5_0>>\nunsat\n"
	r, err := parseResult(raw)
	if err != nil {
		t.Fatalf("parseResult: %v", err)
	}
	if r.Status != StatusSat {
		t.Errorf("status = %q, want %q (unsat probe must not flip overall status)", r.Status, StatusSat)
	}
	if len(r.PairProbes) != 1 || r.PairProbes[0].Sat {
		t.Errorf("want one Sat=false pair probe, got %+v", r.PairProbes)
	}
	if len(r.CoreBlocks) != 0 {
		t.Errorf("a pair probe must not appear in CoreBlocks, got %+v", r.CoreBlocks)
	}
}

// TestParseResultIgnoresPermLabelChatter is the reversal guard: there is NO perm
// probe plumbing anymore (the permission collision probe was removed), so a stray
// "<<CHECK:perm|...>>" block is treated as an ORDINARY sub-solve — it is never
// routed into any perm-specific field (none exists) and its SAT verdict folds
// into Status exactly like any other block. This defends against accidental
// re-emission silently re-introducing perm-specific handling. (lower no longer
// emits perm blocks at all; the all-SAT shape here is purely a re-emission probe.)
func TestParseResultIgnoresPermLabelChatter(t *testing.T) {
	raw := "<<CHECK:unconditional>>\nsat\n()\n" +
		"<<CHECK:perm|C_p1_0|C_p2_0|1>>\nsat\n" +
		"<<CHECK:perm|C_p1_0|C_p2_0|2>>\nsat\n"
	r, err := parseResult(raw)
	if err != nil {
		t.Fatalf("parseResult: %v", err)
	}
	// SAT perm-labeled blocks are ordinary SAT sub-solves: Status stays SAT and
	// nothing perm-specific is recorded (the type/field no longer exist).
	if r.Status != StatusSat {
		t.Errorf("status = %q, want %q (stray perm chatter must not flip status)", r.Status, StatusSat)
	}
	if len(r.CoreBlocks) != 0 {
		t.Errorf("all-SAT script must yield no core blocks, got %+v", r.CoreBlocks)
	}
}

// TestParseResultDomainProbeFires: a value-domain ratio probe block folds into a
// single DomainProbe carrying its check name pair and verdict. The genuine-fire
// shape is !Sat (UNSAT). The probe is recorded out-of-band and must NOT alter the
// overall Status or appear in CoreBlocks (mirrors PermProbes' discipline).
func TestParseResultDomainProbeFires(t *testing.T) {
	raw := "<<CHECK:unconditional>>\nsat\n()\n" +
		"<<CHECK:domain|C_p1_0|C_p2_0>>\nunsat\n"
	r, err := parseResult(raw)
	if err != nil {
		t.Fatalf("parseResult: %v", err)
	}
	if r.Status != StatusSat {
		t.Errorf("status = %q, want %q (domain probe must not flip status)", r.Status, StatusSat)
	}
	if len(r.DomainProbes) != 1 {
		t.Fatalf("want 1 domain probe, got %d (%+v)", len(r.DomainProbes), r.DomainProbes)
	}
	got := r.DomainProbes[0]
	if got.CeilingName != "C_p1_0" || got.AssignName != "C_p2_0" {
		t.Errorf("domain probe names = %q/%q, want C_p1_0/C_p2_0", got.CeilingName, got.AssignName)
	}
	if got.Sat {
		t.Errorf("genuine ratio contradiction must be !Sat (UNSAT); got Sat=%v", got.Sat)
	}
	if !got.Decided {
		t.Errorf("an observed definitive unsat must record Decided=true; got Decided=%v", got.Decided)
	}
	if len(r.CoreBlocks) != 0 {
		t.Errorf("a domain probe must not appear in CoreBlocks, got %+v", r.CoreBlocks)
	}
}

// TestParseResultDomainProbeSatControl: a SATISFIABLE ratio (the control)
// records Sat=true, which defect must read as NOT reportable.
func TestParseResultDomainProbeSatControl(t *testing.T) {
	raw := "<<CHECK:unconditional>>\nsat\n()\n" +
		"<<CHECK:domain|C_p1_0|C_p2_0>>\nsat\n"
	r, err := parseResult(raw)
	if err != nil {
		t.Fatalf("parseResult: %v", err)
	}
	if len(r.DomainProbes) != 1 {
		t.Fatalf("want 1 domain probe, got %d", len(r.DomainProbes))
	}
	if !r.DomainProbes[0].Sat {
		t.Errorf("a satisfiable ratio control must record Sat=true (not reportable); got Sat=false")
	}
	if !r.DomainProbes[0].Decided {
		t.Errorf("an observed definitive sat must record Decided=true; got Decided=false")
	}
}

// TestCheckLiveDomainRatioProbe drives the full spawn → script → parse loop: the
// NDP ratio plant (default == Max vs default ≤ 0.75·Max) yields one DomainProbe
// with the genuine-fire verdict !Sat, while the overall Status stays SAT.
func TestCheckLiveDomainRatioProbe(t *testing.T) {
	if !Available() {
		t.Skip("z3 not on PATH")
	}
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "default", Op: dsl.OpLe, Value: "3/4·Max"}}}},
		{Hash: "p2", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "default", Op: dsl.OpEq, Value: "Max"}}}},
	}
	script := lower.Lower(paragraphs)
	r, err := Check(context.Background(), script, Options{})
	if err != nil {
		t.Fatalf("Check: %v; raw=%q", err, r.Raw)
	}
	if r.Status != StatusSat {
		t.Errorf("overall status must stay SAT (probe out-of-band); got %q; raw=%q", r.Status, r.Raw)
	}
	if len(r.DomainProbes) != 1 {
		t.Fatalf("want 1 domain probe, got %d (%+v); raw=%q", len(r.DomainProbes), r.DomainProbes, r.Raw)
	}
	if got := r.DomainProbes[0]; got.Sat || !got.Decided {
		t.Errorf("ratio probe must fire with a DEFINITIVE verdict (!Sat, Decided); got Sat=%v Decided=%v; raw=%q", got.Sat, got.Decided, r.Raw)
	}
}

func TestParseResultUnknown(t *testing.T) {
	raw := "unknown\n"
	r, err := parseResult(raw)
	if err != nil {
		t.Fatalf("parseResult: %v", err)
	}
	if r.Status != StatusUnknown {
		t.Errorf("status = %q, want %q", r.Status, StatusUnknown)
	}
}

// Live-solver tests below skip when z3 is absent. They exercise the full
// spawn → script → parse loop against an actual Z3 binary.

func TestCheckLiveSat(t *testing.T) {
	if !Available() {
		t.Skip("z3 not on PATH")
	}
	script := lower.Script{
		Source: "(set-option :produce-unsat-cores true)\n(declare-fun x () Bool)\n(assert x)\n(check-sat)\n(get-unsat-core)\n",
	}
	r, err := Check(context.Background(), script, Options{})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if r.Status != StatusSat {
		t.Errorf("status = %q, want %q; raw=%q", r.Status, StatusSat, r.Raw)
	}
}

func TestCheckLiveUnsatWithCore(t *testing.T) {
	if !Available() {
		t.Skip("z3 not on PATH")
	}
	script := lower.Script{
		Source: strings.Join([]string{
			"(set-option :produce-unsat-cores true)",
			"(declare-fun x () Bool)",
			"(assert (! x :named A))",
			"(assert (! (not x) :named B))",
			"(check-sat)",
			"(get-unsat-core)",
			"",
		}, "\n"),
	}
	r, err := Check(context.Background(), script, Options{})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if r.Status != StatusUnsat {
		t.Fatalf("status = %q, want %q; raw=%q", r.Status, StatusUnsat, r.Raw)
	}
	if len(r.UnsatCore) == 0 {
		t.Fatalf("expected non-empty unsat core; raw=%q", r.Raw)
	}
	// Both names should appear (order is not guaranteed by Z3).
	want := map[string]bool{"A": true, "B": true}
	for _, n := range r.UnsatCore {
		delete(want, n)
	}
	if len(want) != 0 {
		t.Errorf("missing names in core: %v; got %v; raw=%q", want, r.UnsatCore, r.Raw)
	}
}

// TestCheckLiveEndToEndWithLower wires Check to a Script produced by the
// lower package to confirm the two collaborate without translation drift.
func TestCheckLiveEndToEndWithLower(t *testing.T) {
	if !Available() {
		t.Skip("z3 not on PATH")
	}
	paragraphs := []dsl.Paragraph{
		{
			Hash: "p1", StartLine: 1, EndLine: 1,
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "issue_token"},
			},
		},
		{
			Hash: "p2", StartLine: 3, EndLine: 3,
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "system", Action: "issue_token"},
			},
		},
	}
	script := lower.Lower(paragraphs)
	r, err := Check(context.Background(), script, Options{})
	if err != nil {
		t.Fatalf("Check: %v; raw=%q", err, r.Raw)
	}
	if r.Status != StatusUnsat {
		t.Errorf("expected UNSAT for contradictory obligation+prohibition; got %q; raw=%q", r.Status, r.Raw)
	}
	if len(r.UnsatCore) == 0 {
		t.Errorf("expected non-empty unsat core; raw=%q", r.Raw)
	}
}

// TestCheckLivePermissionCertifiesClean exercises the full lower→Z3→parse path
// for the reversed permission-collision class. A permission and a prohibition on
// the same act, gated on different-but-reachable antecedents (the guarded
// co-satisfiable shape — the live FP cause), must emit NO permission probe and
// leave the overall Status SAT. The class certifies clean: a permission is a
// liberty never violated by a co-applicable prohibition.
func TestCheckLivePermissionCertifiesClean(t *testing.T) {
	if !Available() {
		t.Skip("z3 not on PATH")
	}
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindPermission, Actor: "ctl", Action: "release the lock",
				When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}}},
		{Hash: "p2", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "ctl", Action: "release the lock",
				When: &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "maintenance"}}}},
	}
	script := lower.Lower(paragraphs)
	if strings.Contains(script.Source, "<<CHECK:perm|") {
		t.Errorf("guarded permission+prohibition must emit NO perm probe (reversed class):\n%s", script.Source)
	}
	r, err := Check(context.Background(), script, Options{})
	if err != nil {
		t.Fatalf("Check: %v; raw=%q", err, r.Raw)
	}
	if r.Status != StatusSat {
		t.Errorf("overall status must stay SAT (class certifies clean); got %q; raw=%q", r.Status, r.Raw)
	}
}

// fakeZ3 writes an executable shell script that ignores its stdin and emits the
// given stdout, then exits with exitCode. It returns the script path for use as
// Options.Binary. This lets the AllDecided reconciliation tests control exactly
// which sub-solve verdicts arrive and whether the process exits cleanly —
// without depending on a real z3 install. The script reads and discards stdin so
// Check's stdin pipe never blocks.
func fakeZ3(t *testing.T, stdout string, exitCode int) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fakeZ3 uses a /bin/sh script; not portable to windows")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "fake-z3")
	// `cat >/dev/null` drains stdin so Check's stdin pipe never blocks. The
	// stdout payload is written to a sibling file and cat'd (rather than
	// embedded in the script text) to avoid shell-quoting pitfalls.
	payload := filepath.Join(dir, "out.txt")
	if err := os.WriteFile(payload, []byte(stdout), 0o644); err != nil {
		t.Fatalf("write payload: %v", err)
	}
	script := "#!/bin/sh\ncat >/dev/null\ncat " + shellQuote(payload) + "\nexit " +
		strconvItoa(exitCode) + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake z3: %v", err)
	}
	return path
}

func strconvItoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	if neg {
		b = append([]byte{'-'}, b...)
	}
	return string(b)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// block renders one labeled sub-solve block exactly as z3 emits it (echo strips
// the surrounding quotes, leaving the literal <<CHECK:...>> sentinel), followed
// by the verdict and a core line.
func block(label, verdict, core string) string {
	out := "<<CHECK:" + label + ">>\n" + verdict + "\n"
	if core != "" {
		out += core + "\n"
	}
	return out
}

// TestAllDecidedFullyDecidedUnsat: a clean exit where every expected block
// produced a definitive verdict (here a single unconditional UNSAT) → AllDecided
// true. The overall Status fold is unchanged (UNSAT).
func TestAllDecidedFullyDecidedUnsat(t *testing.T) {
	out := block(lower.CheckLabelUnconditional, "unsat", "(C_p1_0 C_p2_0)")
	bin := fakeZ3(t, out, 0)
	script := lower.Script{Source: "(check-sat)", ExpectedDecisions: 1}
	r, err := Check(context.Background(), script, Options{Binary: bin})
	if err != nil {
		t.Fatalf("Check: %v; raw=%q", err, r.Raw)
	}
	if r.Status != StatusUnsat {
		t.Errorf("Status = %q, want unsat (fold unchanged); raw=%q", r.Status, r.Raw)
	}
	if !r.AllDecided {
		t.Errorf("AllDecided = false, want true on a fully-decided UNSAT; raw=%q", r.Raw)
	}
}

// TestAllDecidedFullyDecidedSat: a clean exit, two expected blocks, both
// definitive SAT → AllDecided true.
func TestAllDecidedFullyDecidedSat(t *testing.T) {
	out := block(lower.CheckLabelUnconditional, "sat", "()") +
		block("role == admin", "sat", "()")
	bin := fakeZ3(t, out, 0)
	script := lower.Script{Source: "(check-sat)", ExpectedDecisions: 2}
	r, err := Check(context.Background(), script, Options{Binary: bin})
	if err != nil {
		t.Fatalf("Check: %v; raw=%q", err, r.Raw)
	}
	if r.Status != StatusSat {
		t.Errorf("Status = %q, want sat; raw=%q", r.Status, r.Raw)
	}
	if !r.AllDecided {
		t.Errorf("AllDecided = false, want true on a fully-decided SAT; raw=%q", r.Raw)
	}
}

// TestAllDecidedUnknownSubSolve: a clean exit with the right block count, but one
// block reports unknown → not every verdict is definitive → AllDecided false
// (clause c). Detection's Status fold is unchanged (unknown folds to overall
// UNKNOWN when no UNSAT is present).
func TestAllDecidedUnknownSubSolve(t *testing.T) {
	out := block(lower.CheckLabelUnconditional, "sat", "()") +
		block("role == admin", "unknown", "")
	bin := fakeZ3(t, out, 0)
	script := lower.Script{Source: "(check-sat)", ExpectedDecisions: 2}
	r, err := Check(context.Background(), script, Options{Binary: bin})
	if err != nil {
		t.Fatalf("Check: %v; raw=%q", err, r.Raw)
	}
	if r.AllDecided {
		t.Errorf("AllDecided = true, want false when a sub-solve is unknown; raw=%q", r.Raw)
	}
}

// TestAllDecidedCleanTruncation is THE load-bearing case (clause b): z3 exits 0
// having emitted a DEFINITIVE verdict for the first block, but a later block's
// echo never arrives (a truncated stream). Every OBSERVED verdict is definitive
// and the process exited cleanly, so an output-only AND-over-observed would read
// fully-decided — but observed (1) < expected (2), so AllDecided must be false.
func TestAllDecidedCleanTruncation(t *testing.T) {
	// Only the unconditional block echoes + verdicts; the second expected block
	// (a probe) is simply absent from stdout.
	out := block(lower.CheckLabelUnconditional, "unsat", "(C_p1_0 C_p2_0)")
	bin := fakeZ3(t, out, 0)
	script := lower.Script{Source: "(check-sat)", ExpectedDecisions: 2}
	r, err := Check(context.Background(), script, Options{Binary: bin})
	if err != nil {
		t.Fatalf("Check: %v; raw=%q", err, r.Raw)
	}
	// Detection still sees a definitive overall Status from the block that did
	// echo (unchanged behavior); only AllDecided guards the truncation.
	if r.Status != StatusUnsat {
		t.Errorf("Status = %q, want unsat (observed block, fold unchanged); raw=%q", r.Status, r.Raw)
	}
	if r.AllDecided {
		t.Errorf("AllDecided = true, want false on a clean-but-truncated stream (observed < expected); raw=%q", r.Raw)
	}
}

// TestAllDecidedRunError: z3 exits non-zero (crash/kill) AFTER emitting one
// definitive block. Check's swallow path still returns (result, nil) with a
// usable Status, but a non-nil runErr must force AllDecided=false (clause a) — a
// swallowed run error may never leave a true AllDecided.
func TestAllDecidedRunError(t *testing.T) {
	out := block(lower.CheckLabelUnconditional, "unsat", "(C_p1_0 C_p2_0)")
	bin := fakeZ3(t, out, 1) // non-zero exit ⇒ runErr != nil
	script := lower.Script{Source: "(check-sat)", ExpectedDecisions: 1}
	r, err := Check(context.Background(), script, Options{Binary: bin})
	// The swallow path keeps err nil because a usable Status was recovered.
	if err != nil {
		t.Fatalf("expected swallowed run error (nil err) with a usable Status; got %v; raw=%q", err, r.Raw)
	}
	if r.Status != StatusUnsat {
		t.Errorf("Status = %q, want unsat (recovered, fold unchanged); raw=%q", r.Status, r.Raw)
	}
	if r.AllDecided {
		t.Errorf("AllDecided = true, want false when z3 exited non-zero (swallowed run error); raw=%q", r.Raw)
	}
}

// TestAllDecidedBenignUnsatCoreExitAccepted covers a gap: the
// ACCEPT path of the benign-exit carve-out (clause a). z3 exits NON-ZERO because
// the script called (get-unsat-core) after a `sat` check — emitting the benign
// "unsat core is not available" diagnostic on stdout — but the stream is
// OTHERWISE complete and every observed verdict is definitive (clauses b+c hold).
// AllDecided MUST be true: the non-zero exit is the protocol nit, not a crash, so
// it must not, on its own, empty the repair menu.
//
// This is the load-bearing complement to the REJECT tests (TestAllDecidedRunError:
// non-zero exit with NO marker -> false; TestAllDecidedCleanTruncation /
// TestAllDecidedUnknownSubSolve / TestAllDecidedLabelMissingVerdict: clauses b/c
// fail -> false). Without this test, a future change to isBenignUnsatCoreExit (or
// the cleanExit reconciliation) could break the accept path silently — every real
// solve whose unconditional check is SAT exits non-zero this way, so a regression
// here would empty the repair menu on essentially the entire common case, with no
// other test catching it. HERMETIC: fakeZ3 reproduces the exact exit-1 + marker
// shape with no live solver.
func TestAllDecidedBenignUnsatCoreExitAccepted(t *testing.T) {
	// The unconditional block is SAT and carries z3's benign post-sat
	// (get-unsat-core) diagnostic verbatim. The fakeZ3 exits 1 (as real z3 does
	// for this nit), so runErr != nil — but the marker on stdout means
	// isBenignUnsatCoreExit returns true and cleanExit holds.
	out := "<<CHECK:" + lower.CheckLabelUnconditional + ">>\n" +
		"sat\n" +
		"(error \"line 9 column 17: unsat core is not available\")\n"
	bin := fakeZ3(t, out, 1) // non-zero exit ⇒ runErr != nil, but benign
	script := lower.Script{Source: "(check-sat)", ExpectedDecisions: 1}
	r, err := Check(context.Background(), script, Options{Binary: bin})
	// The swallow path keeps err nil because a usable Status was recovered.
	if err != nil {
		t.Fatalf("expected swallowed run error (nil err) with a usable Status; got %v; raw=%q", err, r.Raw)
	}
	// Guard the premise: the marker really is present and the exit really was
	// non-zero — so this exercises the ACCEPT branch of isBenignUnsatCoreExit and
	// not a clean-exit path that would pass for an unrelated reason.
	if !strings.Contains(r.Raw, unsatCoreUnavailableMarker) {
		t.Fatalf("test premise broken: benign marker %q absent from raw=%q", unsatCoreUnavailableMarker, r.Raw)
	}
	if r.Status != StatusSat {
		t.Errorf("Status = %q, want sat (observed block, fold unchanged); raw=%q", r.Status, r.Raw)
	}
	if !r.AllDecided {
		t.Errorf("AllDecided = false, want TRUE on a benign (get-unsat-core)-after-sat exit with an otherwise complete+definitive stream; raw=%q", r.Raw)
	}
}

// TestIsBenignUnsatCoreExitAcceptAndReject pins isBenignUnsatCoreExit's contract
// directly (the predicate the carve-out is built on): a non-nil error WITH the
// marker on stdout is benign (true); a non-nil error WITHOUT it is a real failure
// (false); a nil error is never benign (false). This locks the predicate so the
// accept path cannot be silently inverted independent of the Check reconciliation.
func TestIsBenignUnsatCoreExitAcceptAndReject(t *testing.T) {
	realErr := errors.New("exit status 1")
	withMarker := "sat\n(error \"line 9 column 17: " + unsatCoreUnavailableMarker + "\")\n"
	withoutMarker := "sat\n(error \"line 9 column 17: something else entirely\")\n"

	if !isBenignUnsatCoreExit(realErr, withMarker) {
		t.Errorf("ACCEPT: a non-nil error with the benign marker on stdout must be benign; got false")
	}
	if isBenignUnsatCoreExit(realErr, withoutMarker) {
		t.Errorf("REJECT: a non-nil error WITHOUT the marker (a real crash/kill) must NOT be benign; got true")
	}
	if isBenignUnsatCoreExit(nil, withMarker) {
		t.Errorf("REJECT: a nil run error is never benign (there is nothing to carve out); got true")
	}
}

// TestAllDecidedBenignExitStillRejectsTruncation proves the carve-out CANNOT
// launder a real failure: even WITH the benign marker present (so cleanExit
// holds), a TRUNCATED stream (observed < expected, clause b) still clears
// AllDecided. The benign-exit accept is gated on the stream being otherwise
// complete — it relaxes ONLY the exit-code clause, never the count/definitiveness
// clauses. This guards against a future "marker present ⇒ AllDecided" shortcut
// that would skip clauses b+c.
func TestAllDecidedBenignExitStillRejectsTruncation(t *testing.T) {
	// Only ONE block echoes, but two are expected; the benign marker is present.
	out := "<<CHECK:" + lower.CheckLabelUnconditional + ">>\n" +
		"sat\n" +
		"(error \"line 9 column 17: " + unsatCoreUnavailableMarker + "\")\n"
	bin := fakeZ3(t, out, 1)
	script := lower.Script{Source: "(check-sat)", ExpectedDecisions: 2}
	r, err := Check(context.Background(), script, Options{Binary: bin})
	if err != nil {
		t.Fatalf("expected swallowed run error (nil err); got %v; raw=%q", err, r.Raw)
	}
	if !strings.Contains(r.Raw, unsatCoreUnavailableMarker) {
		t.Fatalf("test premise broken: benign marker absent; raw=%q", r.Raw)
	}
	if r.AllDecided {
		t.Errorf("AllDecided = true, want false: a benign exit must STILL reject a truncated stream (observed 1 < expected 2); raw=%q", r.Raw)
	}
}

// TestAllDecidedZ3Missing: a bogus binary returns ErrZ3NotFound and a zero-value
// Result. AllDecided must be false (no solve happened at all — clause a).
func TestAllDecidedZ3Missing(t *testing.T) {
	script := lower.Script{Source: "(check-sat)", ExpectedDecisions: 1}
	r, err := Check(context.Background(), script, Options{Binary: "/nonexistent/z3-binary-7a2c"})
	if !errors.Is(err, ErrZ3NotFound) {
		t.Fatalf("expected ErrZ3NotFound; got %v", err)
	}
	if r.AllDecided {
		t.Errorf("AllDecided = true, want false when z3 is absent; raw=%q", r.Raw)
	}
}

// TestAllDecidedLabelMissingVerdict: a label arrives but its verdict line never
// does (an echo with no following sat/unsat) — the count is right but the block
// is not definitive (clause c). AllDecided false.
func TestAllDecidedLabelMissingVerdict(t *testing.T) {
	// Two labels, the second with NO verdict line. observed == expected == 2, but
	// the second is non-definitive.
	out := block(lower.CheckLabelUnconditional, "sat", "()") +
		"<<CHECK:role == admin>>\n"
	bin := fakeZ3(t, out, 0)
	script := lower.Script{Source: "(check-sat)", ExpectedDecisions: 2}
	r, err := Check(context.Background(), script, Options{Binary: bin})
	if err != nil {
		t.Fatalf("Check: %v; raw=%q", err, r.Raw)
	}
	if r.AllDecided {
		t.Errorf("AllDecided = true, want false when a label has no verdict; raw=%q", r.Raw)
	}
}

// TestParseResultObservedDecisionsTruncation is the parseResult-level unit behind
// clause (b): the parser counts every observed label and marks definitiveness,
// the inputs Check reconciles against ExpectedDecisions. A truncated stream
// leaves observedDecisions below the lower-emitted count.
func TestParseResultObservedDecisionsTruncation(t *testing.T) {
	raw := block(lower.CheckLabelUnconditional, "unsat", "(A B)") // one block only
	r, err := parseResult(raw)
	if err != nil {
		t.Fatalf("parseResult: %v", err)
	}
	if r.observedDecisions != 1 {
		t.Errorf("observedDecisions = %d, want 1", r.observedDecisions)
	}
	if !r.allDefinitive {
		t.Errorf("allDefinitive = false, want true (the one observed block was definitive)")
	}
}

// ---------------------------------------------------------------------------
// Degraded-z3 probe verdicts — the laundering hole at the PARSE layer. A probe
// Sat field's zero value (false) is indistinguishable from an observed UNSAT,
// and for the domain probe and mandate check-2 an observed UNSAT is exactly the
// genuine-contradiction shape — so a verdict that never arrived (truncation) or
// arrived as `unknown` must set Decided=false, never launder into "z3 proved
// it". Each test drives the full Check path through fakeZ3 so the exit-code and
// stream shapes are exactly what a degraded solver produces.

// TestCheckTruncatedMandateProbeCheck2Undecided is the mid-stream-kill shape:
// z3 emits the unconditional block and mandate check-1 (`sat`), then dies
// (exit 137, a SIGKILL'd process) before check-2's echo ever arrives. Check
// swallows the run error (a usable Status was recovered), but the folded
// MandateProbe must record check-2 as UNDECIDED — Check2Sat's false zero value
// is the same value an observed UNSAT (the genuine-clash half of the defect
// gate) would produce, so without Check2Decided=false this truncation would
// fabricate a "proven" contradiction. AllDecided must also be false (clause a:
// non-benign non-zero exit; clause b: observed 2 < expected 3).
func TestCheckTruncatedMandateProbeCheck2Undecided(t *testing.T) {
	out := block(lower.CheckLabelUnconditional, "sat", "()") +
		block(lower.MandateLabel("C_pm_0", "C_pn_0", 1), "sat", "")
	// check-2's block never arrives: the stream ends here, exit 137 (killed).
	bin := fakeZ3(t, out, 137)
	script := lower.Script{Source: "(check-sat)", ExpectedDecisions: 3}
	r, err := Check(context.Background(), script, Options{Binary: bin})
	// The swallow path keeps err nil because a usable Status was recovered.
	if err != nil {
		t.Fatalf("expected swallowed run error (nil err) with a usable Status; got %v; raw=%q", err, r.Raw)
	}
	if r.Status != StatusSat {
		t.Errorf("Status = %q, want sat (recovered from the unconditional block); raw=%q", r.Status, r.Raw)
	}
	if len(r.MandateProbes) != 1 {
		t.Fatalf("want 1 folded mandate probe, got %d (%+v); raw=%q", len(r.MandateProbes), r.MandateProbes, r.Raw)
	}
	got := r.MandateProbes[0]
	if !got.Check1Decided || !got.Check1Sat {
		t.Errorf("check-1 was observed sat and must record Check1Decided=true, Check1Sat=true; got %+v", got)
	}
	if got.Check2Decided {
		t.Errorf("check-2's verdict never arrived (killed mid-stream) and must record Check2Decided=false — a true here lets Check2Sat's zero value launder into an observed UNSAT; got %+v", got)
	}
	if r.AllDecided {
		t.Errorf("AllDecided = true, want false on a killed (exit 137) truncated stream; raw=%q", r.Raw)
	}
}

// TestCheckUnknownDomainProbeUndecided: z3 answers a domain-probe block with
// `unknown` (a solver give-up, clean exit). The probe must record
// Decided=false — its Sat zero value (false) is the genuine-fire shape for the
// domain gate (report iff Decided && !Sat), so an unknown without the Decided
// gate would classify as a proven ceiling violation.
func TestCheckUnknownDomainProbeUndecided(t *testing.T) {
	out := block(lower.CheckLabelUnconditional, "sat", "()") +
		block(lower.DomainLabel("C_pc_0", "C_pd_0"), "unknown", "")
	bin := fakeZ3(t, out, 0)
	script := lower.Script{Source: "(check-sat)", ExpectedDecisions: 2}
	r, err := Check(context.Background(), script, Options{Binary: bin})
	if err != nil {
		t.Fatalf("Check: %v; raw=%q", err, r.Raw)
	}
	if r.Status != StatusSat {
		t.Errorf("Status = %q, want sat (an unknown PROBE verdict is out-of-band and must not fold into Status); raw=%q", r.Status, r.Raw)
	}
	if len(r.DomainProbes) != 1 {
		t.Fatalf("want 1 domain probe, got %d (%+v); raw=%q", len(r.DomainProbes), r.DomainProbes, r.Raw)
	}
	if got := r.DomainProbes[0]; got.Decided {
		t.Errorf("an `unknown` domain verdict must record Decided=false (never launder into an observed UNSAT); got %+v", got)
	}
	if r.AllDecided {
		t.Errorf("AllDecided = true, want false when a probe verdict is unknown; raw=%q", r.Raw)
	}
}

// TestCheckUnknownMandateCheck2Undecided: check-1 decides `sat` but check-2
// comes back `unknown` (clean exit, full stream). The folded probe must carry
// Check1Decided=true/Check1Sat=true and Check2Decided=false — the same
// no-launder posture as the truncation shape, reached via a solver give-up
// instead of a kill.
func TestCheckUnknownMandateCheck2Undecided(t *testing.T) {
	out := block(lower.CheckLabelUnconditional, "sat", "()") +
		block(lower.MandateLabel("C_pm_0", "C_pn_0", 1), "sat", "") +
		block(lower.MandateLabel("C_pm_0", "C_pn_0", 2), "unknown", "")
	bin := fakeZ3(t, out, 0)
	script := lower.Script{Source: "(check-sat)", ExpectedDecisions: 3}
	r, err := Check(context.Background(), script, Options{Binary: bin})
	if err != nil {
		t.Fatalf("Check: %v; raw=%q", err, r.Raw)
	}
	if len(r.MandateProbes) != 1 {
		t.Fatalf("want 1 folded mandate probe, got %d (%+v); raw=%q", len(r.MandateProbes), r.MandateProbes, r.Raw)
	}
	got := r.MandateProbes[0]
	if !got.Check1Decided || !got.Check1Sat {
		t.Errorf("check-1 was observed sat and must record Check1Decided=true, Check1Sat=true; got %+v", got)
	}
	if got.Check2Decided {
		t.Errorf("an `unknown` check-2 verdict must record Check2Decided=false; got %+v", got)
	}
	if r.AllDecided {
		t.Errorf("AllDecided = true, want false when a sub-check is unknown; raw=%q", r.Raw)
	}
}

// TestCheckDecidedMandateProbePairStillRecorded is the POSITIVE control: a
// definitive check-1 `sat` + check-2 `unsat` pair (the genuine value-distinctness
// clash, clean exit) must fold with BOTH Decided flags true and the
// Check1Sat && !Check2Sat verdict intact — pinning that the Decided gating
// costs recall ONLY on undecided verdicts, never on a definitively-observed
// clash.
func TestCheckDecidedMandateProbePairStillRecorded(t *testing.T) {
	out := block(lower.CheckLabelUnconditional, "sat", "()") +
		block(lower.MandateLabel("C_pm_0", "C_pn_0", 1), "sat", "") +
		block(lower.MandateLabel("C_pm_0", "C_pn_0", 2), "unsat", "()")
	bin := fakeZ3(t, out, 0)
	script := lower.Script{Source: "(check-sat)", ExpectedDecisions: 3}
	r, err := Check(context.Background(), script, Options{Binary: bin})
	if err != nil {
		t.Fatalf("Check: %v; raw=%q", err, r.Raw)
	}
	if r.Status != StatusSat {
		t.Errorf("Status = %q, want sat (a check-2 UNSAT is the EXPECTED clash outcome, out-of-band); raw=%q", r.Status, r.Raw)
	}
	if len(r.MandateProbes) != 1 {
		t.Fatalf("want 1 folded mandate probe, got %d (%+v); raw=%q", len(r.MandateProbes), r.MandateProbes, r.Raw)
	}
	got := r.MandateProbes[0]
	if got.Name1 != "C_pm_0" || got.Name2 != "C_pn_0" {
		t.Errorf("mandate probe names = %q/%q, want C_pm_0/C_pn_0", got.Name1, got.Name2)
	}
	if !(got.Check1Decided && got.Check1Sat && got.Check2Decided && !got.Check2Sat) {
		t.Errorf("definitive sat/unsat pair must fold as Check1Decided+Check1Sat+Check2Decided+!Check2Sat (the reportable shape); got %+v", got)
	}
	if !r.AllDecided {
		t.Errorf("AllDecided = false, want true on a fully-decided clean-exit stream; raw=%q", r.Raw)
	}
}

// ---------------------------------------------------------------------------
// Conjunctive-antecedent (WhenAll) soundness controls
// Each builds dsl.Constraints with a
// real WhenAll directly and drives the live lower→Z3→parse path the sibling
// end-to-end tests use (TestCheckLiveEndToEndWithLower /
// TestCheckLivePermissionCollisionProbe), then asserts on solve.Result. NO LLM.
//
// How a conjunctive clash surfaces on solve.Result (verified against the lower
// package's two channels):
//   - SAME conjunction on both sides — `obligation act | (A∧B)` vs
//     `prohibition ¬act | (A∧B)` — collides inside the conjunction's own
//     per-antecedent push block (lower.trackConjunctionAntecedent), so the
//     overall Status goes UNSAT and the block's core lands in CoreBlocks /
//     UnsatCore.
//   - DIFFERENT antecedents — `obligation act | (A∧B)` vs `prohibition ¬act | A`
//     (atom-sharing) or `... | (A∧B)` vs `... | (B==v)` (the demo SAT
//     control) — are caught by the multi-antecedent PAIR probe, recorded
//     out-of-band in PairProbes. A PairProbe.Sat==true is a reportable
//     contradiction (the two guards are jointly satisfiable); Sat==false means
//     the guards are mutually exclusive and the pair is NOT reportable (0
//     contradictions). This Sat predicate is exactly what
//     defect.classifyPairContradictions consumes.

// whenAllCond is a local terse constructor for a conjunct atom.
func whenAllCond(variable string, op dsl.Op, value string) dsl.Condition {
	return dsl.Condition{Variable: variable, Op: op, Value: value}
}

// TestConjunctionSATControlMustNotFire is the false positive the
// conjunctive lowering eliminates. Modelled on the demo cache pair:
//
//	obligation  cache | (object_size < 1MiB ∧ object_cache_control != no_store)
//	prohibition ¬cache |                       object_cache_control == no_store
//
// The shared atom object_cache_control must become a FIRST-CLASS shared SMT
// variable, so the joint guard reduces to
// (cache_control != no_store ∧ cache_control == no_store) — UNSAT. The pair must
// therefore be recorded with Sat=false (NOT reportable): zero contradictions.
//
// The size threshold is modelled with a NUMERIC byte value (1 MiB = 1048576), the
// faithful lowering of "1 MiB": an ordering op (`<`) is only sound over the Int
// sort. A non-numeric Value with an ordering op lowers `<` over the uninterpreted
// Sym sort, which z3 rejects as a sort mismatch — a pre-existing lift-fidelity
// limitation of the single-When path too (NOT introduced by conjunctive
// lowering), out of scope for this soundness control. The atom under test is the
// cache_control collision; the size atom only needs to be satisfiable alongside.
func TestConjunctionSATControlMustNotFire(t *testing.T) {
	if !Available() {
		t.Skip("z3 not on PATH")
	}
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindObligation, Actor: "gateway", Action: "cache the response",
				WhenAll: []dsl.Condition{
					whenAllCond("object_size", dsl.OpLt, "1048576"),
					whenAllCond("object_cache_control", dsl.OpNe, "no_store"),
				}}}},
		{Hash: "p2", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "gateway", Action: "cache the response",
				When: &dsl.Condition{Variable: "object_cache_control", Op: dsl.OpEq, Value: "no_store"}}}},
	}
	script := lower.Lower(paragraphs)
	r, err := Check(context.Background(), script, Options{})
	if err != nil {
		t.Fatalf("Check: %v; raw=%q", err, r.Raw)
	}
	// The overall Status must stay SAT: the conjunction's own block is satisfiable
	// (the obligation alone is consistent), and the cross-pair clash is recorded
	// out-of-band as a PairProbe, never as an UNSAT block.
	if r.Status != StatusSat {
		t.Errorf("overall Status = %q, want SAT (no genuine contradiction; the demo FP must be suppressed); raw=%q", r.Status, r.Raw)
	}
	// No conjunction block may go UNSAT — an UNSAT CoreBlock here would mean the
	// obligation contradicts the prohibition under a shared antecedent, which it
	// does not.
	if len(r.CoreBlocks) != 0 {
		t.Errorf("CoreBlocks = %+v, want none (the SAT control must NOT produce an UNSAT block); raw=%q", r.CoreBlocks, r.Raw)
	}
	// Exactly one pair probe (obligation×prohibition on the same act), and it must
	// be UNSAT (Sat=false): the shared cache_control variable makes the two guards
	// mutually exclusive, so the pair is NOT a reportable contradiction.
	if len(r.PairProbes) != 1 {
		t.Fatalf("want exactly 1 pair probe for the obligation×prohibition pair, got %d (%+v); raw=%q", len(r.PairProbes), r.PairProbes, r.Raw)
	}
	if got := r.PairProbes[0]; got.Sat {
		t.Errorf("pair probe Sat=%v, want false: the conjunction's shared atom (cache_control != no_store) and the prohibition's (cache_control == no_store) are jointly UNSAT, so this pair MUST NOT fire (zero contradictions). A Sat=true here is the demo false positive resurfacing — a soundness regression in the conjunctive lowering (a dropped/opaque atom), NOT a test to weaken; raw=%q", got.Sat, r.Raw)
	}
}

// TestConjunctionUNSATControlMustFire is the over-suppression
// guard. A genuinely contradictory conjunctive pair sharing the SAME conjunction
// on both sides:
//
//	obligation  act | (A==a ∧ B==b)
//	prohibition ¬act | (A==a ∧ B==b)
//
// must STILL fire. Both constraints assert the same act Bool with opposite sense
// under the identical (and A B) guard, so under that guard the conjunction's own
// per-antecedent block is UNSAT — surfacing as overall Status UNSAT with a
// non-empty core naming BOTH constraints. If the lowering dropped a conjunct
// (narrowing one guard) this pair would spuriously pass; this control is the
// tripwire for that failure mode.
func TestConjunctionUNSATControlMustFire(t *testing.T) {
	if !Available() {
		t.Skip("z3 not on PATH")
	}
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindObligation, Actor: "gateway", Action: "cache the response",
				WhenAll: []dsl.Condition{
					whenAllCond("region", dsl.OpEq, "eu"),
					whenAllCond("tier", dsl.OpEq, "premium"),
				}}}},
		{Hash: "p2", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "gateway", Action: "cache the response",
				WhenAll: []dsl.Condition{
					whenAllCond("region", dsl.OpEq, "eu"),
					whenAllCond("tier", dsl.OpEq, "premium"),
				}}}},
	}
	script := lower.Lower(paragraphs)
	r, err := Check(context.Background(), script, Options{})
	if err != nil {
		t.Fatalf("Check: %v; raw=%q", err, r.Raw)
	}
	if r.Status != StatusUnsat {
		t.Fatalf("Status = %q, want UNSAT: an obligation and prohibition on the SAME act under the IDENTICAL conjunction (region==eu ∧ tier==premium) is a genuine contradiction that MUST fire. A SAT here means a conjunct was dropped (the guard was narrowed so the two acts no longer co-fire) — a soundness BUG in the conjunctive lowering, NOT a test to weaken; raw=%q", r.Status, r.Raw)
	}
	// The unsat core must name both colliding constraints — a contradiction
	// attributable to the conjunction, not a degenerate empty core.
	core := r.UnsatCore
	if len(r.CoreBlocks) > 0 {
		core = r.CoreBlocks[0].Names
	}
	if len(core) == 0 {
		t.Fatalf("expected a non-empty unsat core naming the colliding constraints; got none; raw=%q", r.Raw)
	}
	want := map[string]bool{"C_p1_0": true, "C_p2_0": true}
	for _, n := range core {
		delete(want, n)
	}
	if len(want) != 0 {
		t.Errorf("unsat core %v is missing %v: the genuine conjunctive contradiction must implicate BOTH constraints; raw=%q", core, want, r.Raw)
	}
}

// TestConjunctionAtomSharingMustFire is the variable-sharing guard.
//
//	obligation  act | (A==a ∧ B==b)
//	prohibition ¬act | A==a
//
// The prohibition's single-atom guard (A==a) is IMPLIED by the obligation's
// conjunction (A==a ∧ B==b): the two worlds co-exist (A==a, B==b satisfies both),
// so the opposite-sense act clash is a genuine contradiction and MUST fire. The
// antecedents DIFFER (whenAllSig{A,B} vs conditionSig{A}), so this surfaces via
// the multi-antecedent PAIR probe with Sat=true. This proves each conjunct is
// tracked as a first-class SHARED variable — the prohibition's A==a and the
// conjunction's A==a fold onto the same probe-local variable. If atoms were
// lowered as opaque Bools the shared variable would not collide and the pair
// would (wrongly) be unsatisfiable / unjoinable.
func TestConjunctionAtomSharingMustFire(t *testing.T) {
	if !Available() {
		t.Skip("z3 not on PATH")
	}
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindObligation, Actor: "gateway", Action: "cache the response",
				WhenAll: []dsl.Condition{
					whenAllCond("region", dsl.OpEq, "eu"),
					whenAllCond("tier", dsl.OpEq, "premium"),
				}}}},
		{Hash: "p2", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "gateway", Action: "cache the response",
				When: &dsl.Condition{Variable: "region", Op: dsl.OpEq, Value: "eu"}}}},
	}
	script := lower.Lower(paragraphs)
	r, err := Check(context.Background(), script, Options{})
	if err != nil {
		t.Fatalf("Check: %v; raw=%q", err, r.Raw)
	}
	if len(r.PairProbes) != 1 {
		t.Fatalf("want exactly 1 multi-antecedent pair probe (obligation conjunction × prohibition atom), got %d (%+v); raw=%q", len(r.PairProbes), r.PairProbes, r.Raw)
	}
	if got := r.PairProbes[0]; !got.Sat {
		t.Errorf("pair probe Sat=%v, want true: the prohibition's guard (region==eu) is IMPLIED by the obligation's conjunction (region==eu ∧ tier==premium), so the opposite-sense act clash MUST fire. A Sat=false here means the shared atom (region) was NOT tracked as a first-class shared variable — the atoms were lowered as opaque Bools that cannot collide. That is a soundness BUG in the conjunctive lowering (a missed real contradiction), NOT a test to weaken; raw=%q", got.Sat, r.Raw)
	}
}
