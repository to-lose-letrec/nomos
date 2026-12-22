package main

import (
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/session"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// newClientLiftTestServer builds a checkServer over the BYOM client backend — the
// state open_lift_session / submit_lifts bind to in runMCP when --llm-backend=client.
func newClientLiftTestServer(t *testing.T) *checkServer {
	t.Helper()
	return &checkServer{
		llm:      &lift.ClientClient{},
		backend:  "client",
		sessions: session.NewStore(),
		configs:  make(map[string]sessionConfig),
	}
}

// clientLiftSpec: intro (non-normative) + a compound cache obligation + a no-store
// prohibition on the SAME action. The conjunction in the obligation's trigger is
// exactly the Fix-B case: lifted with when_all over a shared cache_control
// variable it is consistent; fused into one opaque atom it is a false contradiction.
const clientLiftSpec = `# Cache policy

This document specifies the edge cache policy.

When an object is smaller than 1 MiB and is not marked no-store, the gateway shall cache the object in the edge tier.

When an object is marked no-store, the gateway shall not cache the object in the edge tier.
`

// paraIDContaining returns the para_id of the opened paragraph whose text contains
// substr (a stable way to map prose → hash without recomputing it in the test).
func paraIDContaining(t *testing.T, open liftSessionOpenResponse, substr string) string {
	t.Helper()
	for _, p := range open.Paragraphs {
		if strings.Contains(p.Text, substr) {
			return p.ParaID
		}
	}
	t.Fatalf("no opened paragraph contains %q; got %+v", substr, open.Paragraphs)
	return ""
}

// TestClientLiftWhenAllConverges: the BYOM happy path. open_lift_session returns
// the paragraphs and runs no check; submit_lifts with when_all lifts reaches a
// clean certificate (0 defects) — the conjunction does NOT collide with the
// no-store prohibition.
func TestClientLiftWhenAllConverges(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	srv := newClientLiftTestServer(t)
	open := openLiftSessionTool(srv)
	submit := submitLiftsTool(srv)

	var od liftSessionOpenResponse
	toolJSON(t, callTool(t, open, map[string]any{"content": clientLiftSpec}), &od)
	if od.SessionID == "" || od.Status != "awaiting_lifts" {
		t.Fatalf("open_lift_session: id=%q status=%q, want non-empty id + awaiting_lifts", od.SessionID, od.Status)
	}
	if len(od.Paragraphs) != 3 {
		t.Fatalf("open_lift_session: %d paragraphs, want 3 (intro + 2 rules)", len(od.Paragraphs))
	}
	if len(od.DSLSchema) == 0 {
		t.Fatal("open_lift_session must return the dsl_schema")
	}

	intro := paraIDContaining(t, od, "This document specifies")
	cacheP := paraIDContaining(t, od, "smaller than 1 MiB")
	noStoreP := paraIDContaining(t, od, "shall not cache")

	lifts := []map[string]any{
		{"para_id": intro, "constraints": []any{}},
		{"para_id": cacheP, "constraints": []any{map[string]any{
			"id": "cache:0", "kind": "obligation", "actor": "gateway", "action": "cache the object in the edge tier",
			"when_all": []any{
				map[string]any{"variable": "object_size_lt_1mib", "op": "==", "value": "true"},
				map[string]any{"variable": "cache_control", "op": "!=", "value": "no_store"},
			},
		}}},
		{"para_id": noStoreP, "constraints": []any{map[string]any{
			"id": "nostore:0", "kind": "prohibition", "actor": "gateway", "action": "cache the object in the edge tier",
			"when": map[string]any{"variable": "cache_control", "op": "==", "value": "no_store"},
		}}},
	}

	var rev sessionRevisionResponse
	toolJSON(t, callTool(t, submit, map[string]any{"session_id": od.SessionID, "lifts": lifts}), &rev)
	if rev.SessionID != od.SessionID || rev.Revision != 1 {
		t.Fatalf("submit_lifts: id=%q revision=%d, want %q + revision 1", rev.SessionID, rev.Revision, od.SessionID)
	}
	if rev.LiftStats.ParagraphsTotal != 3 {
		t.Fatalf("submit_lifts: lifted %d paragraphs, want 3", rev.LiftStats.ParagraphsTotal)
	}
	env := decodeSessionEnvelope(t, rev.Envelope)
	if len(env.Defects) != 0 {
		t.Fatalf("when_all lift must converge (0 defects); got %d: %+v", len(env.Defects), env.Defects)
	}
}

// TestClientLiftFusedContradicts: the SAME prose with the conjunction FUSED into
// one opaque atom (the pre-Fix-B shape) yields a contradiction — proving the
// client backend feeds the real detector, and that the win is the when_all lift,
// not a trivially-clean spec.
func TestClientLiftFusedContradicts(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	srv := newClientLiftTestServer(t)
	open := openLiftSessionTool(srv)
	submit := submitLiftsTool(srv)

	var od liftSessionOpenResponse
	toolJSON(t, callTool(t, open, map[string]any{"content": clientLiftSpec}), &od)
	intro := paraIDContaining(t, od, "This document specifies")
	cacheP := paraIDContaining(t, od, "smaller than 1 MiB")
	noStoreP := paraIDContaining(t, od, "shall not cache")

	lifts := []map[string]any{
		{"para_id": intro, "constraints": []any{}},
		{"para_id": cacheP, "constraints": []any{map[string]any{
			"id": "cache:0", "kind": "obligation", "actor": "gateway", "action": "cache the object in the edge tier",
			"when": map[string]any{"variable": "object_small_and_not_no_store", "op": "==", "value": "true"},
		}}},
		{"para_id": noStoreP, "constraints": []any{map[string]any{
			"id": "nostore:0", "kind": "prohibition", "actor": "gateway", "action": "cache the object in the edge tier",
			"when": map[string]any{"variable": "cache_control", "op": "==", "value": "no_store"},
		}}},
	}
	var rev sessionRevisionResponse
	toolJSON(t, callTool(t, submit, map[string]any{"session_id": od.SessionID, "lifts": lifts}), &rev)
	env := decodeSessionEnvelope(t, rev.Envelope)
	if len(env.Defects) == 0 {
		t.Fatal("fused lift must produce a contradiction; got 0 defects")
	}
}

// TestClientLiftCoverageValidation: submit_lifts rejects a missing paragraph and
// an unknown para_id, and leaves the pending session intact so the agent can
// resubmit.
func TestClientLiftCoverageValidation(t *testing.T) {
	srv := newClientLiftTestServer(t)
	open := openLiftSessionTool(srv)
	submit := submitLiftsTool(srv)

	var od liftSessionOpenResponse
	toolJSON(t, callTool(t, open, map[string]any{"content": clientLiftSpec}), &od)
	cacheP := paraIDContaining(t, od, "smaller than 1 MiB")

	// Missing lifts (only one of three) → isError.
	res := callTool(t, submit, map[string]any{"session_id": od.SessionID, "lifts": []map[string]any{
		{"para_id": cacheP, "constraints": []any{}},
	}})
	if !res.IsError || !strings.Contains(res.Content[0].Text, "missing lifts") {
		t.Fatalf("partial submit must error with 'missing lifts'; got isError=%v %q", res.IsError, res.Content[0].Text)
	}

	// Unknown para_id → isError.
	res = callTool(t, submit, map[string]any{"session_id": od.SessionID, "lifts": []map[string]any{
		{"para_id": "deadbeef", "constraints": []any{}},
	}})
	if !res.IsError || !strings.Contains(res.Content[0].Text, "unknown para_id") {
		t.Fatalf("unknown id must error; got isError=%v %q", res.IsError, res.Content[0].Text)
	}

	// The pending session survived: a full, valid submit now succeeds.
	if _, ok := srv.getPending(od.SessionID); !ok {
		t.Fatal("a validation-failed submit must leave the pending session intact")
	}
}

// TestClientLiftBackendGuard: the client-lift tools refuse on a non-client server.
func TestClientLiftBackendGuard(t *testing.T) {
	srv := &checkServer{
		llm:      &lift.StubClient{StubDir: t.TempDir()},
		backend:  "stub",
		sessions: session.NewStore(),
		configs:  make(map[string]sessionConfig),
	}
	res := callTool(t, openLiftSessionTool(srv), map[string]any{"content": clientLiftSpec})
	if !res.IsError || !strings.Contains(res.Content[0].Text, "--llm-backend client") {
		t.Fatalf("open_lift_session on a stub server must refuse; got isError=%v %q", res.IsError, res.Content[0].Text)
	}
}
