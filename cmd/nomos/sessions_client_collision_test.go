package main

import (
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/report"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// collisionLiftSpec is the BYOM repro of the constraint-id label collision:
// an obligation to log and a
// prohibition on the SAME act, in two paragraphs. When the agent lifts BOTH
// constraints with the same bare id "c0", the engine must namespace them by
// paragraph so the genuine contradiction survives instead of certifying clean.
const collisionLiftSpec = `# Logging policy

This document specifies the audit logging policy.

The system shall log the authentication event.

The system shall not log the authentication event.
`

// liftCollidingC0 drives open_lift_session + submit_lifts where the obligation and
// the prohibition paragraphs BOTH carry the colliding agent id "c0", on the same
// actor+action with no guards. It returns the rev-1 envelope. This is the exact
// shape that, pre-fix, dropped one z3 assertion and certified clean.
func liftCollidingC0(t *testing.T) report.JSONEnvelope {
	t.Helper()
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
		{"para_id": logP, "constraints": []any{map[string]any{
			"id": "c0", "kind": "obligation", "actor": "system", "action": "log the authentication event",
		}}},
		// SAME bare id "c0" as the obligation — the cross-paragraph collision.
		{"para_id": noLogP, "constraints": []any{map[string]any{
			"id": "c0", "kind": "prohibition", "actor": "system", "action": "log the authentication event",
		}}},
	}

	var rev sessionRevisionResponse
	toolJSON(t, callTool(t, submit, map[string]any{"session_id": od.SessionID, "lifts": lifts}), &rev)
	if rev.Revision != 1 {
		t.Fatalf("submit_lifts: revision=%d, want 1", rev.Revision)
	}
	return decodeSessionEnvelope(t, rev.Envelope)
}

// TestSubmitLiftsCrossParagraphSameIDIsDetected is the BYOM headline regression at
// the session boundary: two paragraphs both lifting id "c0" (obligation vs
// prohibition, same act) are ACCEPTED (cross-paragraph dup ids are legal — the
// engine namespaces them) and the genuine contradiction is DETECTED. Pre-fix this
// returned 0 defects (the false green). Gated on a live solver.
func TestSubmitLiftsCrossParagraphSameIDIsDetected(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; contradiction detection requires the solver")
	}
	env := liftCollidingC0(t)

	var contra *report.JSONDefect
	for i := range env.Defects {
		if env.Defects[i].Kind == "contradiction" {
			contra = &env.Defects[i]
		}
	}
	if contra == nil {
		t.Fatalf("the c0/c0 cross-paragraph collision must be DETECTED, not certified clean; got defects=%+v", env.Defects)
	}
}

// TestSubmitLiftsRoundTripResolvesEngineIDs is the round-trip / displayed-id guard:
// the detected contradiction's surfaced
// constraint_ids must be the engine-stamped <hash>:<index> ids (not the agent
// "c0"), and an apply_move repair driven by those surfaced ids must RESOLVE (no
// apply_move miss) and reach a clean certificate. Gated on a live solver.
func TestSubmitLiftsRoundTripResolvesEngineIDs(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; affirm/repair re-prove via z3")
	}
	srv := newClientLiftTestServer(t)
	open := openLiftSessionTool(srv)
	submit := submitLiftsTool(srv)
	apply := applyMoveTool(srv)

	var od liftSessionOpenResponse
	toolJSON(t, callTool(t, open, map[string]any{"content": collisionLiftSpec}), &od)
	intro := paraIDContaining(t, od, "This document specifies")
	logP := paraIDContaining(t, od, "shall log")
	noLogP := paraIDContaining(t, od, "shall not log")

	lifts := []map[string]any{
		{"para_id": intro, "constraints": []any{}},
		{"para_id": logP, "constraints": []any{map[string]any{
			"id": "c0", "kind": "obligation", "actor": "system", "action": "log the authentication event",
		}}},
		{"para_id": noLogP, "constraints": []any{map[string]any{
			"id": "c0", "kind": "prohibition", "actor": "system", "action": "log the authentication event",
		}}},
	}
	var rev1 sessionRevisionResponse
	toolJSON(t, callTool(t, submit, map[string]any{"session_id": od.SessionID, "lifts": lifts}), &rev1)
	env1 := decodeSessionEnvelope(t, rev1.Envelope)

	var contra *report.JSONDefect
	for i := range env1.Defects {
		if env1.Defects[i].Kind == "contradiction" {
			contra = &env1.Defects[i]
		}
	}
	if contra == nil {
		t.Fatalf("expected a contradiction to drive apply_move; got %+v", env1.Defects)
	}
	if len(contra.ConstraintIDs) == 0 {
		t.Fatalf("the contradiction must surface its conflicting constraint_ids; got %+v", contra)
	}
	// Displayed ids are engine-stamped, NOT the discarded agent id "c0".
	for _, id := range contra.ConstraintIDs {
		if id == "c0" {
			t.Errorf("surfaced constraint id %q is the discarded agent id; it must be the engine <hash>:<index> id", id)
		}
		if !strings.Contains(id, ":") {
			t.Errorf("surfaced constraint id %q is not the engine <hash>:<index> scheme", id)
		}
	}

	// apply_move repair driven by the SURFACED engine id must resolve and certify.
	repair := applyMove{Kind: "repair", DefectID: contra.DefectID, RepairKind: "retract", TargetConstraintID: contra.ConstraintIDs[0]}
	var rev2 sessionRevisionResponse
	res := callTool(t, apply, map[string]any{"session_id": rev1.SessionID, "move": repair})
	if res.IsError {
		t.Fatalf("apply_move on a surfaced engine id must not miss; got error %q", res.Content[0].Text)
	}
	toolJSON(t, res, &rev2)
	env2 := decodeSessionEnvelope(t, rev2.Envelope)
	if len(env2.Defects) != 0 {
		t.Fatalf("repairing the contradiction must certify (0 defects); got %d: %+v", len(env2.Defects), env2.Defects)
	}
}

// TestSubmitLiftsWithinParagraphDuplicateIDRejected is the within-paragraph
// guard: two constraints with the SAME non-empty id in ONE paragraph's lift must
// be rejected with a 400 naming the para_id and the offending id — fail fast
// rather than silently auto-renumber (which would orphan the agent's apply_move
// mental model). This guard does NOT need a solver. Cross-paragraph dup ids are
// covered by the detection test above and are intentionally allowed.
func TestSubmitLiftsWithinParagraphDuplicateIDRejected(t *testing.T) {
	srv := newClientLiftTestServer(t)
	open := openLiftSessionTool(srv)
	submit := submitLiftsTool(srv)

	var od liftSessionOpenResponse
	toolJSON(t, callTool(t, open, map[string]any{"content": collisionLiftSpec}), &od)
	intro := paraIDContaining(t, od, "This document specifies")
	logP := paraIDContaining(t, od, "shall log")
	noLogP := paraIDContaining(t, od, "shall not log")

	// The "shall log" paragraph carries TWO constraints both id "c0" — illegal.
	lifts := []map[string]any{
		{"para_id": intro, "constraints": []any{}},
		{"para_id": logP, "constraints": []any{
			map[string]any{"id": "c0", "kind": "obligation", "actor": "system", "action": "log the authentication event"},
			map[string]any{"id": "c0", "kind": "obligation", "actor": "system", "action": "rotate the key"},
		}},
		{"para_id": noLogP, "constraints": []any{}},
	}

	res := callTool(t, submit, map[string]any{"session_id": od.SessionID, "lifts": lifts})
	if !res.IsError {
		t.Fatalf("within-paragraph duplicate id must be rejected; got non-error result")
	}
	msg := res.Content[0].Text
	if !strings.Contains(msg, "duplicate constraint id") {
		t.Errorf("rejection must name the duplicate-id fault; got %q", msg)
	}
	if !strings.Contains(msg, "c0") {
		t.Errorf("rejection must cite the offending id %q; got %q", "c0", msg)
	}
	if !strings.Contains(msg, logP) {
		t.Errorf("rejection must cite the offending para_id %q; got %q", logP, msg)
	}

	// The pending session must survive a rejected submit so the agent can resubmit.
	if _, ok := srv.getPending(od.SessionID); !ok {
		t.Fatal("a within-paragraph-dup rejection must leave the pending session intact")
	}
}

// TestSubmitLiftsCrossParagraphSameIDNoFalsePositive is the precision companion to
// the detection test: when two paragraphs each lift
// id "c0" but the constraints are NON-contradictory (obligations on DIFFERENT
// acts), the run must remain clean — the re-key fixes the false green without
// manufacturing a false positive. Gated on a live solver.
func TestSubmitLiftsCrossParagraphSameIDNoFalsePositive(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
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
		{"para_id": logP, "constraints": []any{map[string]any{
			"id": "c0", "kind": "obligation", "actor": "system", "action": "log the authentication event",
		}}},
		// Same bare id "c0", but a DIFFERENT, non-conflicting act → no contradiction.
		{"para_id": noLogP, "constraints": []any{map[string]any{
			"id": "c0", "kind": "obligation", "actor": "system", "action": "rotate the signing key",
		}}},
	}
	var rev sessionRevisionResponse
	toolJSON(t, callTool(t, submit, map[string]any{"session_id": od.SessionID, "lifts": lifts}), &rev)
	env := decodeSessionEnvelope(t, rev.Envelope)
	for _, d := range env.Defects {
		if d.Kind == "contradiction" {
			t.Fatalf("same-id but non-contradictory acts must NOT manufacture a contradiction; got %+v", env.Defects)
		}
	}
}
