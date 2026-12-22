// Package mcp implements a minimal, transport-agnostic Model Context Protocol
// (MCP) server speaking JSON-RPC 2.0 over newline-delimited streams.
//
// It deliberately carries NO MCP SDK dependency: the
// surface nomos needs is small — initialize, notifications/initialized,
// tools/list, tools/call — so a stdlib-only JSON-RPC core keeps the project's
// near-zero-dependency posture.
//
// Serve is pure over io.Reader/io.Writer rather than os.Stdin/os.Stdout, so the
// whole protocol is unit-testable with in-memory buffers — no process spawning.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// supportedProtocolVersions is the small set of MCP protocol versions this
// server speaks, newest first. On initialize, if the client requests a version
// in this set we echo it back; otherwise we fall back to our latest (the first
// element). This mirrors the MCP version-negotiation convention.
var supportedProtocolVersions = []string{"2025-06-18", "2024-11-05"}

// maxLineBytes is the bufio.Scanner token cap. JSON-RPC objects are one per
// line and tool arguments (e.g. a whole spec to check) can be large, so we set
// a generous ceiling well above the default 64KB.
const maxLineBytes = 16 << 20 // 16 MB

// JSON-RPC 2.0 standard error codes used by the dispatch table.
const (
	codeParseError     = -32700
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternalError  = -32603
)

// Content is a single MCP content block. Only text blocks are produced here.
type Content struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// ToolResult is the value a Tool.Handle returns on success. IsError marks a
// tool-execution problem reported as data (not a JSON-RPC transport error), per
// the MCP convention.
type ToolResult struct {
	Content []Content `json:"content"`
	IsError bool      `json:"isError"`
}

// Tool is one callable registered on a Server. InputSchema is the JSON Schema
// advertised for arguments; Handle runs the call.
type Tool struct {
	Name        string
	Description string
	InputSchema json.RawMessage
	Handle      func(ctx context.Context, args json.RawMessage) (ToolResult, error)
}

// Server is the registered server identity plus its tool set.
type Server struct {
	Name    string
	Version string
	Tools   []Tool
}

// request is an incoming JSON-RPC 2.0 message. A request carries an id; a
// notification omits it. We keep id as RawMessage so we can echo it verbatim
// (it may be a string, number, or null) and distinguish "absent" (notification)
// from "present but null".
type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

// response is an outgoing JSON-RPC 2.0 message. Exactly one of Result/Error is
// set. ID echoes the request id (null for errors on unidentifiable input).
type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// rpcError is the JSON-RPC error object.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// nullID is the id written when an incoming line is too malformed to recover an
// id from (JSON-RPC requires id: null in that case).
var nullID = json.RawMessage("null")

// Serve reads newline-delimited JSON-RPC 2.0 requests from in, dispatches each
// to srv, and writes responses to out. One JSON-RPC object per line; every
// response is marshalled COMPACT (no embedded newlines) with a trailing
// newline, so out carries only well-formed JSON-RPC.
//
// Requests (with an id) get exactly one response line; notifications (no id)
// get none. A clean EOF returns nil; ctx cancellation returns ctx.Err().
func Serve(ctx context.Context, in io.Reader, out io.Writer, srv Server) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), maxLineBytes)

	for scanner.Scan() {
		// Honour cancellation between messages.
		if err := ctx.Err(); err != nil {
			return err
		}

		line := scanner.Bytes()
		// Skip blank lines: they are not JSON-RPC objects and carry no id, so
		// there is nothing to respond to.
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}

		resp, write := dispatch(ctx, line, srv)
		if !write {
			continue
		}
		if err := writeResponse(out, resp); err != nil {
			return err
		}
	}

	if err := scanner.Err(); err != nil {
		return err
	}
	return nil
}

// dispatch parses one line and routes it to the matching handler. The second
// return value reports whether a response should be written: notifications and
// malformed notifications produce none.
func dispatch(ctx context.Context, line []byte, srv Server) (response, bool) {
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		// Unparseable line: a parse error with a null id (we cannot recover one).
		return errorResponse(nullID, codeParseError, "parse error"), true
	}

	isNotification := len(req.ID) == 0

	// Notifications (no id) — including any "notifications/*" method — never get
	// a response.
	if isNotification || strings.HasPrefix(req.Method, "notifications/") {
		return response{}, false
	}

	switch req.Method {
	case "initialize":
		return resultResponse(req.ID, handleInitialize(req.Params, srv)), true
	case "tools/list":
		return resultResponse(req.ID, handleToolsList(srv)), true
	case "tools/call":
		result, rerr := handleToolsCall(ctx, req.Params, srv)
		if rerr != nil {
			return errorResponse(req.ID, rerr.Code, rerr.Message), true
		}
		return resultResponse(req.ID, result), true
	default:
		return errorResponse(req.ID, codeMethodNotFound, fmt.Sprintf("method not found: %s", req.Method)), true
	}
}

// initializeParams is the subset of the initialize params we read.
type initializeParams struct {
	ProtocolVersion string `json:"protocolVersion"`
}

// handleInitialize negotiates the protocol version and returns the server
// capabilities and identity.
func handleInitialize(params json.RawMessage, srv Server) any {
	var p initializeParams
	// A malformed/absent params block just means no requested version; we fall
	// back to our latest below rather than erroring the handshake.
	_ = json.Unmarshal(params, &p)

	version := negotiateProtocolVersion(p.ProtocolVersion)

	return map[string]any{
		"protocolVersion": version,
		"capabilities": map[string]any{
			"tools": map[string]any{},
		},
		"serverInfo": map[string]any{
			"name":    srv.Name,
			"version": srv.Version,
		},
	}
}

// negotiateProtocolVersion echoes the client's requested version when it is one
// we support, else returns our latest.
func negotiateProtocolVersion(requested string) string {
	for _, v := range supportedProtocolVersions {
		if v == requested {
			return requested
		}
	}
	return supportedProtocolVersions[0]
}

// toolDescriptor is the per-tool shape advertised by tools/list.
type toolDescriptor struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// handleToolsList returns the registered tools with their input schemas.
func handleToolsList(srv Server) any {
	descriptors := make([]toolDescriptor, 0, len(srv.Tools))
	for _, t := range srv.Tools {
		schema := t.InputSchema
		if len(schema) == 0 {
			// Advertise an empty object schema rather than a null, so the field
			// is always valid JSON Schema.
			schema = json.RawMessage("{}")
		}
		descriptors = append(descriptors, toolDescriptor{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: schema,
		})
	}
	return map[string]any{"tools": descriptors}
}

// toolsCallParams is the params block for tools/call.
type toolsCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// handleToolsCall finds the named tool and runs it. An unknown tool name is a
// JSON-RPC invalid-params error (-32602): tool-not-found is a params error, not
// a tool-execution problem. A Handle that returns an error is reported as an
// isError:true ToolResult (data), NOT a transport error.
func handleToolsCall(ctx context.Context, params json.RawMessage, srv Server) (any, *rpcError) {
	var p toolsCallParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: fmt.Sprintf("invalid params: %v", err)}
	}

	tool := findTool(srv, p.Name)
	if tool == nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: fmt.Sprintf("unknown tool: %s", p.Name)}
	}

	result, err, panicked := callToolHandler(ctx, tool, p.Arguments)
	if panicked {
		// Panic firewall: a panicking handler must never escape and crash the
		// Serve loop / process. We convert it to an internal-error JSON-RPC
		// fault (recovery is per tool-call, so the server survives and the next
		// request is handled normally). The message is intentionally generic —
		// only the tool name is disclosed, not the panic value or stack.
		return nil, &rpcError{Code: codeInternalError, Message: fmt.Sprintf("internal error in tool: %s", p.Name)}
	}
	if err != nil {
		// Tool-execution failure: surface as an isError result so the client
		// sees the message as tool output, not a protocol fault.
		return ToolResult{
			Content: []Content{{Type: "text", Text: err.Error()}},
			IsError: true,
		}, nil
	}
	return result, nil
}

// callToolHandler invokes a tool's Handle under a recover() so a panicking
// handler cannot escape and tear down the Serve loop. The recover is scoped to
// this single call: it returns panicked=true on a panic (leaving the result
// zero), letting the caller convert it into a clean JSON-RPC error while the
// server keeps reading subsequent requests.
func callToolHandler(ctx context.Context, tool *Tool, args json.RawMessage) (result ToolResult, err error, panicked bool) {
	defer func() {
		if r := recover(); r != nil {
			// Discard the recovered value and reset any partial result; the
			// caller builds a generic internal-error response from panicked.
			result = ToolResult{}
			err = nil
			panicked = true
		}
	}()
	result, err = tool.Handle(ctx, args)
	return result, err, false
}

// findTool returns the registered tool with the given name, or nil.
func findTool(srv Server, name string) *Tool {
	for i := range srv.Tools {
		if srv.Tools[i].Name == name {
			return &srv.Tools[i]
		}
	}
	return nil
}

// resultResponse builds a success response, marshalling the result payload. A
// marshal failure (should not happen for the values we construct) is downgraded
// to an internal parse-style error rather than panicking.
func resultResponse(id json.RawMessage, result any) response {
	raw, err := json.Marshal(result)
	if err != nil {
		return errorResponse(id, codeParseError, "failed to encode result")
	}
	return response{JSONRPC: "2.0", ID: normalizeID(id), Result: raw}
}

// errorResponse builds an error response.
func errorResponse(id json.RawMessage, code int, message string) response {
	return response{
		JSONRPC: "2.0",
		ID:      normalizeID(id),
		Error:   &rpcError{Code: code, Message: message},
	}
}

// normalizeID returns null when no id was present so the wire form always
// carries an explicit id field.
func normalizeID(id json.RawMessage) json.RawMessage {
	if len(id) == 0 {
		return nullID
	}
	return id
}

// writeResponse marshals resp COMPACT (json.Marshal emits no embedded newlines)
// and writes it followed by a single newline — the newline-delimited framing of
// the stdio transport.
func writeResponse(out io.Writer, resp response) error {
	raw, err := json.Marshal(resp)
	if err != nil {
		return fmt.Errorf("mcp: marshal response: %w", err)
	}
	if _, err := out.Write(raw); err != nil {
		return err
	}
	if _, err := out.Write([]byte{'\n'}); err != nil {
		return err
	}
	return nil
}
