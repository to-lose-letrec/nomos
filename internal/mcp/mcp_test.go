package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// testServer builds a Server with a single "echo" tool that returns its
// arguments as text, plus an optional error-returning "boom" tool.
func testServer() Server {
	return Server{
		Name:    "nomos-test",
		Version: "9.9.9",
		Tools: []Tool{
			{
				Name:        "echo",
				Description: "echoes its arguments",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"msg":{"type":"string"}}}`),
				Handle: func(_ context.Context, args json.RawMessage) (ToolResult, error) {
					return ToolResult{Content: []Content{{Type: "text", Text: string(args)}}}, nil
				},
			},
			{
				Name:        "boom",
				Description: "always fails",
				InputSchema: json.RawMessage(`{}`),
				Handle: func(_ context.Context, _ json.RawMessage) (ToolResult, error) {
					return ToolResult{}, errors.New("kaboom")
				},
			},
			{
				Name:        "panic",
				Description: "panics in its handler",
				InputSchema: json.RawMessage(`{}`),
				Handle: func(_ context.Context, _ json.RawMessage) (ToolResult, error) {
					panic("handler exploded")
				},
			},
		},
	}
}

// run feeds input through Serve and returns the decoded response lines. It
// asserts Serve itself returned nil (clean EOF).
func run(t *testing.T, input string) []response {
	t.Helper()
	var out bytes.Buffer
	if err := Serve(context.Background(), strings.NewReader(input), &out, testServer()); err != nil {
		t.Fatalf("Serve returned error: %v", err)
	}
	return decodeLines(t, out.Bytes())
}

// decodeLines splits output on newlines and unmarshals each non-empty line,
// asserting it is compact (no embedded newline already guaranteed by the split,
// but we also reject any internal whitespace newline within a token).
func decodeLines(t *testing.T, b []byte) []response {
	t.Helper()
	var resps []response
	for _, raw := range bytes.Split(b, []byte{'\n'}) {
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var r response
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatalf("output line is not valid JSON: %q: %v", raw, err)
		}
		resps = append(resps, r)
	}
	return resps
}

func TestInitializeReturnsCapabilitiesAndServerInfo(t *testing.T) {
	resps := run(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	if len(resps) != 1 {
		t.Fatalf("want 1 response, got %d", len(resps))
	}

	var result struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    struct {
			Tools *struct{} `json:"tools"`
		} `json:"capabilities"`
		ServerInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(resps[0].Result, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}

	if result.ProtocolVersion != "2025-06-18" {
		t.Errorf("protocolVersion = %q, want echoed 2025-06-18", result.ProtocolVersion)
	}
	if result.Capabilities.Tools == nil {
		t.Errorf("capabilities.tools missing; want an (empty) object")
	}
	if result.ServerInfo.Name != "nomos-test" || result.ServerInfo.Version != "9.9.9" {
		t.Errorf("serverInfo = %+v, want name=nomos-test version=9.9.9", result.ServerInfo)
	}
}

func TestInitializeEchoesSupportedVersionAndFallsBack(t *testing.T) {
	// A supported-but-older version is echoed.
	resps := run(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`)
	if got := protocolVersionOf(t, resps[0]); got != "2024-11-05" {
		t.Errorf("supported version: protocolVersion = %q, want 2024-11-05", got)
	}

	// An unknown version falls back to our latest (first in the supported set).
	resps = run(t, `{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)
	if got := protocolVersionOf(t, resps[0]); got != supportedProtocolVersions[0] {
		t.Errorf("unknown version: protocolVersion = %q, want fallback %q", got, supportedProtocolVersions[0])
	}
}

func protocolVersionOf(t *testing.T, r response) string {
	t.Helper()
	var result struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := json.Unmarshal(r.Result, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	return result.ProtocolVersion
}

func TestNotificationInitializedProducesZeroOutput(t *testing.T) {
	var out bytes.Buffer
	in := strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if err := Serve(context.Background(), in, &out, testServer()); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("notification produced %d output bytes, want 0: %q", out.Len(), out.String())
	}
}

func TestToolsListReturnsRegisteredToolWithSchema(t *testing.T) {
	resps := run(t, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if len(resps) != 1 {
		t.Fatalf("want 1 response, got %d", len(resps))
	}

	var result struct {
		Tools []toolDescriptor `json:"tools"`
	}
	if err := json.Unmarshal(resps[0].Result, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if len(result.Tools) != 3 {
		t.Fatalf("want 3 tools, got %d", len(result.Tools))
	}
	echo := result.Tools[0]
	if echo.Name != "echo" {
		t.Errorf("first tool name = %q, want echo", echo.Name)
	}
	if echo.Description != "echoes its arguments" {
		t.Errorf("description = %q", echo.Description)
	}
	// The advertised inputSchema must round-trip the registered schema.
	var schema map[string]any
	if err := json.Unmarshal(echo.InputSchema, &schema); err != nil {
		t.Fatalf("inputSchema not valid JSON: %v", err)
	}
	if schema["type"] != "object" {
		t.Errorf("inputSchema.type = %v, want object", schema["type"])
	}
}

func TestToolsCallDispatchesAndReturnsResult(t *testing.T) {
	resps := run(t, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"echo","arguments":{"msg":"hi"}}}`)
	if len(resps) != 1 {
		t.Fatalf("want 1 response, got %d", len(resps))
	}

	var result ToolResult
	if err := json.Unmarshal(resps[0].Result, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if result.IsError {
		t.Errorf("isError = true, want false for a successful call")
	}
	if len(result.Content) != 1 || result.Content[0].Type != "text" {
		t.Fatalf("content = %+v, want one text block", result.Content)
	}
	// The echo tool returns its raw arguments; confirm the dispatch passed them.
	if !strings.Contains(result.Content[0].Text, `"msg":"hi"`) {
		t.Errorf("echoed text = %q, want it to contain the arguments", result.Content[0].Text)
	}
}

func TestToolsCallHandleErrorBecomesIsErrorResult(t *testing.T) {
	resps := run(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"boom","arguments":{}}}`)
	if len(resps) != 1 {
		t.Fatalf("want 1 response, got %d", len(resps))
	}
	// A Handle error must NOT be a JSON-RPC transport error.
	if resps[0].Error != nil {
		t.Fatalf("got JSON-RPC error %+v, want an isError result", resps[0].Error)
	}
	var result ToolResult
	if err := json.Unmarshal(resps[0].Result, &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if !result.IsError {
		t.Errorf("isError = false, want true for a failing Handle")
	}
	if len(result.Content) != 1 || result.Content[0].Text != "kaboom" {
		t.Errorf("content = %+v, want the error message as text", result.Content)
	}
}

func TestToolsCallPanicBecomesInternalError(t *testing.T) {
	// The panic firewall: a handler that panics must NOT crash the Serve loop /
	// process. dispatch must return normally with a clean JSON-RPC internal
	// error, recovered per call.
	req := []byte(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"panic","arguments":{}}}`)
	resp, write := dispatch(context.Background(), req, testServer())
	if !write {
		t.Fatalf("dispatch suppressed the response for a request with an id")
	}
	if resp.Error == nil {
		t.Fatalf("want a JSON-RPC error, got result %s", resp.Result)
	}
	if resp.Error.Code != codeInternalError {
		t.Errorf("error code = %d, want %d (internal error)", resp.Error.Code, codeInternalError)
	}
	// The message must be generic — it may name the tool, but must not leak the
	// panic value or a stack trace.
	if strings.Contains(resp.Error.Message, "handler exploded") {
		t.Errorf("error message leaks the panic value: %q", resp.Error.Message)
	}
	if !strings.Contains(resp.Error.Message, "panic") {
		t.Errorf("error message = %q, want it to name the panic tool", resp.Error.Message)
	}
	// The id must be echoed.
	if string(resp.ID) != "3" {
		t.Errorf("response id = %s, want 3", resp.ID)
	}
}

func TestServerSurvivesPanicAndHandlesNextRequest(t *testing.T) {
	// Per-call recovery: a panicking tool-call must not poison the loop. The
	// request after the panic must still be served normally.
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"panic","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{"msg":"after"}}}`,
	}, "\n")

	resps := run(t, input)
	if len(resps) != 2 {
		t.Fatalf("want 2 responses (panic + recovered next call), got %d", len(resps))
	}
	if resps[0].Error == nil || resps[0].Error.Code != codeInternalError {
		t.Fatalf("first response: want internal error, got %+v", resps[0])
	}
	// The second call after the panic must succeed normally.
	if resps[1].Error != nil {
		t.Fatalf("second response carried an error: %+v", resps[1].Error)
	}
	var result ToolResult
	if err := json.Unmarshal(resps[1].Result, &result); err != nil {
		t.Fatalf("decode second result: %v", err)
	}
	if result.IsError || !strings.Contains(result.Content[0].Text, "after") {
		t.Errorf("second call did not echo normally: %+v", result)
	}
}

func TestToolsCallUnknownNameIsInvalidParams(t *testing.T) {
	resps := run(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"nope","arguments":{}}}`)
	if len(resps) != 1 {
		t.Fatalf("want 1 response, got %d", len(resps))
	}
	if resps[0].Error == nil {
		t.Fatalf("want a JSON-RPC error, got result %s", resps[0].Result)
	}
	if resps[0].Error.Code != codeInvalidParams {
		t.Errorf("error code = %d, want %d (invalid params)", resps[0].Error.Code, codeInvalidParams)
	}
}

func TestUnknownMethodIsMethodNotFound(t *testing.T) {
	resps := run(t, `{"jsonrpc":"2.0","id":1,"method":"does/not/exist"}`)
	if len(resps) != 1 {
		t.Fatalf("want 1 response, got %d", len(resps))
	}
	if resps[0].Error == nil || resps[0].Error.Code != codeMethodNotFound {
		t.Fatalf("want method-not-found (%d), got %+v", codeMethodNotFound, resps[0].Error)
	}
}

func TestMalformedLineIsParseError(t *testing.T) {
	resps := run(t, `{this is not json`)
	if len(resps) != 1 {
		t.Fatalf("want 1 response, got %d", len(resps))
	}
	if resps[0].Error == nil || resps[0].Error.Code != codeParseError {
		t.Fatalf("want parse-error (%d), got %+v", codeParseError, resps[0].Error)
	}
	// The id must be null when we cannot recover one.
	if string(resps[0].ID) != "null" {
		t.Errorf("parse-error id = %s, want null", resps[0].ID)
	}
}

func TestRequestGetsOneResponseNotificationGetsNone(t *testing.T) {
	// A request line then a notification line. Exactly one response total.
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
	}, "\n")

	var out bytes.Buffer
	if err := Serve(context.Background(), strings.NewReader(input), &out, testServer()); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	lines := nonEmptyLines(out.Bytes())
	if len(lines) != 1 {
		t.Fatalf("want exactly 1 output line (request only), got %d: %q", len(lines), out.String())
	}
	// The single response must echo the request id.
	var r response
	if err := json.Unmarshal(lines[0], &r); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if string(r.ID) != "1" {
		t.Errorf("response id = %s, want 1", r.ID)
	}
}

func TestEveryOutputLineIsCompactJSON(t *testing.T) {
	// Drive a mixed session and assert each emitted line is valid compact JSON
	// with no embedded newline — the stdout-purity property of the transport.
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"msg":"x"}}}`,
		`{bad json`,
	}, "\n")

	var out bytes.Buffer
	if err := Serve(context.Background(), strings.NewReader(input), &out, testServer()); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	data := out.Bytes()
	// Output must end with a trailing newline and contain no carriage returns.
	if len(data) == 0 || data[len(data)-1] != '\n' {
		t.Fatalf("output does not end with a newline")
	}

	lines := nonEmptyLines(data)
	// initialize + tools/list + tools/call + parse-error = 4 responses;
	// the notification produces none.
	if len(lines) != 4 {
		t.Fatalf("want 4 response lines, got %d", len(lines))
	}
	for i, line := range lines {
		if bytes.ContainsAny(line, "\n\r") {
			t.Errorf("line %d contains an embedded newline/CR: %q", i, line)
		}
		var probe map[string]any
		if err := json.Unmarshal(line, &probe); err != nil {
			t.Errorf("line %d is not valid JSON: %q: %v", i, line, err)
		}
		// Every line is a well-formed JSON-RPC envelope.
		if probe["jsonrpc"] != "2.0" {
			t.Errorf("line %d missing jsonrpc=2.0: %q", i, line)
		}
	}
}

// nonEmptyLines splits on newline and drops blank lines.
func nonEmptyLines(b []byte) [][]byte {
	var lines [][]byte
	for _, l := range bytes.Split(b, []byte{'\n'}) {
		if len(bytes.TrimSpace(l)) != 0 {
			lines = append(lines, l)
		}
	}
	return lines
}

// TestLargeArgumentsExceedDefaultScannerBuffer confirms the enlarged scanner
// buffer accepts a single line well past bufio's 64KB default — specs can be
// large.
func TestLargeArgumentsExceedDefaultScannerBuffer(t *testing.T) {
	big := strings.Repeat("a", 256*1024) // 256 KB, > default 64 KB
	line := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo","arguments":{"msg":%q}}}`, big)

	resps := run(t, line)
	if len(resps) != 1 {
		t.Fatalf("want 1 response, got %d", len(resps))
	}
	if resps[0].Error != nil {
		t.Fatalf("large line produced an error: %+v", resps[0].Error)
	}
	var result ToolResult
	if err := json.Unmarshal(resps[0].Result, &result); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !strings.Contains(result.Content[0].Text, big) {
		t.Errorf("large argument did not round-trip")
	}
}
