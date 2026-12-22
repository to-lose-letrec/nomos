package main

import (
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/mcp"
)

// These tests pin the BYOM caller-input validation boundary: a caller-supplied
// lift that the engine would SILENTLY drop (a typo'd field, an unknown kind, a
// vacuous body, an uninterpretable guard, a duplicate para_id) must be REJECTED
// with a 400, not accepted into a silent false green. Engine soundness proofs
// cover engine inputs; the BYOM surface is where caller inputs enter, so it must
// reject what it cannot faithfully represent. None of these need a solver —
// validation runs before the check.

// submitOne drives open_lift_session over collisionLiftSpec and submits the given
// constraint lists for the (intro, log, no-log) paragraphs, returning the raw
// tool result so the test can assert on the error.
func submitOneLift(t *testing.T, logCons, noLogCons []any) (srv *checkServer, sessionID string, result mcp.ToolResult) {
	t.Helper()
	srv = newClientLiftTestServer(t)
	open := openLiftSessionTool(srv)
	submit := submitLiftsTool(srv)

	var od liftSessionOpenResponse
	toolJSON(t, callTool(t, open, map[string]any{"content": collisionLiftSpec}), &od)
	intro := paraIDContaining(t, od, "This document specifies")
	logP := paraIDContaining(t, od, "shall log")
	noLogP := paraIDContaining(t, od, "shall not log")

	lifts := []map[string]any{
		{"para_id": intro, "constraints": []any{}},
		{"para_id": logP, "constraints": logCons},
		{"para_id": noLogP, "constraints": noLogCons},
	}
	res := callTool(t, submit, map[string]any{"session_id": od.SessionID, "lifts": lifts})
	return srv, od.SessionID, res
}

// assertRejected checks the submit was a 400-style tool error whose message
// contains every needle, and that the pending session SURVIVES so the agent can
// correct and resubmit (no destructive side effect on a rejected submit).
func assertRejected(t *testing.T, srv *checkServer, sessionID string, res mcp.ToolResult, needles ...string) {
	t.Helper()
	if !res.IsError {
		t.Fatalf("malformed lift must be rejected; got a non-error result")
	}
	msg := res.Content[0].Text
	for _, n := range needles {
		if !strings.Contains(msg, n) {
			t.Errorf("rejection message must mention %q; got %q", n, msg)
		}
	}
	if _, ok := srv.getPending(sessionID); !ok {
		t.Errorf("a rejected submit must leave the pending session intact for resubmission")
	}
}

// TestSubmitLiftsRejectsUnknownField is the SOUNDNESS headline. The prohibition
// that should collide with the obligation carries its action under a TYPO'd key
// ("actn"). Pre-hardening, the unknown field was silently dropped, leaving an
// actionless prohibition that could not collide — so a genuinely contradictory
// spec certified CLEAN (a caller-input false green). Strict decode now rejects it.
func TestSubmitLiftsRejectsUnknownField(t *testing.T) {
	srv, id, res := submitOneLift(t,
		[]any{map[string]any{"id": "c0", "kind": "obligation", "actor": "system", "action": "log the authentication event"}},
		[]any{map[string]any{"id": "c0", "kind": "prohibition", "actor": "system", "actn": "log the authentication event"}},
	)
	assertRejected(t, srv, id, res, "unrecognized field")
}

// TestSubmitLiftsRejectsUnknownKind: a kind outside the closed set lowers to
// nothing → silent drop → false green. Rejected.
func TestSubmitLiftsRejectsUnknownKind(t *testing.T) {
	srv, id, res := submitOneLift(t,
		[]any{map[string]any{"id": "c0", "kind": "obligaton", "actor": "system", "action": "log the authentication event"}},
		[]any{},
	)
	assertRejected(t, srv, id, res, "unknown kind")
}

// TestSubmitLiftsRejectsVacuousObligation: an obligation with neither action nor
// mandate means nothing the lowering can act on → silent drop. Rejected.
func TestSubmitLiftsRejectsVacuousObligation(t *testing.T) {
	srv, id, res := submitOneLift(t,
		[]any{map[string]any{"id": "c0", "kind": "obligation", "actor": "system"}},
		[]any{},
	)
	assertRejected(t, srv, id, res, "needs an action")
}

// TestSubmitLiftsRejectsInvalidGuardOp: a guard with an operator outside the
// closed set is uninterpretable; the lowering cannot relate it to any fact, so it
// silently weakens the constraint. Rejected.
func TestSubmitLiftsRejectsInvalidGuardOp(t *testing.T) {
	srv, id, res := submitOneLift(t,
		[]any{map[string]any{"id": "c0", "kind": "obligation", "actor": "system", "action": "log the authentication event",
			"when": map[string]any{"variable": "mode", "op": "=", "value": "audit"}}},
		[]any{},
	)
	assertRejected(t, srv, id, res, "invalid op")
}

// TestSubmitLiftsRejectsDuplicateParaID: two entries for the same para_id would
// have liftMap silently keep only the last — a dropped lift the caller believes
// counted. Rejected before any check runs.
func TestSubmitLiftsRejectsDuplicateParaID(t *testing.T) {
	srv := newClientLiftTestServer(t)
	open := openLiftSessionTool(srv)
	submit := submitLiftsTool(srv)

	var od liftSessionOpenResponse
	toolJSON(t, callTool(t, open, map[string]any{"content": collisionLiftSpec}), &od)
	intro := paraIDContaining(t, od, "This document specifies")
	logP := paraIDContaining(t, od, "shall log")
	noLogP := paraIDContaining(t, od, "shall not log")

	lifts := []map[string]any{
		{"para_id": intro, "constraints": []any{}},
		{"para_id": logP, "constraints": []any{map[string]any{"id": "c0", "kind": "obligation", "actor": "system", "action": "log the authentication event"}}},
		{"para_id": noLogP, "constraints": []any{}},
		// Duplicate of logP — must be rejected.
		{"para_id": logP, "constraints": []any{map[string]any{"id": "c1", "kind": "permission", "actor": "system", "action": "rotate the key"}}},
	}
	res := callTool(t, submit, map[string]any{"session_id": od.SessionID, "lifts": lifts})
	assertRejected(t, srv, od.SessionID, res, "appears more than once")
}

// TestSubmitLiftsAcceptsValidLifts is the do-no-harm control: a well-formed
// submit (the non-conflicting variant) is ACCEPTED — the hardening rejects only
// malformed input, never a faithful lift.
func TestSubmitLiftsAcceptsValidLifts(t *testing.T) {
	_, _, res := submitOneLift(t,
		[]any{map[string]any{"id": "c0", "kind": "obligation", "actor": "system", "action": "log the authentication event"}},
		[]any{map[string]any{"id": "c0", "kind": "permission", "actor": "system", "action": "rotate the signing key"}},
	)
	if res.IsError {
		t.Fatalf("a well-formed submit must be accepted; got error %q", res.Content[0].Text)
	}
}
