package main

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// sessionApplyRequest is the POST /sessions/{id}/apply body. Only move is
// accepted — options are FROZEN at create (like revise, which takes only
// content), so an apply cannot change the session's tunables.
type sessionApplyRequest struct {
	Move applyMove `json:"move"`
}

// handleSessionApply is POST /sessions/{id}/apply: it applies ONE convergence
// move to the session's LATEST revision and records a STRUCTURAL revision.
// It is the over-the-wire
// agent loop's accumulating step — the fix for /apply's stateless dead-end.
//
// Unlike the stateless /apply (which re-lifts prose every call and so discards
// every prior move), this handler operates on the latest revision's PERSISTED
// post-move dsl.Document, so a multi-turn correct→re-check→correct→… loop
// ACCUMULATES across calls. The algorithm:
//
//   - Re-establish the base from the FROZEN content lift of the latest revision
//     (the revise pattern: cfg.opts with PinnedVocab injected, so unchanged
//     paragraphs hit the cache and LiftStats stays honest).
//   - If the latest revision is a STRUCTURAL one (len(Doc) > 0), override
//     base.Document with the persisted accumulated doc and recheckDocument it, so
//     the defect set / AllDecided / questions reflect the state the agent last
//     saw — while the fresh lift's Drops/coverage carry over. If the latest is a
//     CONTENT revision (empty Doc — a /revisions edit SUPERSEDES structural state
//     and resets to a fresh lift), the fresh-lift base is used as-is.
//   - Apply the move via the shared applyMoveToDoc (the SAME no-laundering gates:
//     repair re-derives-and-matches the verified menu by value; affirm re-proves
//     via z3 + paragraph-existence). A bad move (*applyClientError) → 400; a
//     pipeline fault → 500.
//   - Record a structural revision carrying the SAME content as its parent (a
//     move confirms/edits a reading, it does not edit prose) plus the post-move
//     doc, and respond 200 with {revision:N, lift_stats, envelope}.
//
// The move ALWAYS applies to the latest revision (no stored claim across
// revisions), so there is no stored-claim staleness. The one-contract envelope is
// BYTE-IDENTICAL to /check for the equivalent final defect set (the shared
// buildEnvelope seam). An unknown id, an empty session, or a concurrent delete →
// 404. The POST-only method is enforced by the mux route pattern.
func (s *checkServer) handleSessionApply(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	// 404 on an unknown id BEFORE decoding the body — the original ordering. The core
	// re-checks (harmless) and is the authority for the MCP path, which has no pre-check.
	if _, ok := s.getConfig(id); !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("session %q not found", id))
		return
	}

	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var req sessionApplyRequest
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("malformed request body: %v", err))
		return
	}

	resp, err := s.sessionApplyMove(r.Context(), id, req.Move)
	if err != nil {
		writeSessionFault(w, err)
		return
	}
	writeJSONResponse(w, http.StatusOK, resp)
}
