package main

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/report"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// THREE-TRANSPORT ONE-CONTRACT PARITY (MCP == HTTP == CLI)
// =======================================================
//
// parity_test.go proves CLI == HTTP: internal/check.Check is the single shared
// core and both transports render the SAME schema-v1 report.JSON envelope. The
// MCP `check` tool (cmd/nomos/mcp.go) is the THIRD transport over that same
// core. These tests extend the existing oracle (assertEnvelopesEqual, multiset
// defect/diagnostic comparison, generated_at normalized) to the MCP arm, so the
// load-bearing property is the full triangle:
//
//     MCP envelope == HTTP envelope == CLI envelope
//
// for the SAME spec + SAME options + SAME stub fixtures. They reuse — never
// duplicate — the CLI/HTTP helpers (runCLICheckJSON, postCheckEnvelopeDirect),
// the fixtures (cleanSpecContent / contradictionSpecContent / the diagnostics
// fixture), and the parity oracle. The only new surface is the MCP driver.
//
// If MCP diverges from CLI/HTTP on any field, assertEnvelopesEqual fails NAMING
// the field and the values — the "fail_task naming the field" contract carried
// across to the third transport.

// runMCPCheckEnvelope drives the REAL MCP `check` tool Handle — the exact tool
// runMCP registers (checkTool over a stub-backed LLMClient and a fresh cache) —
// for the given content / source_file / options, and returns the parsed schema-v1
// envelope. It deliberately calls tool.Handle directly rather than reimplementing
// mapCheckOptions+check.Check+report.JSON, so the test exercises mcp.go's ACTUAL
// envelope construction. A direct-Handle transport error or an isError:true
// result is a hard failure: on the parity inputs the tool must produce a data
// envelope, exactly as HTTP returns 200 and the CLI exits with data.
func runMCPCheckEnvelope(t *testing.T, content, sourceFile, stubDir string, options map[string]json.RawMessage) report.JSONEnvelope {
	t.Helper()
	tool := checkTool(&lift.StubClient{StubDir: stubDir}, t.TempDir())

	args, err := json.Marshal(checkToolArgs{
		Content:    content,
		SourceFile: sourceFile,
		Options:    options,
	})
	if err != nil {
		t.Fatalf("marshal MCP tool args: %v", err)
	}

	res, err := tool.Handle(context.Background(), args)
	if err != nil {
		t.Fatalf("MCP check tool returned a transport error: %v", err)
	}
	if res.IsError {
		t.Fatalf("MCP check tool returned isError:true on a parity input (defects/diagnostics are DATA): %+v", res.Content)
	}
	return envelopeFromResult(t, blocksOf(res.Content))
}

// --- Three-way parity 1: clean spec → MCP == HTTP == CLI empty envelope. ---

// TestThreeWayParityCleanSpec is the floor of the three-transport contract: a
// clean spec renders the SAME envelope on CLI, HTTP, and MCP — schema_version,
// empty defects[], present-but-empty diagnostics[], identical coverage_loss
// (high=false). If even the empty envelope diverges on the third transport,
// every run does.
func TestThreeWayParityCleanSpec(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(specPath, []byte(cleanSpecContent), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, specPath, []byte(cleanSpecContent), stubDir, cleanStubs)

	// CLI.
	cliEnv, cliCode := runCLICheckJSON(t, specPath, stubDir)
	if cliCode != exitOK {
		t.Fatalf("CLI clean spec exit = %d, want %d", cliCode, exitOK)
	}
	// HTTP — same content, same source_file (the CLI's path), default options.
	ts := newTestServer(t, stubDir)
	srvEnv, status := postCheckEnvelopeDirect(t, ts, cleanSpecContent, specPath, nil)
	if status != 200 {
		t.Fatalf("HTTP clean spec status = %d, want 200", status)
	}
	// MCP — same content, same source_file, default options, via the real Handle.
	mcpEnv := runMCPCheckEnvelope(t, cleanSpecContent, specPath, stubDir, nil)

	assertThreeWayParity(t, cliEnv, srvEnv, mcpEnv)

	// Guard against a both/all-broke-identically regression: assert the agreed shape.
	if len(mcpEnv.Defects) != 0 {
		t.Errorf("clean spec: MCP defects = %d, want 0", len(mcpEnv.Defects))
	}
	if mcpEnv.Diagnostics == nil {
		t.Errorf("clean spec: MCP diagnostics must be present (non-nil)")
	}
	if mcpEnv.CoverageLoss.High {
		t.Errorf("clean spec: MCP coverage_loss.high should be false")
	}
}

// --- Three-way parity 2: contradiction → MCP == HTTP == CLI defect envelope. ---

// TestThreeWayParityContradiction is the headline defect-bearing proof: a spec
// WITH a contradiction renders an identical envelope on all three transports.
// HTTP is 200, MCP is isError:false (defects are DATA on both), and the single
// contradiction defect — kind, both source spans, confidence — agrees across CLI,
// HTTP, and MCP.
func TestThreeWayParityContradiction(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; contradiction check requires it")
	}
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(specPath, []byte(contradictionSpecContent), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, specPath, []byte(contradictionSpecContent), stubDir, contradictionDeadlineStubs)

	cliEnv, cliCode := runCLICheckJSON(t, specPath, stubDir)
	if cliCode != exitDefects {
		t.Fatalf("CLI contradiction exit = %d, want %d (defects)", cliCode, exitDefects)
	}
	ts := newTestServer(t, stubDir)
	srvEnv, status := postCheckEnvelopeDirect(t, ts, contradictionSpecContent, specPath, nil)
	if status != 200 {
		t.Fatalf("HTTP contradiction status = %d, want 200 (defects are data)", status)
	}
	mcpEnv := runMCPCheckEnvelope(t, contradictionSpecContent, specPath, stubDir, nil)

	assertThreeWayParity(t, cliEnv, srvEnv, mcpEnv)

	// Guard against a vacuous all-empty pass: MCP must actually carry the defect.
	if len(mcpEnv.Defects) == 0 {
		t.Fatalf("expected a contradiction defect on the MCP transport, got none")
	}
	if mcpEnv.Defects[0].Kind != "contradiction" {
		t.Errorf("MCP defect kind = %q, want contradiction", mcpEnv.Defects[0].Kind)
	}
	if len(mcpEnv.Defects[0].SourceSpans) != 2 {
		t.Errorf("MCP contradiction should cite 2 source spans, got %d: %+v",
			len(mcpEnv.Defects[0].SourceSpans), mcpEnv.Defects[0].SourceSpans)
	}
}

// --- Three-way parity 3: coverage-loss / diagnostics → MCP == HTTP == CLI. ---

// TestThreeWayParityCoverageLossDiagnostics drives the diagnostics + coverage-loss
// path through all THREE transports on the same partially-seeded spec and asserts
// the envelopes agree on the FULL diagnostics[] family AND on coverage_loss
// (total/distinct/threshold/high). This is the partiality contract carried to the
// MCP arm: an MCP consumer learns the run was partial exactly as a CLI/HTTP
// consumer does, including coverage_loss.high.
//
// Fixture mirrors TestParityCoverageLossDiagnosticsCLIvsServer: 4 paragraphs; P1
// is multi-modal seeded with ZERO constraints → advisory lift_incomplete; P2..P4
// unseeded → stub-miss llm_error drops. 3/4 distinct dropped (>0.5) →
// coverage_loss.high. lift_samples=1 threads identically through all three so a
// stub miss is a hard drop.
func TestThreeWayParityCoverageLossDiagnostics(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.md")
	spec := "# Diagnostics parity fixture\n\n" +
		"The system shall log every request and shall retain logs for 90 days and must encrypt them at rest.\n\n" +
		"The system shall require a password of at least 12 characters.\n\n" +
		"The system shall lock an account after 5 failed login attempts.\n\n" +
		"The system shall release a locked account after 1 hour.\n"
	if err := os.WriteFile(specPath, []byte(spec), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}

	multiModal := "The system shall log every request and shall retain logs for 90 days and must encrypt them at rest."
	stubDir := t.TempDir()
	seedStubsFromContentSome(t, specPath, []byte(spec), stubDir, map[string]liftFixture{
		multiModal: {Constraints: nil},
	})

	// CLI: --lift-samples=1 so a stub miss is a hard drop.
	cliEnv, cliCode := runCLICheckJSON(t, specPath, stubDir, "--lift-samples=1")
	if cliCode != exitCoverageLoss {
		t.Fatalf("CLI exit = %d, want %d (coverage loss)", cliCode, exitCoverageLoss)
	}
	// HTTP: same lift_samples=1 option.
	ts := newTestServer(t, stubDir)
	srvEnv, status := postCheckEnvelopeDirect(t, ts, spec, specPath, map[string]json.RawMessage{
		"lift_samples": json.RawMessage("1"),
	})
	if status != 200 {
		t.Fatalf("HTTP status = %d, want 200 (coverage loss is data)", status)
	}
	// MCP: same lift_samples=1 option threaded through the shared mapCheckOptions.
	mcpEnv := runMCPCheckEnvelope(t, spec, specPath, stubDir, map[string]json.RawMessage{
		"lift_samples": json.RawMessage("1"),
	})

	assertThreeWayParity(t, cliEnv, srvEnv, mcpEnv)

	// Guard against a vacuous pass: MCP must carry the diagnostics and the high flag.
	if len(mcpEnv.Diagnostics) == 0 {
		t.Fatalf("expected diagnostics on the MCP transport, got none")
	}
	if !mcpEnv.CoverageLoss.High {
		t.Errorf("MCP coverage_loss.high = false, want true (3/4 dropped)")
	}
	if mcpEnv.CoverageLoss.DistinctDropped != 3 {
		t.Errorf("MCP coverage_loss.distinct_dropped = %d, want 3 (advisory excluded)",
			mcpEnv.CoverageLoss.DistinctDropped)
	}
	advisory := 0
	for _, d := range mcpEnv.Diagnostics {
		if d.Advisory {
			advisory++
		}
	}
	if advisory != 1 {
		t.Errorf("MCP: expected exactly 1 advisory diagnostic (lift_incomplete), got %d", advisory)
	}
}

// --- Three-way parity 4: option override threads identically through all three. ---

// TestThreeWayParityOptionOverride proves the OPTION channel reaches parity on
// the MCP arm too: the same normative_gate override, passed as a CLI flag, an
// HTTP option, and an MCP option, produces the same envelope on all three — both
// with the gate ON (contradiction suppressed → empty) and OFF (contradiction
// present → non-empty). The gate-OFF arm proves the option actually MOVED the
// result on all three transports, not a both/all-empty vacuous pass.
func TestThreeWayParityOptionOverride(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; contradiction check requires it")
	}
	dir := t.TempDir()
	specPath := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(specPath, []byte(gateSpecContent), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, specPath, []byte(gateSpecContent), stubDir, gateStubs)
	ts := newTestServer(t, stubDir)

	// gate ON → contradiction suppressed → empty defects on all three.
	cliOn, _ := runCLICheckJSON(t, specPath, stubDir, "--normative-gate=on")
	srvOn, statusOn := postCheckEnvelopeDirect(t, ts, gateSpecContent, specPath, map[string]json.RawMessage{
		"normative_gate": json.RawMessage("true"),
	})
	if statusOn != 200 {
		t.Fatalf("HTTP gate-on status = %d, want 200", statusOn)
	}
	mcpOn := runMCPCheckEnvelope(t, gateSpecContent, specPath, stubDir, map[string]json.RawMessage{
		"normative_gate": json.RawMessage("true"),
	})
	assertThreeWayParity(t, cliOn, srvOn, mcpOn)

	// gate OFF → contradiction present → identical non-empty defects on all three.
	cliOff, _ := runCLICheckJSON(t, specPath, stubDir, "--normative-gate=off")
	srvOff, statusOff := postCheckEnvelopeDirect(t, ts, gateSpecContent, specPath, map[string]json.RawMessage{
		"normative_gate": json.RawMessage("false"),
	})
	if statusOff != 200 {
		t.Fatalf("HTTP gate-off status = %d, want 200", statusOff)
	}
	mcpOff := runMCPCheckEnvelope(t, gateSpecContent, specPath, stubDir, map[string]json.RawMessage{
		"normative_gate": json.RawMessage("false"),
	})
	assertThreeWayParity(t, cliOff, srvOff, mcpOff)

	// The option actually moved the result on the MCP transport (not all-empty).
	if len(mcpOff.Defects) == 0 {
		t.Fatalf("gate off: expected the contradiction to surface on MCP, got 0 defects")
	}
	if len(mcpOn.Defects) >= len(mcpOff.Defects) {
		t.Errorf("normative_gate=on must suppress the contradiction on MCP: on=%d off=%d defects",
			len(mcpOn.Defects), len(mcpOff.Defects))
	}
}

// assertThreeWayParity asserts MCP == HTTP == CLI by running the existing
// pairwise oracle on every edge of the triangle. assertEnvelopesEqual is
// symmetric and field-naming, so three pairwise checks pin down which transport
// diverges on which field (e.g. CLI==HTTP passing but CLI==MCP failing localizes
// the break to the MCP arm). By transitivity, all-three-pass ⇒ one envelope.
func assertThreeWayParity(t *testing.T, cli, http, mcp report.JSONEnvelope) {
	t.Helper()
	// CLI vs HTTP — the existing two-transport contract still holds.
	assertEnvelopesEqual(t, cli, http)
	// CLI vs MCP — the new third-transport edge.
	assertEnvelopesEqual(t, cli, mcp)
	// HTTP vs MCP — closes the triangle (and catches a break that happened to
	// agree with CLI on one field but not the other two).
	assertEnvelopesEqual(t, http, mcp)
}

// --- STDOUT purity (end-to-end) for a DEFECT-bearing session. ---

// TestMCPDefectSessionStdoutPurity confirms STDOUT PURITY holds end-to-end even
// when the tools/call result carries DATA (a contradiction): a full scripted
// session through runMCP — initialize → notifications/initialized → tools/call
// check on a contradiction-bearing stub spec — writes ONLY JSON-RPC lines to
// stdout, the tools/call result is isError:false (defects are data), and its
// envelope carries the contradiction. The TestMCPRunSessionStdoutPurity covers
// the clean-session purity; this extends it to the defect path, where an
// implementation that leaked the report to os.Stdout would corrupt the stream.
func TestMCPDefectSessionStdoutPurity(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; contradiction check requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(contradictionSpecContent), stubDir, contradictionDeadlineStubs)

	contentJSON, _ := json.Marshal(contradictionSpecContent)
	session := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"check","arguments":{"content":` + string(contentJSON) + `}}}`,
	}, "\n") + "\n"

	stdoutRaw := runScriptedMCP(t, stubDir, session)

	// STDOUT PURITY: every non-blank stdout line must be valid JSON-RPC 2.0.
	var lines []rpcLine
	sc := bufio.NewScanner(strings.NewReader(stdoutRaw))
	sc.Buffer(make([]byte, 0, 64*1024), 16<<20)
	for sc.Scan() {
		raw := sc.Bytes()
		if len(strings.TrimSpace(string(raw))) == 0 {
			continue
		}
		var line rpcLine
		if err := json.Unmarshal(raw, &line); err != nil {
			t.Fatalf("stdout carried a non-JSON-RPC line (protocol corruption): %q\nfull stdout:\n%s", raw, stdoutRaw)
		}
		if line.JSONRPC != "2.0" {
			t.Errorf("stdout line is not JSON-RPC 2.0: %q", raw)
		}
		lines = append(lines, line)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan stdout: %v", err)
	}

	// Two requests (ids 1,2) → exactly two responses; the notification gets none.
	if len(lines) != 2 {
		t.Fatalf("expected 2 response lines (notification gets none), got %d:\n%s", len(lines), stdoutRaw)
	}

	// tools/call (id 2): isError:false, envelope carries the contradiction.
	var callResult struct {
		Content []contentBlock `json:"content"`
		IsError bool           `json:"isError"`
	}
	if err := json.Unmarshal(lines[1].Result, &callResult); err != nil {
		t.Fatalf("tools/call result not decodable: %v", err)
	}
	if callResult.IsError {
		t.Errorf("defect-bearing tools/call must be isError:false (defects are data)")
	}
	env := envelopeFromResult(t, callResult.Content)
	if len(env.Defects) == 0 {
		t.Fatalf("defect session: tools/call envelope carried no defects")
	}
	if env.Defects[0].Kind != "contradiction" {
		t.Errorf("defect session: defect kind = %q, want contradiction", env.Defects[0].Kind)
	}
}
