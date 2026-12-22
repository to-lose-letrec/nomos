package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/parse"
	"github.com/to-lose-letrec/nomos/internal/report"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// newTestServer builds a checkServer backed by the stub LLM client over stubDir
// and a fresh cache, then wraps it in an httptest.Server. The returned content
// string is the spec body callers POST in the request; seedStubsFromContent has
// already written one stub per paragraph keyed by content hash, so the stub
// backend resolves every paragraph deterministically with no network.
func newTestServer(t *testing.T, stubDir string) *httptest.Server {
	t.Helper()
	srv := &checkServer{
		llm:      &lift.StubClient{StubDir: stubDir},
		cacheDir: t.TempDir(),
		backend:  "stub",
		model:    "",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/check", srv.handleCheck)
	mux.HandleFunc("/health", srv.handleHealth)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

// seedStubsFromContent parses the in-memory spec bytes (the same bytes the test
// POSTs as the request "content") and writes one stub fixture per paragraph to
// stubDir, keyed by the paragraph's content hash. Paragraphs whose trimmed text
// is absent from stubs get an empty constraints list (a shell paragraph), so a
// stub miss never fails the lift. This mirrors seedStubsForFile but takes bytes,
// because the server reads content from the request body, not from disk.
func seedStubsFromContent(t *testing.T, sourceFile string, content []byte, stubDir string, stubs map[string]liftFixture) {
	t.Helper()
	chunks, err := parse.Paragraphs(sourceFile, content)
	if err != nil {
		t.Fatalf("parse content: %v", err)
	}
	for _, c := range chunks {
		fixture, ok := stubs[trimText(c.Text)]
		para := dsl.Paragraph{
			Hash:      c.Hash,
			StartLine: c.StartLine,
			EndLine:   c.EndLine,
			Text:      c.Text,
		}
		if ok {
			for i, cons := range fixture.Constraints {
				cons.ID = c.Hash + ":" + itoa(i)
				para.Constraints = append(para.Constraints, cons)
			}
		}
		bs, err := json.Marshal(para)
		if err != nil {
			t.Fatalf("marshal stub: %v", err)
		}
		if err := os.WriteFile(filepath.Join(stubDir, c.Hash+".json"), bs, 0o644); err != nil {
			t.Fatalf("write stub: %v", err)
		}
	}
}

// postCheck issues a POST /check with the given JSON body string and returns the
// status code and raw response bytes.
func postCheck(t *testing.T, ts *httptest.Server, body string) (int, []byte) {
	t.Helper()
	resp, err := http.Post(ts.URL+"/check", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST /check: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp.StatusCode, raw
}

// --- clean-spec fixture (reuses cleanStubs paragraph texts) ---

const cleanSpecContent = "# Session timeout\n\nThe system shall close idle sessions after 30 minutes.\n\nThe system shall log every session close.\n"

// TestServeCleanSpecReturns200Envelope: a clean spec POSTed to /check returns
// 200 with the schema-v1 envelope — schema_version, defects [], diagnostics [],
// and a coverage_loss object — exactly the CLI's --format=json contract.
func TestServeCleanSpecReturns200Envelope(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(cleanSpecContent), stubDir, cleanStubs)
	ts := newTestServer(t, stubDir)

	body, _ := json.Marshal(checkRequest{Content: cleanSpecContent})
	status, raw := postCheck(t, ts, string(body))
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200\nbody: %s", status, raw)
	}

	var env report.JSONEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("response not a valid envelope: %v\nbody: %s", err, raw)
	}
	if env.SchemaVersion != "v1" {
		t.Errorf("schema_version = %q, want v1", env.SchemaVersion)
	}
	if len(env.Defects) != 0 {
		t.Errorf("clean spec: defects = %d, want 0: %+v", len(env.Defects), env.Defects)
	}
	if env.Diagnostics == nil {
		t.Errorf("diagnostics must be present (non-nil) even on a clean run")
	}
	if env.CoverageLoss.High {
		t.Errorf("clean spec: coverage_loss.high should be false")
	}
}

// --- contradiction fixture (reuses contradictionDeadlineStubs paragraph texts) ---

const contradictionSpecContent = "# Response deadline\n\nThe system shall respond to a request within 30 seconds of receipt.\n\nThe system shall respond to a request no sooner than 60 seconds after receipt.\n"

// TestServeDefectBearingSpecStill200: a spec WITH a contradiction returns HTTP
// 200 (defects are DATA, not a transport error) and the envelope carries the
// contradiction in defects[].
func TestServeDefectBearingSpecStill200(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; contradiction check requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(contradictionSpecContent), stubDir, contradictionDeadlineStubs)
	ts := newTestServer(t, stubDir)

	body, _ := json.Marshal(checkRequest{Content: contradictionSpecContent})
	status, raw := postCheck(t, ts, string(body))
	if status != http.StatusOK {
		t.Fatalf("defect-bearing spec must still be 200, got %d\nbody: %s", status, raw)
	}
	var env report.JSONEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("response not a valid envelope: %v\nbody: %s", err, raw)
	}
	if len(env.Defects) == 0 {
		t.Fatalf("expected a contradiction defect in the 200 envelope, got none: %s", raw)
	}
	if env.Defects[0].Kind != "contradiction" {
		t.Errorf("defect kind = %q, want contradiction", env.Defects[0].Kind)
	}
}

// TestServeMalformedBodyReturns400: a body that is not valid JSON → 400 with an
// {"error":...} object.
func TestServeMalformedBodyReturns400(t *testing.T) {
	ts := newTestServer(t, t.TempDir())
	status, raw := postCheck(t, ts, "{not json")
	if status != http.StatusBadRequest {
		t.Fatalf("malformed body: status = %d, want 400\nbody: %s", status, raw)
	}
	assertErrorBody(t, raw)
}

// TestServeMissingContentReturns400: a well-formed body missing the required
// content field → 400.
func TestServeMissingContentReturns400(t *testing.T) {
	ts := newTestServer(t, t.TempDir())
	status, raw := postCheck(t, ts, `{"source_file":"x.md"}`)
	if status != http.StatusBadRequest {
		t.Fatalf("missing content: status = %d, want 400\nbody: %s", status, raw)
	}
	assertErrorBody(t, raw)
}

// TestServeUnknownOptionReturns400: an unrecognised option key → 400.
func TestServeUnknownOptionReturns400(t *testing.T) {
	ts := newTestServer(t, t.TempDir())
	status, raw := postCheck(t, ts, `{"content":"x","options":{"no_such_option":true}}`)
	if status != http.StatusBadRequest {
		t.Fatalf("unknown option: status = %d, want 400\nbody: %s", status, raw)
	}
	assertErrorBody(t, raw)
	if !strings.Contains(string(raw), "no_such_option") {
		t.Errorf("error should name the offending key, got: %s", raw)
	}
}

// TestServeBadOptionValueReturns400: a known option with the wrong value type
// (string where a bool is expected) → 400, BEFORE the pipeline runs.
func TestServeBadOptionValueReturns400(t *testing.T) {
	ts := newTestServer(t, t.TempDir())
	status, raw := postCheck(t, ts, `{"content":"x","options":{"normative_gate":"yes"}}`)
	if status != http.StatusBadRequest {
		t.Fatalf("bad option value: status = %d, want 400\nbody: %s", status, raw)
	}
	assertErrorBody(t, raw)
}

// TestServeBadAgreementValueReturns400: a known string option with a value
// outside its enum → 400.
func TestServeBadAgreementValueReturns400(t *testing.T) {
	ts := newTestServer(t, t.TempDir())
	status, raw := postCheck(t, ts, `{"content":"x","options":{"lift_agreement":"loose"}}`)
	if status != http.StatusBadRequest {
		t.Fatalf("bad enum value: status = %d, want 400\nbody: %s", status, raw)
	}
	assertErrorBody(t, raw)
}

// TestServeHealthReturns200: GET /health → 200 with status/backend/model.
func TestServeHealthReturns200(t *testing.T) {
	srv := &checkServer{backend: "fireworks", model: "accounts/x/models/y"}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", srv.handleHealth)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/health")
	if err != nil {
		t.Fatalf("GET /health: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/health status = %d, want 200", resp.StatusCode)
	}
	var h map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&h); err != nil {
		t.Fatalf("/health body not JSON: %v", err)
	}
	if h["status"] != "ok" {
		t.Errorf("status = %q, want ok", h["status"])
	}
	if h["backend"] != "fireworks" {
		t.Errorf("backend = %q, want fireworks", h["backend"])
	}
	if h["model"] != "accounts/x/models/y" {
		t.Errorf("model = %q, want the configured model", h["model"])
	}
}

// --- normative-gate override fixture (mirrors normative.TestGateSuppressesActorHallucination) ---

// gateSpecContent has two paragraphs that lift to an obligation/prohibition pair
// on the same action keyed to the same actor (the_server). Paragraph 2's prose
// does NOT ground "server", so the normative gate treats it as an actor
// hallucination and SUPPRESSES the contradiction. Paragraph 1 is a grounded
// normative twin (server + MUST). So gate=off → 1 contradiction; gate=on → 0.
const gateSpecContent = "# Untagged data\n\nBefore returning an OK to the client, the server MUST send the following untagged data to the client.\n\nIf this is missing, the client can not make any assumptions, and needs to issue a SEARCH command.\n"

var gateStubs = map[string]liftFixture{
	"Before returning an OK to the client, the server MUST send the following untagged data to the client.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "the_server", Action: "send_untagged_data"},
		},
	},
	"If this is missing, the client can not make any assumptions, and needs to issue a SEARCH command.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindProhibition, Actor: "the_server", Action: "send_untagged_data"},
		},
	},
}

// TestServeOptionOverrideChangesResult: the normative_gate option actually
// reaches the pipeline. With gate=false the actor-hallucination contradiction
// surfaces (1 defect); with gate=true it is suppressed (0 defects). Same spec,
// same server, different option → different result.
func TestServeOptionOverrideChangesResult(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; contradiction check requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(gateSpecContent), stubDir, gateStubs)
	ts := newTestServer(t, stubDir)

	// gate OFF (default): contradiction present.
	bodyOff, _ := json.Marshal(checkRequest{
		Content: gateSpecContent,
		Options: map[string]json.RawMessage{"normative_gate": json.RawMessage("false")},
	})
	statusOff, rawOff := postCheck(t, ts, string(bodyOff))
	if statusOff != http.StatusOK {
		t.Fatalf("gate off: status = %d, want 200\nbody: %s", statusOff, rawOff)
	}
	var envOff report.JSONEnvelope
	if err := json.Unmarshal(rawOff, &envOff); err != nil {
		t.Fatalf("gate off: bad envelope: %v\n%s", err, rawOff)
	}

	// gate ON: contradiction suppressed.
	bodyOn, _ := json.Marshal(checkRequest{
		Content: gateSpecContent,
		Options: map[string]json.RawMessage{"normative_gate": json.RawMessage("true")},
	})
	statusOn, rawOn := postCheck(t, ts, string(bodyOn))
	if statusOn != http.StatusOK {
		t.Fatalf("gate on: status = %d, want 200\nbody: %s", statusOn, rawOn)
	}
	var envOn report.JSONEnvelope
	if err := json.Unmarshal(rawOn, &envOn); err != nil {
		t.Fatalf("gate on: bad envelope: %v\n%s", err, rawOn)
	}

	if len(envOff.Defects) == 0 {
		t.Fatalf("gate off: expected the contradiction to surface, got 0 defects: %s", rawOff)
	}
	if len(envOn.Defects) >= len(envOff.Defects) {
		t.Errorf("normative_gate=true must suppress the actor-hallucination contradiction: off=%d on=%d defects",
			len(envOff.Defects), len(envOn.Defects))
	}
}

// TestServeConcurrentChecksAreWellFormed fires many simultaneous POSTs against
// the shared server (shared LLMClient + shared cache) and asserts every response
// is a 200 schema-v1 envelope. Run with -race, this proves no data race on the
// shared client/cache and no panic under concurrency.
func TestServeConcurrentChecksAreWellFormed(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	stubDir := t.TempDir()
	// Seed BOTH fixtures' paragraphs so a mix of clean + contradiction requests
	// all resolve against one shared stub dir.
	seedStubsFromContent(t, "spec.md", []byte(cleanSpecContent), stubDir, cleanStubs)
	seedStubsFromContent(t, "spec.md", []byte(contradictionSpecContent), stubDir, contradictionDeadlineStubs)
	ts := newTestServer(t, stubDir)

	const n = 24
	bodies := []string{cleanSpecContent, contradictionSpecContent}
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body, _ := json.Marshal(checkRequest{Content: bodies[i%len(bodies)]})
			resp, err := http.Post(ts.URL+"/check", "application/json", bytes.NewReader(body))
			if err != nil {
				errs[i] = err
				return
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusOK {
				errs[i] = &badStatusError{code: resp.StatusCode, body: string(raw)}
				return
			}
			var env report.JSONEnvelope
			if err := json.Unmarshal(raw, &env); err != nil {
				errs[i] = err
				return
			}
			if env.SchemaVersion != "v1" {
				errs[i] = &badStatusError{code: resp.StatusCode, body: "schema_version != v1: " + string(raw)}
			}
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("concurrent request %d failed: %v", i, err)
		}
	}
}

type badStatusError struct {
	code int
	body string
}

func (e *badStatusError) Error() string {
	return "unexpected status " + itoa(e.code) + ": " + e.body
}

// assertErrorBody confirms a 4xx/5xx response body is a JSON object carrying a
// non-empty "error" field.
func assertErrorBody(t *testing.T, raw []byte) {
	t.Helper()
	var body map[string]string
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("error response not a JSON object: %v\nbody: %s", err, raw)
	}
	if body["error"] == "" {
		t.Errorf("error response missing \"error\" field: %s", raw)
	}
}
