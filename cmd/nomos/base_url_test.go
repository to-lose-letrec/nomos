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

	"github.com/to-lose-letrec/nomos/internal/lift"
)

func TestSetBaseURLPointsTheOpenAICompatibleBackendElsewhere(t *testing.T) {
	c := &lift.FireworksClient{}
	var errb bytes.Buffer
	if code := setBaseURL(c, "https://models.example/v1/", "some-model", &errb); code != 0 {
		t.Fatalf("code = %d, stderr: %s", code, errb.String())
	}
	if c.BaseURL != "https://models.example/v1" {
		t.Errorf("BaseURL = %q, want the URL without its trailing slash", c.BaseURL)
	}
}

func TestSetBaseURLLeavesTheBackendAloneWhenUnset(t *testing.T) {
	for _, llm := range []lift.LLMClient{&lift.FireworksClient{}, &lift.AnthropicClient{}, &lift.StubClient{}} {
		var errb bytes.Buffer
		if code := setBaseURL(llm, "", "", &errb); code != 0 {
			t.Errorf("%T: code = %d, stderr: %s", llm, code, errb.String())
		}
	}
	c := &lift.FireworksClient{}
	_ = setBaseURL(c, "", "", io.Discard)
	if c.BaseURL != "" {
		t.Errorf("BaseURL = %q, want it left empty", c.BaseURL)
	}
}

func TestSetBaseURLRefusesWhatItCannotHonour(t *testing.T) {
	cases := []struct {
		name    string
		llm     lift.LLMClient
		baseURL string
		model   string
		want    string
	}{
		{"backend that would ignore it", &lift.AnthropicClient{}, "https://models.example/v1", "m", "applies only to"},
		{"stub backend", &lift.StubClient{}, "https://models.example/v1", "m", "applies only to"},
		{"credentials in the URL", &lift.FireworksClient{}, "https://user:secret@models.example/v1", "m", "must not carry credentials"},
		{"query string", &lift.FireworksClient{}, "https://models.example/v1?api-version=1", "m", "no query string or fragment"},
		{"fragment", &lift.FireworksClient{}, "https://models.example/v1#x", "m", "no query string or fragment"},
		{"bare question mark", &lift.FireworksClient{}, "https://models.example/v1?", "m", "no query string or fragment"},
		{"bare hash", &lift.FireworksClient{}, "https://models.example/v1#", "m", "no query string or fragment"},
		{"full request path", &lift.FireworksClient{}, "https://models.example/v1/chat/completions", "m", "must be the API root"},
		{"no scheme", &lift.FireworksClient{}, "models.example/v1", "m", "not an http or https URL"},
		{"other scheme", &lift.FireworksClient{}, "file:///etc/passwd", "m", "not an http or https URL"},
		{"no host", &lift.FireworksClient{}, "https:///v1", "m", "not an http or https URL"},
		{"no model", &lift.FireworksClient{}, "https://models.example/v1", "", "needs --model"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var errb bytes.Buffer
			if code := setBaseURL(tc.llm, tc.baseURL, tc.model, &errb); code != exitUsage {
				t.Errorf("code = %d, want %d", code, exitUsage)
			}
			if !strings.Contains(errb.String(), tc.want) {
				t.Errorf("stderr = %q, want it to contain %q", errb.String(), tc.want)
			}
			if strings.Contains(errb.String(), "secret") {
				t.Errorf("stderr repeats a credential from the URL: %q", errb.String())
			}
			if c, ok := tc.llm.(*lift.FireworksClient); ok && c.BaseURL != "" {
				t.Errorf("BaseURL = %q after a refusal, want it unset", c.BaseURL)
			}
		})
	}
}

// The flag end to end: every model request of a check goes to the endpoint
// named by --base-url, carries the configured key and names the chosen model.
func TestCheckSendsModelRequestsToTheBaseURL(t *testing.T) {
	var (
		mu     sync.Mutex
		paths  []string
		auths  []string
		models []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		paths = append(paths, r.URL.Path)
		auths = append(auths, r.Header.Get("Authorization"))
		models = append(models, body.Model)
		mu.Unlock()
		// Refuse the request the way a provider refuses an unknown model: one
		// answer is enough to see where the request went, and it stops the run.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"message":"no such model"}}`)
	}))
	defer srv.Close()

	t.Setenv("FIREWORKS_API_KEY", "key-for-the-test-endpoint")
	spec := filepath.Join(t.TempDir(), "spec.md")
	if err := os.WriteFile(spec, []byte("The service shall log every request.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errb bytes.Buffer
	code := runCheck([]string{
		"--llm-backend", "fireworks", "--base-url", srv.URL + "/v1", "--model", "served-model",
		"--no-cache", "--cache-dir", t.TempDir(), "--color=never", spec,
	}, &out, &errb)

	if code != exitError {
		t.Errorf("exit code = %d, want %d\nstderr: %s", code, exitError, errb.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) == 0 {
		t.Fatalf("no request reached the endpoint named by --base-url\nstderr: %s", errb.String())
	}
	for i := range paths {
		if paths[i] != "/v1/chat/completions" {
			t.Errorf("request path = %q, want /v1/chat/completions", paths[i])
		}
		if auths[i] != "Bearer key-for-the-test-endpoint" {
			t.Errorf("Authorization = %q, want the configured key as a bearer token", auths[i])
		}
		if models[i] != "served-model" {
			t.Errorf("model = %q, want the --model value", models[i])
		}
	}
	host := strings.TrimPrefix(srv.URL, "http://")
	if !strings.Contains(errb.String(), host+" refused the request") {
		t.Errorf("stderr does not attribute the refusal to %s:\n%s", host, errb.String())
	}
	if !strings.Contains(errb.String(), "no such model") {
		t.Errorf("stderr does not carry the endpoint's own message:\n%s", errb.String())
	}
}

// Every command that takes --base-url applies it: each one refuses the flag on
// a backend that would ignore it, which it can only do if the flag is wired.
func TestEveryCommandAppliesBaseURL(t *testing.T) {
	flags := []string{"--base-url", "https://models.example/v1", "--model", "m"}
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
			var out, errb bytes.Buffer
			code := run(flags, &out, &errb)
			if code != exitUsage {
				t.Errorf("exit code = %d, want %d\nstderr: %s", code, exitUsage, errb.String())
			}
			if !strings.Contains(errb.String(), "--base-url applies only to") {
				t.Errorf("stderr = %q", errb.String())
			}
		})
	}
}
