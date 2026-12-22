package lift

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

func TestAnthropicClientHappyPath(t *testing.T) {
	chunk := parse.Chunk{
		SourceFile: "spec.md",
		Hash:       "h1",
		StartLine:  1, EndLine: 1,
		Text: "The system shall respond within 30 seconds.",
	}
	wantLift := map[string]any{
		"hash":        "h1",
		"start_line":  float64(1),
		"end_line":    float64(1),
		"text":        chunk.Text,
		"constraints": []any{},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assertHeader(t, r, "x-api-key", "test-key")
		assertHeader(t, r, "anthropic-version", anthropicVer)
		assertHeader(t, r, "content-type", "application/json")
		body, _ := io.ReadAll(r.Body)
		var req anthropicRequest
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("server: decode request: %v", err)
		}
		if req.Model == "" || len(req.Messages) != 1 || len(req.Tools) != 1 {
			t.Errorf("server: malformed request: %+v", req)
		}
		// Current models reject a forced tool call, so the call is asked
		// for in the prompt and tool_choice stays "auto".
		if req.ToolChoice.Type != "auto" || !req.ToolChoice.DisableParallelToolUse {
			t.Errorf("server: expected tool_choice auto with at most one call, got %+v", req.ToolChoice)
		}
		if !strings.Contains(req.Messages[0].Content, "calling the "+toolName+" tool") {
			t.Errorf("server: prompt does not ask for the %s tool", toolName)
		}
		if bytes.Contains(body, []byte(`"type":"tool"`)) {
			t.Errorf("server: request still forces a tool: %s", body)
		}

		respond(w, http.StatusOK, anthropicResponse{
			Content: []anthropicContentBlock{
				{Type: "tool_use", Name: toolName, Input: mustMarshal(wantLift)},
			},
		})
	}))
	defer srv.Close()

	c := &AnthropicClient{APIKey: "test-key", BaseURL: srv.URL}
	out, err := c.Lift(context.Background(), chunk, nil, dsl.JSONSchema())
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("parse output: %v; out=%s", err, out)
	}
	if got["hash"] != "h1" {
		t.Errorf("got hash %v, want h1", got["hash"])
	}
}

func TestAnthropicClientMissingAPIKey(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	c := &AnthropicClient{}
	_, err := c.Lift(context.Background(), parse.Chunk{Hash: "h1"}, nil, dsl.JSONSchema())
	if !errors.Is(err, ErrMissingAPIKey) {
		t.Errorf("expected ErrMissingAPIKey, got %v", err)
	}
}

func TestAnthropicClientPicksUpEnvVar(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "from-env")
	gotKey := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("x-api-key")
		respond(w, http.StatusOK, anthropicResponse{
			Content: []anthropicContentBlock{
				{Type: "tool_use", Name: toolName, Input: mustMarshal(map[string]any{"hash": "h1"})},
			},
		})
	}))
	defer srv.Close()
	c := &AnthropicClient{BaseURL: srv.URL}
	if _, err := c.Lift(context.Background(), parse.Chunk{Hash: "h1"}, nil, dsl.JSONSchema()); err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if gotKey != "from-env" {
		t.Errorf("expected env var key, got %q", gotKey)
	}
}

func TestAnthropicClient5xxRetryThenSucceeds(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			respond(w, http.StatusInternalServerError, map[string]any{"error": "transient"})
			return
		}
		respond(w, http.StatusOK, anthropicResponse{
			Content: []anthropicContentBlock{
				{Type: "tool_use", Name: toolName, Input: mustMarshal(map[string]any{"hash": "h1"})},
			},
		})
	}))
	defer srv.Close()
	c := &AnthropicClient{APIKey: "k", BaseURL: srv.URL}
	out, err := c.Lift(context.Background(), parse.Chunk{Hash: "h1"}, nil, dsl.JSONSchema())
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if calls != 2 {
		t.Errorf("expected 2 calls (one retry), got %d", calls)
	}
	if !strings.Contains(out, `"h1"`) {
		t.Errorf("unexpected output: %s", out)
	}
}

func TestAnthropicClient4xxTerminal(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		respond(w, http.StatusBadRequest, map[string]any{"error": "bad model"})
	}))
	defer srv.Close()
	c := &AnthropicClient{APIKey: "k", BaseURL: srv.URL}
	_, err := c.Lift(context.Background(), parse.Chunk{Hash: "h1"}, nil, dsl.JSONSchema())
	if err == nil {
		t.Fatalf("expected error from 400 response, got nil")
	}
	if !strings.Contains(err.Error(), "400") {
		t.Errorf("expected error to mention 400 status, got %q", err)
	}
	if calls != 1 {
		t.Errorf("expected no retry on 4xx, got %d calls", calls)
	}
}

func TestAnthropicClientMalformedResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		respond(w, http.StatusOK, anthropicResponse{
			Content: []anthropicContentBlock{
				{Type: "text", Text: "I refuse to use the tool."},
			},
		})
	}))
	defer srv.Close()
	c := &AnthropicClient{APIKey: "k", BaseURL: srv.URL}
	_, err := c.Lift(context.Background(), parse.Chunk{Hash: "h1"}, nil, dsl.JSONSchema())
	if err == nil {
		t.Fatalf("expected error when no tool_use block, got nil")
	}
	if !strings.Contains(err.Error(), "no tool_use block") {
		t.Errorf("expected no-tool_use error, got %q", err)
	}
}

// TestAnthropicClientImplementsLLMClient is a compile-time check that
// AnthropicClient satisfies the LLMClient interface. If the signatures
// drift, this file fails to compile.
func TestAnthropicClientImplementsLLMClient(t *testing.T) {
	var _ LLMClient = (*AnthropicClient)(nil)
}

// TestAnthropicClientNormalize exercises the canonical-vocabulary
// build path. The server returns a tool_use block named
// submit_vocabulary; the client should extract the input JSON.
func TestAnthropicClientNormalize(t *testing.T) {
	wantVocab := map[string]any{
		"aliases": []any{
			map[string]any{"phrase": "in production", "variable": "environment", "value": "production"},
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req anthropicRequest
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("server: decode: %v", err)
		}
		if req.ToolChoice.Type != "auto" || len(req.Tools) != 1 || req.Tools[0].Name != vocabToolName {
			t.Errorf("expected the vocab tool offered with tool_choice auto, got %+v %+v", req.ToolChoice, req.Tools)
		}
		if !strings.Contains(req.Messages[0].Content, "calling the "+vocabToolName+" tool") {
			t.Errorf("prompt does not ask for the %s tool", vocabToolName)
		}
		respond(w, http.StatusOK, anthropicResponse{
			Content: []anthropicContentBlock{
				{Type: "tool_use", Name: vocabToolName, Input: mustMarshal(wantVocab)},
			},
		})
	}))
	defer srv.Close()

	c := &AnthropicClient{APIKey: "k", BaseURL: srv.URL}
	schema := `{"type":"object"}`
	out, err := c.Normalize(context.Background(), []string{"in production"}, schema)
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	if !strings.Contains(out, `"environment"`) || !strings.Contains(out, `"production"`) {
		t.Errorf("unexpected vocab JSON: %s", out)
	}
}

func assertHeader(t *testing.T, r *http.Request, name, want string) {
	t.Helper()
	if got := r.Header.Get(name); got != want {
		t.Errorf("header %s = %q, want %q", name, got, want)
	}
}

func respond(w http.ResponseWriter, status int, body any) {
	w.Header().Set("content-type", "application/json")
	w.WriteHeader(status)
	bs, _ := json.Marshal(body)
	_, _ = w.Write(bs)
}

func mustMarshal(v any) json.RawMessage {
	bs, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return bs
}
