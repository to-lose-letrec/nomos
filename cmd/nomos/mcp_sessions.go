package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/to-lose-letrec/nomos/internal/mcp"
)

// mcp_sessions.go exposes the STATEFUL session loop as MCP tools, so an agent can drive the
// interactive correct→re-check→correct back-and-forth over a larger spec natively — not
// only the stateless one-shot `check`. Each tool delegates to the SAME transport-neutral
// core (sessions_core.go) the HTTP /sessions handlers use, so the two surfaces behave
// identically. The loop:
//
//   open_session   → returns {session_id, revision:1, lift_stats, envelope}
//   apply_move     → applies ONE move (answer / repair / affirm) to the latest revision,
//                    PERSISTS it, returns the new {revision, lift_stats, envelope}
//   revise_session → re-lifts edited prose (supersedes accumulated structural state)
//   get_session    → revision history (metadata only)
//
// The envelope each call returns is the SAME schema-v1 envelope `check` emits: defects
// (with verified repair menus), questions (the near-miss channel), coverage, and the
// verdict. A bad move / unknown session / bad option is an isError ToolResult carrying the
// message (the agent reads it and retries); a successful call whose envelope still holds
// defects is isError:FALSE — defects are DATA, mirroring the check tool.

// sessionToolResult renders a core result as a ToolResult: a *sessionFault (or any error)
// becomes an isError message the agent can act on; success marshals v as indented JSON
// text. Mirrors checkTool's "problem is data, not a transport fault" convention.
func sessionToolResult(v any, err error) (mcp.ToolResult, error) {
	if err != nil {
		return toolError(err.Error()), nil
	}
	b, mErr := json.MarshalIndent(v, "", "  ")
	if mErr != nil {
		return toolError(fmt.Sprintf("encode result: %v", mErr)), nil
	}
	return mcp.ToolResult{Content: []mcp.Content{{Type: "text", Text: string(b)}}, IsError: false}, nil
}

const openSessionDesc = "Open a stateful consistency session over a specification: lift + check it once and return the session id, the revision number, lift stats, and the schema-v1 defect/question envelope. Use apply_move to correct it turn by turn."

var openSessionSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "content": {"type": "string", "description": "The specification text to open a session over (Markdown or plain text)."},
    "source_file": {"type": "string", "description": "Citation file name for the report spans (default \"spec.md\")."},
    "options": {"type": "object", "description": "Allowlisted pipeline tunables (e.g. normalize_actors, normative_gate, min_confidence), FROZEN for the session's life. Unknown keys are rejected."}
  },
  "required": ["content"]
}`)

// openSessionTool: open_session — create a session and return revision 1's envelope.
func openSessionTool(srv *checkServer) mcp.Tool {
	return mcp.Tool{
		Name:        "open_session",
		Description: openSessionDesc,
		InputSchema: openSessionSchema,
		Handle: func(ctx context.Context, raw json.RawMessage) (mcp.ToolResult, error) {
			var a struct {
				Content    string                     `json:"content"`
				SourceFile string                     `json:"source_file"`
				Options    map[string]json.RawMessage `json:"options"`
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				return toolError(fmt.Sprintf("invalid arguments: %v", err)), nil
			}
			resp, err := srv.sessionOpen(ctx, a.Content, a.SourceFile, a.Options)
			return sessionToolResult(resp, err)
		},
	}
}

const applyMoveDesc = "Apply ONE convergence move to a session's latest revision and persist it, returning the new revision's envelope. Move kinds: " +
	"{\"kind\":\"answer\",\"question_constraint_id\":\"<id>\"} resolves an interpret question (e.g. 'if' means 'only if'); " +
	"{\"kind\":\"repair\",\"defect_id\":\"<id>\",\"repair_kind\":\"retract|weaken_modal|scope_antecedent\",\"target_constraint_id\":\"<id>\",\"scoped_when\":{...}?} fixes a defect via its VERIFIED repair menu; " +
	"{\"kind\":\"affirm\",\"affirm\":{\"actor\":\"...\",\"side_a\":{\"paragraph_hash\":\"...\",\"disposition\":\"required|forbidden|permitted\",\"action\":\"...\",\"condition_variable\":\"...\",\"condition_value\":\"...\"},\"side_b\":{...}}} confirms a conflict reading (z3 re-proves it before it becomes a defect)."

var applyMoveSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "session_id": {"type": "string", "description": "The session to apply the move to (from open_session)."},
    "move": {"type": "object", "description": "One move object — see the tool description for the answer / repair / affirm shapes. Fields are matched by value against the verified menu; a stale or fabricated move is rejected."}
  },
  "required": ["session_id", "move"]
}`)

// applyMoveTool: apply_move — the accumulating step of the interactive loop.
func applyMoveTool(srv *checkServer) mcp.Tool {
	return mcp.Tool{
		Name:        "apply_move",
		Description: applyMoveDesc,
		InputSchema: applyMoveSchema,
		Handle: func(ctx context.Context, raw json.RawMessage) (mcp.ToolResult, error) {
			var a struct {
				SessionID string    `json:"session_id"`
				Move      applyMove `json:"move"`
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				return toolError(fmt.Sprintf("invalid arguments: %v", err)), nil
			}
			if a.SessionID == "" {
				return toolError("session_id is required"), nil
			}
			resp, err := srv.sessionApplyMove(ctx, a.SessionID, a.Move)
			return sessionToolResult(resp, err)
		},
	}
}

const reviseSessionDesc = "Re-lift edited prose for a session: replace the spec text and re-check, returning the new revision's envelope. A content revision SUPERSEDES any accumulated move state (use this when the right fix is rewording the requirement; use apply_move when the fix is a structural correction)."

var reviseSessionSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "session_id": {"type": "string", "description": "The session to revise (from open_session)."},
    "content": {"type": "string", "description": "The full edited specification text (replaces the prior content; the session's options stay frozen)."}
  },
  "required": ["session_id", "content"]
}`)

// reviseSessionTool: revise_session — the prose-edit path.
func reviseSessionTool(srv *checkServer) mcp.Tool {
	return mcp.Tool{
		Name:        "revise_session",
		Description: reviseSessionDesc,
		InputSchema: reviseSessionSchema,
		Handle: func(ctx context.Context, raw json.RawMessage) (mcp.ToolResult, error) {
			var a struct {
				SessionID string `json:"session_id"`
				Content   string `json:"content"`
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				return toolError(fmt.Sprintf("invalid arguments: %v", err)), nil
			}
			if a.SessionID == "" {
				return toolError("session_id is required"), nil
			}
			resp, err := srv.sessionReviseContent(ctx, a.SessionID, a.Content)
			return sessionToolResult(resp, err)
		},
	}
}

const getSessionDesc = "Get a session's revision history (metadata only: revision numbers, timestamps, lift stats) — for inspecting progress. The full envelope rides on open_session / apply_move / revise_session responses."

var getSessionSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "session_id": {"type": "string", "description": "The session to inspect (from open_session)."}
  },
  "required": ["session_id"]
}`)

// getSessionTool: get_session — revision history inspection.
func getSessionTool(srv *checkServer) mcp.Tool {
	return mcp.Tool{
		Name:        "get_session",
		Description: getSessionDesc,
		InputSchema: getSessionSchema,
		Handle: func(ctx context.Context, raw json.RawMessage) (mcp.ToolResult, error) {
			var a struct {
				SessionID string `json:"session_id"`
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				return toolError(fmt.Sprintf("invalid arguments: %v", err)), nil
			}
			if a.SessionID == "" {
				return toolError("session_id is required"), nil
			}
			resp, err := srv.sessionInfo(a.SessionID)
			return sessionToolResult(resp, err)
		},
	}
}

// sessionTools returns the four stateful-loop tools bound to one server-owned checkServer
// (its session store + frozen-config map). Registered alongside check/repair/apply in
// runMCP.
func sessionTools(srv *checkServer) []mcp.Tool {
	return []mcp.Tool{
		openSessionTool(srv),
		openLiftSessionTool(srv),
		submitLiftsTool(srv),
		applyMoveTool(srv),
		reviseSessionTool(srv),
		getSessionTool(srv),
	}
}
