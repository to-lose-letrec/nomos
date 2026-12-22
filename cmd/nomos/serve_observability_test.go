package main

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/to-lose-letrec/nomos/internal/check"
	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/report"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// newObservableServer builds a checkServer wired with REAL observability —
// a Prometheus Metrics over a fresh registry and a slog JSON logger writing to
// the returned buffer — and wraps the mux in the FULL middleware chain
// runServe composes (recover → requestID → limitBody). It returns the
// httptest.Server, the registry (for metric assertions), the Metrics handle,
// and the log buffer. The chain mirrors serve.go line 158 exactly so the test
// exercises the production composition, not a partial stand-in.
func newObservableServer(t *testing.T, stubDir string) (*httptest.Server, *prometheus.Registry, *Metrics, *bytes.Buffer) {
	t.Helper()
	logBuf := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, nil))
	reg := prometheus.NewRegistry()
	metrics := NewMetrics(reg)

	srv := &checkServer{
		llm:      &lift.StubClient{StubDir: stubDir},
		cacheDir: t.TempDir(),
		backend:  "stub",
		model:    "",
		logger:   logger,
		metrics:  metrics,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/check", srv.handleCheck)
	mux.HandleFunc("/health", srv.handleHealth)
	mux.Handle("GET /metrics", metrics.Handler())

	// Mirror runServe's chain composition (OUTER→INNER): recover wraps
	// requestID wraps limitBody wraps the mux. A discarding stderr for recover —
	// the panic path is covered elsewhere; here we want the access-log + metrics
	// path.
	handler := recoverMiddleware(requestIDMiddleware(limitBodyMiddleware(mux), logger), io.Discard)

	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	return ts, reg, metrics, logBuf
}

// TestRequestIDMiddlewareSetsHeaderAndLogsAccessLine drives a request through
// the full chain and asserts the two observable effects of
// requestIDMiddleware: the response carries an X-Request-Id header, and the
// shared logger emitted exactly one JSON access line carrying id/method/path/
// status/latency_ms — and that the logged id MATCHES the header (the
// correlation guarantee). /health is used so the assertion needs no z3.
func TestRequestIDMiddlewareSetsHeaderAndLogsAccessLine(t *testing.T) {
	ts, _, _, logBuf := newObservableServer(t, t.TempDir())

	resp, err := http.Get(ts.URL + "/health")
	if err != nil {
		t.Fatalf("GET /health: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	headerID := resp.Header.Get("X-Request-Id")
	if headerID == "" {
		t.Fatalf("response missing X-Request-Id header")
	}

	// Exactly one access line for the one request.
	lines := nonEmptyLines(logBuf.String())
	if len(lines) != 1 {
		t.Fatalf("want exactly 1 access line, got %d:\n%s", len(lines), logBuf.String())
	}

	var entry map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &entry); err != nil {
		t.Fatalf("access line not valid JSON: %v\nline: %s", err, lines[0])
	}
	for _, field := range []string{"id", "method", "path", "status", "latency_ms"} {
		if _, ok := entry[field]; !ok {
			t.Errorf("access line missing %q field: %s", field, lines[0])
		}
	}
	if entry["id"] != headerID {
		t.Errorf("logged id %v != X-Request-Id header %q (correlation broken)", entry["id"], headerID)
	}
	if entry["method"] != http.MethodGet {
		t.Errorf("logged method = %v, want GET", entry["method"])
	}
	if entry["path"] != "/health" {
		t.Errorf("logged path = %v, want /health", entry["path"])
	}
	// status is captured by statusRecorder; /health writes 200.
	if got, _ := entry["status"].(float64); got != 200 {
		t.Errorf("logged status = %v, want 200", entry["status"])
	}
}

// TestMetricsEndpointServesPrometheusExposition hits GET /metrics through the
// full chain and asserts it is a 200 in the Prometheus text exposition format
// carrying the nomos_ collector series names. This proves the endpoint is
// routed, wrapped by the chain, and serves the PRIVATE registry's collectors.
func TestMetricsEndpointServesPrometheusExposition(t *testing.T) {
	ts, _, metrics, _ := newObservableServer(t, t.TempDir())

	// A *Vec collector exposes NO HELP/TYPE/series lines until at least one
	// label combination has been observed. Seed one ok and one error so the two
	// CounterVec families (check_requests_total, check_errors_total) are present
	// in the exposition; the plain counters/histograms appear from registration
	// alone. This makes the "all series present" assertion deterministic.
	metrics.RecordCheck(zeroResult(), 0, 0, "stub")
	metrics.RecordError("stub")

	resp, err := http.Get(ts.URL + "/metrics")
	if err != nil {
		t.Fatalf("GET /metrics: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read /metrics body: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/metrics status = %d, want 200\nbody: %s", resp.StatusCode, body)
	}
	ct := resp.Header.Get("Content-Type")
	if !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("/metrics Content-Type = %q, want text/plain (Prometheus exposition)", ct)
	}

	// Every nomos_ series the registry was constructed with must appear in the
	// exposition (HELP/TYPE lines are emitted for registered collectors even at
	// zero value).
	for _, series := range []string{
		"nomos_check_requests_total",
		"nomos_lift_seconds",
		"nomos_solve_seconds",
		"nomos_cache_hits_total",
		"nomos_cache_misses_total",
		"nomos_defects_total",
		"nomos_questions_total",
		"nomos_coverage_loss_total",
		"nomos_check_errors_total",
	} {
		if !strings.Contains(string(body), series) {
			t.Errorf("/metrics body missing series %q\nbody:\n%s", series, body)
		}
	}
}

// TestCheckEndpointMovesRequestCounter drives a REAL POST /check end-to-end
// (stub backend + z3) and asserts nomos_check_requests_total{status="ok"} moved
// from 0 to 1 — i.e. recordCheck fired through the production handler path with
// a live Metrics handle. Guarded on solve.Available() because the full pipeline
// needs z3.
func TestCheckEndpointMovesRequestCounter(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end /check requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(cleanSpecContent), stubDir, cleanStubs)
	ts, reg, _, _ := newObservableServer(t, stubDir)

	before := okRequestCount(t, reg)

	body, _ := json.Marshal(checkRequest{Content: cleanSpecContent})
	resp, err := http.Post(ts.URL+"/check", "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("POST /check: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /check status = %d, want 200\nbody: %s", resp.StatusCode, raw)
	}
	var env report.JSONEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("response not a valid envelope: %v\nbody: %s", err, raw)
	}

	after := okRequestCount(t, reg)
	if after != before+1 {
		t.Errorf("nomos_check_requests_total{status=ok} = %v after one /check, want %v (before=%v)", after, before+1, before)
	}
}

// okRequestCount reads the value of
// nomos_check_requests_total{status="ok",backend="stub"} off a gathered
// registry, returning 0 when the series has not yet been observed.
func okRequestCount(t *testing.T, reg *prometheus.Registry) float64 {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	for _, fam := range families {
		if fam.GetName() != "nomos_check_requests_total" {
			continue
		}
		for _, met := range fam.GetMetric() {
			var status, backend string
			for _, lp := range met.GetLabel() {
				switch lp.GetName() {
				case "status":
					status = lp.GetValue()
				case "backend":
					backend = lp.GetValue()
				}
			}
			if status == "ok" && backend == "stub" {
				return met.GetCounter().GetValue()
			}
		}
	}
	return 0
}

// zeroResult is an empty check.Result used to seed the metrics collectors when
// a test needs the CounterVec families to be present in the exposition without
// driving the full pipeline.
func zeroResult() check.Result { return check.Result{} }

// nonEmptyLines splits s on newlines and drops blank lines, so a trailing
// newline in the log buffer does not inflate the access-line count.
func nonEmptyLines(s string) []string {
	var out []string
	for _, ln := range strings.Split(s, "\n") {
		if strings.TrimSpace(ln) != "" {
			out = append(out, ln)
		}
	}
	return out
}
