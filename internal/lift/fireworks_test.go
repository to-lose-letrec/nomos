package lift

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

func TestFireworksClientLiftHappyPath(t *testing.T) {
	chunk := parse.Chunk{
		SourceFile: "spec.md",
		Hash:       "h1",
		StartLine:  1, EndLine: 1,
		Text: "The system shall respond.",
	}
	wantArgs := `{"hash":"h1","start_line":1,"end_line":1,"text":"The system shall respond.","constraints":[]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("Authorization = %q, want %q", got, "Bearer test-key")
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q", got)
		}
		body, _ := io.ReadAll(r.Body)
		var req openaiRequest
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if req.Temperature != 0 {
			t.Errorf("temperature = %v, want 0", req.Temperature)
		}
		// No forced tool-call: response_format (json_schema) is the
		// structured-output mechanism, and the two are mutually exclusive on
		// Fireworks. The request must NOT carry tool_choice.
		if req.ToolChoice != nil {
			t.Errorf("tool_choice must be nil when response_format is used, got %+v", req.ToolChoice)
		}
		respondJSON(w, http.StatusOK, openaiResponse{
			Choices: []openaiChoice{{
				Message: openaiRespMessage{
					ToolCalls: []openaiToolCall{{
						ID: "call_1", Type: "function",
						Function: openaiToolCallFn{Name: toolName, Arguments: wantArgs},
					}},
				},
			}},
		})
	}))
	defer srv.Close()

	c := &FireworksClient{APIKey: "test-key", BaseURL: srv.URL}
	out, err := c.Lift(context.Background(), chunk, nil, dsl.JSONSchema())
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if out != wantArgs {
		t.Errorf("Lift returned %q, want %q", out, wantArgs)
	}
}

func TestFireworksClientLiftSendsResponseFormat(t *testing.T) {
	chunk := parse.Chunk{Hash: "h1", StartLine: 1, EndLine: 1, Text: "x"}
	wantArgs := `{"hash":"h1","start_line":1,"end_line":1,"text":"x","constraints":[]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req openaiRequest
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if req.ResponseFormat == nil {
			t.Fatalf("request missing response_format")
		}
		if req.ResponseFormat.Type != "json_schema" {
			t.Errorf("response_format.type = %q, want json_schema", req.ResponseFormat.Type)
		}
		if req.ResponseFormat.JSONSchema.Name != toolName {
			t.Errorf("response_format.json_schema.name = %q, want %q", req.ResponseFormat.JSONSchema.Name, toolName)
		}
		// The schema object must be the parsed lift schema, not empty.
		if req.ResponseFormat.JSONSchema.Schema == nil {
			t.Errorf("response_format.json_schema.schema is nil")
		}
		if _, ok := req.ResponseFormat.JSONSchema.Schema["properties"]; !ok {
			t.Errorf("response_format schema missing properties: %v", req.ResponseFormat.JSONSchema.Schema)
		}
		// Strict mode is now enforced; the schema is adapted via strictSchema
		// so optional fields are nullable rather than rejected.
		if !req.ResponseFormat.JSONSchema.Strict {
			t.Errorf("response_format.json_schema.strict = false, want true (strictSchema-adapted)")
		}
		respondJSON(w, http.StatusOK, openaiResponse{
			Choices: []openaiChoice{{
				Message: openaiRespMessage{
					ToolCalls: []openaiToolCall{{
						Type:     "function",
						Function: openaiToolCallFn{Name: toolName, Arguments: wantArgs},
					}},
				},
			}},
		})
	}))
	defer srv.Close()

	c := &FireworksClient{APIKey: "test-key", BaseURL: srv.URL}
	if _, err := c.Lift(context.Background(), chunk, nil, dsl.JSONSchema()); err != nil {
		t.Fatalf("Lift: %v", err)
	}
}

func TestFireworksClientLiftForceToolCall(t *testing.T) {
	chunk := parse.Chunk{Hash: "h1", StartLine: 1, EndLine: 1, Text: "x"}
	wantArgs := `{"hash":"h1","start_line":1,"end_line":1,"text":"x","constraints":[]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req openaiRequest
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		// ForceToolCall selects the forced tool-call path: the request must
		// carry Tools + ToolChoice and must NOT carry response_format (they
		// are mutually exclusive on Fireworks).
		if req.ResponseFormat != nil {
			t.Errorf("response_format must be nil when ForceToolCall is set, got %+v", req.ResponseFormat)
		}
		if len(req.Tools) != 1 {
			t.Fatalf("expected exactly one tool, got %d", len(req.Tools))
		}
		if req.Tools[0].Function.Name != toolName {
			t.Errorf("tool name = %q, want %q", req.Tools[0].Function.Name, toolName)
		}
		if req.ToolChoice == nil {
			t.Fatalf("request missing tool_choice")
		}
		if req.ToolChoice.Function.Name != toolName {
			t.Errorf("tool_choice name = %q, want %q", req.ToolChoice.Function.Name, toolName)
		}
		respondJSON(w, http.StatusOK, openaiResponse{
			Choices: []openaiChoice{{
				Message: openaiRespMessage{
					ToolCalls: []openaiToolCall{{
						Type:     "function",
						Function: openaiToolCallFn{Name: toolName, Arguments: wantArgs},
					}},
				},
			}},
		})
	}))
	defer srv.Close()

	c := &FireworksClient{APIKey: "test-key", BaseURL: srv.URL, ForceToolCall: true}
	if _, err := c.Lift(context.Background(), chunk, nil, dsl.JSONSchema()); err != nil {
		t.Fatalf("Lift: %v", err)
	}
}

// TestFireworksClientMandateOutcomeInBothInterfaceModes is the single-valued-
// outcome option's model-agnostic guarantee made executable: a FireworksClient
// with MandateOutcome=true under BOTH ForceToolCall=true (tool-call interface)
// and ForceToolCall=false (response_format interface) produces a request whose
// user-message content carries the mandate-outcome clause. The clause lives in
// the shared BuildPrompt, which fills Messages content regardless of which
// structured-output mechanism applyStructuredOutput selects, so both interfaces
// receive identical text. No network call: httptest captures the body.
func TestFireworksClientMandateOutcomeInBothInterfaceModes(t *testing.T) {
	mandateMarkers := []string{
		"Single-valued outcomes",
		`"mandate" object`,
		"Do NOT bake the value into the action surface",
	}
	chunk := parse.Chunk{SourceFile: "spec.md", Hash: "h1", StartLine: 1, EndLine: 1, Text: "The endpoint shall abort the handshake."}
	wantArgs := `{"hash":"h1","start_line":1,"end_line":1,"text":"x","constraints":[]}`

	for _, forceTool := range []bool{true, false} {
		name := "response_format"
		if forceTool {
			name = "tool-call"
		}
		t.Run(name, func(t *testing.T) {
			var gotContent string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				var req openaiRequest
				if err := json.Unmarshal(body, &req); err != nil {
					t.Fatalf("decode request: %v", err)
				}
				if len(req.Messages) != 1 {
					t.Fatalf("expected exactly one message, got %d", len(req.Messages))
				}
				gotContent = req.Messages[0].Content
				respondJSON(w, http.StatusOK, openaiResponse{
					Choices: []openaiChoice{{
						Message: openaiRespMessage{
							ToolCalls: []openaiToolCall{{
								Type:     "function",
								Function: openaiToolCallFn{Name: toolName, Arguments: wantArgs},
							}},
						},
					}},
				})
			}))
			defer srv.Close()

			c := &FireworksClient{APIKey: "k", BaseURL: srv.URL, ForceToolCall: forceTool, MandateOutcome: true}
			if _, err := c.Lift(context.Background(), chunk, nil, dsl.JSONSchema()); err != nil {
				t.Fatalf("Lift: %v", err)
			}
			for _, marker := range mandateMarkers {
				if !strings.Contains(gotContent, marker) {
					t.Errorf("ForceToolCall=%v: request prompt missing mandate-outcome clause %q; content:\n%s", forceTool, marker, gotContent)
				}
			}
		})
	}
}

// TestFireworksClientNoMandateOutcomeOmitsClause proves the default
// (MandateOutcome=false, the package-zero value) omits the clause from the
// assembled request — the production path, byte-identical to the base prompt.
func TestFireworksClientNoMandateOutcomeOmitsClause(t *testing.T) {
	chunk := parse.Chunk{SourceFile: "spec.md", Hash: "h1", StartLine: 1, EndLine: 1, Text: "x"}
	wantArgs := `{"hash":"h1","start_line":1,"end_line":1,"text":"x","constraints":[]}`
	var gotContent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req openaiRequest
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		gotContent = req.Messages[0].Content
		respondJSON(w, http.StatusOK, openaiResponse{
			Choices: []openaiChoice{{
				Message: openaiRespMessage{
					ToolCalls: []openaiToolCall{{
						Type:     "function",
						Function: openaiToolCallFn{Name: toolName, Arguments: wantArgs},
					}},
				},
			}},
		})
	}))
	defer srv.Close()

	// MandateOutcome unset (false) — the package-zero default.
	c := &FireworksClient{APIKey: "k", BaseURL: srv.URL}
	if _, err := c.Lift(context.Background(), chunk, nil, dsl.JSONSchema()); err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if strings.Contains(gotContent, "Single-valued outcomes") {
		t.Errorf("MandateOutcome=false must omit the mandate-outcome clause; content:\n%s", gotContent)
	}
}

// TestClientLiftIdentityDistinguishesMandateOutcome pins the cache-correctness
// invariant: the mandate-outcome toggle is an output-affecting prompt option, so
// it MUST be folded into LiftIdentity. If it were omitted, a cached lift produced
// with the clause OFF would be served for a run with it ON (and vice versa),
// silently contaminating the cache across the toggle. Asserted for BOTH API
// clients, and pinned to leave the toggle-OFF identity byte-identical to the previous one
// (the field's zero value must not perturb the existing key).
func TestClientLiftIdentityDistinguishesMandateOutcome(t *testing.T) {
	fwOff := (&FireworksClient{Model: "m"}).LiftIdentity()
	fwOn := (&FireworksClient{Model: "m", MandateOutcome: true}).LiftIdentity()
	if fwOff == fwOn {
		t.Errorf("FireworksClient LiftIdentity must differ on MandateOutcome; both = %q", fwOff)
	}
	if !strings.Contains(fwOn, "mandateoutcome=true") || !strings.Contains(fwOff, "mandateoutcome=false") {
		t.Errorf("FireworksClient identity must carry the mandateoutcome field:\noff=%q\non=%q", fwOff, fwOn)
	}

	anOff := (&AnthropicClient{Model: "m"}).LiftIdentity()
	anOn := (&AnthropicClient{Model: "m", MandateOutcome: true}).LiftIdentity()
	if anOff == anOn {
		t.Errorf("AnthropicClient LiftIdentity must differ on MandateOutcome; both = %q", anOff)
	}
	if !strings.Contains(anOn, "mandateoutcome=true") || !strings.Contains(anOff, "mandateoutcome=false") {
		t.Errorf("AnthropicClient identity must carry the mandateoutcome field:\noff=%q\non=%q", anOff, anOn)
	}
}

func TestFireworksClientNormalizeSendsResponseFormat(t *testing.T) {
	wantArgs := `{"aliases":[]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req openaiRequest
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if req.ResponseFormat == nil {
			t.Fatalf("request missing response_format")
		}
		if req.ResponseFormat.Type != "json_schema" {
			t.Errorf("response_format.type = %q, want json_schema", req.ResponseFormat.Type)
		}
		if req.ResponseFormat.JSONSchema.Name != vocabToolName {
			t.Errorf("response_format.json_schema.name = %q, want %q", req.ResponseFormat.JSONSchema.Name, vocabToolName)
		}
		if req.ResponseFormat.JSONSchema.Schema == nil {
			t.Errorf("response_format.json_schema.schema is nil")
		}
		if !req.ResponseFormat.JSONSchema.Strict {
			t.Errorf("response_format.json_schema.strict = false, want true (strictSchema-adapted)")
		}
		respondJSON(w, http.StatusOK, openaiResponse{
			Choices: []openaiChoice{{
				Message: openaiRespMessage{
					ToolCalls: []openaiToolCall{{
						Type:     "function",
						Function: openaiToolCallFn{Name: vocabToolName, Arguments: wantArgs},
					}},
				},
			}},
		})
	}))
	defer srv.Close()

	c := &FireworksClient{APIKey: "k", BaseURL: srv.URL}
	if _, err := c.Normalize(context.Background(), []string{"in production"}, canon.NormalizerSchema); err != nil {
		t.Fatalf("Normalize: %v", err)
	}
}

func TestFireworksClientNormalizeHappyPath(t *testing.T) {
	wantArgs := `{"aliases":[{"phrase":"in production","variable":"environment","value":"production"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req openaiRequest
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("decode: %v", err)
		}
		if req.ToolChoice != nil {
			t.Errorf("tool_choice must be nil when response_format is used, got %+v", req.ToolChoice)
		}
		respondJSON(w, http.StatusOK, openaiResponse{
			Choices: []openaiChoice{{
				Message: openaiRespMessage{
					ToolCalls: []openaiToolCall{{
						Type:     "function",
						Function: openaiToolCallFn{Name: vocabToolName, Arguments: wantArgs},
					}},
				},
			}},
		})
	}))
	defer srv.Close()

	c := &FireworksClient{APIKey: "k", BaseURL: srv.URL}
	out, err := c.Normalize(context.Background(), []string{"in production"}, canon.NormalizerSchema)
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	if !strings.Contains(out, `"environment"`) {
		t.Errorf("Normalize output missing canonical variable: %s", out)
	}
}

func TestFireworksClientMissingAPIKey(t *testing.T) {
	t.Setenv("FIREWORKS_API_KEY", "")
	c := &FireworksClient{}
	_, err := c.Lift(context.Background(), parse.Chunk{Hash: "h"}, nil, dsl.JSONSchema())
	if !errors.Is(err, ErrFireworksMissingAPIKey) {
		t.Errorf("expected ErrFireworksMissingAPIKey, got %v", err)
	}
	_, err = c.Normalize(context.Background(), []string{"p"}, canon.NormalizerSchema)
	if !errors.Is(err, ErrFireworksMissingAPIKey) {
		t.Errorf("Normalize: expected ErrFireworksMissingAPIKey, got %v", err)
	}
}

func TestFireworksClient5xxRetryThenSucceeds(t *testing.T) {
	calls := 0
	wantArgs := `{"hash":"h1","start_line":1,"end_line":1,"text":"x","constraints":[]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			respondJSON(w, http.StatusBadGateway, map[string]any{"error": "transient"})
			return
		}
		respondJSON(w, http.StatusOK, openaiResponse{
			Choices: []openaiChoice{{
				Message: openaiRespMessage{
					ToolCalls: []openaiToolCall{{
						Type:     "function",
						Function: openaiToolCallFn{Name: toolName, Arguments: wantArgs},
					}},
				},
			}},
		})
	}))
	defer srv.Close()

	c := &FireworksClient{APIKey: "k", BaseURL: srv.URL}
	out, err := c.Lift(context.Background(), parse.Chunk{Hash: "h1"}, nil, dsl.JSONSchema())
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if calls != 2 {
		t.Errorf("expected 2 calls (one retry), got %d", calls)
	}
	if out != wantArgs {
		t.Errorf("output mismatch: %s", out)
	}
}

func TestFireworksClient4xxTerminal(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		respondJSON(w, http.StatusBadRequest, map[string]any{"error": "bad model"})
	}))
	defer srv.Close()

	c := &FireworksClient{APIKey: "k", BaseURL: srv.URL}
	_, err := c.Lift(context.Background(), parse.Chunk{Hash: "h1"}, nil, dsl.JSONSchema())
	if err == nil {
		t.Fatalf("expected error from 400, got nil")
	}
	if !strings.Contains(err.Error(), "400") {
		t.Errorf("error should mention 400 status, got %q", err)
	}
	if calls != 1 {
		t.Errorf("expected no retry on 4xx, got %d calls", calls)
	}
}

func TestFireworksClientNoToolCalls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		respondJSON(w, http.StatusOK, openaiResponse{
			Choices: []openaiChoice{{
				Message: openaiRespMessage{ToolCalls: nil},
			}},
		})
	}))
	defer srv.Close()

	c := &FireworksClient{APIKey: "k", BaseURL: srv.URL}
	_, err := c.Lift(context.Background(), parse.Chunk{Hash: "h1"}, nil, dsl.JSONSchema())
	if err == nil {
		t.Fatalf("expected error when no tool_calls, got nil")
	}
	if !strings.Contains(err.Error(), "no tool_call") {
		t.Errorf("expected no-tool_call message, got %q", err)
	}
}

// TestFireworksClientImplementsLLMClient is a compile-time check.
func TestFireworksClientImplementsLLMClient(t *testing.T) {
	var _ LLMClient = (*FireworksClient)(nil)
}

// TestFireworksClientImplementsNormalizer is a compile-time check.
func TestFireworksClientImplementsNormalizer(t *testing.T) {
	var _ canon.Normalizer = (*FireworksClient)(nil)
}

// TestClientsImplementCacheIdentity is a compile-time check pinning the
// twin cache-identity interfaces (lift.LiftIdentifier and its
// cycle-avoiding canon twin, NormalizerIdentifier). If LiftIdentity's
// signature drifts on either side, the runtime type assertions would
// silently route clients to the empty-identity cache bucket and
// resurrect the cross-model contamination — this makes that drift a
// compile failure instead.
func TestClientsImplementCacheIdentity(t *testing.T) {
	var _ LiftIdentifier = (*FireworksClient)(nil)
	var _ LiftIdentifier = (*AnthropicClient)(nil)
	var _ canon.NormalizerIdentifier = (*FireworksClient)(nil)
	var _ canon.NormalizerIdentifier = (*AnthropicClient)(nil)
}

// contentToolCallResponse builds a Fireworks response with the tool
// call emitted as text in message.content rather than via the
// structured tool_calls array. Models like qwen3-8b and kimi-k2p6
// have been observed to do this on Fireworks's OpenAI-compatible
// endpoint.
func contentToolCallResponse(content string) openaiResponse {
	return openaiResponse{
		Choices: []openaiChoice{{
			Message: openaiRespMessage{Content: content},
		}},
	}
}

func TestFireworksClientContentFallbackWithCloseTag(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		respondJSON(w, http.StatusOK, contentToolCallResponse(
			"<tool_call>"+`{"name":"submit_paragraph_lift","arguments":{"hash":"h1","start_line":1,"end_line":1,"text":"x","constraints":[]}}`+"</tool_call>",
		))
	}))
	defer srv.Close()
	c := &FireworksClient{APIKey: "k", BaseURL: srv.URL}
	out, err := c.Lift(context.Background(), parse.Chunk{Hash: "h1"}, nil, dsl.JSONSchema())
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if !strings.Contains(out, `"h1"`) {
		t.Errorf("unexpected output: %s", out)
	}
}

func TestFireworksClientContentFallbackWithoutCloseTag(t *testing.T) {
	// qwen3-8b in the wild: opening tag, JSON, no close tag.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		respondJSON(w, http.StatusOK, contentToolCallResponse(
			"<tool_call>\n"+`{"name":"submit_paragraph_lift","arguments":{"hash":"h1","start_line":1,"end_line":1,"text":"x","constraints":[]}}`,
		))
	}))
	defer srv.Close()
	c := &FireworksClient{APIKey: "k", BaseURL: srv.URL}
	out, err := c.Lift(context.Background(), parse.Chunk{Hash: "h1"}, nil, dsl.JSONSchema())
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if !strings.Contains(out, `"h1"`) {
		t.Errorf("unexpected output: %s", out)
	}
}

func TestFireworksClientContentFallbackWithPrecedingProse(t *testing.T) {
	// kimi-k2p6 in the wild: reasoning text before the tool call.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		respondJSON(w, http.StatusOK, contentToolCallResponse(
			"Let me think about this paragraph carefully.\n\nThe user wants extraction.\n\n<tool_call>"+`{"name":"submit_paragraph_lift","arguments":{"hash":"h1","start_line":1,"end_line":1,"text":"x","constraints":[]}}`+"</tool_call>",
		))
	}))
	defer srv.Close()
	c := &FireworksClient{APIKey: "k", BaseURL: srv.URL}
	out, err := c.Lift(context.Background(), parse.Chunk{Hash: "h1"}, nil, dsl.JSONSchema())
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if !strings.Contains(out, `"h1"`) {
		t.Errorf("unexpected output: %s", out)
	}
}

func TestFireworksClientContentFallbackLlamaPythonTag(t *testing.T) {
	// Llama-3.x in the wild: a `<|python_tag|>` marker, then a call object
	// using "parameters" (not "arguments"), no closing tag.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		respondJSON(w, http.StatusOK, contentToolCallResponse(
			"<|python_tag|>"+`{"name":"submit_paragraph_lift","parameters":{"hash":"h1","start_line":1,"end_line":1,"text":"x","constraints":[]}}`,
		))
	}))
	defer srv.Close()
	c := &FireworksClient{APIKey: "k", BaseURL: srv.URL}
	out, err := c.Lift(context.Background(), parse.Chunk{Hash: "h1"}, nil, dsl.JSONSchema())
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if !strings.Contains(out, `"h1"`) {
		t.Errorf("unexpected output: %s", out)
	}
}

func TestFireworksClientContentFallbackLlamaTrailingTokens(t *testing.T) {
	// Trailing end-of-message tokens after the call object must be ignored
	// by the streaming decoder.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		respondJSON(w, http.StatusOK, contentToolCallResponse(
			"<|python_tag|>"+`{"name":"submit_paragraph_lift","parameters":{"hash":"h1","start_line":1,"end_line":1,"text":"x","constraints":[]}}`+"<|eom_id|>",
		))
	}))
	defer srv.Close()
	c := &FireworksClient{APIKey: "k", BaseURL: srv.URL}
	out, err := c.Lift(context.Background(), parse.Chunk{Hash: "h1"}, nil, dsl.JSONSchema())
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if !strings.Contains(out, `"h1"`) {
		t.Errorf("unexpected output: %s", out)
	}
}

func TestFireworksClientContentFallbackLlamaWrongToolName(t *testing.T) {
	// `<|python_tag|>` marker but the wrong tool name — must not be slurped.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		respondJSON(w, http.StatusOK, contentToolCallResponse(
			"<|python_tag|>"+`{"name":"some_other_tool","parameters":{"x":1}}`,
		))
	}))
	defer srv.Close()
	c := &FireworksClient{APIKey: "k", BaseURL: srv.URL}
	_, err := c.Lift(context.Background(), parse.Chunk{Hash: "h1"}, nil, dsl.JSONSchema())
	if err == nil {
		t.Fatalf("expected error when llama content tool_call has wrong name")
	}
	if !strings.Contains(err.Error(), "structured or content-embedded") {
		t.Errorf("expected fallback-attempted error, got %q", err)
	}
}

func TestFireworksClientContentFallbackFencedObject(t *testing.T) {
	// response_format content wrapped in a ```json fence (the parser strips it).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		respondJSON(w, http.StatusOK, contentToolCallResponse(
			"```json\n"+`{"hash":"h1","start_line":1,"end_line":1,"text":"x","constraints":[]}`+"\n```",
		))
	}))
	defer srv.Close()
	c := &FireworksClient{APIKey: "k", BaseURL: srv.URL}
	out, err := c.Lift(context.Background(), parse.Chunk{Hash: "h1"}, nil, dsl.JSONSchema())
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if !strings.Contains(out, `"h1"`) {
		t.Errorf("unexpected output: %s", out)
	}
}

func TestFireworksClientContentFallbackBareConstraintsArray(t *testing.T) {
	// A prompt-driven model (a deployment that doesn't enforce response_format)
	// emits just the constraints array, fenced, with no paragraph wrapper. The
	// parser strips the fence and wraps the array as {"constraints":[...]}.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		respondJSON(w, http.StatusOK, contentToolCallResponse(
			"```json\n"+`[{"id":"h1:0","kind":"obligation","actor":"system","action":"log"}]`+"\n```",
		))
	}))
	defer srv.Close()
	c := &FireworksClient{APIKey: "k", BaseURL: srv.URL}
	out, err := c.Lift(context.Background(), parse.Chunk{Hash: "h1"}, nil, dsl.JSONSchema())
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if !strings.Contains(out, `"constraints":`) || !strings.Contains(out, `"obligation"`) {
		t.Errorf("bare constraints array should be wrapped as a constraints object: %s", out)
	}
}

func TestFireworksClientContentFallbackMalformedJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		respondJSON(w, http.StatusOK, contentToolCallResponse(
			"<tool_call>this is not valid json</tool_call>",
		))
	}))
	defer srv.Close()
	c := &FireworksClient{APIKey: "k", BaseURL: srv.URL}
	_, err := c.Lift(context.Background(), parse.Chunk{Hash: "h1"}, nil, dsl.JSONSchema())
	if err == nil {
		t.Fatalf("expected error on malformed tool_call body")
	}
	if !strings.Contains(err.Error(), "structured or content-embedded") {
		t.Errorf("expected fallback-attempted error message, got %q", err)
	}
}

func TestFireworksClientContentFallbackWrongToolName(t *testing.T) {
	// Content has a tool_call but with the wrong name — must NOT be
	// slurped. We only accept tool_calls whose name matches what we
	// asked for.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		respondJSON(w, http.StatusOK, contentToolCallResponse(
			"<tool_call>"+`{"name":"some_other_tool","arguments":{"x":1}}`+"</tool_call>",
		))
	}))
	defer srv.Close()
	c := &FireworksClient{APIKey: "k", BaseURL: srv.URL}
	_, err := c.Lift(context.Background(), parse.Chunk{Hash: "h1"}, nil, dsl.JSONSchema())
	if err == nil {
		t.Fatalf("expected error when content tool_call has wrong name")
	}
	if !strings.Contains(err.Error(), "structured or content-embedded") {
		t.Errorf("expected fallback-attempted error, got %q", err)
	}
}

func TestFireworksClientErrorMessageMentionsBothPaths(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		respondJSON(w, http.StatusOK, openaiResponse{
			Choices: []openaiChoice{{Message: openaiRespMessage{}}},
		})
	}))
	defer srv.Close()
	c := &FireworksClient{APIKey: "k", BaseURL: srv.URL}
	_, err := c.Lift(context.Background(), parse.Chunk{Hash: "h1"}, nil, dsl.JSONSchema())
	if err == nil {
		t.Fatalf("expected error with no tool_call anywhere")
	}
	if !strings.Contains(err.Error(), "structured or content-embedded") {
		t.Errorf("error message must mention both paths: %q", err)
	}
}

// TestFireworksClientLiveSmoke is opt-in: only runs when
// FIREWORKS_API_KEY is set in the environment. Costs a few tokens
// against the configured account but bounded by 30s.
//
// The model defaults to DefaultFireworksModel but can be overridden
// via FIREWORKS_TEST_MODEL — useful when the account doesn't have
// the documented default serverlessly provisioned and the smoke test
// wants to verify the integration against whatever IS available.
func TestFireworksClientLiveSmoke(t *testing.T) {
	if os.Getenv("FIREWORKS_API_KEY") == "" {
		t.Skip("FIREWORKS_API_KEY not set; skipping live smoke test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c := &FireworksClient{Model: os.Getenv("FIREWORKS_TEST_MODEL")}
	chunk := parse.Chunk{
		SourceFile: "spec.md",
		Hash:       "smoke",
		StartLine:  1, EndLine: 1,
		Text: "The system shall log every request.",
	}
	out, err := c.Lift(ctx, chunk, nil, dsl.JSONSchema())
	if err != nil {
		t.Fatalf("live Lift: %v", err)
	}
	if out == "" {
		t.Errorf("live Lift returned empty arguments")
	}
}

// asMap is a test helper that asserts v is a map[string]any.
func asMap(t *testing.T, v any, ctx string) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("%s: expected object node, got %T", ctx, v)
	}
	return m
}

// requiredEqualsProps asserts that node's `required` list contains exactly
// the keys of its `properties` map (order-insensitive).
func requiredEqualsProps(t *testing.T, node map[string]any, ctx string) {
	t.Helper()
	props := asMap(t, node["properties"], ctx+".properties")
	reqArr, ok := node["required"].([]any)
	if !ok {
		t.Fatalf("%s.required is not an array: %T", ctx, node["required"])
	}
	reqSet := map[string]struct{}{}
	for _, r := range reqArr {
		reqSet[r.(string)] = struct{}{}
	}
	if len(reqSet) != len(props) {
		t.Errorf("%s: required has %d entries, properties has %d", ctx, len(reqSet), len(props))
	}
	for k := range props {
		if _, ok := reqSet[k]; !ok {
			t.Errorf("%s: property %q missing from required", ctx, k)
		}
	}
}

// typeAllowsNull reports whether a schema node's "type" admits "null".
func typeAllowsNull(node map[string]any) bool {
	switch t := node["type"].(type) {
	case []any:
		for _, e := range t {
			if s, ok := e.(string); ok && s == "null" {
				return true
			}
		}
	}
	return false
}

func TestStrictSchemaPromotesRequiredAndNullsOptional(t *testing.T) {
	var base map[string]any
	if err := json.Unmarshal([]byte(dsl.JSONSchema()), &base); err != nil {
		t.Fatalf("parse base schema: %v", err)
	}
	got := strictSchema(base)

	// (a) Every object node's required == all its property keys.
	requiredEqualsProps(t, got, "root")

	props := asMap(t, got["properties"], "root.properties")
	constraints := asMap(t, props["constraints"], "constraints")
	item := asMap(t, constraints["items"], "constraints.items")
	requiredEqualsProps(t, item, "constraints.items")

	itemProps := asMap(t, item["properties"], "constraints.items.properties")
	when := asMap(t, itemProps["when"], "when")
	requiredEqualsProps(t, when, "when")
	timing := asMap(t, itemProps["timing"], "timing")
	requiredEqualsProps(t, timing, "timing")

	// Nested `agreement` object too.
	agreement := asMap(t, props["agreement"], "agreement")
	requiredEqualsProps(t, agreement, "agreement")

	// (b) Originally-optional fields are nullable; originally-required ones
	// are not widened to null.
	sourceFile := asMap(t, props["source_file"], "source_file")
	if !typeAllowsNull(sourceFile) {
		t.Errorf("source_file (originally optional) should allow null, got type %v", sourceFile["type"])
	}
	hash := asMap(t, props["hash"], "hash")
	if typeAllowsNull(hash) {
		t.Errorf("hash (originally required) must not be widened to null, got type %v", hash["type"])
	}

	// Within a constraint: actor optional -> nullable; kind required -> not.
	actor := asMap(t, itemProps["actor"], "actor")
	if !typeAllowsNull(actor) {
		t.Errorf("actor (originally optional) should allow null, got type %v", actor["type"])
	}
	kind := asMap(t, itemProps["kind"], "kind")
	if typeAllowsNull(kind) {
		t.Errorf("kind (originally required) must not be widened to null, got type %v", kind["type"])
	}
	// kind's enum must survive the copy.
	if _, ok := kind["enum"]; !ok {
		t.Errorf("kind enum dropped by strictSchema: %v", kind)
	}

	// additionalProperties:false must be preserved.
	if ap, ok := got["additionalProperties"].(bool); !ok || ap {
		t.Errorf("root additionalProperties = %v, want false", got["additionalProperties"])
	}

	// The input map must not be mutated: its required stays the original set.
	rootReq, _ := base["required"].([]any)
	if len(rootReq) != 5 {
		t.Errorf("strictSchema mutated input required: got %v", rootReq)
	}
}

func respondJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	bs, _ := json.Marshal(body)
	_, _ = w.Write(bs)
}
