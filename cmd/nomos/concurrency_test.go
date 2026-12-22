package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/to-lose-letrec/nomos/internal/lift"
)

func TestSetConcurrencyAppliesAndRestoresTheDefault(t *testing.T) {
	t.Cleanup(func() { lift.SetDefaultConcurrency(0) })
	var errb bytes.Buffer
	if code := setConcurrency(3, &errb); code != 0 {
		t.Fatalf("code = %d, stderr: %s", code, errb.String())
	}
	if got := lift.DefaultConcurrency(); got != 3 {
		t.Errorf("DefaultConcurrency() = %d, want 3", got)
	}
	if code := setConcurrency(0, &errb); code != 0 {
		t.Fatalf("code = %d, stderr: %s", code, errb.String())
	}
	if got := lift.DefaultConcurrency(); got != 8 {
		t.Errorf("DefaultConcurrency() = %d after --concurrency 0, want the default of 8", got)
	}
}

func TestSetConcurrencyRefusesANegativeNumber(t *testing.T) {
	t.Cleanup(func() { lift.SetDefaultConcurrency(0) })
	lift.SetDefaultConcurrency(5)
	var errb bytes.Buffer
	if code := setConcurrency(-1, &errb); code != exitUsage {
		t.Errorf("code = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(errb.String(), "--concurrency takes a number of requests") {
		t.Errorf("stderr = %q", errb.String())
	}
	if got := lift.DefaultConcurrency(); got != 5 {
		t.Errorf("a refused value changed the limit to %d", got)
	}
}

func TestEveryCommandAppliesConcurrency(t *testing.T) {
	commands := map[string]func(args []string, stdout, stderr *bytes.Buffer) int{
		"check": func(a []string, o, e *bytes.Buffer) int { return runCheck(append(a, "x.md"), o, e) },
		"converge": func(a []string, o, e *bytes.Buffer) int {
			return runConverge(append(a, "x.md"), o, e)
		},
		"mcp": func(a []string, o, e *bytes.Buffer) int { return runMCP(a, o, e) },
		"serve": func(a []string, o, e *bytes.Buffer) int {
			return runServe(append(a, "--addr", "127.0.0.1:0"), o, e)
		},
		"review": func(a []string, o, e *bytes.Buffer) int {
			spec := filepath.Join(t.TempDir(), "spec.md")
			if err := os.WriteFile(spec, []byte("The service shall log every request.\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			return runReview(append(a, spec), strings.NewReader(""), o, e)
		},
	}
	for name, run := range commands {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(func() { lift.SetDefaultConcurrency(0) })
			var out, errb bytes.Buffer
			code := run([]string{"--concurrency", "-1"}, &out, &errb)
			if code != exitUsage {
				t.Errorf("exit code = %d, want %d\nstderr: %s", code, exitUsage, errb.String())
			}
			if !strings.Contains(errb.String(), "--concurrency takes a number of requests") {
				t.Errorf("stderr = %q", errb.String())
			}
		})
	}
}

// countingEndpoint refuses every model request after a short pause and
// records the most requests it held at once.
type countingEndpoint struct {
	*httptest.Server
	mu       sync.Mutex
	inFlight int
	peak     int
	total    int
}

func newCountingEndpoint(t *testing.T) *countingEndpoint {
	t.Helper()
	e := &countingEndpoint{}
	e.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		e.mu.Lock()
		e.inFlight++
		e.total++
		if e.inFlight > e.peak {
			e.peak = e.inFlight
		}
		e.mu.Unlock()
		time.Sleep(40 * time.Millisecond)
		e.mu.Lock()
		e.inFlight--
		e.mu.Unlock()
		// A refusal of this one request: it fails the sample and says nothing
		// about the next, so the run carries on through every paragraph.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"not this one"}}`)
	}))
	t.Cleanup(e.Close)
	return e
}

func (e *countingEndpoint) counts() (peak, total int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.peak, e.total
}

const sixRequirements = "The service shall log every request.\n\n" +
	"The service shall encrypt every backup.\n\n" +
	"The service shall rotate its keys monthly.\n\n" +
	"The service shall notify the owner of a failed sign-in.\n\n" +
	"The service shall archive closed accounts.\n\n" +
	"The service shall validate every upload.\n"

func checkSixRequirements(t *testing.T, e *countingEndpoint, extra ...string) (code int, stderr string) {
	t.Helper()
	t.Cleanup(func() { lift.SetDefaultConcurrency(0) })
	t.Setenv("FIREWORKS_API_KEY", "key-for-the-test-endpoint")
	spec := filepath.Join(t.TempDir(), "spec.md")
	if err := os.WriteFile(spec, []byte(sixRequirements), 0o600); err != nil {
		t.Fatal(err)
	}
	args := append([]string{
		"--llm-backend", "fireworks", "--base-url", e.URL + "/v1", "--model", "served-model",
		"--no-cache", "--cache-dir", t.TempDir(), "--color=never",
	}, extra...)
	var out, errb bytes.Buffer
	code = runCheck(append(args, spec), &out, &errb)
	return code, errb.String()
}

func TestCheckSendsRequestsSideBySideByDefault(t *testing.T) {
	e := newCountingEndpoint(t)
	code, stderr := checkSixRequirements(t, e)
	if code != exitCoverageLoss {
		t.Errorf("exit code = %d, want %d (every paragraph unread)\nstderr: %s", code, exitCoverageLoss, stderr)
	}
	peak, total := e.counts()
	if peak < 2 {
		t.Errorf("at most %d request in flight; the default run was sequential", peak)
	}
	if peak > 8 {
		t.Errorf("%d requests in flight at once, want at most the default of 8", peak)
	}
	if total < 18 {
		t.Errorf("%d requests made, want at least three samples for each of six paragraphs", total)
	}
}

func TestCheckKeepsRequestsWithinConcurrency(t *testing.T) {
	for _, tc := range []struct {
		flag string
		max  int
	}{{"1", 1}, {"3", 3}} {
		t.Run("--concurrency "+tc.flag, func(t *testing.T) {
			e := newCountingEndpoint(t)
			code, stderr := checkSixRequirements(t, e, "--concurrency", tc.flag)
			if code != exitCoverageLoss {
				t.Errorf("exit code = %d, want %d\nstderr: %s", code, exitCoverageLoss, stderr)
			}
			if peak, _ := e.counts(); peak > tc.max {
				t.Errorf("%d requests in flight at once, want at most %d", peak, tc.max)
			}
		})
	}
}

// The diagnostics a run prints are in document order whatever order the
// answers came back in.
func TestCheckReportsParagraphsInDocumentOrder(t *testing.T) {
	e := newCountingEndpoint(t)
	_, concurrent := checkSixRequirements(t, e)
	e2 := newCountingEndpoint(t)
	_, sequential := checkSixRequirements(t, e2, "--concurrency", "1")
	strip := func(s string) string {
		// The two runs use different temp files and ports.
		var lines []string
		for _, l := range strings.Split(s, "\n") {
			if i := strings.Index(l, "spec.md"); i >= 0 {
				l = l[i:]
			}
			for _, u := range []string{e.URL, e2.URL} {
				l = strings.ReplaceAll(l, strings.TrimPrefix(u, "http://"), "ENDPOINT")
			}
			lines = append(lines, l)
		}
		return strings.Join(lines, "\n")
	}
	if strip(concurrent) != strip(sequential) {
		t.Errorf("diagnostics differ between a concurrent and a sequential run\nconcurrent:\n%s\nsequential:\n%s", concurrent, sequential)
	}
}
