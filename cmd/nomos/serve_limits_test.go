package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// newLimitedTestServer builds the SAME stub-backed checkServer as newTestServer
// but wraps the mux in the production middleware chain (limitBodyMiddleware +
// recoverMiddleware) so the body cap is exercised exactly as it ships. The bare
// newTestServer mux skips the chain, so it cannot prove the cap.
func newLimitedTestServer(t *testing.T, stubDir string) *httptest.Server {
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
	ts := httptest.NewServer(recoverMiddleware(limitBodyMiddleware(mux), io.Discard))
	t.Cleanup(ts.Close)
	return ts
}

// TestServeOversizedBodyRejectedAs400: a POST body larger than the request-body
// cap trips http.MaxBytesReader mid-decode, which the handler's existing decode
// error path turns into a CLEAN 400 with the {"error":...} envelope — not a 500
// and not an unbounded in-memory read.
func TestServeOversizedBodyRejectedAs400(t *testing.T) {
	ts := newLimitedTestServer(t, t.TempDir())

	// One byte over the cap. The body is valid JSON shape (a giant content
	// string) so the rejection is the SIZE cap firing, not a parse error on
	// garbage — MaxBytesReader trips before the decoder finishes the value.
	filler := strings.Repeat("a", maxRequestBodyBytes+1)
	body := fmt.Sprintf(`{"content":%q}`, filler)

	resp, err := http.Post(ts.URL+"/check", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST oversized /check: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("oversized body: status = %d, want 400\nbody: %s", resp.StatusCode, raw)
	}
	assertErrorBody(t, raw)
}

// TestServeNormalBodyStillWorksWithLimits: a normal small request through the
// SAME limited middleware chain still completes the full pipeline and returns
// the 200 schema-v1 envelope — the cap does not bite legitimate traffic.
func TestServeNormalBodyStillWorksWithLimits(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(cleanSpecContent), stubDir, cleanStubs)
	ts := newLimitedTestServer(t, stubDir)

	body := fmt.Sprintf(`{"content":%q}`, cleanSpecContent)
	resp, err := http.Post(ts.URL+"/check", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST normal /check: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("normal body through limits: status = %d, want 200\nbody: %s", resp.StatusCode, raw)
	}
	if !strings.Contains(string(raw), "schema_version") {
		t.Errorf("normal body: response missing schema_version envelope\nbody: %s", raw)
	}
}
