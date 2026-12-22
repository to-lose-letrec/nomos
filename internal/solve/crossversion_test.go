package solve

import (
	"context"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
)

// envZ3Binaries names the env var holding the z3 binaries to cross-check. It is
// colon- OR comma-separated absolute paths to distinct z3 builds (e.g.
// "/opt/z3-4.8.12/bin/z3:/opt/z3-4.13.0/bin/z3"). With fewer than two paths the
// determinism question is vacuous and the test skips — this sandbox ships a
// single z3, so the real run happens only on a host that provides several.
const envZ3Binaries = "NOMOS_Z3_BINARIES"

// parseZ3Binaries splits the env value on ':' and ',' (both common PATH-style and
// list separators), trimming whitespace and dropping empties. It does NOT verify
// the paths exist — Check resolves each via exec.LookPath and the harness reports
// a per-binary error, which is more informative than a pre-flight stat.
func parseZ3Binaries(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ':' || r == ','
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// TestCrossVersionDeterminism proves that every supplied z3 binary agrees on
// both the VERDICT and the DEFECT IDENTITY for two fixed, lower-produced scripts:
// a contradiction (obligation + prohibition on the same act, both unconditional →
// must be UNSAT with a stable unsat core) and a clean doc (one lone obligation →
// must be decided and NOT a false UNSAT). Disagreement between z3 versions on
// either axis would mean nomos's verdicts are solver-build-dependent — a
// soundness hazard the BYOM surface cannot tolerate.
//
// This environment has a single z3, so the test SKIPS unless NOMOS_Z3_BINARIES
// names >= 2 binaries. Run it for real via `make z3-crossversion`.
//
// Identity is compared at the solve.Result level — Status, AllDecided, and the
// SORTED unsat-core labels — deliberately NOT through internal/defect. Defect
// classification consumes solve.Result, so importing it here would invert the
// dependency; the sorted core labels are the identity-stability signal (which
// named assertions z3 blamed) without the cycle.
func TestCrossVersionDeterminism(t *testing.T) {
	binaries := parseZ3Binaries(os.Getenv(envZ3Binaries))
	if len(binaries) < 2 {
		t.Skip("set NOMOS_Z3_BINARIES to >=2 z3 binary paths to run the cross-version determinism check; this environment has a single z3")
	}

	// Contradiction: obligation + prohibition on the same act, both unconditional.
	// The lone-act collision is the canonical UNSAT (mirrors
	// TestCheckLiveEndToEndWithLower).
	contradiction := lower.Lower([]dsl.Paragraph{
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
	})

	// Clean: a single lone obligation. Decided and satisfiable — a false UNSAT
	// here would be a build-specific unsoundness.
	clean := lower.Lower([]dsl.Paragraph{
		{
			Hash: "c1", StartLine: 1, EndLine: 1,
			Constraints: []dsl.Constraint{
				{ID: "c1:0", Kind: dsl.KindObligation, Actor: "system", Action: "issue_token"},
			},
		},
	})

	// observation is one binary's verdict on one fixed script.
	type observation struct {
		binary  string
		status  Status
		decided bool
		core    []string // sorted unsat-core labels (identity signal)
	}

	observe := func(t *testing.T, script lower.Script) []observation {
		t.Helper()
		obs := make([]observation, 0, len(binaries))
		for _, bin := range binaries {
			r, err := Check(context.Background(), script, Options{Binary: bin})
			if err != nil {
				t.Fatalf("z3 %q: Check failed: %v; raw=%q", bin, err, r.Raw)
			}
			core := append([]string(nil), r.UnsatCore...)
			sort.Strings(core)
			obs = append(obs, observation{
				binary:  bin,
				status:  r.Status,
				decided: r.AllDecided,
				core:    core,
			})
		}
		return obs
	}

	// agree compares every binary's observation against the first and reports each
	// divergence with which-binary-said-what. want* are the expected canonical
	// values the FIRST binary must also satisfy (a single binary agreeing only
	// with itself but being wrong is still a failure).
	agree := func(t *testing.T, label string, obs []observation, wantStatus Status, wantDecided bool, wantUnsatCore bool) {
		t.Helper()
		base := obs[0]
		if base.status != wantStatus {
			t.Errorf("%s: z3 %q reported status %q, want %q (raw verdict disagrees with the fixed expectation)",
				label, base.binary, base.status, wantStatus)
		}
		if base.decided != wantDecided {
			t.Errorf("%s: z3 %q AllDecided=%v, want %v", label, base.binary, base.decided, wantDecided)
		}
		if wantUnsatCore && len(base.core) == 0 {
			t.Errorf("%s: z3 %q produced an empty unsat core; want a stable non-empty core", label, base.binary)
		}
		for _, o := range obs[1:] {
			if o.status != base.status {
				t.Errorf("%s: STATUS disagreement — z3 %q said %q but z3 %q said %q",
					label, base.binary, base.status, o.binary, o.status)
			}
			if o.decided != base.decided {
				t.Errorf("%s: AllDecided disagreement — z3 %q said %v but z3 %q said %v",
					label, base.binary, base.decided, o.binary, o.decided)
			}
			if !equalStrings(o.core, base.core) {
				t.Errorf("%s: UNSAT-CORE (defect identity) disagreement — z3 %q blamed %v but z3 %q blamed %v",
					label, base.binary, base.core, o.binary, o.core)
			}
		}
	}

	agree(t, "contradiction", observe(t, contradiction), StatusUnsat, true, true)
	agree(t, "clean", observe(t, clean), StatusSat, true, false)
}

// equalStrings reports whether two already-sorted string slices are identical.
func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
