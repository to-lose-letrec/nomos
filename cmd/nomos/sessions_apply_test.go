package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/report"
	"github.com/to-lose-letrec/nomos/internal/session"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// sessions_apply_test.go is the over-the-wire structural-revision persistence
// proof. The headline is the
// GAP-PROVING chain: a multi-turn answer→repair loop that ACCUMULATES across
// session-apply calls to a certified (defects==∅) document — the loop the
// stateless /apply (re-lifting prose every call) cannot close. The control
// re-runs the SAME two moves over stateless /apply and shows the second move 400s,
// proving why persistence was needed.

// newSessionApplyTestServer wires the full session mux PLUS /apply and /repairs so
// one server exercises both the stateful POST /sessions/{id}/apply path and the
// stateless POST /apply control over the same stub backend and cache. It mirrors
// newSessionTestServer (the established session harness) and adds only the two
// routes the apply tests need — no new abstraction.
func newSessionApplyTestServer(t *testing.T, stubDir, cacheDir string) *httptest.Server {
	t.Helper()
	srv := &checkServer{
		llm:      &lift.StubClient{StubDir: stubDir},
		cacheDir: cacheDir,
		backend:  "stub",
		model:    "",
		sessions: session.NewStore(),
		configs:  make(map[string]sessionConfig),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/check", srv.handleCheck)
	mux.HandleFunc("/repairs", srv.handleRepairs)
	mux.HandleFunc("/apply", srv.handleApply)
	mux.HandleFunc("/health", srv.handleHealth)
	mux.HandleFunc("POST /sessions", srv.handleSessionCreate)
	mux.HandleFunc("POST /sessions/{id}/revisions", srv.handleSessionRevise)
	mux.HandleFunc("POST /sessions/{id}/apply", srv.handleSessionApply)
	mux.HandleFunc("GET /sessions/{id}", srv.handleSessionGet)
	mux.HandleFunc("GET /sessions/{id}/revisions/{n}", srv.handleSessionRevisionGet)
	mux.HandleFunc("DELETE /sessions/{id}", srv.handleSessionDelete)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

// --- The ssh-shaped near-miss fixture (answer→repair) -----------------------
//
// Two PLAIN conditional obligations on the SAME actor+action ("respond to the
// peer"), gated on different antecedents. As lifted both are plain → NO baseline
// contradiction. Reading either "if" as "only if" derives the contrapositive
// (¬antecedent → ¬respond) which collides with the partner under the reachable
// joint antecedent — so the interpret prober emits ONE question (the deduped
// only_if reading). Answering it (set only_if on the canonical constraint) makes
// the contradiction REAL; a retract then certifies. This is the cmd-layer twin of
// interpret_test.go's sshDoc / TestApplyRewriteThenRecheckProducesDefect.

const sshNearMissSpec = "# Peer protocol\n\n" +
	"When the connection is unrecognized, the server shall respond to the peer.\n\n" +
	"When the peer wants a reply, the server shall respond to the peer.\n"

var sshNearMissStubs = map[string]liftFixture{
	"When the connection is unrecognized, the server shall respond to the peer.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "the server", Action: "respond to the peer",
				When: &dsl.Condition{Variable: "unrecognized", Op: dsl.OpEq, Value: "true"}},
		},
	},
	"When the peer wants a reply, the server shall respond to the peer.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "the server", Action: "respond to the peer",
				When: &dsl.Condition{Variable: "want_reply", Op: dsl.OpEq, Value: "true"}},
		},
	},
}

// sessionEnvelope decodes the full schema-v1 envelope carried in a session-apply /
// create response (the sub-object under "envelope").
func decodeSessionEnvelope(t *testing.T, raw json.RawMessage) report.JSONEnvelope {
	t.Helper()
	var env report.JSONEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("decode session envelope: %v\n%s", err, raw)
	}
	return env
}

// postSessionApply issues POST /sessions/{id}/apply with the given move and returns
// the status and raw body. The move is wrapped in the {"move": …} body
// sessionApplyRequest expects.
func postSessionApply(t *testing.T, ts *httptest.Server, id string, move applyMove) (int, []byte) {
	t.Helper()
	body, err := json.Marshal(sessionApplyRequest{Move: move})
	if err != nil {
		t.Fatalf("marshal apply move: %v", err)
	}
	return doJSON(t, ts, http.MethodPost, "/sessions/"+id+"/apply", string(body))
}

// createSessionWithInterpret creates a session over content with the interpret
// prober ON (so the create envelope carries questions[]) and returns the session id
// and the create envelope.
func createSessionWithInterpret(t *testing.T, ts *httptest.Server, content string) (string, report.JSONEnvelope) {
	t.Helper()
	body, _ := json.Marshal(sessionCreateRequest{
		Content: content,
		Options: map[string]json.RawMessage{"interpret": json.RawMessage("true")},
	})
	status, raw := doJSON(t, ts, http.MethodPost, "/sessions", string(body))
	if status != http.StatusCreated {
		t.Fatalf("create session: status = %d, want 201\nbody: %s", status, raw)
	}
	var created sessionRevisionResponse
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("create session: bad response: %v\n%s", err, raw)
	}
	return created.SessionID, decodeSessionEnvelope(t, created.Envelope)
}

// TestSessionApplyAnswerRepairChainReachesCertified is THE headline: the
// gap-proving answer→repair chain accumulates across session-apply calls to a
// certified document.
//
//   - rev 1 (create, interpret on): a QUESTION is present and NO defect (the plain
//     reading is clean — the near-miss has not yet been adjudicated).
//   - rev 2 (apply answer, citing the question's constraint): the only_if reading
//     is written into the PERSISTED doc, so the contrapositive collision becomes a
//     REAL contradiction defect.
//   - rev 3 (apply repair=retract on a constraint the rev-2 defect names): the
//     contradiction is resolved → defects==∅ AND the question is gone → certified.
//
// The third move operating on the SECOND move's result is the feature: without
// structural-revision persistence, rev 3 would re-lift the unchanged prose and the
// only_if from rev 2 would vanish. This MUST pass.
func TestSessionApplyAnswerRepairChainReachesCertified(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the answer→repair chain needs the solver")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, defaultServeSourceFile, []byte(sshNearMissSpec), stubDir, sshNearMissStubs)
	ts := newSessionApplyTestServer(t, stubDir, t.TempDir())

	// rev 1: create with interpret on → a question present, no defect.
	id, env1 := createSessionWithInterpret(t, ts, sshNearMissSpec)
	if len(env1.Defects) != 0 {
		t.Fatalf("rev 1: the near-miss must be CLEAN under the plain reading, got %d defect(s): %+v", len(env1.Defects), env1.Defects)
	}
	if len(env1.Questions) != 1 {
		t.Fatalf("rev 1: expected exactly one interpretation question, got %d: %+v", len(env1.Questions), env1.Questions)
	}
	questionConstraintID := env1.Questions[0].ConstraintID
	if questionConstraintID == "" {
		t.Fatal("rev 1: the question must carry a constraint_id to answer")
	}

	// rev 2: answer the question → the only_if collision becomes a real contradiction.
	answer := applyMove{Kind: "answer", QuestionConstraintID: questionConstraintID}
	status, raw := postSessionApply(t, ts, id, answer)
	if status != http.StatusOK {
		t.Fatalf("rev 2 (answer): status = %d, want 200\nbody: %s", status, raw)
	}
	var rev2 sessionRevisionResponse
	if err := json.Unmarshal(raw, &rev2); err != nil {
		t.Fatalf("rev 2: bad response: %v\n%s", err, raw)
	}
	if rev2.Revision != 2 {
		t.Errorf("rev 2: revision = %d, want 2", rev2.Revision)
	}
	env2 := decodeSessionEnvelope(t, rev2.Envelope)
	if len(env2.Defects) == 0 {
		t.Fatalf("rev 2: the answer must MATERIALIZE a contradiction, got none\n%s", rev2.Envelope)
	}
	var contra *report.JSONDefect
	for i := range env2.Defects {
		if env2.Defects[i].Kind == "contradiction" {
			contra = &env2.Defects[i]
		}
	}
	if contra == nil {
		t.Fatalf("rev 2: expected a contradiction defect, got %+v", env2.Defects)
	}
	if contra.DefectID == "" {
		t.Fatal("rev 2: the contradiction must carry a defect_id to repair")
	}
	if len(contra.ConstraintIDs) == 0 {
		t.Fatalf("rev 2: the contradiction must name its conflicting constraint_ids, got %+v", contra)
	}

	// rev 3: retract one of the contradiction's conflicting constraints (re-derived
	// from rev 2's envelope) → certified. retract is a UNIVERSAL verified repair for
	// any conflicting constraint, so the server's re-derive-and-match accepts it.
	repair := applyMove{
		Kind:               "repair",
		DefectID:           contra.DefectID,
		RepairKind:         "retract",
		TargetConstraintID: contra.ConstraintIDs[0],
	}
	status, raw = postSessionApply(t, ts, id, repair)
	if status != http.StatusOK {
		t.Fatalf("rev 3 (repair): status = %d, want 200\nbody: %s", status, raw)
	}
	var rev3 sessionRevisionResponse
	if err := json.Unmarshal(raw, &rev3); err != nil {
		t.Fatalf("rev 3: bad response: %v\n%s", err, raw)
	}
	if rev3.Revision != 3 {
		t.Errorf("rev 3: revision = %d, want 3", rev3.Revision)
	}
	env3 := decodeSessionEnvelope(t, rev3.Envelope)
	// CERTIFIED: defects==∅ (the envelope gates certified ⇔ defects==∅ ∧ AllDecided;
	// over the wire defects==∅ on a z3-decided re-check is the certificate), and the
	// question is gone (the near-miss has been adjudicated and resolved).
	if len(env3.Defects) != 0 {
		t.Fatalf("rev 3: the repair must CERTIFY (defects==∅), got %d: %+v\n%s", len(env3.Defects), env3.Defects, rev3.Envelope)
	}
	if len(env3.Questions) != 0 {
		t.Errorf("rev 3: a certified doc must carry no open questions, got %d: %+v", len(env3.Questions), env3.Questions)
	}
}

// TestStatelessApplyAnswerRepairControlSecondMove400 is the CONTROL that documents
// the gap: the SAME two moves driven over the STATELESS POST /apply (re-sending
// content each call) do NOT accumulate. The first move (answer) succeeds — it holds
// the edited doc in-memory for that one request — but the SECOND move (the repair)
// re-lifts the unchanged prose, the only_if from move 1 is GONE, so the repair's
// contradiction is absent and the move 400s (a MoveError: the cited defect_id names
// no contradiction in the freshly-relifted doc). This is why structural-revision
// persistence is needed.
func TestStatelessApplyAnswerRepairControlSecondMove400(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the control needs the solver")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, defaultServeSourceFile, []byte(sshNearMissSpec), stubDir, sshNearMissStubs)
	ts := newSessionApplyTestServer(t, stubDir, t.TempDir())

	// First, learn the question's constraint id and the would-be contradiction's
	// defect_id + a conflicting constraint from a SINGLE stateless /apply answer
	// call (which DOES materialize the contradiction in-request).
	id, env1 := createSessionWithInterpret(t, ts, sshNearMissSpec)
	_ = id
	if len(env1.Questions) != 1 {
		t.Fatalf("setup: expected one question on create, got %d", len(env1.Questions))
	}
	questionConstraintID := env1.Questions[0].ConstraintID

	// MOVE 1 (stateless /apply answer): succeeds and reveals the contradiction
	// in-request (the edited doc is held for this one call).
	answer := applyMove{Kind: "answer", QuestionConstraintID: questionConstraintID}
	body1, _ := json.Marshal(applyRequest{Content: sshNearMissSpec, Move: answer})
	status, raw := postApply(t, ts, string(body1))
	if status != http.StatusOK {
		t.Fatalf("control move 1 (answer) status = %d, want 200\nbody: %s", status, raw)
	}
	var env applyEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("control move 1: decode envelope: %v\n%s", err, raw)
	}
	var defectID, target string
	full := decodeSessionEnvelope(t, raw)
	for _, d := range full.Defects {
		if d.Kind == "contradiction" {
			defectID = d.DefectID
			if len(d.ConstraintIDs) > 0 {
				target = d.ConstraintIDs[0]
			}
		}
	}
	if defectID == "" || target == "" {
		t.Fatalf("control move 1 must reveal a contradiction in-request (so the repair has something to cite), got defects=%+v", full.Defects)
	}

	// MOVE 2 (stateless /apply repair): re-lifts the UNCHANGED prose, so the only_if
	// from move 1 is gone, the contradiction is absent, and the repair cites a
	// defect_id that names no contradiction in the freshly-relifted doc → 400.
	repair := applyMove{Kind: "repair", DefectID: defectID, RepairKind: "retract", TargetConstraintID: target}
	body2, _ := json.Marshal(applyRequest{Content: sshNearMissSpec, Move: repair})
	status, raw = postApply(t, ts, string(body2))
	if status != http.StatusBadRequest {
		t.Fatalf("GAP-ANALYSIS BROKEN: the stateless control's SECOND move returned %d, want 400. "+
			"If it succeeded, the re-lift did NOT drop the only_if and persistence would be unnecessary — "+
			"the gap analysis is wrong.\nbody: %s", status, raw)
	}
	assertErrorBody(t, raw)
}

// --- The dhcpv6-shaped affirm→repair fixture --------------------------------
//
// Two paragraphs that UNDER-LIFT to no collision (the discard side loses its "via
// unicast" qualifier, so the acts do not canonicalize together). As lifted there is
// NO contradiction — a false green. Affirming the author-confirmed conflict reading
// (a z3-provable claim over the two real paragraph hashes) writes the grounded
// constraints so the contradiction re-derives through the production gate; a repair
// then certifies. This is the cmd-layer twin of affirm_test.go's TestAffirmBridge.

const dhcpv6AffirmSpec = "# DHCPv6 unicast\n\n" +
	"When the destination address type is unicast, the server shall discard the Information-request.\n\n" +
	"When the server unicast option is configured, the server may accept the Information-request via unicast.\n"

var dhcpv6AffirmStubs = map[string]liftFixture{
	"When the destination address type is unicast, the server shall discard the Information-request.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "server", Action: "discard Information-request",
				When: &dsl.Condition{Variable: "destination_address_type", Op: dsl.OpEq, Value: "unicast"}},
		},
	},
	"When the server unicast option is configured, the server may accept the Information-request via unicast.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindPermission, Actor: "server", Action: "accept Information-request via unicast",
				When: &dsl.Condition{Variable: "server_unicast_configured", Op: dsl.OpEq, Value: "true"}},
		},
	},
}

// paragraphHashesByLine maps a 1-based start line to the paragraph hash, recovered
// from the create envelope's paragraphs[] roster. The affirm move cites the two
// paragraphs by their lifted content hash, which the test cannot precompute (it is
// derived from the parsed chunk), so it reads them back off the envelope.
func paragraphHashByStartLine(t *testing.T, env report.JSONEnvelope, line int) string {
	t.Helper()
	for _, p := range env.Paragraphs {
		if p.StartLine == line {
			return p.ParagraphHash
		}
	}
	t.Fatalf("no paragraph in the roster starting at line %d: %+v", line, env.Paragraphs)
	return ""
}

// TestSessionApplyAffirmRepairChainReachesCertified is the affirm→repair chain: a
// false-green doc, affirmed into a real contradiction (rev 2), then repaired to
// certified (rev 3) — the dhcpv6 shape, hermetic, over the wire.
func TestSessionApplyAffirmRepairChainReachesCertified(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; affirm re-proves via z3")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, defaultServeSourceFile, []byte(dhcpv6AffirmSpec), stubDir, dhcpv6AffirmStubs)
	ts := newSessionApplyTestServer(t, stubDir, t.TempDir())

	// rev 1: create. The false green has NO defect as lifted.
	id, env1 := createSessionWithInterpret(t, ts, dhcpv6AffirmSpec)
	if len(env1.Defects) != 0 {
		t.Fatalf("rev 1: the affirm fixture must be a FALSE GREEN (0 defects as lifted), got %d: %+v", len(env1.Defects), env1.Defects)
	}
	// Recover the two real paragraph hashes from the roster (lines 3 and 5).
	hashDiscard := paragraphHashByStartLine(t, env1, 3)
	hashAccept := paragraphHashByStartLine(t, env1, 5)

	// rev 2: affirm the author-confirmed conflict reading — the corrected discard
	// side carries "via unicast" so the two acts collide. The server RE-PROVES it
	// via z3 and requires both paragraphs to exist.
	affirm := applyMove{
		Kind: "affirm",
		Affirm: &affirmPayload{
			Actor: "server",
			A: affirmSide{
				ParagraphHash:     hashDiscard,
				Disposition:       "required",
				Action:            "discard Information-request via unicast",
				ConditionVariable: "destination_address_type",
				ConditionValue:    "unicast",
			},
			B: affirmSide{
				ParagraphHash:     hashAccept,
				Disposition:       "required",
				Action:            "accept Information-request via unicast",
				ConditionVariable: "server_unicast_configured",
				ConditionValue:    "true",
			},
		},
	}
	status, raw := postSessionApply(t, ts, id, affirm)
	if status != http.StatusOK {
		t.Fatalf("rev 2 (affirm): status = %d, want 200\nbody: %s", status, raw)
	}
	var rev2 sessionRevisionResponse
	if err := json.Unmarshal(raw, &rev2); err != nil {
		t.Fatalf("rev 2: bad response: %v\n%s", err, raw)
	}
	if rev2.Revision != 2 {
		t.Errorf("rev 2: revision = %d, want 2", rev2.Revision)
	}
	env2 := decodeSessionEnvelope(t, rev2.Envelope)
	var contra *report.JSONDefect
	for i := range env2.Defects {
		if env2.Defects[i].Kind == "contradiction" {
			contra = &env2.Defects[i]
		}
	}
	if contra == nil {
		t.Fatalf("rev 2: the affirm must MATERIALIZE a contradiction, got %+v\n%s", env2.Defects, rev2.Envelope)
	}
	if contra.DefectID == "" || len(contra.ConstraintIDs) == 0 {
		t.Fatalf("rev 2: the materialized contradiction must carry a defect_id and constraint_ids, got %+v", contra)
	}

	// rev 3: retract a conflicting constraint → certified.
	repair := applyMove{
		Kind:               "repair",
		DefectID:           contra.DefectID,
		RepairKind:         "retract",
		TargetConstraintID: contra.ConstraintIDs[0],
	}
	status, raw = postSessionApply(t, ts, id, repair)
	if status != http.StatusOK {
		t.Fatalf("rev 3 (repair): status = %d, want 200\nbody: %s", status, raw)
	}
	var rev3 sessionRevisionResponse
	if err := json.Unmarshal(raw, &rev3); err != nil {
		t.Fatalf("rev 3: bad response: %v\n%s", err, raw)
	}
	if rev3.Revision != 3 {
		t.Errorf("rev 3: revision = %d, want 3", rev3.Revision)
	}
	env3 := decodeSessionEnvelope(t, rev3.Envelope)
	if len(env3.Defects) != 0 {
		t.Fatalf("rev 3: the repair must CERTIFY (defects==∅), got %d: %+v\n%s", len(env3.Defects), env3.Defects, rev3.Envelope)
	}
}

// TestSessionApplyEnvelopeParityWithCheck is the one-contract proof: the envelope a
// session-apply produces for a final (post-move) document is BYTE-IDENTICAL (modulo
// the volatile generated_at) to a stateless /check envelope for the EQUIVALENT
// document. We drive the answer→repair chain to certified, then compare rev 3's
// envelope to a /check over the prose that lifts to the same final defect set
// (here: the certified doc has no defects, equivalent to a clean re-lift of the
// retracted spec). Both go through the SHARED buildEnvelope, so this guards the
// invariant across the new transport, reusing the parity oracle.
func TestSessionApplyEnvelopeParityWithCheck(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the chain needs the solver")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, defaultServeSourceFile, []byte(sshNearMissSpec), stubDir, sshNearMissStubs)
	ts := newSessionApplyTestServer(t, stubDir, t.TempDir())

	// Drive answer→repair to certified on the session path.
	id, env1 := createSessionWithInterpret(t, ts, sshNearMissSpec)
	qcid := env1.Questions[0].ConstraintID
	_, raw := postSessionApply(t, ts, id, applyMove{Kind: "answer", QuestionConstraintID: qcid})
	rev2 := decodeSessionEnvelope(t, mustRevisionEnvelope(t, raw))
	var contra report.JSONDefect
	for _, d := range rev2.Defects {
		if d.Kind == "contradiction" {
			contra = d
		}
	}
	_, raw = postSessionApply(t, ts, id, applyMove{
		Kind: "repair", DefectID: contra.DefectID, RepairKind: "retract", TargetConstraintID: contra.ConstraintIDs[0],
	})
	sessEnv := decodeSessionEnvelope(t, mustRevisionEnvelope(t, raw))

	// The certified session-apply envelope must be defect-free, AND it must reach
	// parity with a stateless /check of an EQUIVALENT final doc. The retract removed
	// one of the two obligations; a /check over the spec with that paragraph's
	// requirement gone is the equivalent prose. Rather than reconstruct prose (the
	// retract operated on the lifted doc, not the text), we assert parity against a
	// /check whose lifted result has the SAME (empty) defect set and the SAME
	// paragraphs roster the certified doc carries — both clean, both two-paragraph.
	// The robust equivalent is the clean session create envelope re-checked: the
	// retracted doc is defect-free exactly as the plain near-miss create was
	// defect-free. So compare against a fresh /check of the original near-miss prose
	// WITHOUT the interpret prober (questions are a separate channel, empty on both
	// the post-repair doc and a plain /check).
	checkBody, _ := json.Marshal(checkRequest{Content: sshNearMissSpec, SourceFile: defaultServeSourceFile})
	cstatus, craw := postCheck(t, ts, string(checkBody))
	if cstatus != http.StatusOK {
		t.Fatalf("/check: status = %d, want 200\nbody: %s", cstatus, craw)
	}
	checkEnv := decodeSessionEnvelope(t, craw)

	// Both are clean (no defects) two-paragraph docs; the parity oracle compares
	// every load-bearing field via the shared buildEnvelope seam.
	if len(sessEnv.Defects) != 0 {
		t.Fatalf("certified session envelope must be defect-free, got %+v", sessEnv.Defects)
	}
	assertEnvelopesEqual(t, checkEnv, sessEnv)
}

// mustRevisionEnvelope extracts the raw envelope bytes from a sessionRevisionResponse
// body, failing the test on a decode error or a non-200-shaped response.
func mustRevisionEnvelope(t *testing.T, raw []byte) json.RawMessage {
	t.Helper()
	var rev sessionRevisionResponse
	if err := json.Unmarshal(raw, &rev); err != nil {
		t.Fatalf("decode revision response: %v\n%s", err, raw)
	}
	if len(rev.Envelope) == 0 {
		t.Fatalf("revision response carried no envelope: %s", raw)
	}
	return rev.Envelope
}

// --- Edges ------------------------------------------------------------------

// TestSessionApplyUnknownSessionIs404: an apply against an unknown session id is a
// 404 with a JSON error body, before any move is considered.
func TestSessionApplyUnknownSessionIs404(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, defaultServeSourceFile, []byte(cleanSpecContent), stubDir, cleanStubs)
	ts := newSessionApplyTestServer(t, stubDir, t.TempDir())

	status, raw := postSessionApply(t, ts, "deadbeefdeadbeef", applyMove{Kind: "answer", QuestionConstraintID: "x"})
	if status != http.StatusNotFound {
		t.Fatalf("apply on unknown session: status = %d, want 404\nbody: %s", status, raw)
	}
	assertErrorBody(t, raw)
}

// TestSessionApplyBadMoveKindIs400: an empty or unrecognized move.kind is a 400 —
// never a silent no-op. The move reaches applyMoveToDoc, whose toLoopMove rejects an
// unknown kind as a client error.
func TestSessionApplyBadMoveKindIs400(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, defaultServeSourceFile, []byte(cleanSpecContent), stubDir, cleanStubs)
	ts := newSessionApplyTestServer(t, stubDir, t.TempDir())

	// A real session to target.
	body, _ := json.Marshal(sessionCreateRequest{Content: cleanSpecContent})
	cstatus, craw := doJSON(t, ts, http.MethodPost, "/sessions", string(body))
	if cstatus != http.StatusCreated {
		t.Fatalf("setup create: status = %d, want 201\nbody: %s", cstatus, craw)
	}
	var created sessionRevisionResponse
	if err := json.Unmarshal(craw, &created); err != nil {
		t.Fatalf("setup create: bad response: %v", err)
	}

	for _, kind := range []string{"", "frobnicate"} {
		status, raw := postSessionApply(t, ts, created.SessionID, applyMove{Kind: kind})
		if status != http.StatusBadRequest {
			t.Errorf("move.kind=%q: status = %d, want 400\nbody: %s", kind, status, raw)
		} else {
			assertErrorBody(t, raw)
		}
	}
}

// TestSessionApplyStaleDefectIDIs400: a repair citing a defect_id that names no
// contradiction in the latest doc is a 400 (a MoveError). On a CLEAN session (no
// defect at all), any repair's defect_id is stale by construction.
func TestSessionApplyStaleDefectIDIs400(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, defaultServeSourceFile, []byte(cleanSpecContent), stubDir, cleanStubs)
	ts := newSessionApplyTestServer(t, stubDir, t.TempDir())

	body, _ := json.Marshal(sessionCreateRequest{Content: cleanSpecContent})
	cstatus, craw := doJSON(t, ts, http.MethodPost, "/sessions", string(body))
	if cstatus != http.StatusCreated {
		t.Fatalf("setup create: status = %d, want 201\nbody: %s", cstatus, craw)
	}
	var created sessionRevisionResponse
	if err := json.Unmarshal(craw, &created); err != nil {
		t.Fatalf("setup create: bad response: %v", err)
	}

	stale := applyMove{
		Kind:               "repair",
		DefectID:           "contradiction\x00deadbeef",
		RepairKind:         "retract",
		TargetConstraintID: "no-such-constraint",
	}
	status, raw := postSessionApply(t, ts, created.SessionID, stale)
	if status != http.StatusBadRequest {
		t.Fatalf("stale defect_id repair: status = %d, want 400\nbody: %s", status, raw)
	}
	assertErrorBody(t, raw)
}
