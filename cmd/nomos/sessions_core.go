package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/to-lose-letrec/nomos/internal/check"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lift"
)

// sessions_core.go is the TRANSPORT-NEUTRAL core of the stateful session loop. The HTTP
// handlers (sessions.go / sessions_apply.go) and the MCP session tools (mcp_sessions.go)
// both delegate here, so the lifecycle — open → apply move (persisting) → inspect / revise
// — behaves IDENTICALLY over both surfaces. Transport concerns stay in the handlers
// (HTTP body decode + status codes; MCP argument decode + isError), while validation, the
// pipeline call, the shared envelope, the vocab pin, and the store writes live here once.
//
// Errors are classified with sessionFault {status, message}: HTTP maps status→writeError,
// MCP maps any fault to an isError ToolResult carrying the message. This is the single
// error contract both transports share.

// sessionFault is a transport-neutral session error: an HTTP-shaped status plus a message.
type sessionFault struct {
	status int
	msg    string
}

func (e *sessionFault) Error() string { return e.msg }

func sessionFaultf(status int, format string, a ...any) *sessionFault {
	return &sessionFault{status: status, msg: fmt.Sprintf(format, a...)}
}

// writeSessionFault maps a core error onto an HTTP response: a *sessionFault uses its
// carried status; any other error is an unclassified 500.
func writeSessionFault(w http.ResponseWriter, err error) {
	var f *sessionFault
	if errors.As(err, &f) {
		writeError(w, f.status, f.msg)
		return
	}
	writeError(w, http.StatusInternalServerError, err.Error())
}

// sessionOpen creates a session: validate content, map + FREEZE the options, run one
// check, freeze the vocab pin, create the session, and record revision 1. Returns the
// create response (SessionID set) or a *sessionFault. The core of POST /sessions and the
// open_session MCP tool.
func (s *checkServer) sessionOpen(ctx context.Context, content, sourceFile string, options map[string]json.RawMessage) (sessionRevisionResponse, error) {
	if content == "" {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusBadRequest, "missing required field \"content\"")
	}
	if sourceFile == "" {
		sourceFile = defaultServeSourceFile
	}

	// Map and FREEZE the options at creation. A bad/unknown option is a client error.
	opts, minTier, oerr := mapCheckOptions(options, s.cacheDir)
	if oerr != nil {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusBadRequest, "%s", oerr.Error())
	}

	res, err := check.Check(ctx, sourceFile, []byte(content), opts, s.llm, io.Discard)
	if err != nil {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusInternalServerError, "pipeline error: %v", err)
	}
	envelope, err := s.buildEnvelope(ctx, res, minTier, opts.SolveBinary)
	if err != nil {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusInternalServerError, "encoding response: %v", err)
	}

	// Freeze the pin: a deep copy of the vocab the create check used, immutable for
	// the session's life so every revision feeds it back and unchanged paragraphs cache.
	pin := pinFromVocab(res.Vocab)

	id := s.sessions.Create(sourceFile)
	s.setConfig(id, sessionConfig{sourceFile: sourceFile, opts: opts, minTier: minTier, pinnedVocab: pin})

	rev, err := s.sessions.AddRevision(id, content, json.RawMessage(envelope), liftStatsFromCheck(res.LiftStats))
	if err != nil {
		// The id was just created under the store lock and not deleted, so AddRevision
		// cannot legitimately miss it — treat any error as an internal fault.
		return sessionRevisionResponse{}, sessionFaultf(http.StatusInternalServerError, "recording revision: %v", err)
	}

	return sessionRevisionResponse{SessionID: id, Revision: rev.Num, LiftStats: rev.LiftStats, Envelope: rev.Envelope}, nil
}

// sessionReviseContent re-lifts edited prose: replay the session's STORED options (with
// the pinned vocab injected), run one check, append a CONTENT revision (which supersedes
// any accumulated structural state), and return {revision, lift_stats, envelope}. The core
// of POST /sessions/{id}/revisions and the revise_session MCP tool.
func (s *checkServer) sessionReviseContent(ctx context.Context, id, content string) (sessionRevisionResponse, error) {
	cfg, ok := s.getConfig(id)
	if !ok {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusNotFound, "session %q not found", id)
	}
	if content == "" {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusBadRequest, "missing required field \"content\"")
	}

	// A client-lift (BYOM) session lifts from agent-supplied DSL keyed by chunk
	// hash; editing the prose changes which paragraphs exist (new hashes with no
	// submitted lift), so a re-lift here would fail. Direct the agent back to the
	// open_lift_session/submit_lifts handshake instead of surfacing a lift miss.
	if cfg.clientLifts != nil {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusBadRequest,
			"session %q is a client-lift (BYOM) session: revising prose changes the paragraphs to lift — open a new session with open_lift_session and submit lifts for the edited text", id)
	}

	// Replay the frozen options, injecting the session's pinned vocab: cfg.opts is a
	// value copy, so this mutates only this call.
	opts := cfg.opts
	opts.PinnedVocab = cfg.pinnedVocab

	res, err := check.Check(ctx, cfg.sourceFile, []byte(content), opts, s.llm, io.Discard)
	if err != nil {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusInternalServerError, "pipeline error: %v", err)
	}
	envelope, err := s.buildEnvelope(ctx, res, cfg.minTier, opts.SolveBinary)
	if err != nil {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusInternalServerError, "encoding response: %v", err)
	}

	rev, err := s.sessions.AddRevision(id, content, json.RawMessage(envelope), liftStatsFromCheck(res.LiftStats))
	if err != nil {
		// Deleted concurrently between the config lookup and this append — report gone.
		return sessionRevisionResponse{}, sessionFaultf(http.StatusNotFound, "session %q not found", id)
	}

	return sessionRevisionResponse{Revision: rev.Num, LiftStats: rev.LiftStats, Envelope: rev.Envelope}, nil
}

// sessionApplyMove applies ONE convergence move to the session's LATEST revision and
// records a STRUCTURAL revision, so a multi-turn correct→re-check→correct loop ACCUMULATES
// across calls (the fix for stateless /apply's dead-end). The core of POST
// /sessions/{id}/apply and the apply_move MCP tool. A bad move (*applyClientError) → 400; a
// pipeline fault → 500; an unknown/empty/concurrently-deleted session → 404.
func (s *checkServer) sessionApplyMove(ctx context.Context, id string, move applyMove) (sessionRevisionResponse, error) {
	cfg, ok := s.getConfig(id)
	if !ok {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusNotFound, "session %q not found", id)
	}
	sess, ok := s.sessions.Get(id)
	if !ok || len(sess.Revisions) == 0 {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusNotFound, "session %q not found", id)
	}
	latest := sess.Revisions[len(sess.Revisions)-1]

	// Re-establish the base from the FROZEN content lift of the latest revision (the
	// revise pattern: pinned vocab injected so unchanged paragraphs cache).
	opts := cfg.opts
	opts.PinnedVocab = cfg.pinnedVocab

	// For a client-lift (BYOM) session, re-inject the agent's submitted lifts so
	// the re-lift of the (unchanged) prose replays them rather than calling out to
	// a model. The prose is identical to the submit, so every chunk hash hits.
	liftCtx := ctx
	if cfg.clientLifts != nil {
		liftCtx = lift.WithClientLifts(ctx, cfg.clientLifts)
	}

	base, err := check.Check(liftCtx, cfg.sourceFile, []byte(latest.Content), opts, s.llm, io.Discard)
	if err != nil {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusInternalServerError, "pipeline error: %v", err)
	}

	// If the latest revision is STRUCTURAL, override the fresh lift's Document with the
	// persisted accumulated doc and recheck it, so the defect set / AllDecided / questions
	// reflect the state the agent last saw. An empty Doc means a content revision — use
	// the fresh-lift base as-is.
	if len(latest.Doc) > 0 {
		var d dsl.Document
		if err := json.Unmarshal(latest.Doc, &d); err != nil {
			return sessionRevisionResponse{}, sessionFaultf(http.StatusInternalServerError, "decoding persisted document: %v", err)
		}
		base.Document = d
		base = recheckDocument(ctx, base, d, opts.SolveBinary)
	}

	newDoc, rechecked, err := applyMoveToDoc(ctx, base, move, opts.SolveBinary)
	if err != nil {
		var ce *applyClientError
		if errors.As(err, &ce) {
			return sessionRevisionResponse{}, sessionFaultf(http.StatusBadRequest, "%s", err.Error())
		}
		return sessionRevisionResponse{}, sessionFaultf(http.StatusInternalServerError, "pipeline error: %v", err)
	}

	env, err := s.buildEnvelope(ctx, rechecked, cfg.minTier, opts.SolveBinary)
	if err != nil {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusInternalServerError, "encoding response: %v", err)
	}
	docBytes, err := json.Marshal(newDoc)
	if err != nil {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusInternalServerError, "encoding document: %v", err)
	}

	rev, err := s.sessions.AddStructuralRevision(id, latest.Content, docBytes, json.RawMessage(env), liftStatsFromCheck(base.LiftStats))
	if err != nil {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusNotFound, "session %q not found", id)
	}

	return sessionRevisionResponse{Revision: rev.Num, LiftStats: rev.LiftStats, Envelope: rev.Envelope}, nil
}

// sessionInfo returns session metadata and a per-revision metadata list (no envelopes).
// The core of GET /sessions/{id} and the get_session MCP tool. Unknown id → 404.
func (s *checkServer) sessionInfo(id string) (sessionGetResponse, error) {
	sess, ok := s.sessions.Get(id)
	if !ok {
		return sessionGetResponse{}, sessionFaultf(http.StatusNotFound, "session %q not found", id)
	}
	metas := make([]sessionRevisionMeta, 0, len(sess.Revisions))
	for _, rev := range sess.Revisions {
		metas = append(metas, sessionRevisionMeta{
			Num:       rev.Num,
			CheckedAt: rev.CheckedAt.UTC().Format(time.RFC3339),
			LiftStats: rev.LiftStats,
		})
	}
	return sessionGetResponse{
		SessionID:  sess.ID,
		SourceFile: sess.SourceFile,
		Created:    sess.Created.UTC().Format(time.RFC3339),
		Revisions:  metas,
	}, nil
}
