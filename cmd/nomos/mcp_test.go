package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/mcp"
	"github.com/to-lose-letrec/nomos/internal/report"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// TestMCPCheckToolCleanSpec: the check tool on a stub-backed clean spec returns
// isError:false and a single text Content block that parses as a schema-v1
// envelope with zero defects.
func TestMCPCheckToolCleanSpec(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(cleanSpecContent), stubDir, cleanStubs)
	tool := checkTool(&lift.StubClient{StubDir: stubDir}, t.TempDir())

	args, _ := json.Marshal(checkToolArgs{Content: cleanSpecContent})
	res, err := tool.Handle(context.Background(), args)
	if err != nil {
		t.Fatalf("Handle returned a transport error: %v", err)
	}
	if res.IsError {
		t.Fatalf("clean spec must be isError:false, got true: %+v", res.Content)
	}
	env := envelopeFromResult(t, blocksOf(res.Content))
	if env.SchemaVersion != "v1" {
		t.Errorf("schema_version = %q, want v1", env.SchemaVersion)
	}
	if len(env.Defects) != 0 {
		t.Errorf("clean spec: defects = %d, want 0", len(env.Defects))
	}
	if env.Diagnostics == nil {
		t.Errorf("diagnostics must be present (non-nil)")
	}
}

// TestMCPCheckToolDefectBearingSpec: a contradiction-bearing spec returns
// isError:FALSE (defects are DATA) with the contradiction in defects[].
func TestMCPCheckToolDefectBearingSpec(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; contradiction check requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(contradictionSpecContent), stubDir, contradictionDeadlineStubs)
	tool := checkTool(&lift.StubClient{StubDir: stubDir}, t.TempDir())

	args, _ := json.Marshal(checkToolArgs{Content: contradictionSpecContent})
	res, err := tool.Handle(context.Background(), args)
	if err != nil {
		t.Fatalf("Handle returned a transport error: %v", err)
	}
	if res.IsError {
		t.Fatalf("a defect-bearing spec must be isError:false, got true: %+v", res.Content)
	}
	env := envelopeFromResult(t, blocksOf(res.Content))
	if len(env.Defects) == 0 {
		t.Fatalf("expected a contradiction defect, got none")
	}
	if env.Defects[0].Kind != "contradiction" {
		t.Errorf("defect kind = %q, want contradiction", env.Defects[0].Kind)
	}
}

// TestMCPCheckToolMissingContent: empty/missing content → isError:true with the
// "content is required" message.
func TestMCPCheckToolMissingContent(t *testing.T) {
	tool := checkTool(&lift.StubClient{StubDir: t.TempDir()}, t.TempDir())
	res, err := tool.Handle(context.Background(), json.RawMessage(`{"source_file":"x.md"}`))
	if err != nil {
		t.Fatalf("Handle returned a transport error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("missing content must be isError:true")
	}
	if len(res.Content) == 0 || !strings.Contains(res.Content[0].Text, "content is required") {
		t.Errorf("expected \"content is required\" message, got: %+v", res.Content)
	}
}

// TestMCPCheckToolBadOption: an unknown option key → isError:true (the shared
// allowlist rejects it), BEFORE the pipeline runs.
func TestMCPCheckToolBadOption(t *testing.T) {
	tool := checkTool(&lift.StubClient{StubDir: t.TempDir()}, t.TempDir())
	res, err := tool.Handle(context.Background(), json.RawMessage(`{"content":"x","options":{"no_such_option":true}}`))
	if err != nil {
		t.Fatalf("Handle returned a transport error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("unknown option must be isError:true")
	}
	if len(res.Content) == 0 || !strings.Contains(res.Content[0].Text, "no_such_option") {
		t.Errorf("error should name the offending key, got: %+v", res.Content)
	}
}

// envelopeFromResult asserts a tool result carries exactly one text Content
// block whose body parses as a schema-v1 envelope, and returns it. It accepts
// the (type, text) pairs decoded from either a direct mcp.ToolResult or a
// wire-decoded tools/call result.
func envelopeFromResult(t *testing.T, blocks []contentBlock) report.JSONEnvelope {
	t.Helper()
	if len(blocks) != 1 {
		t.Fatalf("expected exactly one content block, got %d", len(blocks))
	}
	if blocks[0].Type != "text" {
		t.Errorf("content type = %q, want text", blocks[0].Type)
	}
	var env report.JSONEnvelope
	if err := json.Unmarshal([]byte(blocks[0].Text), &env); err != nil {
		t.Fatalf("content text is not a valid envelope: %v\ntext: %s", err, blocks[0].Text)
	}
	return env
}

// contentBlock is the (type, text) pair shared by the direct-Handle path
// (mapped from mcp.Content) and the wire-decoded tools/call result.
type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// blocksOf maps mcp.Content slices onto the test's contentBlock shape.
func blocksOf(content []mcp.Content) []contentBlock {
	out := make([]contentBlock, len(content))
	for i, c := range content {
		out[i] = contentBlock{Type: c.Type, Text: c.Text}
	}
	return out
}

// --- full scripted session through runMCP over swapped stdin/stdout ---

// rpcLine is a parsed JSON-RPC response line. Result/Error are left raw so the
// test can inspect the shape it cares about per method.
type rpcLine struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

// TestMCPRunSessionStdoutPurity drives a complete scripted session through
// runMCP — initialize → notifications/initialized → tools/list → tools/call
// check on a clean stub-backed spec — by swapping os.Stdin/os.Stdout for pipes,
// the way a real MCP host spawns the process. It asserts:
//   - the handshake, tools/list (check present), and tools/call all succeed;
//   - the tools/call result envelope is a valid schema-v1 envelope;
//   - STDOUT PURITY: every non-blank line on stdout is valid JSON-RPC (no stray
//     diagnostic / log line leaked into the protocol channel).
func TestMCPRunSessionStdoutPurity(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(cleanSpecContent), stubDir, cleanStubs)

	// The scripted client session: one object per line, newline-delimited.
	contentJSON, _ := json.Marshal(cleanSpecContent)
	session := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"check","arguments":{"content":` + string(contentJSON) + `}}}`,
	}, "\n") + "\n"

	stdoutRaw := runScriptedMCP(t, stubDir, session)

	// STDOUT PURITY: every non-blank stdout line must be valid JSON-RPC.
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

	// Three requests (ids 1,2,3) → exactly three responses; the notification
	// gets none.
	if len(lines) != 3 {
		t.Fatalf("expected 3 response lines (notification gets none), got %d:\n%s", len(lines), stdoutRaw)
	}

	// tools/list (id 2) advertises the check tool.
	var listResult struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(lines[1].Result, &listResult); err != nil {
		t.Fatalf("tools/list result not decodable: %v", err)
	}
	if !hasTool(listResult.Tools, "check") {
		t.Errorf("tools/list must advertise the check tool, got %+v", listResult.Tools)
	}

	// tools/call (id 3) returns a result whose first content block is a
	// schema-v1 envelope.
	var callResult struct {
		Content []contentBlock `json:"content"`
		IsError bool           `json:"isError"`
	}
	if err := json.Unmarshal(lines[2].Result, &callResult); err != nil {
		t.Fatalf("tools/call result not decodable: %v", err)
	}
	if callResult.IsError {
		t.Errorf("clean spec tools/call must be isError:false")
	}
	env := envelopeFromResult(t, callResult.Content)
	if env.SchemaVersion != "v1" {
		t.Errorf("tools/call envelope schema_version = %q, want v1", env.SchemaVersion)
	}
	if len(env.Defects) != 0 {
		t.Errorf("clean spec via tools/call: defects = %d, want 0", len(env.Defects))
	}
}

func hasTool(tools []struct {
	Name string `json:"name"`
}, name string) bool {
	for _, tl := range tools {
		if tl.Name == name {
			return true
		}
	}
	return false
}

// runScriptedMCP swaps os.Stdin/os.Stdout for OS pipes, runs runMCP with the
// given session bytes fed on stdin, and returns everything runMCP wrote to
// stdout. Stderr is captured separately to a buffer so any startup logging does
// NOT contaminate the stdout capture (and the test can ignore it). The swap is
// restored on return.
func runScriptedMCP(t *testing.T, stubDir, session string) string {
	t.Helper()

	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}

	origIn, origOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = inR, outW
	t.Cleanup(func() { os.Stdin, os.Stdout = origIn, origOut })

	// Drain stdout concurrently so a full pipe buffer cannot deadlock runMCP.
	captured := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, outR)
		captured <- buf.String()
	}()

	// Feed the session and close stdin so Serve sees EOF and returns.
	go func() {
		_, _ = io.WriteString(inW, session)
		_ = inW.Close()
	}()

	var stderr bytes.Buffer
	code := runMCP([]string{"--llm-backend", "stub", "--stub-dir", stubDir, "--cache-dir", t.TempDir()}, io.Discard, &stderr)

	// runMCP has returned (Serve hit EOF); close the write end so the drain
	// goroutine sees EOF and the capture completes.
	_ = outW.Close()
	out := <-captured

	if code != exitOK {
		t.Fatalf("runMCP exit code = %d, want 0; stderr:\n%s", code, stderr.String())
	}
	return out
}

// --- signal-derived-context shutdown wiring (mcp.go) ---
//
// runMCP wraps its protocol loop in a signal.NotifyContext(SIGINT/SIGTERM) and
// passes that ctx to mcp.Serve, which checks ctx.Err() between scanned lines and
// returns ctx.Err() on cancellation. We cannot fire a real SIGTERM at the test
// process (it would kill the runner), so we prove the two halves of the wiring
// that the signal drives:
//   - mcp.Serve, given an already-cancelled ctx, returns context.Canceled
//     PROMPTLY (does not hang) even with more input pending on the reader; this
//     is exactly what a delivered signal causes.
//   - runMCP, given a clean EOF on stdin (parent closes the pipe), exits 0 — the
//     non-signal teardown path — which the stdout-purity test above also covers,
//     reaffirmed here as the contrast case.

// TestMCPServeCancelledContextReturnsPromptly asserts that a cancelled context
// stops mcp.Serve's loop cleanly with ctx.Err() and does not hang, even when the
// reader still has buffered input the loop would otherwise process. This is the
// behaviour runMCP's signal.NotifyContext relies on for a clean signal-driven
// shutdown.
func TestMCPServeCancelledContextReturnsPromptly(t *testing.T) {
	// A non-empty reader: were the loop not honouring cancellation, it would
	// happily dispatch these lines. The cancelled ctx must short-circuit first.
	in := strings.NewReader(strings.Repeat(
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n", 100))
	var out bytes.Buffer

	srv := mcp.Server{Name: "nomos-test", Version: "test", Tools: nil}

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel BEFORE Serve runs, simulating a signal already delivered.

	done := make(chan error, 1)
	go func() { done <- mcp.Serve(ctx, in, &out, srv) }()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("mcp.Serve(cancelled ctx) = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("mcp.Serve did not return promptly on a cancelled context (hang)")
	}
}

// TestMCPServeContextCancelledMidStreamReturns proves cancellation observed
// BETWEEN messages (the real signal timing: a request was just handled, then the
// signal arrives) terminates the loop with ctx.Err() rather than continuing to
// process the next line. We gate cancellation on the first tool call so the
// cancel happens strictly between two messages.
func TestMCPServeContextCancelledMidStreamReturns(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())

	// A tool whose handler cancels the context the first time it runs. After it
	// returns, mcp.Serve loops back, observes ctx.Err(), and must return — the
	// SECOND identical request line must never be dispatched.
	calls := 0
	tool := mcp.Tool{
		Name:        "trip",
		Description: "cancels the context on first call",
		InputSchema: json.RawMessage(`{"type":"object"}`),
		Handle: func(_ context.Context, _ json.RawMessage) (mcp.ToolResult, error) {
			calls++
			cancel()
			return mcp.ToolResult{Content: []mcp.Content{{Type: "text", Text: "ok"}}}, nil
		},
	}
	srv := mcp.Server{Name: "nomos-test", Version: "test", Tools: []mcp.Tool{tool}}

	// Two identical tool calls. The first runs and cancels; the loop must stop
	// before dispatching the second.
	line := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"trip","arguments":{}}}` + "\n"
	in := strings.NewReader(line + line)
	var out bytes.Buffer

	done := make(chan error, 1)
	go func() { done <- mcp.Serve(ctx, in, &out, srv) }()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("mcp.Serve = %v, want context.Canceled after mid-stream cancel", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("mcp.Serve did not return after mid-stream cancellation (hang)")
	}
	if calls != 1 {
		t.Errorf("tool dispatched %d times, want 1 (loop must stop on ctx cancel before the 2nd line)", calls)
	}
}

// TestRunMCPCleanEOFExitsZero asserts the NON-signal teardown contrast: when the
// parent closes stdin (clean EOF) rather than sending a signal, runMCP's
// mcp.Serve returns nil and runMCP exits 0. This pins that the signal-derived
// ctx wrapping did not turn a normal EOF into an error exit.
func TestRunMCPCleanEOFExitsZero(t *testing.T) {
	// Empty session: nothing but immediate EOF on stdin. No z3 needed (no tool
	// call), so this runs everywhere.
	out := runScriptedMCP(t, t.TempDir(), "")
	// runScriptedMCP already asserts exit code 0; a clean-EOF session writes no
	// protocol lines.
	if strings.TrimSpace(out) != "" {
		t.Errorf("clean-EOF session should write nothing to stdout, got:\n%s", out)
	}
}
