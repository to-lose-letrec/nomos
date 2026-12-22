package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/to-lose-letrec/nomos/internal/check"
	"github.com/to-lose-letrec/nomos/internal/lift"
)

func TestSetTimeLimitsAppliesBothLimits(t *testing.T) {
	t.Cleanup(func() { check.SetDefaultTimeout(0) })
	clients := map[string]struct {
		llm     lift.LLMClient
		timeout func() time.Duration
	}{}
	fw, an := &lift.FireworksClient{}, &lift.AnthropicClient{}
	clients["fireworks"] = struct {
		llm     lift.LLMClient
		timeout func() time.Duration
	}{fw, func() time.Duration { return fw.HTTPClient.Timeout }}
	clients["anthropic"] = struct {
		llm     lift.LLMClient
		timeout func() time.Duration
	}{an, func() time.Duration { return an.HTTPClient.Timeout }}

	for name, c := range clients {
		t.Run(name, func(t *testing.T) {
			var errb bytes.Buffer
			if code := setTimeLimits(c.llm, 15*time.Minute, 3*time.Minute, &errb); code != 0 {
				t.Fatalf("code = %d, stderr: %s", code, errb.String())
			}
			if got := check.DefaultTimeout(); got != 15*time.Minute {
				t.Errorf("whole-check limit = %s, want 15m0s", got)
			}
			if got := c.timeout(); got != 3*time.Minute {
				t.Errorf("request limit = %s, want 3m0s", got)
			}
		})
	}
}

func TestSetTimeLimitsKeepsTheDefaultsWhenUnset(t *testing.T) {
	t.Cleanup(func() { check.SetDefaultTimeout(0) })
	check.SetDefaultTimeout(time.Hour) // a value left by an earlier run in this process
	c := &lift.FireworksClient{}
	var errb bytes.Buffer
	if code := setTimeLimits(c, 0, 0, &errb); code != 0 {
		t.Fatalf("code = %d, stderr: %s", code, errb.String())
	}
	if got := check.DefaultTimeout(); got != 5*time.Minute {
		t.Errorf("whole-check limit = %s, want the 5m0s default", got)
	}
	if c.HTTPClient != nil {
		t.Error("an unset --request-timeout replaced the backend's own HTTP client")
	}
}

func TestSetTimeLimitsAcceptsBackendsThatMakeNoRequests(t *testing.T) {
	t.Cleanup(func() { check.SetDefaultTimeout(0) })
	for name, llm := range map[string]lift.LLMClient{"stub": &lift.StubClient{}, "client": &lift.ClientClient{}, "none": nil} {
		t.Run(name, func(t *testing.T) {
			var errb bytes.Buffer
			if code := setTimeLimits(llm, time.Minute, time.Minute, &errb); code != 0 {
				t.Errorf("code = %d, stderr: %s", code, errb.String())
			}
		})
	}
}

func TestSetTimeLimitsRefusesNegativeDurations(t *testing.T) {
	t.Cleanup(func() { check.SetDefaultTimeout(0) })
	for name, d := range map[string][2]time.Duration{
		"timeout":         {-time.Second, 0},
		"request timeout": {0, -time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			check.SetDefaultTimeout(0)
			c := &lift.FireworksClient{}
			var errb bytes.Buffer
			if code := setTimeLimits(c, d[0], d[1], &errb); code != exitUsage {
				t.Errorf("code = %d, want %d", code, exitUsage)
			}
			if !strings.Contains(errb.String(), "--timeout and --request-timeout take a positive duration") {
				t.Errorf("stderr = %q", errb.String())
			}
			if c.HTTPClient != nil || check.DefaultTimeout() != 5*time.Minute {
				t.Error("a refused value was applied anyway")
			}
		})
	}
}

// hangingEndpoint accepts every model request and never answers it.
func hangingEndpoint(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		// The server notices a client that has gone away only once the request
		// body has been read.
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(20 * time.Second):
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func checkAgainst(t *testing.T, srv *httptest.Server, extra ...string) (code int, stdout, stderr string, elapsed time.Duration) {
	t.Helper()
	t.Cleanup(func() { check.SetDefaultTimeout(0) })
	t.Setenv("FIREWORKS_API_KEY", "key-for-the-test-endpoint")
	spec := filepath.Join(t.TempDir(), "spec.md")
	if err := os.WriteFile(spec, []byte("The service shall log every request.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	args := append([]string{
		"--llm-backend", "fireworks", "--base-url", srv.URL + "/v1", "--model", "served-model",
		"--no-cache", "--cache-dir", t.TempDir(), "--color=never",
	}, extra...)
	var out, errb bytes.Buffer
	start := time.Now()
	code = runCheck(append(args, spec), &out, &errb)
	return code, out.String(), errb.String(), time.Since(start)
}

func TestCheckStopsAtTimeoutAndSaysSo(t *testing.T) {
	code, stdout, stderr, elapsed := checkAgainst(t, hangingEndpoint(t), "--timeout", "300ms")
	if elapsed > 15*time.Second {
		t.Fatalf("run took %s; --timeout 300ms did not stop it", elapsed)
	}
	if code != exitError {
		t.Errorf("exit code = %d, want %d\nstderr: %s", code, exitError, stderr)
	}
	if !strings.Contains(stderr, "reached the 300ms time limit before the check finished") {
		t.Errorf("stderr does not name the limit:\n%s", stderr)
	}
	if strings.Contains(stdout, "consistent") {
		t.Errorf("a run cut short by the time limit reported a verdict:\n%s", stdout)
	}
}

func TestCheckAbandonsARequestAtRequestTimeout(t *testing.T) {
	code, stdout, stderr, elapsed := checkAgainst(t, hangingEndpoint(t), "--request-timeout", "100ms")
	// Without the flag each request would wait a full minute.
	if elapsed > 15*time.Second {
		t.Fatalf("run took %s; --request-timeout 100ms did not cut the requests short", elapsed)
	}
	// Every request failed, so nothing was read: that is coverage loss,
	// never a clean result.
	if code != exitCoverageLoss {
		t.Errorf("exit code = %d, want %d\nstderr: %s", code, exitCoverageLoss, stderr)
	}
	if !strings.Contains(stderr, "Client.Timeout exceeded") {
		t.Errorf("stderr does not show the request timing out:\n%s", stderr)
	}
	if strings.Contains(stderr, "time limit before the check finished") {
		t.Errorf("the whole-check limit was blamed for a request timeout:\n%s", stderr)
	}
	if strings.Contains(stdout, "consistent") {
		t.Errorf("a run with no answered request reported a verdict:\n%s", stdout)
	}
}

func TestEveryCommandAppliesTheTimeLimits(t *testing.T) {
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
	for _, flag := range []string{"--timeout", "--request-timeout"} {
		for name, run := range commands {
			t.Run(flag+"/"+name, func(t *testing.T) {
				t.Cleanup(func() { check.SetDefaultTimeout(0) })
				var out, errb bytes.Buffer
				code := run([]string{flag, "-1s"}, &out, &errb)
				if code != exitUsage {
					t.Errorf("exit code = %d, want %d\nstderr: %s", code, exitUsage, errb.String())
				}
				if !strings.Contains(errb.String(), "take a positive duration") {
					t.Errorf("stderr = %q", errb.String())
				}
			})
		}
	}
}

// stallingZ3 puts a z3 on PATH that answers its first `allow` calls with the
// real solver and then stalls for longer than the test's time limit before
// exiting with no answer, so the limit can be made to expire at any chosen
// solver call.
func stallingZ3(t *testing.T, allow int) {
	t.Helper()
	real, err := exec.LookPath("z3")
	if err != nil {
		t.Skip("z3 not installed")
	}
	dir := t.TempDir()
	script := fmt.Sprintf(`#!/bin/sh
n=$(cat %[1]s/count 2>/dev/null || echo 0)
n=$((n+1))
echo $n > %[1]s/count
if [ $n -gt %[2]d ]; then exec sleep 2; fi
exec %[3]s "$@"
`, dir, allow, real)
	if err := os.WriteFile(filepath.Join(dir, "z3"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// Wherever in the run the time limit expires, the result is an error: never a
// clean verdict, and never a run that quietly lost a question. This spec ends
// with an open question (exit 5) when nothing is cut short; a limit that
// expires while that question is being proved must not turn it into exit 0.
func TestTimeoutNeverYieldsAVerdictWhereverItExpires(t *testing.T) {
	t.Cleanup(func() { check.SetDefaultTimeout(0) })
	run := func(t *testing.T, allow int) (int, string, string) {
		stallingZ3(t, allow)
		specPath, stubDir := writeSpecWithStubs(t, aiNearMissSpec, aiNearMissStubs)
		var out, errb bytes.Buffer
		code := runCheck([]string{
			"--stub-dir", stubDir, "--no-cache", "--cache-dir", t.TempDir(),
			"--color=never", "--timeout", "1s", specPath,
		}, &out, &errb)
		return code, out.String(), errb.String()
	}

	t.Run("uninterrupted", func(t *testing.T) {
		code, stdout, stderr := run(t, 1000)
		if code != exitQuestions {
			t.Fatalf("exit code = %d, want %d (an open question)\nstdout: %s\nstderr: %s", code, exitQuestions, stdout, stderr)
		}
	})

	stalled := 0
	for allow := 0; allow <= 6; allow++ {
		t.Run(fmt.Sprintf("stall after %d solver calls", allow), func(t *testing.T) {
			code, stdout, stderr := run(t, allow)
			if code == exitOK {
				t.Fatalf("a run with a stalled solver call passed (exit %d):\nstdout: %s\nstderr: %s", code, stdout, stderr)
			}
			if !strings.Contains(stderr, "reached the 1s time limit before the check finished") {
				return // the stall fell outside the timed check
			}
			stalled++
			if strings.Contains(stdout, "consistent") {
				t.Errorf("a run cut short by the time limit reported a verdict:\n%s", stdout)
			}
			if code != exitError {
				t.Errorf("exit code = %d, want %d\nstdout: %s\nstderr: %s", code, exitError, stdout, stderr)
			}
		})
	}
	if stalled < 3 {
		t.Errorf("only %d of the stall points cut the run short; the test no longer reaches the later solver calls", stalled)
	}
}
