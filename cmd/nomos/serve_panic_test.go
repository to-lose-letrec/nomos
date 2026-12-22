package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestServeRecoverMiddlewarePanicReturns500: a handler that panics, when wrapped
// by recoverMiddleware, returns a clean 500 with the {"error":...} envelope
// instead of net/http dropping the connection. The server survives — a follow-up
// request to a normal route on the SAME server still succeeds.
func TestServeRecoverMiddlewarePanicReturns500(t *testing.T) {
	srv := &checkServer{backend: "stub", model: ""}
	mux := http.NewServeMux()
	mux.HandleFunc("/boom", func(http.ResponseWriter, *http.Request) {
		panic("handler exploded")
	})
	mux.HandleFunc("/health", srv.handleHealth)

	ts := httptest.NewServer(recoverMiddleware(mux, io.Discard))
	defer ts.Close()

	// Hit the panicking route → 500 with the error envelope.
	resp, err := http.Get(ts.URL + "/boom")
	if err != nil {
		t.Fatalf("GET /boom: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("panicking handler: status = %d, want 500\nbody: %s", resp.StatusCode, raw)
	}
	assertErrorBody(t, raw)

	// The server must keep serving: a normal route on the SAME server still works.
	healthResp, err := http.Get(ts.URL + "/health")
	if err != nil {
		t.Fatalf("GET /health after panic: %v", err)
	}
	defer healthResp.Body.Close()
	if healthResp.StatusCode != http.StatusOK {
		t.Fatalf("/health after panic: status = %d, want 200 (server should survive)", healthResp.StatusCode)
	}
	var h map[string]string
	if err := json.NewDecoder(healthResp.Body).Decode(&h); err != nil {
		t.Fatalf("/health body not JSON after panic: %v", err)
	}
	if h["status"] != "ok" {
		t.Errorf("status = %q, want ok", h["status"])
	}
}
