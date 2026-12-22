package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/report"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// THREE-VERDICT paragraphs[] PARITY (the key deliverable)
// =========================================================
//
// parity_test.go / parity_mcp_test.go prove the envelope's defects/diagnostics/
// coverage_loss reach CLI == HTTP == MCP parity. assertEnvelopesEqual now also
// walks paragraphs[] (assertParagraphsEqual, order-sensitive). This fixture
// exercises ALL THREE verdicts in ONE document so the paragraphs[] arm of the
// oracle has a non-trivial roster to agree on across every transport:
//
//   - a CHECKED paragraph (seeded, lifts a satisfiable obligation),
//   - a DEFECTIVE pair (two obligations on the same action with incompatible
//     time bounds → joint UNSAT contradiction; both hashes land in the defect),
//   - an UNVERIFIABLE paragraph (unseeded → stub miss → llm_error drop →
//     constraint-free shell → unverifiable under the constraint-count gate).
//
// --lift-samples=1 threads identically through all three transports so a stub
// miss is a hard drop (a single failed sample), matching the existing diagnostics
// parity fixtures.

// threeVerdictSpecContent is a single document with the checked paragraph first,
// the defective contradiction pair next, and the unverifiable (unseeded)
// paragraph last — so the document-order roster is
// [checked, defective, defective, unverifiable].
const threeVerdictSpecContent = "# Three verdicts\n\n" +
	"The system shall close idle sessions after 30 minutes.\n\n" +
	"The system shall respond to a request within 30 seconds of receipt.\n\n" +
	"The system shall respond to a request no sooner than 60 seconds after receipt.\n\n" +
	"The system shall do something the lifter has no fixture for.\n"

// threeVerdictStubs seeds the checked paragraph and BOTH halves of the
// contradiction pair; the fourth paragraph is deliberately ABSENT so the stub
// client returns a miss → an llm_error drop → an unverifiable verdict.
var threeVerdictStubs = map[string]liftFixture{
	"The system shall close idle sessions after 30 minutes.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "system", Action: "close_idle_session"},
		},
	},
	"The system shall respond to a request within 30 seconds of receipt.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "system", Action: "respond",
				Timing: &dsl.Timing{Bound: dsl.BoundWithin, MaxSec: intPtr(30)}},
		},
	},
	"The system shall respond to a request no sooner than 60 seconds after receipt.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "system", Action: "respond",
				Timing: &dsl.Timing{Bound: dsl.BoundAfter, MinSec: intPtr(60)}},
		},
	},
}

// TestThreeVerdictParagraphsParity is the headline paragraphs[] parity proof: a
// single document carrying all three verdicts renders an IDENTICAL, order-sensitive
// paragraphs[] roster on CLI, HTTP, and MCP. assertThreeWayParity runs the full
// oracle (which now includes assertParagraphsEqual) over every edge of the triangle,
// so a divergence on any paragraph field on any transport fails NAMING the index and
// the field.
func TestThreeVerdictParagraphsParity(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the contradiction half of the fixture requires it")
	}
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(specPath, []byte(threeVerdictSpecContent), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	stubDir := t.TempDir()
	// Seed only three of the four paragraphs; the fourth stays unseeded → drop.
	seedStubsFromContentSome(t, specPath, []byte(threeVerdictSpecContent), stubDir, threeVerdictStubs)

	opts := map[string]json.RawMessage{"lift_samples": json.RawMessage("1")}

	// CLI: a defect-bearing run exits 1 (defects dominate the coverage gate).
	cliEnv, cliCode := runCLICheckJSON(t, specPath, stubDir, "--lift-samples=1")
	if cliCode != exitDefects {
		t.Fatalf("CLI exit = %d, want %d (defects present)", cliCode, exitDefects)
	}
	// HTTP and MCP.
	ts := newTestServer(t, stubDir)
	srvEnv, status := postCheckEnvelopeDirect(t, ts, threeVerdictSpecContent, specPath, opts)
	if status != 200 {
		t.Fatalf("HTTP status = %d, want 200", status)
	}
	mcpEnv := runMCPCheckEnvelope(t, threeVerdictSpecContent, specPath, stubDir, opts)

	assertThreeWayParity(t, cliEnv, srvEnv, mcpEnv)

	// Guard against a vacuous pass: assert the roster actually carries all three
	// verdicts in document order on the CLI envelope (parity already proved the
	// other two transports match it field-for-field).
	if len(cliEnv.Paragraphs) != 4 {
		t.Fatalf("expected 4 paragraph entries, got %d: %+v", len(cliEnv.Paragraphs), cliEnv.Paragraphs)
	}
	want := []string{
		report.VerdictChecked,
		report.VerdictDefective,
		report.VerdictDefective,
		report.VerdictUnverifiable,
	}
	for i, w := range want {
		if cliEnv.Paragraphs[i].Verdict != w {
			t.Errorf("paragraphs[%d].verdict = %q, want %q\nfull roster: %+v",
				i, cliEnv.Paragraphs[i].Verdict, w, cliEnv.Paragraphs)
		}
	}
	// The unverifiable entry carries the drop's taxonomy reason.
	if cliEnv.Paragraphs[3].Reason == "" {
		t.Errorf("unverifiable paragraph must carry a reason, got empty: %+v", cliEnv.Paragraphs[3])
	}
}

// clean02FourSeeded seeds 4 of clean-02.md's 5 paragraphs with satisfiable,
// non-colliding obligations; the 5th ("log every authentication attempt") is
// left UNSEEDED so the stub client misses → an llm_error drop → a
// constraint-free shell → exactly ONE unverifiable paragraph. One of five
// dropped is 0.2 < the 0.5 coverage-loss threshold, so the run stays exit 0:
// the honesty SUMMARY must fire WITHOUT changing the clean exit code.
var clean02FourSeeded = map[string]liftFixture{
	"The system shall require a password of at least 12 characters.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "system", Action: "require_long_password"},
		},
	},
	"The system shall lock an account after 5 failed login attempts.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "system", Action: "lock_account"},
		},
	},
	"When an account is locked, the system shall notify the account owner by email.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "system", Action: "notify_owner"},
		},
	},
	"The system shall release a locked account after 1 hour.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "system", Action: "release_account"},
		},
	},
	// "The system shall log every authentication attempt." is intentionally
	// ABSENT → stub miss → unverifiable.
}

// TestRunCleanWithUnverifiableExitsZeroAndHonestSummary is the EXIT-CODE
// NON-REGRESSION + HONESTY-RULE end-to-end proof. A clean run
// (0 defects) carrying ONE unverifiable paragraph — below the 0.5 coverage gate
// (1/5) — must:
//
//   - exit 0 (the honesty summary is TEXT-PRESENTATION ONLY: it must NOT
//     introduce a new non-zero exit; the existing exit-4 gate is the SOLE
//     coverage gate and 1/5 does not trip it), AND
//   - print "consistent as lifted where checked; 1 paragraph(s) unverifiable" — NEVER a bare
//     "sound:" — because the tool must not claim soundness about prose it could
//     not see.
//
// This is the complement of TestRunHighCoverageLossExits4 (4/5 dropped → exit 4):
// same machinery, but here the drop fraction stays below the gate, isolating the
// claim that the per-paragraph honesty line did NOT change exit selection.
func TestRunCleanWithUnverifiableExitsZeroAndHonestSummary(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	specPath := "../../testdata/clean-02.md"
	stubDir := t.TempDir()
	seedStubsForSomeParagraphs(t, specPath, stubDir, clean02FourSeeded)

	var stdout, stderr bytes.Buffer
	code := run([]string{
		"check", "--format=text",
		"--cache-dir=" + t.TempDir(),
		"--stub-dir=" + stubDir,
		"--lift-samples=1",
		specPath,
	}, &stdout, &stderr)

	// EXIT NON-REGRESSION: a clean run with K unverifiable still exits 0 (NOT a
	// new non-zero), and the coverage gate did NOT trip (1/5 < 0.5).
	if code != exitOK {
		t.Fatalf("clean run with 1/5 unverifiable exit = %d, want %d (honesty summary must NOT change the exit code)\nstdout: %s\nstderr: %s",
			code, exitOK, stdout.String(), stderr.String())
	}
	if strings.Contains(stderr.String(), "high coverage loss") {
		t.Errorf("1/5 dropped must NOT trip the coverage gate, but stderr claimed high coverage loss: %q", stderr.String())
	}

	// HONESTY RULE: the exact phrasing, with K=1; and NEVER a bare "sound:".
	out := stdout.String()
	if !strings.Contains(out, "consistent as lifted where checked; 1 paragraph(s) unverifiable") {
		t.Errorf("honesty rule: want exact \"sound where checked; 1 paragraph(s) unverifiable\", got: %q", out)
	}
	if strings.Contains(out, "consistent as lifted: ") {
		t.Errorf("must NOT print a bare \"sound:\" when a paragraph is unverifiable: %q", out)
	}
}

// TestRunCleanWithUnverifiableEnvelopeHonestyInvariant is the ENVELOPE arm of the
// same clean+unverifiable run: --format json over the SAME fixture must exit 0
// AND emit a paragraphs[] roster that covers EVERY parsed paragraph (the honesty
// invariant — no paragraph silently missing from the roster), with exactly one
// unverifiable entry carrying a taxonomy reason and the rest checked. The roster
// length is pinned to the parsed-paragraph count so a regression that DROPPED a
// paragraph from the envelope (the silent-miss failure mode) fails loudly.
func TestRunCleanWithUnverifiableEnvelopeHonestyInvariant(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	specPath := "../../testdata/clean-02.md"
	stubDir := t.TempDir()
	seedStubsForSomeParagraphs(t, specPath, stubDir, clean02FourSeeded)

	env, code := runCLICheckJSON(t, specPath, stubDir, "--lift-samples=1")
	if code != exitOK {
		t.Fatalf("clean+unverifiable JSON run exit = %d, want %d", code, exitOK)
	}

	// HONESTY INVARIANT: the roster covers EVERY paragraph. clean-02.md has five
	// paragraphs; the envelope must list all five (no silent miss), and the
	// coverage-loss total must agree with the roster length.
	if len(env.Paragraphs) != 5 {
		t.Fatalf("roster must cover every paragraph (5), got %d: %+v", len(env.Paragraphs), env.Paragraphs)
	}
	if env.CoverageLoss.TotalParagraphs != len(env.Paragraphs) {
		t.Errorf("roster length (%d) must equal coverage_loss.total_paragraphs (%d) — no paragraph silently missing",
			len(env.Paragraphs), env.CoverageLoss.TotalParagraphs)
	}

	// Exactly one unverifiable, carrying a taxonomy reason; the rest checked; no
	// defects.
	if len(env.Defects) != 0 {
		t.Fatalf("clean fixture must have 0 defects, got %d", len(env.Defects))
	}
	var checked, unverifiable int
	var unverifiableReason string
	seen := map[string]bool{}
	for _, p := range env.Paragraphs {
		seen[p.ParagraphHash] = true
		switch p.Verdict {
		case report.VerdictChecked:
			checked++
		case report.VerdictUnverifiable:
			unverifiable++
			unverifiableReason = p.Reason
		case report.VerdictDefective:
			t.Errorf("no paragraph should be defective in a clean run, got one at %d-%d", p.StartLine, p.EndLine)
		}
	}
	if checked != 4 || unverifiable != 1 {
		t.Errorf("verdict mix = %d checked, %d unverifiable, want 4 + 1\nroster: %+v", checked, unverifiable, env.Paragraphs)
	}
	if unverifiableReason == "" {
		t.Errorf("the unverifiable paragraph must carry a taxonomy reason, got empty")
	}
	// Every roster entry has a non-empty hash (provenance intact — the honesty
	// feature is built on full-provenance shells, not blanks).
	for i, p := range env.Paragraphs {
		if p.ParagraphHash == "" {
			t.Errorf("paragraphs[%d] has an empty hash — provenance must survive on every roster entry", i)
		}
	}
}
