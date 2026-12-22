package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/to-lose-letrec/nomos/internal/check"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/mcp"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// sessions_client.go is the BYOM ("bring your own model") session surface: the
// AGENT driving the MCP connection is the lifter, not a server-owned model. It is
// a TWO-CALL handshake over the same session store + check core the ordinary
// loop uses:
//
//	open_lift_session  → parse the prose, return {session_id, paragraphs[], dsl_schema}
//	                     and PARK the prose (no check yet — there are no lifts).
//	submit_lifts       → the agent hands back one DSL lift per paragraph; we prime
//	                     the request context (lift.WithClientLifts), run the SAME
//	                     check.Check the server-lifted path runs, and record
//	                     revision 1 with the standard schema-v1 envelope.
//
// After submit, the session is an ordinary session: apply_move repairs work (the
// submitted lifts are re-injected from the frozen config on each same-prose
// recheck). revise_session is refused — editing prose changes which paragraphs
// need lifting, so the agent must open a fresh client-lift session.
//
// Both tools require the server to run with --llm-backend client; otherwise the
// context-threaded lifts would be ignored by whatever model backend is wired, so
// the tools refuse up front with an actionable message.

// pendingLift is a client-lift session that has been OPENED but not yet
// SUBMITTED: the parsed prose plus the frozen check config, held between
// open_lift_session and submit_lifts. hashes is the document-order list of chunk
// hashes submit_lifts validates the agent's coverage against.
type pendingLift struct {
	content    string
	sourceFile string
	opts       check.Options
	minTier    defect.Tier
	hashes     []string
}

func (s *checkServer) setPending(id string, p pendingLift) {
	s.pendMu.Lock()
	defer s.pendMu.Unlock()
	if s.pending == nil {
		s.pending = make(map[string]pendingLift)
	}
	s.pending[id] = p
}

func (s *checkServer) getPending(id string) (pendingLift, bool) {
	s.pendMu.Lock()
	defer s.pendMu.Unlock()
	p, ok := s.pending[id]
	return p, ok
}

func (s *checkServer) deletePending(id string) {
	s.pendMu.Lock()
	defer s.pendMu.Unlock()
	delete(s.pending, id)
}

// liftParagraphReq is one paragraph the agent must lift: its stable id (the
// content hash the lift is keyed on), its source span, and the verbatim prose.
type liftParagraphReq struct {
	ParaID    string `json:"para_id"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Text      string `json:"text"`
}

// liftSessionOpenResponse is the open_lift_session result: the session id, the
// paragraphs awaiting lift, the DSL JSON schema the lifts must conform to, and a
// short how-to. The agent reads paragraphs[], authors one lift per para_id, and
// calls submit_lifts.
type liftSessionOpenResponse struct {
	SessionID    string             `json:"session_id"`
	Status       string             `json:"status"`
	Paragraphs   []liftParagraphReq `json:"paragraphs"`
	DSLSchema    json.RawMessage    `json:"dsl_schema"`
	Instructions string             `json:"instructions"`
}

const liftSubmitInstructions = "Author ONE lift per paragraph and call submit_lifts(session_id, lifts:[{para_id, constraints:[...]}]). " +
	"Each constraint follows the dsl_schema: {id, kind:obligation|prohibition|permission|timing|mutual_exclusion|domain, actor, action, when?, when_all?}. " +
	"A conjunctive trigger ('A and B', 'X that is not Y') MUST use when_all:[{variable,op,value},...] with ONE atom per conjunct, each naming the SAME variable another rule uses for that fact (e.g. a no-store prohibition's cache_control), so the solver can relate them — never fuse a conjunction into one synthetic variable. " +
	"A paragraph with no normative content (prose, headings) takes constraints:[]. Submit a lift for EVERY para_id."

// sessionOpenClient parses the prose, parks it as a pending client-lift session,
// and returns the paragraphs the agent must lift. It runs NO check (there are no
// lifts yet). The check config is mapped and frozen here so a bad option fails
// fast, before the agent does the lifting work. CacheDir is forced empty and
// NoCache set: the agent's in-context lifts are authoritative and per-session, so
// a shared disk cache must never serve or capture them.
func (s *checkServer) sessionOpenClient(content, sourceFile string, options map[string]json.RawMessage) (liftSessionOpenResponse, error) {
	if s.backend != "client" {
		return liftSessionOpenResponse{}, sessionFaultf(http.StatusBadRequest,
			"open_lift_session requires the server to run with --llm-backend client (this server is %q); use open_session to have the server's model lift", s.backend)
	}
	if content == "" {
		return liftSessionOpenResponse{}, sessionFaultf(http.StatusBadRequest, "missing required field \"content\"")
	}
	if sourceFile == "" {
		sourceFile = defaultServeSourceFile
	}
	opts, minTier, oerr := mapCheckOptions(options, "")
	if oerr != nil {
		return liftSessionOpenResponse{}, sessionFaultf(http.StatusBadRequest, "%s", oerr.Error())
	}
	opts.NoCache = true

	chunks, err := parse.Paragraphs(sourceFile, []byte(content))
	if err != nil {
		return liftSessionOpenResponse{}, sessionFaultf(http.StatusInternalServerError, "parsing spec: %v", err)
	}

	paras := make([]liftParagraphReq, 0, len(chunks))
	hashes := make([]string, 0, len(chunks))
	for _, c := range chunks {
		paras = append(paras, liftParagraphReq{ParaID: c.Hash, StartLine: c.StartLine, EndLine: c.EndLine, Text: c.Text})
		hashes = append(hashes, c.Hash)
	}

	id := s.sessions.Create(sourceFile)
	s.setPending(id, pendingLift{content: content, sourceFile: sourceFile, opts: opts, minTier: minTier, hashes: hashes})

	return liftSessionOpenResponse{
		SessionID:    id,
		Status:       "awaiting_lifts",
		Paragraphs:   paras,
		DSLSchema:    json.RawMessage(dsl.JSONSchema()),
		Instructions: liftSubmitInstructions,
	}, nil
}

// clientLiftIn is one entry of the submit_lifts payload: the paragraph id and the
// agent's authored constraints for it.
type clientLiftIn struct {
	ParaID      string          `json:"para_id"`
	Constraints json.RawMessage `json:"constraints"`
}

// validClientKinds / validClientOps are the closed sets a caller-supplied
// constraint may use. An out-of-set value would lower to nothing (a silent
// false green), so it is rejected at the BYOM boundary.
var validClientKinds = map[dsl.Kind]bool{
	dsl.KindObligation:      true,
	dsl.KindProhibition:     true,
	dsl.KindPermission:      true,
	dsl.KindTiming:          true,
	dsl.KindMutualExclusion: true,
	dsl.KindValueDomain:     true,
}

var validClientOps = map[dsl.Op]bool{
	dsl.OpEq: true, dsl.OpNe: true, dsl.OpLt: true,
	dsl.OpLe: true, dsl.OpGt: true, dsl.OpGe: true,
}

// validateClientConstraint rejects a caller-supplied constraint that would lower
// to NOTHING — an unknown kind, a kind-vacuous body, or an uninterpretable guard.
// Each such shape is silently dropped by the engine, so the spec would certify
// clean while the caller believed they asserted a rule: the caller-input
// false-green class (sibling to the label-collision bug). This validates ONLY the BYOM/client
// path; the LLM lift path is unaffected.
func validateClientConstraint(c dsl.Constraint) error {
	idLabel := c.ID
	if idLabel == "" {
		idLabel = "(no id)"
	}
	if !validClientKinds[c.Kind] {
		return fmt.Errorf("constraint %s has unknown kind %q (want obligation, prohibition, permission, timing, mutual_exclusion, or domain)", idLabel, c.Kind)
	}

	// Per-kind non-vacuity: the body must carry what makes the constraint mean
	// something the lowering can act on.
	switch c.Kind {
	case dsl.KindObligation:
		if c.Action == "" && c.Mandate == nil {
			return fmt.Errorf("obligation %s needs an action or a mandate", idLabel)
		}
	case dsl.KindProhibition, dsl.KindPermission:
		if c.Action == "" {
			return fmt.Errorf("%s %s needs an action", c.Kind, idLabel)
		}
	case dsl.KindTiming:
		if c.Timing == nil {
			return fmt.Errorf("timing %s needs a timing bound", idLabel)
		}
	case dsl.KindMutualExclusion:
		if c.Action == "" || len(c.Excludes) == 0 {
			return fmt.Errorf("mutual_exclusion %s needs an action and a non-empty excludes list", idLabel)
		}
	case dsl.KindValueDomain:
		if c.Bound == nil || c.Bound.Var == "" {
			return fmt.Errorf("domain %s needs a bound with a var", idLabel)
		}
	}

	// Guard atoms (When + every WhenAll atom) must be interpretable: an empty
	// variable or an unknown operator is a vacuous guard that the lowering cannot
	// relate to any other fact — it silently weakens or drops the constraint.
	atoms := append([]dsl.Condition(nil), c.WhenAll...)
	if c.When != nil {
		atoms = append(atoms, *c.When)
	}
	for _, a := range atoms {
		if a.Variable == "" {
			return fmt.Errorf("constraint %s has a guard with an empty variable", idLabel)
		}
		if !validClientOps[a.Op] {
			return fmt.Errorf("constraint %s has a guard with invalid op %q (want ==, !=, <, <=, >, >=)", idLabel, a.Op)
		}
	}
	if c.Bound != nil && !validClientOps[c.Bound.Op] {
		return fmt.Errorf("constraint %s has a domain bound with invalid op %q (want ==, !=, <, <=, >, >=)", idLabel, c.Bound.Op)
	}
	return nil
}

// sessionSubmitLifts consumes the agent's lifts for a pending client-lift
// session, runs the check with those lifts threaded through the context, records
// revision 1, and returns its envelope. It validates coverage (one lift per
// paragraph, no unknown ids) and that each lift parses, BEFORE running the check,
// and leaves the pending entry intact on any validation error so the agent can
// correct and resubmit.
func (s *checkServer) sessionSubmitLifts(ctx context.Context, id string, lifts []clientLiftIn) (sessionRevisionResponse, error) {
	if s.backend != "client" {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusBadRequest,
			"submit_lifts requires the server to run with --llm-backend client (this server is %q)", s.backend)
	}
	p, ok := s.getPending(id)
	if !ok {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusNotFound,
			"no pending client-lift session %q (call open_lift_session first; a session already submitted is driven with apply_move)", id)
	}

	want := make(map[string]bool, len(p.hashes))
	for _, h := range p.hashes {
		want[h] = true
	}

	liftMap := make(map[string]string, len(lifts))
	for _, in := range lifts {
		if !want[in.ParaID] {
			return sessionRevisionResponse{}, sessionFaultf(http.StatusBadRequest,
				"lift for unknown para_id %q — it is not a paragraph of this session", in.ParaID)
		}
		// Reject a DUPLICATE para_id in the payload: liftMap is keyed by para_id, so
		// a second entry would silently overwrite the first (a dropped lift the
		// caller believes counted — a caller-input false-green path). Fail fast.
		if _, dup := liftMap[in.ParaID]; dup {
			return sessionRevisionResponse{}, sessionFaultf(http.StatusBadRequest,
				"para_id %q appears more than once — submit exactly one lift per paragraph", in.ParaID)
		}
		cons := in.Constraints
		if len(cons) == 0 {
			cons = json.RawMessage("[]")
		}
		paraJSON := []byte(fmt.Sprintf(`{"constraints":%s}`, cons))
		// STRICT decode (DisallowUnknownFields, recursively): a typo'd or
		// unrecognized field on a caller-supplied constraint ("wen", "kindd") would
		// otherwise be SILENTLY DROPPED, leaving a vacuous constraint that certifies
		// the spec clean — a caller-input false green. Engine soundness proofs cover
		// engine inputs, NOT caller inputs;
		// the BYOM boundary must reject what it cannot faithfully represent.
		var probe dsl.Paragraph
		dec := json.NewDecoder(bytes.NewReader(paraJSON))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&probe); err != nil {
			return sessionRevisionResponse{}, sessionFaultf(http.StatusBadRequest,
				"lift for para_id %q is not a valid constraint array (or carries an unrecognized field): %v", in.ParaID, err)
		}
		// Reject WITHIN-paragraph duplicate constraint ids with a clear 400. The
		// engine re-keys every constraint to <paragraph-hash>:<index> before
		// lowering, so cross-paragraph dups (every paragraph starting at "c0") are
		// legal and intentionally allowed. But two constraints sharing an id in the
		// SAME lift would be silently renumbered, so an apply_move on that id would
		// no longer match a surfaced id — fail fast and tell the agent to fix it.
		//
		seenIDs := make(map[string]bool, len(probe.Constraints))
		for _, c := range probe.Constraints {
			// Soundness validation: reject any constraint that would lower to nothing
			// (an unknown kind, a vacuous body, an uninterpretable guard). Such a
			// constraint is silently dropped by the engine, so the spec certifies
			// clean when the caller believed they asserted a rule — the cardinal
			// false-green failure, here at the caller boundary.
			if err := validateClientConstraint(c); err != nil {
				return sessionRevisionResponse{}, sessionFaultf(http.StatusBadRequest,
					"lift for para_id %q has an invalid constraint: %v", in.ParaID, err)
			}
			if c.ID == "" {
				continue
			}
			if seenIDs[c.ID] {
				return sessionRevisionResponse{}, sessionFaultf(http.StatusBadRequest,
					"lift for para_id %q has duplicate constraint id %q — ids must be unique within a paragraph (across paragraphs they may repeat; the engine namespaces them)", in.ParaID, c.ID)
			}
			seenIDs[c.ID] = true
		}
		liftMap[in.ParaID] = string(paraJSON)
	}

	missing := make([]string, 0)
	for _, h := range p.hashes {
		if _, ok := liftMap[h]; !ok {
			missing = append(missing, h)
		}
	}
	if len(missing) > 0 {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusBadRequest,
			"missing lifts for %d paragraph(s): %v — submit one lift per para_id (use constraints:[] for non-normative prose)", len(missing), missing)
	}

	ctx = lift.WithClientLifts(ctx, liftMap)
	res, err := check.Check(ctx, p.sourceFile, []byte(p.content), p.opts, s.llm, io.Discard)
	if err != nil {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusInternalServerError, "pipeline error: %v", err)
	}
	envelope, err := s.buildEnvelope(ctx, res, p.minTier, p.opts.SolveBinary)
	if err != nil {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusInternalServerError, "encoding response: %v", err)
	}

	pin := pinFromVocab(res.Vocab)
	s.setConfig(id, sessionConfig{sourceFile: p.sourceFile, opts: p.opts, minTier: p.minTier, pinnedVocab: pin, clientLifts: liftMap})

	rev, err := s.sessions.AddRevision(id, p.content, json.RawMessage(envelope), liftStatsFromCheck(res.LiftStats))
	if err != nil {
		return sessionRevisionResponse{}, sessionFaultf(http.StatusInternalServerError, "recording revision: %v", err)
	}
	s.deletePending(id)

	return sessionRevisionResponse{SessionID: id, Revision: rev.Num, LiftStats: rev.LiftStats, Envelope: rev.Envelope}, nil
}

const openLiftSessionDesc = "Open a BYOM (bring-your-own-model) consistency session where YOU, the calling agent, are the lifter. Parses the spec and returns {session_id, paragraphs[] to lift, dsl_schema}. No check runs yet. Author one DSL lift per paragraph, then call submit_lifts. Requires the server's --llm-backend=client."

var openLiftSessionSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "content": {"type": "string", "description": "The specification text to open a BYOM lift session over (Markdown or plain text)."},
    "source_file": {"type": "string", "description": "Citation file name for the report spans (default \"spec.md\")."},
    "options": {"type": "object", "description": "Allowlisted pipeline tunables, FROZEN for the session's life. Unknown keys are rejected."}
  },
  "required": ["content"]
}`)

func openLiftSessionTool(srv *checkServer) mcp.Tool {
	return mcp.Tool{
		Name:        "open_lift_session",
		Description: openLiftSessionDesc,
		InputSchema: openLiftSessionSchema,
		Handle: func(ctx context.Context, raw json.RawMessage) (mcp.ToolResult, error) {
			var a struct {
				Content    string                     `json:"content"`
				SourceFile string                     `json:"source_file"`
				Options    map[string]json.RawMessage `json:"options"`
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				return toolError(fmt.Sprintf("invalid arguments: %v", err)), nil
			}
			resp, err := srv.sessionOpenClient(a.Content, a.SourceFile, a.Options)
			return sessionToolResult(resp, err)
		},
	}
}

const submitLiftsDesc = "Submit your authored DSL lifts for a client-lift session opened with open_lift_session, then run the check. lifts is one object per paragraph: {para_id (from open_lift_session), constraints:[...]}. Conjunctive triggers MUST use when_all (one atom per conjunct, shared variable names). Returns revision 1's schema-v1 defect/question envelope; drive any defects with apply_move."

var submitLiftsSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "session_id": {"type": "string", "description": "The client-lift session from open_lift_session."},
    "lifts": {
      "type": "array",
      "description": "One lift per paragraph: {para_id, constraints}. Cover every para_id (use constraints:[] for non-normative prose).",
      "items": {
        "type": "object",
        "properties": {
          "para_id": {"type": "string", "description": "The paragraph id from open_lift_session."},
          "constraints": {"type": "array", "description": "The DSL constraints lifted from this paragraph (dsl_schema shape); [] if none.", "items": {"type": "object"}}
        },
        "required": ["para_id", "constraints"]
      }
    }
  },
  "required": ["session_id", "lifts"]
}`)

func submitLiftsTool(srv *checkServer) mcp.Tool {
	return mcp.Tool{
		Name:        "submit_lifts",
		Description: submitLiftsDesc,
		InputSchema: submitLiftsSchema,
		Handle: func(ctx context.Context, raw json.RawMessage) (mcp.ToolResult, error) {
			var a struct {
				SessionID string         `json:"session_id"`
				Lifts     []clientLiftIn `json:"lifts"`
			}
			if err := json.Unmarshal(raw, &a); err != nil {
				return toolError(fmt.Sprintf("invalid arguments: %v", err)), nil
			}
			if a.SessionID == "" {
				return toolError("session_id is required"), nil
			}
			resp, err := srv.sessionSubmitLifts(ctx, a.SessionID, a.Lifts)
			return sessionToolResult(resp, err)
		},
	}
}
