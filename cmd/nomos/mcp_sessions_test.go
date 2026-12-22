package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/mcp"
	"github.com/to-lose-letrec/nomos/internal/report"
	"github.com/to-lose-letrec/nomos/internal/session"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// mcp_sessions_test.go proves the STATEFUL session loop drives end-to-end over the MCP
// tool surface — the SAME affirm→repair chain the HTTP test (sessions_apply_test.go)
// exercises, but through open_session / apply_move / get_session. Because both transports
// delegate to the one transport-neutral core (sessions_core.go), this guards that the MCP
// surface accumulates corrections to a certificate identically.

// callTool invokes a tool's Handle with JSON-marshaled args and returns the ToolResult.
func callTool(t *testing.T, tool mcp.Tool, args any) mcp.ToolResult {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal tool args: %v", err)
	}
	res, err := tool.Handle(context.Background(), raw)
	if err != nil {
		t.Fatalf("tool %q returned a transport error: %v", tool.Name, err)
	}
	return res
}

// toolJSON returns the single text content of a SUCCESS ToolResult, failing if it is an
// isError result, and unmarshals it into v.
func toolJSON(t *testing.T, res mcp.ToolResult, v any) {
	t.Helper()
	if res.IsError {
		t.Fatalf("tool returned isError: %s", res.Content[0].Text)
	}
	if len(res.Content) != 1 || res.Content[0].Type != "text" {
		t.Fatalf("expected one text content, got %+v", res.Content)
	}
	if err := json.Unmarshal([]byte(res.Content[0].Text), v); err != nil {
		t.Fatalf("decode tool result: %v\n%s", err, res.Content[0].Text)
	}
}

// newMCPSessionTestServer builds a checkServer over the stub backend — the same state the
// MCP session tools bind to in runMCP.
func newMCPSessionTestServer(t *testing.T, stubDir string) *checkServer {
	t.Helper()
	return &checkServer{
		llm:      &lift.StubClient{StubDir: stubDir},
		cacheDir: t.TempDir(),
		backend:  "stub",
		sessions: session.NewStore(),
		configs:  make(map[string]sessionConfig),
	}
}

// TestMCPSessionAffirmRepairChainReachesCertified drives the false-green→affirm→repair
// chain to certified through the MCP tools, then confirms get_session shows three
// revisions.
func TestMCPSessionAffirmRepairChainReachesCertified(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; affirm re-proves via z3")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, defaultServeSourceFile, []byte(dhcpv6AffirmSpec), stubDir, dhcpv6AffirmStubs)
	srv := newMCPSessionTestServer(t, stubDir)
	open := openSessionTool(srv)
	apply := applyMoveTool(srv)
	get := getSessionTool(srv)

	// open_session — rev 1, a false green (0 defects as lifted).
	var rev1 sessionRevisionResponse
	toolJSON(t, callTool(t, open, map[string]any{"content": dhcpv6AffirmSpec}), &rev1)
	if rev1.SessionID == "" || rev1.Revision != 1 {
		t.Fatalf("open_session: session_id=%q revision=%d, want non-empty id and revision 1", rev1.SessionID, rev1.Revision)
	}
	env1 := decodeSessionEnvelope(t, rev1.Envelope)
	if len(env1.Defects) != 0 {
		t.Fatalf("rev 1 must be a FALSE GREEN (0 defects as lifted); got %d: %+v", len(env1.Defects), env1.Defects)
	}
	hashDiscard := paragraphHashByStartLine(t, env1, 3)
	hashAccept := paragraphHashByStartLine(t, env1, 5)

	// apply_move affirm — rev 2 materializes the z3-proved contradiction.
	affirm := applyMove{Kind: "affirm", Affirm: &affirmPayload{
		Actor: "server",
		A:     affirmSide{ParagraphHash: hashDiscard, Disposition: "required", Action: "discard Information-request via unicast", ConditionVariable: "destination_address_type", ConditionValue: "unicast"},
		B:     affirmSide{ParagraphHash: hashAccept, Disposition: "required", Action: "accept Information-request via unicast", ConditionVariable: "server_unicast_configured", ConditionValue: "true"},
	}}
	var rev2 sessionRevisionResponse
	toolJSON(t, callTool(t, apply, map[string]any{"session_id": rev1.SessionID, "move": affirm}), &rev2)
	if rev2.Revision != 2 {
		t.Fatalf("apply affirm: revision=%d, want 2", rev2.Revision)
	}
	env2 := decodeSessionEnvelope(t, rev2.Envelope)
	var contra *report.JSONDefect
	for i := range env2.Defects {
		if env2.Defects[i].Kind == "contradiction" {
			contra = &env2.Defects[i]
		}
	}
	if contra == nil {
		t.Fatalf("apply affirm must MATERIALIZE a contradiction; got %+v", env2.Defects)
	}

	// apply_move repair — rev 3 certifies (the third move operates on the SECOND's
	// persisted result: the accumulation MCP could not do statelessly).
	repair := applyMove{Kind: "repair", DefectID: contra.DefectID, RepairKind: "retract", TargetConstraintID: contra.ConstraintIDs[0]}
	var rev3 sessionRevisionResponse
	toolJSON(t, callTool(t, apply, map[string]any{"session_id": rev1.SessionID, "move": repair}), &rev3)
	if rev3.Revision != 3 {
		t.Fatalf("apply repair: revision=%d, want 3", rev3.Revision)
	}
	env3 := decodeSessionEnvelope(t, rev3.Envelope)
	if len(env3.Defects) != 0 {
		t.Fatalf("apply repair must CERTIFY (defects==0); got %d: %+v", len(env3.Defects), env3.Defects)
	}

	// get_session — the history shows the three revisions.
	var info sessionGetResponse
	toolJSON(t, callTool(t, get, map[string]any{"session_id": rev1.SessionID}), &info)
	if len(info.Revisions) != 3 {
		t.Fatalf("get_session: revisions=%d, want 3", len(info.Revisions))
	}
}

// TestMCPApplyMoveErrorsAreIsError confirms the bad-input paths surface as isError
// ToolResults (data the agent reads and retries), not transport faults.
func TestMCPApplyMoveErrorsAreIsError(t *testing.T) {
	srv := newMCPSessionTestServer(t, t.TempDir())
	apply := applyMoveTool(srv)

	// Missing session_id.
	res := callTool(t, apply, map[string]any{"move": applyMove{Kind: "answer", QuestionConstraintID: "x"}})
	if !res.IsError {
		t.Fatal("apply_move with no session_id must be isError")
	}

	// Unknown session.
	res = callTool(t, apply, map[string]any{"session_id": "does-not-exist", "move": applyMove{Kind: "answer", QuestionConstraintID: "x"}})
	if !res.IsError {
		t.Fatal("apply_move on an unknown session must be isError")
	}
}
