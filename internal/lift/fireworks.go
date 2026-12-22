package lift

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// FireworksClient implements LLMClient + canon.Normalizer against
// Fireworks.AI's OpenAI-compatible /chat/completions endpoint. Same
// tool-use pattern as AnthropicClient: a tool is declared with the
// dsl (or canon) JSON schema as its input_schema, tool_choice forces
// the model to call it, and the resulting function-call arguments
// are returned as a JSON string.
//
// The shape is intentionally similar to AnthropicClient — both
// retry/error/body-limit policies match — so swapping backends is a
// pure configuration change. Any other provider or local server that
// speaks the OpenAI-compatible chat-completions API is reached by setting
// BaseURL (the --base-url CLI flag).
type FireworksClient struct {
	// APIKey is the Fireworks API key. If empty at call time, falls
	// back to FIREWORKS_API_KEY env var; if both are empty, returns
	// ErrFireworksMissingAPIKey.
	APIKey string
	// Model is the Fireworks model slug (e.g. accounts/fireworks/models/
	// llama-v3p1-8b-instruct). Defaults to DefaultFireworksModel.
	Model string
	// BaseURL is the OpenAI-compatible API root, without a trailing slash;
	// /chat/completions is appended to it. Defaults to
	// defaultFireworksBaseURL. Driven by a CLI flag.
	BaseURL string
	// HTTPClient overrides the default 60s-timeout client.
	HTTPClient *http.Client
	// Temperature is the sampling temperature for the lift call. Zero
	// (the default) is greedy/deterministic, which makes repeated samples
	// identical — so the agreement gate and confidence grading only do
	// real work when this is > 0. The canon Normalize call stays greedy.
	Temperature float64
	// ForceToolCall selects the legacy forced tool-call structured-output
	// path instead of the default response_format (json_schema, strict).
	// The two are mutually exclusive on Fireworks. The zero value (false)
	// keeps the default response_format path; set true for
	// models that perform better on the tool-call interface. Driven by a CLI flag.
	ForceToolCall bool
	// NoFewShot, when true, omits the worked few-shot example from the lift
	// prompt. The zero value (false) keeps few-shot ON — the current
	// default — so this field preserves package-zero behaviour. Used to
	// A/B whether the examples help a given model. Driven by a CLI flag.
	NoFewShot bool
	// MandateOutcome, when true, appends the single-valued-outcome clause (see
	// mandateOutcomeClause) to the lift prompt — teaching the model to peel a
	// named single-valued categorical outcome (an alert/status/error/result
	// code) into a `mandate` object instead of baking the value into the action
	// surface, so two obligations mandating DIFFERENT codes for the SAME outcome
	// collide. The zero value (false) keeps it OFF, byte-identical to the
	// production prompt; it is a capability-dependent prompt option, opt-in until
	// measured on the model in use. Because the clause lives in the shared BuildPrompt, the
	// toggle applies identically across both interface modes. Driven by a CLI flag.
	MandateOutcome bool
}

// LiftIdentity satisfies LiftIdentifier so the lift cache keys on this
// client's full identity, not just the paragraph hash. It folds in every
// field that can change a lift's output: the model slug, the endpoint
// (BaseURL — a different deployment of the same slug can differ), the
// structured-output interface (ForceToolCall), the two prompt options
// (few-shot, mandate-outcome), and the sampling
// temperature. The API key is
// deliberately excluded: it is a credential, not an output-affecting
// parameter, and must never leak into an on-disk filename.
func (c *FireworksClient) LiftIdentity() string {
	model := c.Model
	if model == "" {
		model = DefaultFireworksModel
	}
	baseURL := c.BaseURL
	if baseURL == "" {
		baseURL = defaultFireworksBaseURL
	}
	return fmt.Sprintf("fireworks\x00model=%s\x00base=%s\x00tool=%t\x00fewshot=%t\x00mandateoutcome=%t\x00temp=%s",
		model, baseURL, c.ForceToolCall, !c.NoFewShot, c.MandateOutcome,
		strconv.FormatFloat(c.Temperature, 'g', -1, 64))
}

// ErrFireworksMissingAPIKey is returned when no API key is
// configured. Callers (notably tests and cmd/nomos) use errors.Is to
// surface a usage-shaped error.
var ErrFireworksMissingAPIKey = errors.New("lift: FIREWORKS_API_KEY not set")

// DefaultFireworksModel is the model slug used when
// FireworksClient.Model is empty: a serverless reasoning model that handles
// structured output reliably. Fireworks's catalog and each account's access to
// it change over time, so if this slug is not available to you, pass one that
// is via the `--model` CLI flag or the struct field.
const DefaultFireworksModel = "accounts/fireworks/models/kimi-k3"

const (
	defaultFireworksBaseURL = "https://api.fireworks.ai/inference/v1"
)

// Complete POSTs an arbitrary prompt to Fireworks's chat-completions endpoint
// with structured output forced against the supplied JSON schema, returning the
// raw structured-output JSON string (tool-call arguments or response_format
// content). It reuses this client's full config/retry/structured-output/parse
// machinery — the same model, BaseURL, ForceToolCall mode, temperature, and
// 5xx-retry policy as Lift — so a caller building a different
// prompt + schema (paraphrase, interrogation) gets the
// identical backend behaviour without re-deriving the HTTP surface. name and
// description label the structured-output tool/schema; schema is its JSON-Schema
// text. This is the exported seam for callers that need the backend but a
// non-default prompt/schema; Lift, LiftWithCensus, etc. remain the per-paragraph
// fast paths.
func (c *FireworksClient) Complete(ctx context.Context, prompt, name, description, schema string) (string, error) {
	key, model, baseURL, httpc, err := c.resolveConfig()
	if err != nil {
		return "", err
	}
	var schemaObj map[string]any
	if err := json.Unmarshal([]byte(schema), &schemaObj); err != nil {
		return "", fmt.Errorf("complete fireworks: schema is not valid JSON: %w", err)
	}
	body := openaiRequest{
		Model:       model,
		Messages:    []openaiMessage{{Role: "user", Content: prompt}},
		Temperature: c.Temperature,
		MaxTokens:   4096,
	}
	c.applyStructuredOutput(&body, name, description, schemaObj)
	return c.do(ctx, baseURL, key, httpc, body, name)
}

// paraphraseSchema is the structured-output schema for Paraphrase: a single
// object carrying the rewritten prose under "paraphrase". Strict-mode promotion
// (strictSchema) requires every property be listed in `required` and
// additionalProperties:false, both already satisfied here, so the response_format
// path token-constrains the model to exactly this one-string object.
const paraphraseSchema = `{"type":"object","additionalProperties":false,"required":["paraphrase"],"properties":{"paraphrase":{"type":"string"}}}`

const (
	paraphraseToolName = "submit_paraphrase"
	paraphraseToolDesc = "Submit the natural-language paraphrase of the requirement prose, preserving its exact normative meaning."
)

// paraphrasePromptPrefix instructs the model to rewrite a requirement in
// natural, varied RFC/spec prose WITHOUT changing its normative meaning. The
// gold constraints are never shown to the model — only the prose — so the
// rewrite cannot "teach to the answer"; the downstream re-lift→ConstraintsAgree
// filter is what proves meaning was preserved (a paraphrase that drifts is
// dropped, never silently shipped).
const paraphrasePromptPrefix = `Rewrite the requirement below in natural, varied RFC/specification prose by changing ONLY the sentence structure, clause order, and connecting words. You MUST keep these tokens VERBATIM, with NO synonym substitution:
- the ACTOR noun phrase exactly as written (e.g. "the auth service" stays "the auth service" — never "the authentication service");
- the ACTION verb phrase exactly as written (e.g. "record an audit entry" stays "record an audit entry" — never "log an audit entry");
- the MODAL verb exactly as written (e.g. "shall" stays "shall" — never "should"/"must"; "must not" stays "must not");
- every CONDITION variable/value and any timing, exactly as written.
Do NOT add, drop, weaken, strengthen, or restate any requirement; do NOT introduce new requirements. Vary the prose's shape, not its words. Return only the rewritten prose.

Requirement:
`

// Paraphrase rewrites prose into natural-language requirement text via the
// chat-completions endpoint, reusing Complete's structured-output/retry/parse
// machinery against a {"paraphrase": string} schema. It is the paraphrase
// capability the interrogate independence check consumes: the gold
// constraints are NEVER passed in, so the model cannot be cued by the target;
// meaning preservation is enforced downstream by re-lift→ConstraintsAgree, not
// trusted here. Returns the extracted paraphrase string (the structured-output
// object's "paraphrase" field), or an error if the call or the JSON parse fails.
func (c *FireworksClient) Paraphrase(ctx context.Context, prose string) (string, error) {
	raw, err := c.Complete(ctx, paraphrasePromptPrefix+prose, paraphraseToolName, paraphraseToolDesc, paraphraseSchema)
	if err != nil {
		return "", err
	}
	var out struct {
		Paraphrase string `json:"paraphrase"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return "", fmt.Errorf("paraphrase fireworks: decode structured output: %w; raw=%s", err, truncate(raw, 256))
	}
	if out.Paraphrase == "" {
		return "", fmt.Errorf("paraphrase fireworks: empty paraphrase in structured output; raw=%s", truncate(raw, 256))
	}
	return out.Paraphrase, nil
}

// Lift POSTs the chunk to Fireworks's chat-completions endpoint with a
// tool-use call forced against the dsl schema; returns the JSON
// arguments from the resulting tool call.
func (c *FireworksClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	key, model, baseURL, httpc, err := c.resolveConfig()
	if err != nil {
		return "", err
	}
	var schemaObj map[string]any
	if err := json.Unmarshal([]byte(schema), &schemaObj); err != nil {
		return "", fmt.Errorf("lift fireworks: schema is not valid JSON: %w", err)
	}
	body := openaiRequest{
		Model:       model,
		Messages:    []openaiMessage{{Role: "user", Content: BuildPrompt(chunk, vocab, !c.NoFewShot, c.MandateOutcome)}},
		Temperature: c.Temperature,
		MaxTokens:   4096,
	}
	c.applyStructuredOutput(&body, toolName, toolDescription, schemaObj)
	return c.do(ctx, baseURL, key, httpc, body, toolName)
}

// LiftWithCensus is Lift with the document-level signature census folded into
// the prompt via BuildPromptCensus — the census-aware lift path the
// agreement gate's censusLifter seam routes to when a non-empty census is
// offered. It is otherwise byte-identical to Lift (same structured-output
// config, same do call); the ONLY difference is the prompt assembler, so a
// census-conditioned pass-2 reaches BOTH interface modes (ForceToolCall and
// response_format) identically — the model-agnostic guarantee BuildPromptCensus
// gives lives here too. An empty census never reaches this method (the seam
// falls back to Lift), but BuildPromptCensus would render byte-identically to
// BuildPrompt anyway.
func (c *FireworksClient) LiftWithCensus(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, census canon.Census, schema string) (string, error) {
	key, model, baseURL, httpc, err := c.resolveConfig()
	if err != nil {
		return "", err
	}
	var schemaObj map[string]any
	if err := json.Unmarshal([]byte(schema), &schemaObj); err != nil {
		return "", fmt.Errorf("lift fireworks: schema is not valid JSON: %w", err)
	}
	body := openaiRequest{
		Model:       model,
		Messages:    []openaiMessage{{Role: "user", Content: BuildPromptCensus(chunk, vocab, census, !c.NoFewShot, c.MandateOutcome)}},
		Temperature: c.Temperature,
		MaxTokens:   4096,
	}
	c.applyStructuredOutput(&body, toolName, toolDescription, schemaObj)
	return c.do(ctx, baseURL, key, httpc, body, toolName)
}

// BuildCensus satisfies canon.CensusBuilder: it runs the pass-1 document-level
// census build (one call per file) by POSTing every paragraph text under the
// census prompt and schema, forcing structured output the same way Normalize
// does for the vocab build. The census it returns is the model's raw pass-1
// JSON; canon.BuildCensus applies the build-time evidence gate.
func (c *FireworksClient) BuildCensus(ctx context.Context, paragraphs []string, schema string) (string, error) {
	key, model, baseURL, httpc, err := c.resolveConfig()
	if err != nil {
		return "", err
	}
	var schemaObj map[string]any
	if err := json.Unmarshal([]byte(schema), &schemaObj); err != nil {
		return "", fmt.Errorf("build census fireworks: schema is not valid JSON: %w", err)
	}
	body := openaiRequest{
		Model:       model,
		Messages:    []openaiMessage{{Role: "user", Content: canon.BuildCensusPrompt(paragraphs)}},
		Temperature: 0,
		MaxTokens:   4096,
	}
	c.applyStructuredOutput(&body, censusToolName, censusToolDesc, schemaObj)
	return c.do(ctx, baseURL, key, httpc, body, censusToolName)
}

// LiftRepair re-calls the model ONCE to fix a sample that failed to parse
// even after type-coercion (unmarshalLiftedParagraph). It reuses the same
// request machinery as Lift — forced tool-call, strict json_schema
// response_format — but appends a repair section to the base prompt that
// shows the model its prior raw output and the specific validation/parse
// error, instructing it to emit corrected JSON. There is no internal loop:
// exactly one call, one attempt. The agreement gate is responsible for the
// "only one repair per sample" bound.
func (c *FireworksClient) LiftRepair(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string, priorOutput string, validationErr string) (string, error) {
	key, model, baseURL, httpc, err := c.resolveConfig()
	if err != nil {
		return "", err
	}
	var schemaObj map[string]any
	if err := json.Unmarshal([]byte(schema), &schemaObj); err != nil {
		return "", fmt.Errorf("lift repair fireworks: schema is not valid JSON: %w", err)
	}
	prompt := BuildPrompt(chunk, vocab, !c.NoFewShot, c.MandateOutcome) + buildRepairSuffix(priorOutput, validationErr)
	body := openaiRequest{
		Model:       model,
		Messages:    []openaiMessage{{Role: "user", Content: prompt}},
		Temperature: c.Temperature,
		MaxTokens:   4096,
	}
	c.applyStructuredOutput(&body, toolName, toolDescription, schemaObj)
	return c.do(ctx, baseURL, key, httpc, body, toolName)
}

// buildRepairSuffix appends the repair instruction to the base lift prompt:
// it shows the model its prior (rejected) output and the exact parse/
// validation error, and asks for a single corrected JSON object. Kept terse
// — the base prompt already carries the schema and the paragraph.
func buildRepairSuffix(priorOutput, validationErr string) string {
	return fmt.Sprintf(`
Your previous attempt produced output that FAILED to parse against the schema.

Previous output:
%s

Parse/validation error:
%s

Return a corrected JSON object that fixes the named field and matches the
schema exactly. Emit ONLY the JSON — no prose, no explanation.
`, priorOutput, validationErr)
}

// Normalize calls Fireworks with the canon vocabulary tool forced.
// Mirrors AnthropicClient.Normalize.
func (c *FireworksClient) Normalize(ctx context.Context, phrases []string, schema string) (string, error) {
	key, model, baseURL, httpc, err := c.resolveConfig()
	if err != nil {
		return "", err
	}
	var schemaObj map[string]any
	if err := json.Unmarshal([]byte(schema), &schemaObj); err != nil {
		return "", fmt.Errorf("normalize fireworks: schema is not valid JSON: %w", err)
	}
	body := openaiRequest{
		Model:       model,
		Messages:    []openaiMessage{{Role: "user", Content: BuildVocabPrompt(phrases)}},
		Temperature: 0,
		MaxTokens:   4096,
	}
	c.applyStructuredOutput(&body, vocabToolName, vocabToolDesc, schemaObj)
	return c.do(ctx, baseURL, key, httpc, body, vocabToolName)
}

// applyStructuredOutput configures body for structured output of the named
// tool/schema. By default it uses response_format (json_schema, strict) — the
// model-agnostic path that token-constrains any honouring endpoint. When the
// client's ForceToolCall field is set it selects the legacy forced tool-call
// path instead (the format some models are more fluent in); the two are
// mutually exclusive on Fireworks, so this is an either/or. A toggle for
// A/B-ing interface fidelity on a given model, default (false) unchanged.
func (c *FireworksClient) applyStructuredOutput(body *openaiRequest, name, description string, schemaObj map[string]any) {
	if c.ForceToolCall {
		body.Tools = []openaiTool{{
			Type:     "function",
			Function: openaiFunction{Name: name, Description: description, Parameters: schemaObj},
		}}
		body.ToolChoice = &openaiToolChoice{
			Type:     "function",
			Function: openaiToolChoiceFn{Name: name},
		}
		return
	}
	body.ResponseFormat = &openaiResponseFormat{
		Type:       "json_schema",
		JSONSchema: openaiJSONSchema{Name: name, Schema: strictSchema(schemaObj), Strict: true},
	}
}

// resolveConfig fills in defaults from env vars and constants. Returns
// ErrFireworksMissingAPIKey before any HTTP work when no key is
// available.
func (c *FireworksClient) resolveConfig() (key, model, baseURL string, httpc *http.Client, err error) {
	key = c.APIKey
	if key == "" {
		key = os.Getenv("FIREWORKS_API_KEY")
	}
	if key == "" {
		return "", "", "", nil, ErrFireworksMissingAPIKey
	}
	model = c.Model
	if model == "" {
		model = DefaultFireworksModel
	}
	baseURL = c.BaseURL
	if baseURL == "" {
		baseURL = defaultFireworksBaseURL
	}
	httpc = c.HTTPClient
	if httpc == nil {
		httpc = &http.Client{Timeout: defaultTimeout}
	}
	return key, model, baseURL, httpc, nil
}

// endpointName is how an error names the endpoint that answered: "fireworks"
// for Fireworks itself, and the host for any other OpenAI-compatible endpoint,
// so a refusal is attributed to the provider that issued it.
func endpointName(baseURL string) string {
	if baseURL == defaultFireworksBaseURL {
		return "fireworks"
	}
	if u, err := url.Parse(baseURL); err == nil && u.Host != "" {
		return u.Host
	}
	return baseURL
}

// do drives the HTTP request with the same 5xx-retry / 4xx-terminal /
// 1MiB-body-cap policy as AnthropicClient.do, extracting the
// tool-call arguments named toolNameWanted from the OpenAI response.
func (c *FireworksClient) do(ctx context.Context, baseURL, key string, httpc *http.Client, body openaiRequest, toolNameWanted string) (string, error) {
	reqBytes, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("fireworks: marshal request: %w", err)
	}
	url := baseURL + "/chat/completions"

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(retryBackoff):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(reqBytes))
		if err != nil {
			return "", fmt.Errorf("fireworks: build request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")

		resp, err := httpc.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("fireworks: http: %w", err)
			continue
		}
		out, class, err := handleFireworksResponse(resp, toolNameWanted, endpointName(baseURL))
		if err == nil {
			return out, nil
		}
		switch class {
		case classRetry:
			lastErr = err
			continue
		case classTerminal:
			return "", err
		default:
			return "", err
		}
	}
	return "", lastErr
}

func handleFireworksResponse(resp *http.Response, toolNameWanted string, endpoint string) (string, responseClass, error) {
	defer resp.Body.Close()
	bodyBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if readErr != nil {
		return "", classTerminal, fmt.Errorf("fireworks: read response: %w", readErr)
	}
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return parseOpenAIToolCall(bodyBytes, toolNameWanted)
	case resp.StatusCode >= 500:
		return "", classRetry, fmt.Errorf("%s: server error %d: %s", endpoint, resp.StatusCode, string(bodyBytes))
	default:
		return "", classTerminal, newBackendRefused(endpoint, resp.StatusCode, bodyBytes)
	}
}

func parseOpenAIToolCall(body []byte, toolNameWanted string) (string, responseClass, error) {
	var resp openaiResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", classTerminal, fmt.Errorf("fireworks: decode response: %w; body=%s", err, truncate(string(body), 512))
	}
	// First-choice: structured tool_calls schema (the contract the
	// OpenAI/Fireworks API documents).
	for _, choice := range resp.Choices {
		for _, tc := range choice.Message.ToolCalls {
			if tc.Type != "function" {
				continue
			}
			if tc.Function.Name != toolNameWanted {
				continue
			}
			// Arguments is a JSON-encoded string; return it
			// verbatim. Callers parse it into the relevant struct.
			return tc.Function.Arguments, classOK, nil
		}
	}
	// Fallback: some open-source models on Fireworks emit tool calls
	// inside message.content instead of populating tool_calls. Observed
	// empirically with qwen3-8b and kimi-k2p6 (`<tool_call>…`) and with
	// Llama-3.x (`<|python_tag|>…`). The wrapper shape is well-defined;
	// we accept only a known leading marker followed by the call object,
	// not arbitrary JSON-in-content, to avoid slurping model-reasoning
	// prose that happens to contain JSON.
	for _, choice := range resp.Choices {
		if choice.Message.Content == "" {
			continue
		}
		if args, ok := extractContentToolCall(choice.Message.Content, toolNameWanted); ok {
			return args, classOK, nil
		}
	}
	// Fallback: response_format (json_schema) mode returns the result directly
	// as message.content — no tool_call wrapper, no marker. Models vary in how
	// they present it: some emit the bare object, some wrap it in a ```json
	// fence, and some (prompt-driven models that do NOT enforce response_format,
	// e.g. some custom deployments) emit just the bare constraints array without the
	// paragraph wrapper. Accept all three. We decode only the first JSON value
	// so trailing tokens are ignored; prose that isn't JSON falls through to the
	// error below.
	for _, choice := range resp.Choices {
		content := stripCodeFence(strings.TrimSpace(choice.Message.Content))
		if content == "" {
			continue
		}
		switch content[0] {
		case '{':
			var obj json.RawMessage
			if err := json.NewDecoder(strings.NewReader(content)).Decode(&obj); err == nil {
				return string(obj), classOK, nil
			}
		case '[':
			// A bare array is the constraints list emitted without the
			// paragraph wrapper; wrap it so it unmarshals as a Paragraph
			// (provenance is normalised from the chunk by the caller).
			var arr json.RawMessage
			if err := json.NewDecoder(strings.NewReader(content)).Decode(&arr); err == nil {
				return `{"constraints":` + string(arr) + `}`, classOK, nil
			}
		}
	}
	return "", classTerminal, fmt.Errorf("fireworks: no tool_call named %q (structured or content-embedded), and no fenced or bare-array json content, in response; body=%s", toolNameWanted, truncate(string(body), 512))
}

// stripCodeFence removes a leading ```lang fence and its trailing ``` from
// content that some models wrap their JSON in (e.g. "```json\n{...}\n```").
// Returns the inner text trimmed; if no opening fence is present, returns the
// input unchanged.
func stripCodeFence(s string) string {
	if !strings.HasPrefix(s, "```") {
		return s
	}
	// Drop the opening fence line (``` or ```json etc.).
	if nl := strings.IndexByte(s, '\n'); nl >= 0 {
		s = s[nl+1:]
	} else {
		s = strings.TrimPrefix(s, "```")
	}
	// Drop a trailing closing fence if present.
	if i := strings.LastIndex(s, "```"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// contentToolCallMarkers are the leading markers open-source models put
// before an inline tool-call JSON object in message.content instead of
// populating structured tool_calls. `<tool_call>` is qwen3-8b / kimi-k2p6;
// `<|python_tag|>` is Llama-3.x. Each is followed by a JSON object of the
// form {"name":…, "arguments"|"parameters": {…}}. Markers are matched in
// order; the first that yields a name-matching call wins.
var contentToolCallMarkers = []string{"<tool_call>", "<|python_tag|>"}

// extractContentToolCall handles inline tool-call objects some open-source
// models emit in message.content behind a known marker (see
// contentToolCallMarkers). Returns the arguments JSON string verbatim when
// the content carries a tool_call whose name matches toolNameWanted;
// (_, false) otherwise.
//
// The call object is read with a streaming JSON decoder, so any trailing
// tokens after it — a closing `</tool_call>` tag, a `<|eom_id|>` marker, or
// nothing at all (qwen3-8b in the wild truncates its close tag) — are
// ignored. Both `arguments` (qwen/OpenAI) and `parameters` (Llama) name the
// args payload; we accept either.
func extractContentToolCall(content, toolNameWanted string) (string, bool) {
	for _, marker := range contentToolCallMarkers {
		i := strings.Index(content, marker)
		if i < 0 {
			continue
		}
		rest := strings.TrimSpace(content[i+len(marker):])
		var call struct {
			Name       string          `json:"name"`
			Arguments  json.RawMessage `json:"arguments"`
			Parameters json.RawMessage `json:"parameters"`
		}
		// Decode only the first JSON value; trailing markers/prose are
		// left unread and ignored.
		if err := json.NewDecoder(strings.NewReader(rest)).Decode(&call); err != nil {
			continue
		}
		if call.Name != toolNameWanted {
			continue
		}
		args := call.Arguments
		if len(args) == 0 {
			args = call.Parameters
		}
		if len(args) == 0 {
			continue
		}
		return string(args), true
	}
	return "", false
}

// OpenAI-compatible request/response shapes. Only the fields Nomos
// actually uses; we don't model the full OpenAI surface here.

type openaiRequest struct {
	Model       string          `json:"model"`
	Messages    []openaiMessage `json:"messages"`
	Temperature float64         `json:"temperature"`
	MaxTokens   int             `json:"max_tokens"`
	// Tools / ToolChoice (forced function call) and ResponseFormat are
	// MUTUALLY EXCLUSIVE on Fireworks — sending both yields a 400 ("cannot
	// specify response format and function call at the same time"). We use
	// ResponseFormat as the structured-output mechanism (it token-constrains
	// types, which a forced tool-call does not), so these stay nil/omitted.
	// The fields remain on the request model for callers that prefer the
	// tool-call path; the openaiToolCall response parsing is independent.
	Tools      []openaiTool      `json:"tools,omitempty"`
	ToolChoice *openaiToolChoice `json:"tool_choice,omitempty"`
	// ResponseFormat token-constrains generation to the JSON schema so any
	// OpenAI-compatible endpoint emits schema-valid DSL. The model returns the
	// schema object directly as message.content (parsed by the bare-content
	// fallback in parseOpenAIToolCall).
	ResponseFormat *openaiResponseFormat `json:"response_format,omitempty"`
}

// openaiResponseFormat is the OpenAI/Fireworks `response_format` field for
// structured-output (json_schema) generation. When present, the endpoint
// grammar-constrains decoding to JSONSchema.Schema.
type openaiResponseFormat struct {
	Type       string           `json:"type"`
	JSONSchema openaiJSONSchema `json:"json_schema"`
}

type openaiJSONSchema struct {
	Name string `json:"name"`
	// Schema is the parsed JSON-schema object (the same map we already
	// unmarshal for the tool's Parameters).
	Schema map[string]any `json:"schema"`
	// Strict=true gives guaranteed type enforcement: Fireworks/OpenAI
	// strict json_schema token-constrains decoding so every present value
	// matches its declared type. Strict requires every property be listed
	// in `required` and additionalProperties:false everywhere. The nomos
	// DSL schema (internal/dsl/schema.go) and canon vocab schema have
	// OPTIONAL fields (e.g. source_file, lift_notes, agreement, actor,
	// action, when, timing, excludes); callers therefore pass the schema
	// through strictSchema (strict_schema.go), which promotes every
	// property into `required` and widens the originally-optional ones to
	// also accept "null" — satisfying strict mode while still letting those
	// fields be absent-as-null.
	Strict bool `json:"strict"`
}

type openaiMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type openaiTool struct {
	Type     string         `json:"type"`
	Function openaiFunction `json:"function"`
}

type openaiFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters"`
}

type openaiToolChoice struct {
	Type     string             `json:"type"`
	Function openaiToolChoiceFn `json:"function"`
}

type openaiToolChoiceFn struct {
	Name string `json:"name"`
}

type openaiResponse struct {
	Choices []openaiChoice `json:"choices"`
}

type openaiChoice struct {
	Message openaiRespMessage `json:"message"`
}

type openaiRespMessage struct {
	ToolCalls []openaiToolCall `json:"tool_calls"`
	Content   string           `json:"content,omitempty"`
}

type openaiToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function openaiToolCallFn `json:"function"`
}

type openaiToolCallFn struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}
