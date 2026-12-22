package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/check"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/report"
	"github.com/to-lose-letrec/nomos/internal/session"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// defaultServeAddr is the bind address the serve subcommand listens on when
// --addr is not supplied. ":8080" binds ALL interfaces, not just loopback —
// the default exists for the container use-case, where the process must be
// reachable from outside its network namespace. The server has no auth and,
// with a provider backend, holds the operator's API key, so deployers on a
// shared host must firewall the port or front it with an authenticating
// proxy, or pass --addr 127.0.0.1:8080 to keep it loopback-only.
const defaultServeAddr = ":8080"

// Service hardening defaults. The body cap is GENEROUS — real whole-doc specs
// are ~40 KiB, so an 8 MiB ceiling never bites legitimate traffic; it only
// bounds the memory a single malicious/buggy client can force the server to
// read. The timeout and header limits protect against slow-loris and oversized
// header attacks (a connection that dribbles headers, or sends a huge header
// block, ties up a server goroutine indefinitely on the bare ListenAndServe
// path because net/http imposes none of these by default).
const (
	maxRequestBodyBytes = 8 << 20 // 8 MiB request-body ceiling (~200x the largest real spec)
	serveReadHeaderTO   = 10 * time.Second
	serveReadTO         = 30 * time.Second
	serveMaxHeaderBytes = 1 << 20 // 1 MiB header block ceiling
	// serveShutdownTO bounds the graceful drain: on SIGINT/SIGTERM the server
	// stops accepting new connections and waits up to this long for in-flight
	// requests to finish before forcing the rest closed. 10s comfortably covers a
	// single /check (one lift + one solve) without letting a wedged request keep
	// the process alive indefinitely on shutdown.
	serveShutdownTO = 10 * time.Second
)

// runServe starts the stateless HTTP /check service. The server OWNS the model: backend, model, and stub directory are
// configured ONCE at startup via buildLLMClient and shared across every request —
// they are NOT per-request, which is the server-owned-model posture. Each request runs
// one check.Check with r.Context() threaded for cancellation; the shared LLMClient
// and lift cache hold no per-call mutable state (the cache writes via atomic
// temp+rename, a benign last-writer-wins race), so concurrent requests are safe
// without a mutex.
func runServe(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", defaultServeAddr, "TCP bind address for the HTTP server")
	llmBackend := fs.String("llm-backend", "stub", "LLM backend the server owns: stub, anthropic, or fireworks")
	model := fs.String("model", "", "model identifier (backend-specific; empty = default per backend; ignored by stub)")
	baseURL := fs.String("base-url", "", "API root of an OpenAI-compatible endpoint for the fireworks backend, e.g. https://host/v1 (needs --model; empty = Fireworks)")
	timeout := fs.Duration("timeout", 0, "time limit for checking one file, e.g. 15m (0 = the default, 5m)")
	requestTimeout := fs.Duration("request-timeout", 0, "time limit for one model request, e.g. 3m (0 = the default, 1m)")
	concurrency := fs.Int("concurrency", 0, "most model requests in flight at once (0 = the default, 8; 1 = one at a time)")
	stubDir := fs.String("stub-dir", lift.DefaultStubDir, "stub LLM fixture directory (stub backend)")
	cacheDir := fs.String("cache-dir", lift.DefaultCacheDir, "lift cache directory shared across requests")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "nomos serve: unexpected arguments %v; serve takes flags only\n", fs.Args())
		return exitUsage
	}

	// Build the LLMClient ONCE at startup. The server owns this client for its
	// whole lifetime; every request shares it. A construction failure (e.g. a
	// missing API key for a keyed backend) returns the buildLLMClient exit code
	// before the server ever binds — the operator learns immediately, not on the
	// first request. Temperature/interface/prompt knobs are server-default
	// here (greedy, response_format, few-shot on) and are NOT
	// request-overridable; only the pipeline tunables below are.
	serverLLM, code := buildLLMClient(*llmBackend, *stubDir, *model, 0, false, false, false, stderr)
	if serverLLM != nil {
		if code := setBaseURL(serverLLM, *baseURL, *model, stderr); code != 0 {
			return code
		}
	}
	if serverLLM == nil {
		return code
	}
	if code := setTimeLimits(serverLLM, *timeout, *requestTimeout, stderr); code != 0 {
		return code
	}
	if code := setConcurrency(*concurrency, stderr); code != 0 {
		return code
	}

	// Structured logging: ONE JSON handler over stderr, shared by runServe (startup/
	// shutdown/server-error lines) and the access-log middleware (one line per
	// request). JSON (not text) so a log aggregator can index the fields; stderr (not
	// stdout) so the log stream never collides with a response body or a future stdout
	// channel. Held on the server so the request handlers can log through the same sink.
	logger := slog.New(slog.NewJSONHandler(stderr, nil))

	// Prometheus instrumentation against a PRIVATE registry (not the process-global
	// default) so /metrics exposes exactly the nomos_ collectors and nothing else.
	// NewMetrics registers every collector on reg at construction; the server holds
	// the Metrics handle and records around each pipeline run. The prometheus import
	// is confined to cmd/nomos (metrics.go owns the collectors; serve.go owns the
	// registry+endpoint) — internal/ stays observability-free and embeddable.
	reg := prometheus.NewRegistry()
	metrics := NewMetrics(reg)

	srv := &checkServer{
		llm:      serverLLM,
		cacheDir: *cacheDir,
		backend:  *llmBackend,
		model:    *model,
		sessions: session.NewStore(),
		configs:  make(map[string]sessionConfig),
		logger:   logger,
		metrics:  metrics,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/check", srv.handleCheck)
	mux.HandleFunc("/repairs", srv.handleRepairs)
	mux.HandleFunc("/apply", srv.handleApply)
	mux.HandleFunc("/health", srv.handleHealth)
	// Go 1.22 method+wildcard patterns (go.mod is go 1.22): the session routes
	// match on both HTTP method and a path wildcard, so a wrong method or a
	// missing id is a routing decision rather than a hand-rolled check.
	mux.HandleFunc("POST /sessions", srv.handleSessionCreate)
	mux.HandleFunc("POST /sessions/{id}/revisions", srv.handleSessionRevise)
	mux.HandleFunc("POST /sessions/{id}/apply", srv.handleSessionApply)
	mux.HandleFunc("POST /sessions/{id}/repin", srv.handleSessionRepin)
	mux.HandleFunc("GET /sessions/{id}", srv.handleSessionGet)
	mux.HandleFunc("GET /sessions/{id}/revisions/{n}", srv.handleSessionRevisionGet)
	mux.HandleFunc("DELETE /sessions/{id}", srv.handleSessionDelete)
	// /metrics exposes the Prometheus exposition for the private registry only. A
	// GET-method pattern (Go 1.22) so a wrong method is a routing 405, and it sits on
	// the same mux as the analytical routes so the access-log + recover middleware
	// wrap it too.
	mux.Handle("GET /metrics", metrics.Handler())

	logger.Info("serve listening", "addr", *addr, "backend", *llmBackend, "model", *model)
	// Compose the middleware chain ONCE for the whole mux (wrapping here, not
	// per-HandleFunc, covers every route uniformly). Order is OUTER→INNER:
	//   recoverMiddleware → a panicking handler returns a clean 500 and the
	//     server keeps serving instead of net/http dropping the connection. It is
	//     OUTERMOST so a panic ANYWHERE downstream — including inside the access-log
	//     middleware's wrapped handler — is still recovered.
	//   requestIDMiddleware → mints a request id, threads it on the context and the
	//     X-Request-Id response header, and (after the inner handler returns) emits the
	//     single per-request access-log line with the captured status. It sits INSIDE
	//     recover (so a panic is still caught and turned into a 500) but OUTSIDE
	//     limitBody, so the access line is emitted for EVERY request including one whose
	//     body the limiter would reject. A panic short-circuits ServeHTTP, so the
	//     access line is skipped for a panicking request — by design, recover owns that
	//     case and logs it separately.
	//   limitBodyMiddleware → caps the request body so an over-limit body trips
	//     a clean decode error (→ 400 via the handlers' existing writeError path)
	//     rather than being read into memory unbounded.
	handler := recoverMiddleware(requestIDMiddleware(limitBodyMiddleware(mux), logger), stderr)

	// An explicit http.Server (rather than the bare http.ListenAndServe) lets us
	// set the slow-request defenses net/http omits by default: header-read and
	// full-read deadlines bound how long a single slow/idle connection can hold a
	// server goroutine, and MaxHeaderBytes bounds the header block.
	server := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: serveReadHeaderTO,
		ReadTimeout:       serveReadTO,
		MaxHeaderBytes:    serveMaxHeaderBytes,
	}
	// Graceful shutdown. signal.NotifyContext cancels ctx on the first SIGINT or
	// SIGTERM, which is the only thing that distinguishes an operator-requested
	// stop from the server dying on its own. ListenAndServe BLOCKS for the
	// process's lifetime, so it runs in a goroutine and reports its terminal error
	// on a buffered (size-1, so the send never blocks even if nobody is reading)
	// channel; the main flow then selects on whichever fires first:
	//   - ctx.Done()  → a signal arrived: drain in-flight requests via Shutdown.
	//   - <-serveErr  → the listener failed on its own (e.g. addr in use): report.
	// Shutdown closes the listener, which makes ListenAndServe return
	// http.ErrServerClosed — that is the EXPECTED outcome of a clean drain, never a
	// failure, so it is guarded against everywhere we inspect the listener error.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- server.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		// The listener returned before any signal — it died on its own.
		// ErrServerClosed here would mean someone else called Shutdown, which on
		// this path nobody did, but guard it anyway so it is never an error.
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server error", "err", err)
			return exitError
		}
		return exitOK
	case <-ctx.Done():
		// Signal received: stop accepting new connections and give in-flight
		// requests up to serveShutdownTO to finish. A Shutdown error means the
		// drain deadline was exceeded (or the context was otherwise cancelled);
		// surface it and exit non-zero so the operator knows the stop was not clean.
		logger.Info("shutting down", "drain", serveShutdownTO)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), serveShutdownTO)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			logger.Error("shutdown error", "err", err)
			return exitError
		}
		return exitOK
	}
}

// limitBodyMiddleware wraps r.Body in an http.MaxBytesReader so any handler that
// reads the body (every POST route json-decodes it) sees at most
// maxRequestBodyBytes. An over-limit body surfaces to the handler as a read
// error mid-decode, which the decode handlers already turn into a 400 via
// writeError — so an oversized body is a clean client error, NOT a 500 and NOT
// an unbounded in-memory read. It wraps the WHOLE mux so the cap applies
// uniformly to every body-reading route (and is a no-op for bodyless GET/DELETE
// routes, which never read r.Body). MaxBytesReader needs the ResponseWriter so
// it can signal the connection should close after the limit is hit.
func limitBodyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
		}
		next.ServeHTTP(w, r)
	})
}

// recoverMiddleware wraps next so a panic in any handler is recovered: the panic
// goroutine does not propagate (the server survives), the panic value is logged
// to stderr, and the client gets the SAME {"error":...} 500 shape writeError
// emits elsewhere. Writing the 500 after a handler already wrote a status is
// best-effort (net/http logs a superfluous-WriteHeader warning); the invariant
// that matters is server survival, not a perfectly clean body in that edge case.
func recoverMiddleware(next http.Handler, stderr io.Writer) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				fmt.Fprintf(stderr, "nomos serve: panic recovered in handler for %s %s: %v\n", r.Method, r.URL.Path, rec)
				writeError(w, http.StatusInternalServerError, "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// requestIDContextKey is the unexported context key the request id is stored
// under. A dedicated unexported type avoids collisions with any other package's
// context values (the standard context-key idiom).
type requestIDContextKey struct{}

// requestIDLen is the number of random bytes in a request id; hex-encoded it
// yields a 16-character id — short enough to scan in a log, long enough to be
// effectively unique across the lifetime of a single server process.
const requestIDLen = 8

// newRequestID returns a random hex request id. crypto/rand is the source; if it
// ever fails (effectively never on a healthy host), we fall back to a fixed
// sentinel rather than failing the request — a request id is observability, not
// correctness, so a degraded id must never break the response path.
func newRequestID() string {
	buf := make([]byte, requestIDLen)
	if _, err := rand.Read(buf); err != nil {
		return "no-request-id"
	}
	return hex.EncodeToString(buf)
}

// statusRecorder wraps an http.ResponseWriter to capture the status code so the
// access-log middleware can record it after the handler returns. net/http exposes
// no read-back of the written status, so we intercept WriteHeader; a handler that
// writes a body without an explicit WriteHeader implicitly sends 200, which we
// default to here so the captured status is correct in that common case.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (sr *statusRecorder) WriteHeader(code int) {
	if !sr.wroteHeader {
		sr.status = code
		sr.wroteHeader = true
	}
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Write(b []byte) (int, error) {
	// A Write before any WriteHeader implies a 200 — capture it so the access line
	// reports 200 rather than the zero value for a body-only handler.
	if !sr.wroteHeader {
		sr.status = http.StatusOK
		sr.wroteHeader = true
	}
	return sr.ResponseWriter.Write(b)
}

// requestIDMiddleware mints a request id for every request, threads it onto the
// request context under requestIDContextKey (so handler-level logging can pick
// it up without plumbing changes; no handler reads it today) AND echoes it on
// the X-Request-Id response header (so a client/operator can correlate a
// response with the server-side access line), wraps the ResponseWriter to capture
// the final status, and after the inner handler returns emits ONE structured
// access-log line carrying the id, method, path, status, and latency in
// milliseconds. It is a pure observability layer: it never alters the request,
// the response body, or the status — only the X-Request-Id header is added.
func requestIDMiddleware(next http.Handler, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := newRequestID()
		w.Header().Set("X-Request-Id", id)

		ctx := context.WithValue(r.Context(), requestIDContextKey{}, id)
		// Default the captured status to 200: a handler that writes a body without an
		// explicit WriteHeader sends 200, and statusRecorder.Write upgrades this on the
		// first write anyway — this seed only matters for a handler that writes nothing.
		sr := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

		start := time.Now()
		next.ServeHTTP(sr, r.WithContext(ctx))
		elapsed := time.Since(start)

		logger.Info("request",
			"id", id,
			"method", r.Method,
			"path", r.URL.Path,
			"status", sr.status,
			"latency_ms", elapsed.Milliseconds(),
		)
	})
}

// checkServer holds the server-owned, request-shared state: the single LLMClient
// (model identity), the shared cache directory, and the configured backend/model
// strings echoed by /health. The /check fields are never mutated per request; the
// session state (sessions store + configs map) IS mutated by the /sessions
// handlers, each behind its own lock (the store is internally RWMutex-guarded;
// configs is guarded by cfgMu here).
type checkServer struct {
	llm      lift.LLMClient
	cacheDir string
	backend  string
	model    string

	// logger is the shared structured-logging sink (JSON over stderr), set by
	// runServe. nil in tests that build a bare checkServer — every use MUST
	// nil-check (handlers do not log when nil).
	logger *slog.Logger

	// metrics is the Prometheus instrumentation handle, set by runServe against a
	// private registry. Handlers call recordCheck after the pipeline runs to fold the
	// outcome into the collectors. nil in tests that build a bare checkServer, so
	// recordCheck and every direct caller MUST nil-check before recording (the
	// metrics calls are pure side effects; skipping them changes no response).
	metrics *Metrics

	// sessions is the in-memory session store (revision history). It is
	// internally concurrency-safe; nil only in tests that never touch the
	// session routes.
	sessions *session.Store

	// configs holds the per-session check configuration, FIXED at session
	// creation: the source file, the mapped check.Options, and the
	// presentation min-confidence tier. The session.Store deliberately does
	// not hold options (it stays pure, with no check dependency), so the HTTP
	// layer keeps this side map keyed by session id. cfgMu guards it.
	cfgMu   sync.RWMutex
	configs map[string]sessionConfig

	// pendMu guards pending: the side table of client-lift (BYOM) sessions that
	// have been OPENED (open_lift_session parsed the prose and handed the agent
	// the paragraphs to lift) but not yet SUBMITTED (submit_lifts ran the check
	// and recorded revision 1). An entry lives only between those two calls; a
	// successful submit removes it. Lazily created so serve's constructor (which
	// never opens client-lift sessions over HTTP) needs no change.
	pendMu  sync.Mutex
	pending map[string]pendingLift
}

// sessionConfig is the check configuration captured at session creation and
// replayed verbatim on every subsequent revision. The editing loop holds
// tunables constant across revisions; a revision
// that wants different options creates a new session.
type sessionConfig struct {
	sourceFile string
	opts       check.Options
	minTier    defect.Tier

	// pinnedVocab is the canonical antecedent vocabulary FROZEN at session
	// creation: a deep copy of the create
	// check's Result.Vocab, immutable for the session's life. Every revision
	// feeds it back via check.Options.PinnedVocab so the lift fingerprint stays
	// stable and unchanged paragraphs hit the cache. It lives here, on the HTTP
	// layer's side map, rather than on session.Session because the session store
	// is deliberately pure (stdlib-only, no canon dependency); this map is
	// already the home for the per-session check state the store excludes (the
	// frozen opts), so the pin co-locates with the opts repin must reuse. Only
	// the VOCAB is pinned — the census is rebuilt fresh each revision (a stale
	// census risks a false collision).
	pinnedVocab *canon.Vocab

	// clientLifts is set ONLY for client-lift (BYOM) sessions: the per-paragraph
	// lift JSON the agent submitted via submit_lifts, keyed by chunk hash. It is
	// re-injected into the request context (lift.WithClientLifts) on every
	// subsequent same-prose recheck (apply_move) so the agent-as-lifter backend
	// can replay the same lifts without the agent resubmitting. nil for ordinary
	// server-lifted sessions. See cmd/nomos/sessions_client.go.
	clientLifts map[string]string
}

// checkRequest is the POST /check request body. content is REQUIRED; sourceFile
// defaults to "spec.md" when omitted (it only affects citation file names, not
// the lift, which keys on content hash). options is the allowlisted tunable
// override map — see toCheckOptions for the allowlist and validation.
type checkRequest struct {
	Content    string                     `json:"content"`
	SourceFile string                     `json:"source_file"`
	Options    map[string]json.RawMessage `json:"options"`
}

// defaultServeSourceFile is the citation file name used when a /check request
// omits source_file. The lift keys on content hash, so this only labels the
// source spans in the response envelope.
const defaultServeSourceFile = "spec.md"

// handleCheck decodes the request, maps the allowlisted options onto
// check.Options, runs the shared pipeline once, and writes the SAME schema-v1
// JSON envelope the CLI's --format=json emits. A spec WITH defects is still
// HTTP 200 — defects are data, not a transport error. Malformed JSON, a missing
// content field, an unknown option key, or a bad option value → 400. A pipeline
// error (lift backend failure, solver error, parse failure) → 500.
func (s *checkServer) handleCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, fmt.Sprintf("method %s not allowed on /check; use POST", r.Method))
		return
	}

	// DisallowUnknownFields rejects stray top-level keys so a typo'd field is a
	// 400 rather than a silently-ignored request. Option-key validation happens
	// separately in toCheckOptions (options is a free-form map by design).
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var req checkRequest
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("malformed request body: %v", err))
		return
	}
	if req.Content == "" {
		writeError(w, http.StatusBadRequest, "missing required field \"content\"")
		return
	}

	sourceFile := req.SourceFile
	if sourceFile == "" {
		sourceFile = defaultServeSourceFile
	}

	// Map the request options onto check.Options. The server owns the cache dir;
	// backend/model are NOT in the allowlist (the server owns the model). An
	// unknown key or a bad value is a client error → 400. minConfidence is a
	// presentation gate the CLI owns; we accept it as an option here (default
	// "low" = no filter, mirroring the CLI default).
	opts, minTier, oerr := mapCheckOptions(req.Options, s.cacheDir)
	if oerr != nil {
		writeError(w, http.StatusBadRequest, oerr.Error())
		return
	}

	// One Check per request. r.Context() threads cancellation/timeout into the
	// pipeline. diag is io.Discard: the server path emits NO operational lines to
	// any stream — the per-paragraph diagnostic family still reaches the response
	// via Result.Drops, exactly as the CLI's JSON envelope carries it.
	res, err := check.Check(r.Context(), sourceFile, []byte(req.Content), opts, s.llm, io.Discard)
	if err != nil {
		s.recordCheck(res, err)
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("pipeline error: %v", err))
		return
	}
	s.recordCheck(res, nil)

	// Build the schema-v1 envelope via the shared helper — the SAME bytes the
	// /sessions handlers produce for the same Result+minTier, which is the
	// one-contract invariant. buildEnvelope renders into a buffer, so on the
	// (genuinely unexpected) encode failure we can still send a clean 500 before
	// any body write, rather than truncating a 200.
	envelope, err := s.buildEnvelope(r.Context(), res, minTier, opts.SolveBinary)
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("encoding response: %v", err))
		return
	}

	// The envelope IS the response body — identical schema to the CLI's
	// --format=json (report.JSON), so HTTP and CLI consumers see one contract.
	w.Header().Set("Content-Type", "application/json")
	if _, err := w.Write(envelope); err != nil {
		// The status line is already 200 once the body write begins; nothing to
		// recover here (no diag sink on the server path).
		return
	}
}

// buildEnvelope renders a check.Result into the schema-v1 JSON envelope bytes —
// the SINGLE place the envelope is built, shared verbatim by handleCheck and the
// /sessions handlers so every transport emits a BYTE-IDENTICAL envelope for the
// same content+options. It applies the caller's presentation policy (confidence
// filtering at minTier and the coverage-loss High predicate) exactly as the CLI's
// --format=json path does, then encodes via report.JSON into a buffer.
//
// anyErr is false here by construction: a pipeline error never reaches this
// function (the handler returns 500 first), and a single in-process request has
// no cross-file aggregate. report.JSON is passed now=nil so the timestamp matches
// the CLI's default (time.Now) — the only volatile field, normalized away by the
// parity oracle.
func (s *checkServer) buildEnvelope(ctx context.Context, res check.Result, minTier defect.Tier, z3 string) ([]byte, error) {
	// Apply the SAME confidence filtering the CLI does before rendering. With the
	// default min_confidence ("low") this is a no-op and every defect surfaces.
	defects := filterByConfidence(res.Defects, minTier)

	// Build the coverage-loss summary with the SAME predicate the CLI uses
	// (coverageLossSummary): High folds in the post-filter defect count.
	drops := mapDrops(res.Drops)
	diagnostics := jsonDiagnostics(drops)
	totalParagraphs := len(res.Document.Paragraphs)
	distinctDropped := countDistinctDroppedParagraphs(drops)
	coverageLoss := coverageLossSummary(totalParagraphs, distinctDropped, len(defects), false)

	// Would-be confirm previews for each action-identity near-miss, computed with
	// the SAME solver the check used (z3; "" = the default `z3` lookup). Empty when
	// the action-identity prober is off, so the envelope is unchanged.
	previews := actionIdentityConfirmPreviews(ctx, res, z3)

	var buf bytes.Buffer
	// res.Questions is nil unless the request enabled the interpret prober; the
	// report layer []-nil-guards it to an empty questions[]. It is a SEPARATE
	// channel — passing it never changes defects or paragraphs[] (the 0-FP
	// invariant), so HTTP/MCP/CLI stay byte-identical on the defect surface.
	// z3_present/all_decided ride the SAME seam (report.JSON) as every other
	// envelope field: z3PresentFor resolves the SAME solver this check used
	// (z3; "" = the default `z3` lookup, exactly solve.Available()), and
	// res.AllDecided is the pipeline's own verdict-completeness signal — so
	// HTTP, MCP, and CLI carry the two fields by construction, never
	// hand-assembled per transport.
	if err := report.JSON(&buf, defects, res.Document, nil, diagnostics, coverageLoss, res.Questions, res.ActionIdentityQuestions, previews, res.AmbiguityQuestions, res.CompletenessQuestions, z3PresentFor(z3), res.AllDecided); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// z3PresentFor reports whether the solver binary a run resolved is actually on
// PATH — the envelope's z3_present signal. "" means the default `z3` lookup
// (exactly solve.Available(), the same predicate the CLI passes emitReport); a
// non-empty binary is looked up directly, matching how solve.Check resolves
// Options.SolveBinary. Presentation-only: nothing gates on it here.
func z3PresentFor(binary string) bool {
	if binary == "" {
		return solve.Available()
	}
	_, err := exec.LookPath(binary)
	return err == nil
}

// recordCheck folds one pipeline outcome into the Prometheus collectors. It is
// the SINGLE instrumentation chokepoint shared by every analytical handler
// (/check, /repairs, /apply), so the metric semantics are identical across them:
// a non-nil err is an error outcome (RecordError); otherwise the run succeeded
// and RecordCheck observes it.
//
// The timing it reports comes from the RESULT (res.LiftElapsed / res.SolveElapsed),
// NOT from a stopwatch in the handler: check.Check already measures the two phases
// internally and surfaces them on the Result, so the serve layer reads those
// fields rather than re-timing the call. This keeps the metric attribution
// phase-accurate (lift vs. solve) without coupling serve to the pipeline's
// internal structure — the only contract is the two Result fields.
//
// s.metrics is nil in tests that build a bare checkServer; the nil-guard makes
// the call a no-op there so those tests never panic and the recorded metrics are
// a pure side effect of the production serve path.
func (s *checkServer) recordCheck(res check.Result, err error) {
	if s.metrics == nil {
		return
	}
	if err != nil {
		s.metrics.RecordError(s.backend)
		return
	}
	s.metrics.RecordCheck(res, res.LiftElapsed, res.SolveElapsed, s.backend)
}

// handleHealth answers GET /health with the server's configured identity so a
// caller can confirm liveness AND which model the server owns without issuing a
// check. It never touches the pipeline.
func (s *checkServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, fmt.Sprintf("method %s not allowed on /health; use GET", r.Method))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"status":  "ok",
		"backend": s.backend,
		"model":   s.model,
	})
}

// mapCheckOptions maps a request's option map onto check.Options, returning the
// presentation min-confidence tier separately (the pipeline does not filter; the
// caller does). It enforces the allowlist: every key must be recognised, and
// every value must have the right JSON type, or it returns an error the caller
// turns into a 400 (serve) or an isError tool result (mcp).
//
// It is PACKAGE-LEVEL — shared verbatim by both the HTTP /check handler and the
// MCP `check` tool — so the option allowlist is ONE contract across every
// transport. cacheDir is supplied by the caller (the server owns the cache
// directory; it is NOT in the allowlist, exactly like backend/model).
//
// Allowlist (pipeline tunables only — backend/model are server-owned and NOT
// overridable): normalize_actors, normative_gate, interpret, action_identity,
// completeness, lift_samples, lift_agreement, resample_rounds, conflation_check,
// plus the presentation gate min_confidence. Defaults mirror the CLI
// (normalize_actors on, conflation_check on, normative gate off).
func mapCheckOptions(raw map[string]json.RawMessage, cacheDir string) (check.Options, defect.Tier, error) {
	// Server-side defaults mirror the CLI's runCheck defaults.
	opts := check.Options{
		CacheDir:        cacheDir,
		AgreementMode:   "",
		ConflationCheck: true,
		NormalizeActors: true,
		ActionIdentity:  true,
		ResampleSeed:    defaultResampleSeed,
	}
	minTier := defect.TierLow

	for key, rawVal := range raw {
		switch key {
		case "normalize_actors":
			v, err := decodeBool(key, rawVal)
			if err != nil {
				return check.Options{}, minTier, err
			}
			opts.NormalizeActors = v
		case "normative_gate":
			v, err := decodeBool(key, rawVal)
			if err != nil {
				return check.Options{}, minTier, err
			}
			opts.NormativeGate = v
		case "interpret":
			// The read-only interpretation-question prober. Off by
			// default; on populates res.Questions → questions[] in the envelope. It
			// NEVER affects defects/paragraphs[] (the 0-FP invariant), so enabling it
			// keeps the defect surface byte-identical across CLI/HTTP/MCP.
			v, err := decodeBool(key, rawVal)
			if err != nil {
				return check.Options{}, minTier, err
			}
			opts.Interpret = v
		case "action_identity":
			// The read-only action-identity near-miss prober (a sibling to
			// interpret). Off by default; on populates res.ActionIdentityQuestions →
			// the action-identity question channel in the envelope. Like interpret it
			// NEVER affects defects/paragraphs[] (the 0-FP invariant), so enabling it
			// keeps the defect surface byte-identical across CLI/HTTP/MCP.
			v, err := decodeBool(key, rawVal)
			if err != nil {
				return check.Options{}, minTier, err
			}
			opts.ActionIdentity = v
		case "completeness":
			// The read-only completeness coverage-gap prober (a sibling to
			// interpret/action_identity/ambiguity). Off by default; on populates
			// res.CompletenessQuestions → the completeness question channel in the
			// envelope. Like its siblings it NEVER affects defects/paragraphs[] (the
			// 0-FP invariant), so enabling it keeps the defect surface byte-identical
			// across CLI/HTTP/MCP. It is NOT z3-gated and reads the lifted doc only,
			// so a warm cache serves it. The MCP `check` tool flows through this SAME
			// allowlist, so this one case covers the MCP option knob too.
			v, err := decodeBool(key, rawVal)
			if err != nil {
				return check.Options{}, minTier, err
			}
			opts.Completeness = v
		case "conflation_check":
			v, err := decodeBool(key, rawVal)
			if err != nil {
				return check.Options{}, minTier, err
			}
			opts.ConflationCheck = v
		case "lift_samples":
			v, err := decodeInt(key, rawVal)
			if err != nil {
				return check.Options{}, minTier, err
			}
			if v < 0 {
				return check.Options{}, minTier, fmt.Errorf("invalid option %q: must be >= 0", key)
			}
			opts.SampleCount = v
		case "resample_rounds":
			v, err := decodeInt(key, rawVal)
			if err != nil {
				return check.Options{}, minTier, err
			}
			if v < 0 {
				return check.Options{}, minTier, fmt.Errorf("invalid option %q: must be >= 0", key)
			}
			opts.ResampleRounds = v
		case "lift_agreement":
			v, err := decodeString(key, rawVal)
			if err != nil {
				return check.Options{}, minTier, err
			}
			switch v {
			case "", lift.AgreementStrict, lift.AgreementMajority:
				opts.AgreementMode = v
			default:
				return check.Options{}, minTier, fmt.Errorf("invalid option %q: %q; want strict or majority", key, v)
			}
		case "min_confidence":
			v, err := decodeString(key, rawVal)
			if err != nil {
				return check.Options{}, minTier, err
			}
			tier, ok := parseMinConfidence(v)
			if !ok {
				return check.Options{}, minTier, fmt.Errorf("invalid option %q: %q; want high, medium, or low", key, v)
			}
			minTier = tier
		default:
			return check.Options{}, minTier, fmt.Errorf("unknown option %q", key)
		}
	}
	return opts, minTier, nil
}

// writeError emits a {"error": msg} body with the given status. Used for every
// 4xx/5xx response so error shapes are uniform across the API.
func writeError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// decodeBool/decodeInt/decodeString unmarshal a single option value with a typed
// error on a JSON type mismatch, so a bad value (e.g. a string where a bool is
// expected) becomes a 400 with a precise message rather than a silent zero
// value.
func decodeBool(key string, raw json.RawMessage) (bool, error) {
	var v bool
	if err := json.Unmarshal(raw, &v); err != nil {
		return false, fmt.Errorf("invalid option %q: want a boolean", key)
	}
	return v, nil
}

func decodeInt(key string, raw json.RawMessage) (int, error) {
	var v int
	if err := json.Unmarshal(raw, &v); err != nil {
		return 0, fmt.Errorf("invalid option %q: want an integer", key)
	}
	return v, nil
}

func decodeString(key string, raw json.RawMessage) (string, error) {
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		return "", fmt.Errorf("invalid option %q: want a string", key)
	}
	return v, nil
}
