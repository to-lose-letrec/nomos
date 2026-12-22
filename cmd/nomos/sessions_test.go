package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/report"
	"github.com/to-lose-letrec/nomos/internal/session"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// newSessionTestServer builds a checkServer backed by the stub LLM over stubDir,
// a FIXED cache dir (so incrementality tests can observe cold→warm cache
// behaviour across requests), the session store, and the config map; it wires the
// full mux (/check + the /sessions routes) so session and parity behaviour are
// exercised over the same server the production runServe builds. cacheDir is
// passed explicitly so a test can point create and a later revise at the SAME
// cache and assert cache hits.
func newSessionTestServer(t *testing.T, stubDir, cacheDir string) *httptest.Server {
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
	mux.HandleFunc("/health", srv.handleHealth)
	mux.HandleFunc("POST /sessions", srv.handleSessionCreate)
	mux.HandleFunc("POST /sessions/{id}/revisions", srv.handleSessionRevise)
	mux.HandleFunc("POST /sessions/{id}/repin", srv.handleSessionRepin)
	mux.HandleFunc("GET /sessions/{id}", srv.handleSessionGet)
	mux.HandleFunc("GET /sessions/{id}/revisions/{n}", srv.handleSessionRevisionGet)
	mux.HandleFunc("DELETE /sessions/{id}", srv.handleSessionDelete)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

// doJSON issues an HTTP request with the given method, path, and optional JSON
// body, returning the status and raw response bytes.
func doJSON(t *testing.T, ts *httptest.Server, method, path, body string) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, ts.URL+path, r)
	if err != nil {
		t.Fatalf("build %s %s: %v", method, path, err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s response: %v", method, path, err)
	}
	return resp.StatusCode, raw
}

// TestSessionLifecycle drives the full create→revise→get→get-revision→delete→404
// path against a session-wired server and asserts every status code, the revision
// numbering, and that envelopes are carried where expected.
func TestSessionLifecycle(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(cleanSpecContent), stubDir, cleanStubs)
	ts := newSessionTestServer(t, stubDir, t.TempDir())

	// Create.
	body, _ := json.Marshal(sessionCreateRequest{Content: cleanSpecContent})
	status, raw := doJSON(t, ts, http.MethodPost, "/sessions", string(body))
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d, want 201\nbody: %s", status, raw)
	}
	var created sessionRevisionResponse
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("create: bad response: %v\n%s", err, raw)
	}
	if created.SessionID == "" {
		t.Fatalf("create: empty session_id")
	}
	if created.Revision != 1 {
		t.Errorf("create: revision = %d, want 1", created.Revision)
	}
	assertEnvelopeV1(t, created.Envelope)
	id := created.SessionID

	// Revise.
	revBody, _ := json.Marshal(sessionReviseRequest{Content: cleanSpecContent})
	status, raw = doJSON(t, ts, http.MethodPost, "/sessions/"+id+"/revisions", string(revBody))
	if status != http.StatusOK {
		t.Fatalf("revise: status = %d, want 200\nbody: %s", status, raw)
	}
	var revised sessionRevisionResponse
	if err := json.Unmarshal(raw, &revised); err != nil {
		t.Fatalf("revise: bad response: %v\n%s", err, raw)
	}
	if revised.Revision != 2 {
		t.Errorf("revise: revision = %d, want 2", revised.Revision)
	}
	if revised.SessionID != "" {
		t.Errorf("revise: session_id should be omitted on revise, got %q", revised.SessionID)
	}
	assertEnvelopeV1(t, revised.Envelope)

	// GET session: metadata only, NO envelopes per revision.
	status, raw = doJSON(t, ts, http.MethodGet, "/sessions/"+id, "")
	if status != http.StatusOK {
		t.Fatalf("get session: status = %d, want 200\nbody: %s", status, raw)
	}
	var got sessionGetResponse
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("get session: bad response: %v\n%s", err, raw)
	}
	if got.SessionID != id {
		t.Errorf("get session: session_id = %q, want %q", got.SessionID, id)
	}
	if got.SourceFile != defaultServeSourceFile {
		t.Errorf("get session: source_file = %q, want %q", got.SourceFile, defaultServeSourceFile)
	}
	if len(got.Revisions) != 2 {
		t.Fatalf("get session: revisions = %d, want 2", len(got.Revisions))
	}
	if got.Revisions[0].Num != 1 || got.Revisions[1].Num != 2 {
		t.Errorf("get session: revision nums = %d,%d, want 1,2", got.Revisions[0].Num, got.Revisions[1].Num)
	}
	// The GET /sessions/{id} list is metadata-only: it must NOT carry envelopes.
	// sessionRevisionMeta has no Envelope field, so re-decode the raw JSON and
	// assert no "envelope" key appears under any revision.
	if strings.Contains(string(raw), "\"envelope\"") {
		t.Errorf("get session: revision list must NOT include envelopes, got: %s", raw)
	}

	// GET revision N: carries the envelope.
	status, raw = doJSON(t, ts, http.MethodGet, "/sessions/"+id+"/revisions/2", "")
	if status != http.StatusOK {
		t.Fatalf("get revision: status = %d, want 200\nbody: %s", status, raw)
	}
	var revGot sessionRevisionResponse
	if err := json.Unmarshal(raw, &revGot); err != nil {
		t.Fatalf("get revision: bad response: %v\n%s", err, raw)
	}
	if revGot.Revision != 2 {
		t.Errorf("get revision: revision = %d, want 2", revGot.Revision)
	}
	assertEnvelopeV1(t, revGot.Envelope)

	// DELETE.
	status, raw = doJSON(t, ts, http.MethodDelete, "/sessions/"+id, "")
	if status != http.StatusNoContent {
		t.Fatalf("delete: status = %d, want 204\nbody: %s", status, raw)
	}
	if len(raw) != 0 {
		t.Errorf("delete: 204 body should be empty, got: %s", raw)
	}

	// GET after delete → 404.
	status, raw = doJSON(t, ts, http.MethodGet, "/sessions/"+id, "")
	if status != http.StatusNotFound {
		t.Fatalf("get after delete: status = %d, want 404\nbody: %s", status, raw)
	}
	assertErrorBody(t, raw)
}

// TestSessionErrorCodes covers the 4xx paths: an unknown id (revise/get/delete →
// 404), missing content on create and revise (→ 400), a bad option on create (→
// 400), and an out-of-range / non-numeric revision (→ 404).
func TestSessionErrorCodes(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(cleanSpecContent), stubDir, cleanStubs)
	ts := newSessionTestServer(t, stubDir, t.TempDir())

	// Unknown id on revise/get/delete → 404.
	for _, tc := range []struct {
		method, path, body string
	}{
		{http.MethodPost, "/sessions/deadbeef/revisions", `{"content":"x"}`},
		{http.MethodGet, "/sessions/deadbeef", ""},
		{http.MethodGet, "/sessions/deadbeef/revisions/1", ""},
		{http.MethodDelete, "/sessions/deadbeef", ""},
	} {
		status, raw := doJSON(t, ts, tc.method, tc.path, tc.body)
		if status != http.StatusNotFound {
			t.Errorf("%s %s: status = %d, want 404\nbody: %s", tc.method, tc.path, status, raw)
		} else {
			assertErrorBody(t, raw)
		}
	}

	// Missing content on create → 400.
	status, raw := doJSON(t, ts, http.MethodPost, "/sessions", `{"source_file":"x.md"}`)
	if status != http.StatusBadRequest {
		t.Errorf("create missing content: status = %d, want 400\nbody: %s", status, raw)
	} else {
		assertErrorBody(t, raw)
	}

	// Bad option on create → 400, before the pipeline runs.
	status, raw = doJSON(t, ts, http.MethodPost, "/sessions",
		`{"content":"x","options":{"no_such_option":true}}`)
	if status != http.StatusBadRequest {
		t.Errorf("create bad option: status = %d, want 400\nbody: %s", status, raw)
	} else {
		assertErrorBody(t, raw)
		if !strings.Contains(string(raw), "no_such_option") {
			t.Errorf("create bad option: error should name the key, got: %s", raw)
		}
	}

	// Create a real session so the revise/revision-range errors target a live id.
	body, _ := json.Marshal(sessionCreateRequest{Content: cleanSpecContent})
	cstatus, craw := doJSON(t, ts, http.MethodPost, "/sessions", string(body))
	if cstatus != http.StatusCreated {
		t.Fatalf("setup create: status = %d, want 201\nbody: %s", cstatus, craw)
	}
	var created sessionRevisionResponse
	if err := json.Unmarshal(craw, &created); err != nil {
		t.Fatalf("setup create: bad response: %v", err)
	}
	id := created.SessionID

	// Missing content on revise → 400.
	status, raw = doJSON(t, ts, http.MethodPost, "/sessions/"+id+"/revisions", `{}`)
	if status != http.StatusBadRequest {
		t.Errorf("revise missing content: status = %d, want 400\nbody: %s", status, raw)
	} else {
		assertErrorBody(t, raw)
	}

	// Out-of-range and non-numeric revision → 404 (only revision 1 exists).
	for _, n := range []string{"0", "2", "99", "abc"} {
		status, raw = doJSON(t, ts, http.MethodGet, "/sessions/"+id+"/revisions/"+n, "")
		if status != http.StatusNotFound {
			t.Errorf("get revision %q: status = %d, want 404\nbody: %s", n, status, raw)
		} else {
			assertErrorBody(t, raw)
		}
	}
}

// TestSessionEnvelopeParityWithCheck is the load-bearing parity proof for the
// stateful path: the envelope carried inside a POST /sessions create response is
// BYTE-IDENTICAL (modulo the volatile generated_at timestamp) to the envelope a
// stateless POST /check returns for the same content + options. Both go through
// the SAME buildEnvelope helper, so this guards the one-contract invariant across
// the new transport. We compare via the parity oracle on the envelope sub-object.
func TestSessionEnvelopeParityWithCheck(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; contradiction check requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(contradictionSpecContent), stubDir, contradictionDeadlineStubs)

	// Stateless /check with a fresh cache.
	checkSrv := newSessionTestServer(t, stubDir, t.TempDir())
	checkBody, _ := json.Marshal(checkRequest{Content: contradictionSpecContent})
	cstatus, craw := postCheck(t, checkSrv, string(checkBody))
	if cstatus != http.StatusOK {
		t.Fatalf("/check: status = %d, want 200\nbody: %s", cstatus, craw)
	}
	var checkEnv report.JSONEnvelope
	if err := json.Unmarshal(craw, &checkEnv); err != nil {
		t.Fatalf("/check: bad envelope: %v\n%s", err, craw)
	}

	// Stateful create with a fresh (independent) cache — parity must NOT depend on
	// cache state; the envelope is a function of the lifted Result, which is the
	// same for the same content.
	sessSrv := newSessionTestServer(t, stubDir, t.TempDir())
	sbody, _ := json.Marshal(sessionCreateRequest{Content: contradictionSpecContent})
	sstatus, sraw := doJSON(t, sessSrv, http.MethodPost, "/sessions", string(sbody))
	if sstatus != http.StatusCreated {
		t.Fatalf("/sessions create: status = %d, want 201\nbody: %s", sstatus, sraw)
	}
	var created sessionRevisionResponse
	if err := json.Unmarshal(sraw, &created); err != nil {
		t.Fatalf("/sessions create: bad response: %v\n%s", err, sraw)
	}
	var sessEnv report.JSONEnvelope
	if err := json.Unmarshal(created.Envelope, &sessEnv); err != nil {
		t.Fatalf("/sessions create: envelope not a valid v1 envelope: %v\n%s", err, created.Envelope)
	}

	assertEnvelopesEqual(t, checkEnv, sessEnv)

	// Guard against a vacuous pass: the shared content carries a contradiction, so
	// both envelopes must report it.
	if len(sessEnv.Defects) == 0 {
		t.Fatalf("expected the contradiction in the session envelope, got none: %s", created.Envelope)
	}
	if sessEnv.Defects[0].Kind != "contradiction" {
		t.Errorf("session envelope defect kind = %q, want contradiction", sessEnv.Defects[0].Kind)
	}
}

// TestSessionIncrementality proves lift_stats reflects the cache reality: a create
// on a COLD cache lifts every paragraph (cached==0, lifted==total), and an
// IMMEDIATE revise with IDENTICAL content against the now-WARM shared cache serves
// every paragraph from cache (cached==total, lifted==0). Both requests run against
// the same server, so they share the one cache dir.
func TestSessionIncrementality(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(cleanSpecContent), stubDir, cleanStubs)
	ts := newSessionTestServer(t, stubDir, t.TempDir())

	// COLD: create on a fresh cache → all lifted, none cached.
	body, _ := json.Marshal(sessionCreateRequest{Content: cleanSpecContent})
	status, raw := doJSON(t, ts, http.MethodPost, "/sessions", string(body))
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d, want 201\nbody: %s", status, raw)
	}
	var created sessionRevisionResponse
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("create: bad response: %v\n%s", err, raw)
	}
	cold := created.LiftStats
	if cold.ParagraphsTotal == 0 {
		t.Fatalf("create: paragraphs_total = 0, fixture should have paragraphs")
	}
	if cold.ParagraphsCached != 0 {
		t.Errorf("cold create: paragraphs_cached = %d, want 0 (fresh cache)", cold.ParagraphsCached)
	}
	if cold.ParagraphsLifted != cold.ParagraphsTotal {
		t.Errorf("cold create: lifted = %d, want total = %d", cold.ParagraphsLifted, cold.ParagraphsTotal)
	}

	// WARM: revise with IDENTICAL content against the warmed shared cache → all
	// cached, none lifted.
	revBody, _ := json.Marshal(sessionReviseRequest{Content: cleanSpecContent})
	status, raw = doJSON(t, ts, http.MethodPost, "/sessions/"+created.SessionID+"/revisions", string(revBody))
	if status != http.StatusOK {
		t.Fatalf("revise: status = %d, want 200\nbody: %s", status, raw)
	}
	var revised sessionRevisionResponse
	if err := json.Unmarshal(raw, &revised); err != nil {
		t.Fatalf("revise: bad response: %v\n%s", err, raw)
	}
	warm := revised.LiftStats
	if warm.ParagraphsTotal != cold.ParagraphsTotal {
		t.Errorf("warm revise: paragraphs_total = %d, want %d (same content)", warm.ParagraphsTotal, cold.ParagraphsTotal)
	}
	if warm.ParagraphsCached != warm.ParagraphsTotal {
		t.Errorf("warm revise: paragraphs_cached = %d, want total = %d (identical content, warm cache)", warm.ParagraphsCached, warm.ParagraphsTotal)
	}
	if warm.ParagraphsLifted != 0 {
		t.Errorf("warm revise: paragraphs_lifted = %d, want 0 (identical content, warm cache)", warm.ParagraphsLifted)
	}
}

// incrMultiParaSpec is the COLD spec for the one-paragraph-edit incrementality
// proof: three independent clean paragraphs, each with its own stub fixture. It
// is "edited paragraphs re-lift, untouched ones are free" made
// concrete — and it needs MORE than one paragraph so a single-paragraph edit can
// leave the rest cached.
const incrMultiParaSpec = "# Multi-paragraph spec\n\n" +
	"The system shall close idle sessions after 30 minutes.\n\n" +
	"The system shall log every session close.\n\n" +
	"The system shall encrypt all data at rest.\n"

// incrMultiParaEditedSpec is incrMultiParaSpec with EXACTLY ONE paragraph edited
// (the third: "at rest" → "in transit") and the other two BYTE-IDENTICAL. The
// edit changes that paragraph's content hash but not the others', so on a warm
// shared cache the two untouched paragraphs hit cache and only the edited one
// re-lifts.
const incrMultiParaEditedSpec = "# Multi-paragraph spec\n\n" +
	"The system shall close idle sessions after 30 minutes.\n\n" +
	"The system shall log every session close.\n\n" +
	"The system shall encrypt all data in transit.\n"

// incrMultiParaStubs seeds every paragraph across BOTH the cold and edited specs
// (the two shared paragraphs once, plus both variants of the third) so the stub
// client resolves every chunk the test ever lifts. The two reused paragraphs draw
// their constraints from cleanStubs; the two encryption variants lift to a shell
// (no constraints) — enough to exercise the lift+cache path without adding a
// contradiction.
var incrMultiParaStubs = map[string]liftFixture{
	"The system shall close idle sessions after 30 minutes.": cleanStubs["The system shall close idle sessions after 30 minutes."],
	"The system shall log every session close.":              cleanStubs["The system shall log every session close."],
	"The system shall encrypt all data at rest.":             {},
	"The system shall encrypt all data in transit.":          {},
}

// TestSessionIncrementalityOnePivotEdited is the feature's load-bearing
// justification: an editing loop that re-lifts ONLY the paragraphs that changed.
// A cold create over a THREE-paragraph spec lifts all three (cached==0,
// lifted==total); a revise that edits EXACTLY ONE paragraph (the other two
// byte-identical) against the now-warm shared cache serves the two untouched
// paragraphs from cache and re-lifts only the edited one. With the stub backend
// the per-paragraph fingerprint is stable across the edit (the stub builds no
// document census/vocabulary), so the incremental win is exact: cached==total-1,
// lifted==1. This is the honest measurement — the assertions bound the win
// (cached>=total-1, lifted>=1) rather than forcing lifted==1, so a backend whose
// edit perturbed the census would still pass by reporting MORE lifted, never a
// false incremental win.
func TestSessionIncrementalityOnePivotEdited(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	stubDir := t.TempDir()
	// Seed BOTH specs so every paragraph (including both encryption variants) has a
	// stub; the cold and edited runs share the same stub directory.
	seedStubsFromContent(t, "spec.md", []byte(incrMultiParaSpec), stubDir, incrMultiParaStubs)
	seedStubsFromContent(t, "spec.md", []byte(incrMultiParaEditedSpec), stubDir, incrMultiParaStubs)
	ts := newSessionTestServer(t, stubDir, t.TempDir())

	// COLD: create over the three-paragraph spec on a fresh cache → all lifted.
	body, _ := json.Marshal(sessionCreateRequest{Content: incrMultiParaSpec})
	status, raw := doJSON(t, ts, http.MethodPost, "/sessions", string(body))
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d, want 201\nbody: %s", status, raw)
	}
	var created sessionRevisionResponse
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("create: bad response: %v\n%s", err, raw)
	}
	cold := created.LiftStats
	if cold.ParagraphsTotal < 3 {
		t.Fatalf("cold create: paragraphs_total = %d, want >= 3 (multi-paragraph fixture)", cold.ParagraphsTotal)
	}
	if cold.ParagraphsCached != 0 {
		t.Errorf("cold create: paragraphs_cached = %d, want 0 (fresh cache)", cold.ParagraphsCached)
	}
	if cold.ParagraphsLifted != cold.ParagraphsTotal {
		t.Errorf("cold create: lifted = %d, want total = %d", cold.ParagraphsLifted, cold.ParagraphsTotal)
	}

	// EDIT: revise with ONE paragraph changed against the warm shared cache.
	revBody, _ := json.Marshal(sessionReviseRequest{Content: incrMultiParaEditedSpec})
	status, raw = doJSON(t, ts, http.MethodPost, "/sessions/"+created.SessionID+"/revisions", string(revBody))
	if status != http.StatusOK {
		t.Fatalf("revise: status = %d, want 200\nbody: %s", status, raw)
	}
	var revised sessionRevisionResponse
	if err := json.Unmarshal(raw, &revised); err != nil {
		t.Fatalf("revise: bad response: %v\n%s", err, raw)
	}
	edit := revised.LiftStats

	// Same paragraph count (we replaced one paragraph's text, not its existence).
	if edit.ParagraphsTotal != cold.ParagraphsTotal {
		t.Errorf("edit revise: paragraphs_total = %d, want %d (same paragraph count)", edit.ParagraphsTotal, cold.ParagraphsTotal)
	}
	// The incremental win must be REAL and VISIBLE: the untouched paragraphs are
	// free. With N paragraphs and ONE edited, at least N-1 are cached.
	if edit.ParagraphsCached < edit.ParagraphsTotal-1 {
		t.Errorf("edit revise: paragraphs_cached = %d, want >= %d (only the edited paragraph should re-lift)",
			edit.ParagraphsCached, edit.ParagraphsTotal-1)
	}
	// And SOME re-lift happened — the edited paragraph is not free. (Honest lower
	// bound: a census-perturbing backend would report MORE, never a vacuous 0.)
	if edit.ParagraphsLifted < 1 {
		t.Errorf("edit revise: paragraphs_lifted = %d, want >= 1 (the edited paragraph re-lifts)", edit.ParagraphsLifted)
	}
	// The accounting must close: cached + lifted == total on every run.
	if edit.ParagraphsCached+edit.ParagraphsLifted != edit.ParagraphsTotal {
		t.Errorf("edit revise: cached(%d) + lifted(%d) != total(%d)", edit.ParagraphsCached, edit.ParagraphsLifted, edit.ParagraphsTotal)
	}
	// Strict incremental win on the stub backend (stable fingerprint): exactly the
	// edited paragraph re-lifts. This is the concrete "untouched paragraphs are
	// free" claim. It is a tighter check than the bounds above; if a future change
	// perturbs the per-paragraph fingerprint under the stub, this localizes it.
	if edit.ParagraphsLifted != 1 {
		t.Errorf("edit revise: paragraphs_lifted = %d, want exactly 1 on the stub backend (stable fingerprint, one paragraph edited)", edit.ParagraphsLifted)
	}
	if edit.ParagraphsCached != edit.ParagraphsTotal-1 {
		t.Errorf("edit revise: paragraphs_cached = %d, want total-1 = %d (the two untouched paragraphs are free)",
			edit.ParagraphsCached, edit.ParagraphsTotal-1)
	}
}

// TestSessionContradictionStill201 confirms a defect-bearing spec routed through a
// session is still 201 on create (and 200 on revise) with the contradiction
// carried in the envelope — defects are data on the stateful path too.
func TestSessionContradictionStill201(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; contradiction check requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(contradictionSpecContent), stubDir, contradictionDeadlineStubs)
	ts := newSessionTestServer(t, stubDir, t.TempDir())

	body, _ := json.Marshal(sessionCreateRequest{Content: contradictionSpecContent})
	status, raw := doJSON(t, ts, http.MethodPost, "/sessions", string(body))
	if status != http.StatusCreated {
		t.Fatalf("create defect-bearing: status = %d, want 201 (defects are data)\nbody: %s", status, raw)
	}
	var created sessionRevisionResponse
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("create: bad response: %v\n%s", err, raw)
	}
	var env report.JSONEnvelope
	if err := json.Unmarshal(created.Envelope, &env); err != nil {
		t.Fatalf("create: bad envelope: %v\n%s", err, created.Envelope)
	}
	if len(env.Defects) == 0 {
		t.Fatalf("create: expected a contradiction in the 201 envelope, got none: %s", created.Envelope)
	}
	if env.Defects[0].Kind != "contradiction" {
		t.Errorf("create: defect kind = %q, want contradiction", env.Defects[0].Kind)
	}

	// Revise → still 200 with the contradiction.
	revBody, _ := json.Marshal(sessionReviseRequest{Content: contradictionSpecContent})
	status, raw = doJSON(t, ts, http.MethodPost, "/sessions/"+created.SessionID+"/revisions", string(revBody))
	if status != http.StatusOK {
		t.Fatalf("revise defect-bearing: status = %d, want 200\nbody: %s", status, raw)
	}
	var revised sessionRevisionResponse
	if err := json.Unmarshal(raw, &revised); err != nil {
		t.Fatalf("revise: bad response: %v\n%s", err, raw)
	}
	var renv report.JSONEnvelope
	if err := json.Unmarshal(revised.Envelope, &renv); err != nil {
		t.Fatalf("revise: bad envelope: %v\n%s", err, revised.Envelope)
	}
	if len(renv.Defects) == 0 {
		t.Errorf("revise: expected the contradiction in the 200 envelope, got none: %s", revised.Envelope)
	}
}

// defectFixContradictionSpec is REVISION 1 of the defect-fixing loop: the
// deadline contradiction (respond within 30s AND no sooner than 60s — joint
// UNSAT), reusing the contradictionDeadlineStubs fixture.
const defectFixContradictionSpec = "# Response deadline\n\n" +
	"The system shall respond to a request within 30 seconds of receipt.\n\n" +
	"The system shall respond to a request no sooner than 60 seconds after receipt.\n"

// defectFixCleanSpec is REVISION 2: the second paragraph is EDITED so it no
// longer conflicts with the first (a logging obligation, not a contradictory
// timing bound). The first paragraph is byte-identical, so the contradiction is
// gone while the surviving paragraph stays cached — the fix is local and the
// envelope's defects change across revisions accordingly.
const defectFixCleanSpec = "# Response deadline\n\n" +
	"The system shall respond to a request within 30 seconds of receipt.\n\n" +
	"The system shall log every response sent to a client.\n"

// defectFixStubs resolves every paragraph across both revisions: the two
// contradiction paragraphs (from contradictionDeadlineStubs) and the replacement
// logging paragraph (a single clean obligation, borrowed from cleanStubs).
var defectFixStubs = map[string]liftFixture{
	"The system shall respond to a request within 30 seconds of receipt.":            contradictionDeadlineStubs["The system shall respond to a request within 30 seconds of receipt."],
	"The system shall respond to a request no sooner than 60 seconds after receipt.": contradictionDeadlineStubs["The system shall respond to a request no sooner than 60 seconds after receipt."],
	"The system shall log every response sent to a client.":                          {Constraints: cleanStubs["The system shall log every session close."].Constraints},
}

// TestSessionDefectFixingEditLoop is the defect-bearing edit loop: a session whose
// first revision carries a contradiction, then an edit that FIXES it. Revision 1
// (create, 201) reports the contradiction in its envelope; revision 2 (revise,
// 200) edits the conflicting paragraph and the envelope is clean — the defect set
// CHANGES across revisions, and every status is 2xx (defects are data, not
// transport errors). It also confirms the fix is LOCAL: the surviving first
// paragraph is served from cache while only the edited paragraph re-lifts, and the
// per-revision GET replays each revision's envelope faithfully (the history is the
// audit trail of the fix). Finally it checks the REVISE envelope reaches /check
// parity — closing the parity gap on the revise path, where create parity is
// covered by TestSessionEnvelopeParityWithCheck.
func TestSessionDefectFixingEditLoop(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; contradiction check requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(defectFixContradictionSpec), stubDir, defectFixStubs)
	seedStubsFromContent(t, "spec.md", []byte(defectFixCleanSpec), stubDir, defectFixStubs)
	ts := newSessionTestServer(t, stubDir, t.TempDir())

	// REVISION 1: create with the contradiction → 201, defect present.
	body, _ := json.Marshal(sessionCreateRequest{Content: defectFixContradictionSpec})
	status, raw := doJSON(t, ts, http.MethodPost, "/sessions", string(body))
	if status != http.StatusCreated {
		t.Fatalf("create (rev1): status = %d, want 201\nbody: %s", status, raw)
	}
	var rev1 sessionRevisionResponse
	if err := json.Unmarshal(raw, &rev1); err != nil {
		t.Fatalf("create (rev1): bad response: %v\n%s", err, raw)
	}
	var env1 report.JSONEnvelope
	if err := json.Unmarshal(rev1.Envelope, &env1); err != nil {
		t.Fatalf("create (rev1): bad envelope: %v\n%s", err, rev1.Envelope)
	}
	if len(env1.Defects) == 0 {
		t.Fatalf("rev1: expected the contradiction in the create envelope, got none: %s", rev1.Envelope)
	}
	if env1.Defects[0].Kind != "contradiction" {
		t.Errorf("rev1: defect kind = %q, want contradiction", env1.Defects[0].Kind)
	}

	// REVISION 2: revise with the FIX → 200, defects gone.
	revBody, _ := json.Marshal(sessionReviseRequest{Content: defectFixCleanSpec})
	status, raw = doJSON(t, ts, http.MethodPost, "/sessions/"+rev1.SessionID+"/revisions", string(revBody))
	if status != http.StatusOK {
		t.Fatalf("revise (rev2): status = %d, want 200\nbody: %s", status, raw)
	}
	var rev2 sessionRevisionResponse
	if err := json.Unmarshal(raw, &rev2); err != nil {
		t.Fatalf("revise (rev2): bad response: %v\n%s", err, raw)
	}
	var env2 report.JSONEnvelope
	if err := json.Unmarshal(rev2.Envelope, &env2); err != nil {
		t.Fatalf("revise (rev2): bad envelope: %v\n%s", err, rev2.Envelope)
	}
	// The defect set CHANGED across revisions: the fix cleared the contradiction.
	if len(env2.Defects) != 0 {
		t.Errorf("rev2: expected the fix to clear all defects, got %d: %+v", len(env2.Defects), env2.Defects)
	}

	// The fix is LOCAL: the unchanged first paragraph stayed cached, only the
	// edited paragraph re-lifted (2 paragraphs total, 1 edited).
	if rev2.LiftStats.ParagraphsTotal != 2 {
		t.Fatalf("rev2: paragraphs_total = %d, want 2", rev2.LiftStats.ParagraphsTotal)
	}
	if rev2.LiftStats.ParagraphsCached != 1 {
		t.Errorf("rev2: paragraphs_cached = %d, want 1 (the unchanged first paragraph is free)", rev2.LiftStats.ParagraphsCached)
	}
	if rev2.LiftStats.ParagraphsLifted != 1 {
		t.Errorf("rev2: paragraphs_lifted = %d, want 1 (only the edited paragraph re-lifts)", rev2.LiftStats.ParagraphsLifted)
	}

	// The history is the audit trail of the fix: the per-revision GET replays each
	// revision's envelope faithfully — rev 1 still carries the contradiction, rev 2
	// is clean — so a consumer can diff the fix after the fact.
	_, raw = doJSON(t, ts, http.MethodGet, "/sessions/"+rev1.SessionID+"/revisions/1", "")
	var got1 sessionRevisionResponse
	if err := json.Unmarshal(raw, &got1); err != nil {
		t.Fatalf("get rev1: bad response: %v\n%s", err, raw)
	}
	var gotEnv1 report.JSONEnvelope
	if err := json.Unmarshal(got1.Envelope, &gotEnv1); err != nil {
		t.Fatalf("get rev1: bad envelope: %v\n%s", err, got1.Envelope)
	}
	if len(gotEnv1.Defects) == 0 {
		t.Errorf("get rev1: history must still carry the original contradiction, got none")
	}
	_, raw = doJSON(t, ts, http.MethodGet, "/sessions/"+rev1.SessionID+"/revisions/2", "")
	var got2 sessionRevisionResponse
	if err := json.Unmarshal(raw, &got2); err != nil {
		t.Fatalf("get rev2: bad response: %v\n%s", err, raw)
	}
	var gotEnv2 report.JSONEnvelope
	if err := json.Unmarshal(got2.Envelope, &gotEnv2); err != nil {
		t.Fatalf("get rev2: bad envelope: %v\n%s", err, got2.Envelope)
	}
	if len(gotEnv2.Defects) != 0 {
		t.Errorf("get rev2: history of the fixed revision must be clean, got %d defects", len(gotEnv2.Defects))
	}

	// REVISE-path envelope parity: the revision-2 envelope must equal a stateless
	// /check envelope for the SAME fixed content. TestSessionEnvelopeParityWithCheck
	// proves CREATE parity; this closes the gap on the REVISE path through the SAME
	// shared buildEnvelope. A fresh, independent cache for /check proves parity does
	// not depend on cache state (the envelope is a function of the lifted Result).
	checkSrv := newSessionTestServer(t, stubDir, t.TempDir())
	checkBody, _ := json.Marshal(checkRequest{Content: defectFixCleanSpec})
	cstatus, craw := postCheck(t, checkSrv, string(checkBody))
	if cstatus != http.StatusOK {
		t.Fatalf("/check (fixed spec): status = %d, want 200\nbody: %s", cstatus, craw)
	}
	var checkEnv report.JSONEnvelope
	if err := json.Unmarshal(craw, &checkEnv); err != nil {
		t.Fatalf("/check (fixed spec): bad envelope: %v\n%s", err, craw)
	}
	assertEnvelopesEqual(t, checkEnv, env2)
}

// TestSessionRepin drives the repin verb: create → revise → repin. The repin rebuilds the pin from the
// CURRENT revision's content (so rebuilt_from_revision is the latest, here 2),
// reusing the session's frozen opts, and responds 200 with the rebuild metadata.
// A subsequent revise still succeeds (the session is unbroken). Repin on an
// unknown id → 404. With the stub backend (no Normalizer) the rebuilt vocab is
// empty, so vocab_entries is 0 — the route, the current-revision selection, and
// the replace are what this guards; the vocab/census-fresh mechanics are pinned
// at the check layer (internal/check/pin_test.go).
func TestSessionRepin(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(cleanSpecContent), stubDir, cleanStubs)
	ts := newSessionTestServer(t, stubDir, t.TempDir())

	// Repin on an unknown id → 404, before any session exists.
	status, raw := doJSON(t, ts, http.MethodPost, "/sessions/deadbeef/repin", "")
	if status != http.StatusNotFound {
		t.Errorf("repin unknown id: status = %d, want 404\nbody: %s", status, raw)
	} else {
		assertErrorBody(t, raw)
	}

	// Create, then revise once so the current revision is #2.
	body, _ := json.Marshal(sessionCreateRequest{Content: cleanSpecContent})
	status, raw = doJSON(t, ts, http.MethodPost, "/sessions", string(body))
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d, want 201\nbody: %s", status, raw)
	}
	var created sessionRevisionResponse
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("create: bad response: %v\n%s", err, raw)
	}
	id := created.SessionID

	revBody, _ := json.Marshal(sessionReviseRequest{Content: cleanSpecContent})
	status, raw = doJSON(t, ts, http.MethodPost, "/sessions/"+id+"/revisions", string(revBody))
	if status != http.StatusOK {
		t.Fatalf("revise: status = %d, want 200\nbody: %s", status, raw)
	}

	// Repin: rebuilds from the CURRENT revision (#2) under the frozen opts.
	status, raw = doJSON(t, ts, http.MethodPost, "/sessions/"+id+"/repin", "")
	if status != http.StatusOK {
		t.Fatalf("repin: status = %d, want 200\nbody: %s", status, raw)
	}
	var repin sessionRepinResponse
	if err := json.Unmarshal(raw, &repin); err != nil {
		t.Fatalf("repin: bad response: %v\n%s", err, raw)
	}
	if repin.SessionID != id {
		t.Errorf("repin: session_id = %q, want %q", repin.SessionID, id)
	}
	if repin.RebuiltFrom != 2 {
		t.Errorf("repin: rebuilt_from_revision = %d, want 2 (the current revision)", repin.RebuiltFrom)
	}

	// The session survives the repin: a further revise still succeeds.
	status, raw = doJSON(t, ts, http.MethodPost, "/sessions/"+id+"/revisions", string(revBody))
	if status != http.StatusOK {
		t.Fatalf("post-repin revise: status = %d, want 200\nbody: %s", status, raw)
	}
}

// assertEnvelopeV1 confirms a raw envelope sub-object is a well-formed schema-v1
// envelope (schema_version=v1, diagnostics present). Used wherever a response
// carries an envelope to guard that the shared builder ran.
func assertEnvelopeV1(t *testing.T, raw json.RawMessage) {
	t.Helper()
	if len(bytes.TrimSpace(raw)) == 0 {
		t.Fatalf("envelope is empty")
	}
	var env report.JSONEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("envelope not a valid v1 envelope: %v\n%s", err, raw)
	}
	if env.SchemaVersion != "v1" {
		t.Errorf("envelope schema_version = %q, want v1", env.SchemaVersion)
	}
	if env.Diagnostics == nil {
		t.Errorf("envelope diagnostics must be present (non-nil)")
	}
}
