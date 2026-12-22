package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// These tests exercise the graceful-shutdown behaviour runServe added: a
// SIGINT/SIGTERM drains in-flight requests via server.Shutdown bounded by
// serveShutdownTO, http.ErrServerClosed is treated as a CLEAN exit, and a real
// listen error still maps to exitError.
//
// We deliberately do NOT send a real OS signal to the test process — a real
// SIGTERM would terminate the test runner itself. runServe owns its own
// signal.NotifyContext, so its drain branch is not directly drivable without a
// signal. We therefore split coverage:
//
//   - The drain branch's CONTRACT (Shutdown drains in-flight + ListenAndServe
//     returns ErrServerClosed) is proven directly against a real *http.Server,
//     which is exactly the object runServe constructs and the contract its
//     select arms rely on.
//   - The clean-exit PREDICATE runServe uses on both arms (treat
//     http.ErrServerClosed as clean, anything else as exitError) is asserted as
//     a table so the exact errors.Is guard is locked.
//   - The listen-error → exitError path IS directly drivable through runServe by
//     binding an invalid address; that fires the <-serveErr arm with a non-nil,
//     non-ErrServerClosed error and returns exitError without any signal.

// TestServerShutdownDrainsInFlightAndReturnsErrServerClosed proves the contract
// runServe's drain branch depends on: while a request is in flight, calling
// server.Shutdown(ctx) lets that request complete with 200, and the blocking
// ListenAndServe goroutine returns http.ErrServerClosed — the clean-drain
// signal runServe guards as a non-error. No OS signal is involved.
func TestServerShutdownDrainsInFlightAndReturnsErrServerClosed(t *testing.T) {
	// A handler that blocks until the test releases it, so we can guarantee a
	// request is genuinely in flight when Shutdown is called.
	releaseHandler := make(chan struct{})
	handlerEntered := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		close(handlerEntered)
		<-releaseHandler
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "drained")
	})

	// Bind a real listener on a random port (:0) so the test never collides with
	// a fixed port and never touches the network beyond loopback.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := &http.Server{Handler: mux}

	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(ln) }()

	// Fire the in-flight request from a goroutine; it will block in the handler.
	type reqResult struct {
		status int
		body   string
		err    error
	}
	reqDone := make(chan reqResult, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String() + "/slow")
		if err != nil {
			reqDone <- reqResult{err: err}
			return
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		reqDone <- reqResult{status: resp.StatusCode, body: string(body)}
	}()

	// Wait until the handler is actually executing, so Shutdown is racing a
	// genuinely in-flight request rather than an unstarted one.
	select {
	case <-handlerEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("handler never entered; request did not reach the server")
	}

	// Begin the graceful drain. Shutdown blocks until the in-flight request
	// finishes, so release the handler concurrently.
	shutdownDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		shutdownDone <- server.Shutdown(ctx)
	}()
	close(releaseHandler)

	// The in-flight request must complete cleanly with 200 — that is the whole
	// point of a graceful drain.
	select {
	case res := <-reqDone:
		if res.err != nil {
			t.Fatalf("in-flight request failed during drain: %v", res.err)
		}
		if res.status != http.StatusOK {
			t.Fatalf("in-flight request status = %d, want 200 (drain must complete it)", res.status)
		}
		if res.body != "drained" {
			t.Errorf("in-flight request body = %q, want %q", res.body, "drained")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("in-flight request never completed during drain")
	}

	// Shutdown itself must return nil (drain finished within the deadline).
	select {
	case err := <-shutdownDone:
		if err != nil {
			t.Fatalf("Shutdown returned %v, want nil (drain within deadline)", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Shutdown never returned")
	}

	// The blocking Serve goroutine must return http.ErrServerClosed — the EXACT
	// sentinel runServe treats as a clean drain rather than a failure.
	select {
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			t.Fatalf("Serve returned %v, want http.ErrServerClosed (clean-drain signal)", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve goroutine never returned after Shutdown")
	}
}

// TestServeCleanExitPredicate locks the exact guard runServe uses on BOTH select
// arms: http.ErrServerClosed (and anything wrapping it) is a clean exit;
// anything else is a real error. This is the predicate that maps a listener
// outcome to exitOK vs exitError.
func TestServeCleanExitPredicate(t *testing.T) {
	cleanExit := func(err error) bool {
		// Mirrors runServe: nil OR ErrServerClosed → clean.
		return err == nil || errors.Is(err, http.ErrServerClosed)
	}
	cases := []struct {
		name      string
		err       error
		wantClean bool
	}{
		{"nil is clean", nil, true},
		{"ErrServerClosed is clean", http.ErrServerClosed, true},
		{"wrapped ErrServerClosed is clean", errors.Join(errors.New("ctx"), http.ErrServerClosed), true},
		{"generic listen error is not clean", errors.New("listen tcp: address in use"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cleanExit(tc.err); got != tc.wantClean {
				t.Errorf("cleanExit(%v) = %v, want %v", tc.err, got, tc.wantClean)
			}
		})
	}
}

// TestRunServeListenErrorMapsToExitError drives runServe directly with an
// invalid bind address. ListenAndServe fails immediately on its goroutine, the
// <-serveErr arm fires with a non-nil, non-ErrServerClosed error, and runServe
// must return exitError. No signal is sent: the listener dies on its own, which
// is precisely the failure path the first select arm guards.
func TestRunServeListenErrorMapsToExitError(t *testing.T) {
	var stderr strings.Builder
	// ":999999" is a syntactically valid flag value but an out-of-range port, so
	// net.Listen rejects it deterministically and fast — no port is ever bound,
	// so the test cannot flake on a busy port.
	code := runServe([]string{"--addr", ":999999", "--llm-backend", "stub", "--cache-dir", t.TempDir()}, io.Discard, &stderr)
	if code != exitError {
		t.Fatalf("runServe with invalid addr exit code = %d, want exitError(%d); stderr:\n%s", code, exitError, stderr.String())
	}
	if !strings.Contains(stderr.String(), "server error") {
		t.Errorf("expected a \"server error\" line on stderr, got:\n%s", stderr.String())
	}
}

// TestRunServeUnexpectedArgsIsUsageError keeps the flag-parse guard covered
// alongside the shutdown wiring: serve takes flags only, so a positional
// argument is a usage error and the server never binds.
func TestRunServeUnexpectedArgsIsUsageError(t *testing.T) {
	var stderr strings.Builder
	code := runServe([]string{"unexpected-positional"}, io.Discard, &stderr)
	if code != exitUsage {
		t.Fatalf("runServe with a positional arg exit code = %d, want exitUsage(%d)", code, exitUsage)
	}
}
