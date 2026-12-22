package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/check"
	"github.com/to-lose-letrec/nomos/internal/session"
)

// The /sessions surface layers a stateful editing
// loop over the SAME pipeline /check uses. Every response carries the EXACT
// schema-v1 envelope /check returns (built by checkServer.buildEnvelope, the one
// shared seam), plus a session wrapper with lift_stats — the incrementality
// signal that rides ALONGSIDE the envelope, never inside it (so /check parity is
// untouched).
//
// Options are FIXED at session creation: the editing loop holds tunables constant
// across revisions. handleSessionCreate maps and stores them in checkServer.configs
// (a side map, because session.Store stays pure and holds no options); every
// subsequent revision replays the stored config verbatim.

// sessionCreateRequest is the POST /sessions body. content is REQUIRED;
// source_file defaults to defaultServeSourceFile; options is the SAME allowlisted
// map /check accepts (mapCheckOptions validates it).
type sessionCreateRequest struct {
	Content    string                     `json:"content"`
	SourceFile string                     `json:"source_file"`
	Options    map[string]json.RawMessage `json:"options"`
}

// sessionReviseRequest is the POST /sessions/{id}/revisions body. Only content
// is accepted — options are fixed at create, so a revision cannot change them.
type sessionReviseRequest struct {
	Content string `json:"content"`
}

// sessionRevisionResponse is the body for create (with SessionID set) and revise
// (SessionID empty). Envelope is the raw schema-v1 bytes; LiftStats rides
// alongside it.
type sessionRevisionResponse struct {
	SessionID string            `json:"session_id,omitempty"`
	Revision  int               `json:"revision"`
	LiftStats session.LiftStats `json:"lift_stats"`
	Envelope  json.RawMessage   `json:"envelope"`
}

// sessionRevisionMeta is one entry in the GET /sessions/{id} revisions list:
// metadata only, NOT the full envelope (a session may hold many large
// envelopes; the per-revision GET fetches one when needed).
type sessionRevisionMeta struct {
	Num       int               `json:"num"`
	CheckedAt string            `json:"checked_at"`
	LiftStats session.LiftStats `json:"lift_stats"`
}

// sessionGetResponse is the GET /sessions/{id} body: session metadata plus the
// per-revision metadata list (no envelopes).
type sessionGetResponse struct {
	SessionID  string                `json:"session_id"`
	SourceFile string                `json:"source_file"`
	Created    string                `json:"created"`
	Revisions  []sessionRevisionMeta `json:"revisions"`
}

// handleSessionCreate decodes {content, source_file?, options?}, maps the options
// (a bad/unknown option → 400, a missing content → 400), creates a session,
// captures the FIXED config, runs one check, builds the shared envelope, records
// the first revision, and responds 201 with {session_id, revision:1, lift_stats,
// envelope}. A defect-bearing spec is still 201 — defects are data.
func (s *checkServer) handleSessionCreate(w http.ResponseWriter, r *http.Request) {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var req sessionCreateRequest
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("malformed request body: %v", err))
		return
	}

	resp, err := s.sessionOpen(r.Context(), req.Content, req.SourceFile, req.Options)
	if err != nil {
		writeSessionFault(w, err)
		return
	}
	writeJSONResponse(w, http.StatusCreated, resp)
}

// handleSessionRevise decodes {content} for the path id, replays the session's
// STORED options, runs one check, builds the shared envelope, appends a revision,
// and responds 200 with {revision:N, lift_stats, envelope}. An unknown id → 404;
// missing content → 400.
func (s *checkServer) handleSessionRevise(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	// 404 on an unknown id BEFORE decoding the body — the original ordering. The core
	// re-checks (harmless) and is the authority for the MCP path, which has no pre-check.
	if _, ok := s.getConfig(id); !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("session %q not found", id))
		return
	}

	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var req sessionReviseRequest
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("malformed request body: %v", err))
		return
	}

	resp, err := s.sessionReviseContent(r.Context(), id, req.Content)
	if err != nil {
		writeSessionFault(w, err)
		return
	}
	writeJSONResponse(w, http.StatusOK, resp)
}

// sessionRepinResponse is the POST /sessions/{id}/repin body: the revision the
// pin was rebuilt against and the number of canonical entries the rebuilt vocab
// holds. It does NOT carry the vocab itself (an internal lift input, never part
// of any client contract).
type sessionRepinResponse struct {
	SessionID    string `json:"session_id"`
	RebuiltFrom  int    `json:"rebuilt_from_revision"`
	VocabEntries int    `json:"vocab_entries"`
}

// handleSessionRepin rebuilds the session's pinned vocab from the CURRENT
// revision's content and replaces the pin. An operator whose pin has drifted (an edit introduced an
// antecedent the old vocab does not normalize) calls this to refresh
// DELIBERATELY — per-revision auto-repin is forbidden, because it would defeat
// the pin (every revision would shift the fingerprint and re-lift every
// paragraph, the very cliff the pin exists to flatten).
//
// The rebuild reuses the session's FROZEN cfg.opts (NOT request-derived) so the
// rebuilt vocab folds the same tunables into the fingerprint as the original
// pin did — with PinnedVocab cleared so Check BUILDS the vocab fresh rather than
// reusing the stale pin. The freshly-built Result.Vocab becomes the new pin. An
// unknown id → 404; an empty session (no revision yet, which cannot occur via
// the normal create flow) → 404.
func (s *checkServer) handleSessionRepin(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cfg, ok := s.getConfig(id)
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("session %q not found", id))
		return
	}
	sess, ok := s.sessions.Get(id)
	if !ok || len(sess.Revisions) == 0 {
		writeError(w, http.StatusNotFound, fmt.Sprintf("session %q not found", id))
		return
	}
	current := sess.Revisions[len(sess.Revisions)-1]

	// Build the vocab fresh from the current content under the FROZEN opts. The
	// pin is cleared on this local copy so Check does NOT reuse the stale pin —
	// it runs canon.BuildCached and returns the freshly-built vocab in
	// Result.Vocab, which becomes the new pin.
	opts := cfg.opts
	opts.PinnedVocab = nil
	res, err := check.Check(r.Context(), cfg.sourceFile, []byte(current.Content), opts, s.llm, io.Discard)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("pipeline error: %v", err))
		return
	}

	pin := pinFromVocab(res.Vocab)
	entries := 0
	if pin != nil {
		entries = len(*pin)
	}

	// Replace the pin on the config, leaving sourceFile/opts/minTier untouched
	// (the editing loop's tunables stay frozen; only the pinned vocab refreshes).
	cfg.pinnedVocab = pin
	s.setConfig(id, cfg)

	writeJSONResponse(w, http.StatusOK, sessionRepinResponse{
		SessionID:    id,
		RebuiltFrom:  current.Num,
		VocabEntries: entries,
	})
}

// handleSessionGet responds 200 with session metadata and a per-revision metadata
// list (num/checked_at/lift_stats) — NOT the envelopes. Unknown id → 404.
func (s *checkServer) handleSessionGet(w http.ResponseWriter, r *http.Request) {
	resp, err := s.sessionInfo(r.PathValue("id"))
	if err != nil {
		writeSessionFault(w, err)
		return
	}
	writeJSONResponse(w, http.StatusOK, resp)
}

// handleSessionRevisionGet responds 200 with {revision:n, lift_stats, envelope}
// for one revision. Unknown id, a non-numeric n, or an out-of-range n → 404.
func (s *checkServer) handleSessionRevisionGet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sess, ok := s.sessions.Get(id)
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("session %q not found", id))
		return
	}

	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 1 || n > len(sess.Revisions) {
		writeError(w, http.StatusNotFound, fmt.Sprintf("revision %q not found in session %q", r.PathValue("n"), id))
		return
	}

	// Revisions are 1-based and appended in order, so revision n lives at index
	// n-1 (the store never reorders or deletes individual revisions).
	rev := sess.Revisions[n-1]
	writeJSONResponse(w, http.StatusOK, sessionRevisionResponse{
		Revision:  rev.Num,
		LiftStats: rev.LiftStats,
		Envelope:  rev.Envelope,
	})
}

// handleSessionDelete removes a session (and its frozen config) and responds 204.
// An unknown id → 404. Delete is the only place the config map shrinks.
func (s *checkServer) handleSessionDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.sessions.Delete(id) {
		writeError(w, http.StatusNotFound, fmt.Sprintf("session %q not found", id))
		return
	}
	s.deleteConfig(id)
	w.WriteHeader(http.StatusNoContent)
}

// --- helpers ---

// setConfig/getConfig/deleteConfig guard the per-session config side map with
// cfgMu. The map is keyed by session id and mirrors the store's lifecycle:
// written on Create, read on every revise, removed on Delete.
func (s *checkServer) setConfig(id string, cfg sessionConfig) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	s.configs[id] = cfg
}

func (s *checkServer) getConfig(id string) (sessionConfig, bool) {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	cfg, ok := s.configs[id]
	return cfg, ok
}

func (s *checkServer) deleteConfig(id string) {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	delete(s.configs, id)
}

// pinFromVocab freezes a check result's vocab into a session pin: a DEEP COPY
// (so it can never alias a live build) wrapped in a pointer. A nil vocab — a
// backend that builds none (no Normalizer) — yields a nil pointer, so the
// revise path's Options.PinnedVocab stays nil and Check builds the vocab fresh
// (byte-identical to /check). A non-nil vocab, even an empty one, yields a
// non-nil pin so the pin is honored verbatim across revisions.
func pinFromVocab(v canon.Vocab) *canon.Vocab {
	if v == nil {
		return nil
	}
	cp := v.Clone()
	return &cp
}

// liftStatsFromCheck projects check.LiftStats (the pipeline's per-run cache split)
// onto session.LiftStats (the wrapper's reported shape). The two carry the same
// three counts under different field names; session.LiftStats is the JSON-tagged
// form that lands in the response and revision record.
func liftStatsFromCheck(ls check.LiftStats) session.LiftStats {
	return session.LiftStats{
		ParagraphsTotal:  ls.Total,
		ParagraphsCached: ls.Cached,
		ParagraphsLifted: ls.Lifted,
	}
}

// writeJSON encodes v as the response body with the given status and the JSON
// content type. It mirrors writeError's shape for the success path so every
// /sessions response is uniform.
func writeJSONResponse(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
