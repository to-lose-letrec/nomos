package lift

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

func TestBackendRefusedMessage(t *testing.T) {
	cases := []struct {
		name, body, want string
	}{
		{"error object", `{"error":{"message":"Model not found, inaccessible, and/or not deployed","code":"NOT_FOUND"}}`, "Model not found, inaccessible, and/or not deployed"},
		{"error string", `{"error":"invalid x-api-key"}`, "invalid x-api-key"},
		{"top-level message", `{"message":"quota exceeded"}`, "quota exceeded"},
		{"not json", "upstream said no", "upstream said no"},
		{"empty", "", "no message"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := newBackendRefused("fireworks", 404, []byte(tc.body)).Message; got != tc.want {
				t.Errorf("message = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBackendRefusedSaysWhatToCheck(t *testing.T) {
	notFound := newBackendRefused("fireworks", 404, []byte(`{"error":{"message":"Model not found"}}`))
	if msg := notFound.Error(); !strings.Contains(msg, "--model") || strings.Contains(msg, "{") {
		t.Errorf("a 404 should point at --model and carry no raw JSON: %q", msg)
	}
	if msg := newBackendRefused("anthropic", 401, nil).Error(); !strings.Contains(msg, "API key") {
		t.Errorf("a 401 should point at the API key: %q", msg)
	}
	for status, permanent := range map[int]bool{400: false, 401: true, 402: true, 403: true, 404: true, 412: true, 422: false, 429: false} {
		if got := newBackendRefused("x", status, nil).Permanent(); got != permanent {
			t.Errorf("HTTP %d permanent = %v, want %v", status, got, permanent)
		}
	}
}

type refusingClient struct {
	status int
	calls  int
}

func (r *refusingClient) Lift(context.Context, parse.Chunk, canon.Vocab, string) (string, error) {
	r.calls++
	return "", newBackendRefused("fireworks", r.status, []byte(`{"error":{"message":"no"}}`))
}

// TestLiftStopsOnceOnAPermanentRefusal: a wrong model or key fails every
// request, so the run stops at the first one with that error, not with one
// diagnostic per paragraph.
func TestLiftStopsOnceOnAPermanentRefusal(t *testing.T) {
	rc := &refusingClient{status: 404}
	chunks := []parse.Chunk{chunkOne(), privateModeChunk()}
	_, err := Lift(context.Background(), chunks, Options{CacheDir: t.TempDir(), LLMClient: rc})
	var refused *BackendRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("expected the refusal as the run's error, got %v", err)
	}
	if rc.calls != 1 {
		t.Errorf("expected the run to stop after 1 call, got %d", rc.calls)
	}
	if strings.Contains(err.Error(), "lift chunk") {
		t.Errorf("a refusal is not about one paragraph: %q", err)
	}
}

// TestLiftKeepsGoingOnARefusedRequest: a refusal of one request (HTTP 400)
// says nothing about the next paragraph, so it stays a per-paragraph
// diagnostic.
func TestLiftKeepsGoingOnARefusedRequest(t *testing.T) {
	rc := &refusingClient{status: 400}
	res, err := Lift(context.Background(), []parse.Chunk{chunkOne(), privateModeChunk()}, Options{CacheDir: t.TempDir(), LLMClient: rc})
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(res.Diagnostics) != 2 {
		t.Errorf("expected a diagnostic per paragraph, got %+v", res.Diagnostics)
	}
}

func TestEndpointNameAttributesAnErrorToTheAnsweringEndpoint(t *testing.T) {
	cases := map[string]string{
		defaultFireworksBaseURL:        "fireworks",
		"https://models.example/v1":    "models.example",
		"http://127.0.0.1:8080/v1":     "127.0.0.1:8080",
		"not a url with a host at all": "not a url with a host at all",
	}
	for baseURL, want := range cases {
		if got := endpointName(baseURL); got != want {
			t.Errorf("endpointName(%q) = %q, want %q", baseURL, got, want)
		}
	}
}
