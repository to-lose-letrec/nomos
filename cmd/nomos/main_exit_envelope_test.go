package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/report"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// forceZ3Absent makes solve.Available() false HERMETICALLY for the calling
// test by pointing PATH at a freshly created EMPTY directory. A naive PATH
// trim is not enough on a usr-merged host (a /bin symlink or z3-adjacent
// binary can survive the trim), so we verify the invariant rather than assume
// it: if a z3 is still reachable after the swap, the environment is broken
// for this test and we fail loudly instead of asserting on the wrong arm.
//
// t.Setenv scopes the swap to this test (restored on cleanup) and forbids
// t.Parallel(), which is exactly the isolation the PATH manipulation needs.
// runCheck never sets Options.SolveBinary (every solve uses the default `z3`
// lookup), so an empty PATH is precisely the z3-absent condition the
// undecided exit gate keys on.
func forceZ3Absent(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
	if solve.Available() {
		t.Fatalf("z3 still reachable with PATH pointed at an empty temp dir; cannot exercise the z3-absent arm hermetically")
	}
}

// TestRunZ3AbsentExits3 pins the UNDECIDED exit gate: a run without z3 must
// NEVER exit 0, whatever the spec contains. This test runs EVERYWHERE — it
// does not skip on z3 presence; it manufactures absence via forceZ3Absent.
//
// Three arms share the contract:
//
//   - contradiction: the false-green case that motivates the gate. With z3
//     absent, contradiction checking is SKIPPED, so the genuine contradiction
//     in the committed stub lifts goes UNDETECTED (no exit 1). Pre-gate this
//     run exited 0 — a certified-clean verdict on a contradictory spec. Now
//     it exits 3 with the "cannot verify" refusal.
//   - clean: even a genuinely clean spec cannot be CERTIFIED clean without
//     the solver; "we didn't find anything" and "we couldn't look" must not
//     share an exit code.
//   - triage: --triage SHARES runCheck's exit contract (no early return in
//     the triage branch): the report BODY keeps its advisory z3-absent
//     banner, but the process still exits 3, so a z3-absent triage cannot
//     certify by exit code either.
func TestRunZ3AbsentExits3(t *testing.T) {
	cases := []struct {
		name       string
		specPath   string
		stubs      map[string]liftFixture
		extraFlags []string
		wantStdout string // substring the report body must carry ("" = no body assertion)
	}{
		{
			name:     "contradiction_not_green",
			specPath: "../../testdata/contradiction-deadline.md",
			stubs:    contradictionDeadlineStubs,
		},
		{
			name:     "clean_not_green",
			specPath: "../../testdata/clean-01.md",
			stubs:    cleanStubs,
		},
		{
			name:       "triage_shares_contract",
			specPath:   "../../testdata/clean-01.md",
			stubs:      cleanStubs,
			extraFlags: []string{"--triage"},
			// The triage BODY keeps its own leading advisory banner …
			wantStdout: "BANNER: z3 unavailable",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cacheDir := t.TempDir()
			stubDir := t.TempDir()
			seedStubsForFile(t, tc.specPath, stubDir, tc.stubs)

			forceZ3Absent(t)

			args := []string{"check", "--format=text", "--cache-dir=" + cacheDir, "--stub-dir=" + stubDir}
			args = append(args, tc.extraFlags...)
			args = append(args, tc.specPath)
			var stdout, stderr bytes.Buffer
			code := run(args, &stdout, &stderr)

			if code != exitError {
				t.Fatalf("exit = %d, want %d (z3-absent must never certify)\nstdout: %s\nstderr: %s",
					code, exitError, stdout.String(), stderr.String())
			}
			if !strings.Contains(stderr.String(), "cannot verify") {
				t.Errorf("expected the 'cannot verify' refusal on stderr, got %q", stderr.String())
			}
			if tc.wantStdout != "" && !strings.Contains(stdout.String(), tc.wantStdout) {
				t.Errorf("expected report body to contain %q, got %q", tc.wantStdout, stdout.String())
			}
		})
	}
}

// TestRunZeroCheckableExits4 pins the CARDINAL SIN guard beyond the reach of
// the older coverage-loss gate: never exit 0 when nomos verified NOTHING.
//
// The fixture is built to EVADE coverageLoss.High and still be 100%
// unverifiable: a spec of two OCCURRENCES of the SAME paragraph text (one
// distinct content hash) with an empty stub dir. Both occurrences stub-miss
// and drop, so:
//
//	distinctDropped = 1, totalParagraphs = 2 → ratio 0.5, NOT > the 0.5
//	threshold → coverageLoss.High is false (that gate stays silent), yet
//	DistinctChecked+DistinctDefective == 0 → the zero-checkable gate fires.
//
// This proves the gate is REACHABLE (not shadowed by the coverage gate) and
// pins the message channel. No z3 needed: the zero-checkable gate precedes
// the undecided gate, so this test runs everywhere without a skip.
func TestRunZeroCheckableExits4(t *testing.T) {
	// Two identical paragraphs → two occurrences, ONE distinct hash.
	spec := "The gateway shall retry failed upstream calls twice.\n\n" +
		"The gateway shall retry failed upstream calls twice.\n"
	specPath := filepath.Join(t.TempDir(), "duplicate-paragraph.md")
	if err := os.WriteFile(specPath, []byte(spec), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}

	cacheDir := t.TempDir()
	stubDir := t.TempDir() // deliberately EMPTY: every lift is a stub miss → drop

	var stdout, stderr bytes.Buffer
	code := run([]string{"check", "--format=text", "--cache-dir=" + cacheDir, "--stub-dir=" + stubDir, "--lift-samples=1", specPath}, &stdout, &stderr)
	if code != exitCoverageLoss {
		t.Fatalf("exit = %d, want %d (nothing checkable)\nstdout: %s\nstderr: %s",
			code, exitCoverageLoss, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "nothing checkable:") {
		t.Errorf("expected the 'nothing checkable:' refusal on stderr, got %q", stderr.String())
	}
	if !strings.Contains(stderr.String(), "0 of 2 paragraphs were checkable") {
		t.Errorf("expected the occurrence-space count '0 of 2 paragraphs were checkable', got %q", stderr.String())
	}
	// The load-bearing reachability half: the OLD coverage gate must NOT have
	// fired (ratio exactly 0.5 is not > 0.5). If this trips, the fixture no
	// longer evades coverageLoss.High and the test stops proving the
	// zero-checkable gate's own reachability.
	if strings.Contains(stderr.String(), "high coverage loss") {
		t.Errorf("coverage-loss gate fired first; fixture must evade it (ratio exactly 0.5) to pin the zero-checkable gate, stderr: %q", stderr.String())
	}
}

// TestRunEnvelopeZ3PresenceFields pins the VALUES of the schema-v1 additive
// booleans z3_present / all_decided on the CLI JSON envelope (parity_test.go
// already asserts cross-transport AGREEMENT on them; nothing asserted the
// values). A decided z3-present clean run carries true/true and still exits
// 0; a z3-absent run carries false/false, and the envelope is still emitted
// (report first, exit gate after) alongside the exit-3 refusal — so a JSON
// consumer sees the same fact the exit code encodes.
func TestRunEnvelopeZ3PresenceFields(t *testing.T) {
	specPath := "../../testdata/clean-01.md"

	t.Run("z3_present_clean_true_true", func(t *testing.T) {
		if !solve.Available() {
			t.Skip("z3 not on PATH; the present/decided arm needs the live solver")
		}
		stubDir := t.TempDir()
		seedStubsForFile(t, specPath, stubDir, cleanStubs)
		env, code := runCLICheckJSON(t, specPath, stubDir)
		if code != exitOK {
			t.Fatalf("exit = %d, want %d (decided clean run must stay green)", code, exitOK)
		}
		if !env.Z3Present {
			t.Errorf("z3_present = false, want true on a z3-present run")
		}
		if !env.AllDecided {
			t.Errorf("all_decided = false, want true on a fully decided clean run")
		}
	})

	t.Run("z3_absent_false_false", func(t *testing.T) {
		stubDir := t.TempDir()
		seedStubsForFile(t, specPath, stubDir, cleanStubs)

		forceZ3Absent(t)

		var stdout, stderr bytes.Buffer
		code := run([]string{"check", "--format=json", "--cache-dir=" + t.TempDir(), "--stub-dir=" + stubDir, specPath}, &stdout, &stderr)
		if code != exitError {
			t.Fatalf("exit = %d, want %d (z3-absent must not certify)\nstderr: %s", code, exitError, stderr.String())
		}
		var env report.JSONEnvelope
		if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
			t.Fatalf("stdout not a valid envelope: %v\nstdout: %s", err, stdout.String())
		}
		if env.Z3Present {
			t.Errorf("z3_present = true, want false on a z3-absent run")
		}
		if env.AllDecided {
			t.Errorf("all_decided = true, want false on a z3-absent run (no solver check decided)")
		}
	})
}
