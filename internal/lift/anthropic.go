package lift

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// AnthropicClient implements LLMClient against Anthropic's messages API.
// The client uses the API's tool-use feature for structured output: a
// single tool named submit_paragraph_lift is declared whose input_schema
// is the dsl JSON schema, the model is asked to call it, and the tool's
// input is parsed back as the lifted paragraph JSON.
//
// The client is intentionally dependency-free — net/http and encoding/json
// only. No SDK; no streaming. If those become useful later, swap the
// implementation behind LLMClient and keep callers unchanged.
type AnthropicClient struct {
	// APIKey is the Anthropic API key. If empty at Lift time, the
	// ANTHROPIC_API_KEY environment variable is consulted; if that is
	// also empty, Lift returns ErrMissingAPIKey.
	APIKey string
	// Model is the model identifier. Defaults to DefaultModel.
	Model string
	// BaseURL is the API root. Defaults to "https://api.anthropic.com".
	// Tests inject httptest.NewServer URLs here.
	BaseURL string
	// HTTPClient overrides the default 60s-timeout client.
	HTTPClient *http.Client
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
	// measured. Because the clause lives in the shared BuildPrompt, the toggle
	// applies identically across both interface modes. Driven by a CLI flag.
	MandateOutcome bool
}

// LiftIdentity satisfies LiftIdentifier so the lift cache keys on this
// client's full identity. It folds in every field that can change a lift's
// output: the model slug, the endpoint (BaseURL), and the two prompt
// options (few-shot, mandate-outcome). AnthropicClient
// has no interface toggle (it always asks for a tool call) and no
// temperature field, so neither appears. The API key is excluded — it is a credential, not an
// output-affecting parameter, and must never reach an on-disk filename.
func (c *AnthropicClient) LiftIdentity() string {
	model := c.Model
	if model == "" {
		model = DefaultModel
	}
	baseURL := c.BaseURL
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	return fmt.Sprintf("anthropic\x00model=%s\x00base=%s\x00fewshot=%t\x00mandateoutcome=%t",
		model, baseURL, !c.NoFewShot, c.MandateOutcome)
}

// ErrMissingAPIKey is returned when no API key is configured. Callers use
// errors.Is to surface a usage-shaped error to the user.
var ErrMissingAPIKey = errors.New("lift: ANTHROPIC_API_KEY not set")

// DefaultModel is the model identifier used when AnthropicClient.Model is
// empty. Sonnet is the default: fast enough for paragraph-by-paragraph
// lift, capable enough for structured output, and the cost floor an
// operator hits scales linearly with paragraph count.
const DefaultModel = "claude-sonnet-5-5"

const (
	defaultBaseURL  = "https://api.anthropic.com"
	defaultTimeout  = 60 * time.Second
	retryBackoff    = 250 * time.Millisecond
	anthropicVer    = "2023-06-01"
	maxResponseSize = 1 << 20 // 1 MiB cap on response body to bound damage from a runaway server
	toolName        = "submit_paragraph_lift"
	toolDescription = "Submit the structured constraint set extracted from the spec paragraph. Each constraint must use the paragraph hash as the id prefix."
	vocabToolName   = "submit_vocabulary"
	vocabToolDesc   = "Submit the canonical antecedent vocabulary mapping each free-form phrase to a (variable, value) pair shared across the spec."
	censusToolName  = "submit_census"
	censusToolDesc  = "Submit the document-level signature census: the distinct actors, repeated acts (with distinguishing tokens), and numeric quantities that appear across at least two paragraphs, each with a canonical surface and its aliases."
)

// Lift POSTs the chunk to Anthropic, forces a tool_use response against
// the dsl schema, and returns the JSON input the model supplied to the
// tool.
func (c *AnthropicClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	key := c.APIKey
	if key == "" {
		key = os.Getenv("ANTHROPIC_API_KEY")
	}
	if key == "" {
		return "", ErrMissingAPIKey
	}

	model := c.Model
	if model == "" {
		model = DefaultModel
	}
	baseURL := c.BaseURL
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	httpc := c.HTTPClient
	if httpc == nil {
		httpc = &http.Client{Timeout: defaultTimeout}
	}

	// Parse the schema string into a generic map so it embeds as a real
	// JSON object inside the tool definition (not as an escaped string).
	var schemaObj map[string]any
	if err := json.Unmarshal([]byte(schema), &schemaObj); err != nil {
		return "", fmt.Errorf("lift anthropic: schema is not valid JSON: %w", err)
	}

	body := anthropicRequest{
		Model:     model,
		MaxTokens: anthropicMaxTokens,
		Messages: []anthropicMessage{
			{Role: "user", Content: askForTool(BuildPrompt(chunk, vocab, !c.NoFewShot, c.MandateOutcome), toolName)},
		},
		Tools: []anthropicTool{
			{
				Name:        toolName,
				Description: toolDescription,
				InputSchema: schemaObj,
			},
		},
		ToolChoice: toolChoiceAuto,
	}

	return c.do(ctx, baseURL, key, httpc, body, toolName)
}

// LiftWithCensus is Lift with the document-level signature census folded into
// the prompt via BuildPromptCensus — the census-aware lift path the
// agreement gate's censusLifter seam routes to when a non-empty census is
// offered. It is otherwise byte-identical to Lift (same tool call, same
// do call); the ONLY difference is the prompt assembler, so a census reaches
// the assembled request through the same surface as the vocab does.
func (c *AnthropicClient) LiftWithCensus(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, census canon.Census, schema string) (string, error) {
	key := c.APIKey
	if key == "" {
		key = os.Getenv("ANTHROPIC_API_KEY")
	}
	if key == "" {
		return "", ErrMissingAPIKey
	}

	model := c.Model
	if model == "" {
		model = DefaultModel
	}
	baseURL := c.BaseURL
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	httpc := c.HTTPClient
	if httpc == nil {
		httpc = &http.Client{Timeout: defaultTimeout}
	}

	var schemaObj map[string]any
	if err := json.Unmarshal([]byte(schema), &schemaObj); err != nil {
		return "", fmt.Errorf("lift anthropic: schema is not valid JSON: %w", err)
	}

	body := anthropicRequest{
		Model:     model,
		MaxTokens: anthropicMaxTokens,
		Messages: []anthropicMessage{
			{Role: "user", Content: askForTool(BuildPromptCensus(chunk, vocab, census, !c.NoFewShot, c.MandateOutcome), toolName)},
		},
		Tools: []anthropicTool{
			{
				Name:        toolName,
				Description: toolDescription,
				InputSchema: schemaObj,
			},
		},
		ToolChoice: toolChoiceAuto,
	}

	return c.do(ctx, baseURL, key, httpc, body, toolName)
}

// BuildCensus satisfies canon.CensusBuilder: it runs the pass-1 document-level
// census build (one call per file) by forcing a tool_use response against the
// census schema, the same way Normalize forces the vocab tool. The returned
// JSON is the model's raw pass-1 census; canon.BuildCensus applies the
// build-time evidence gate.
func (c *AnthropicClient) BuildCensus(ctx context.Context, paragraphs []string, schema string) (string, error) {
	key := c.APIKey
	if key == "" {
		key = os.Getenv("ANTHROPIC_API_KEY")
	}
	if key == "" {
		return "", ErrMissingAPIKey
	}

	model := c.Model
	if model == "" {
		model = DefaultModel
	}
	baseURL := c.BaseURL
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	httpc := c.HTTPClient
	if httpc == nil {
		httpc = &http.Client{Timeout: defaultTimeout}
	}

	var schemaObj map[string]any
	if err := json.Unmarshal([]byte(schema), &schemaObj); err != nil {
		return "", fmt.Errorf("build census anthropic: schema is not valid JSON: %w", err)
	}

	body := anthropicRequest{
		Model:     model,
		MaxTokens: anthropicMaxTokens,
		Messages: []anthropicMessage{
			{Role: "user", Content: askForTool(canon.BuildCensusPrompt(paragraphs), censusToolName)},
		},
		Tools: []anthropicTool{
			{
				Name:        censusToolName,
				Description: censusToolDesc,
				InputSchema: schemaObj,
			},
		},
		ToolChoice: toolChoiceAuto,
	}

	return c.do(ctx, baseURL, key, httpc, body, censusToolName)
}

// Normalize calls the messages API with the canonical-vocabulary tool
// offered. Used by the canon package to build the cross-paragraph
// vocabulary that downstream lift prompts consume.
func (c *AnthropicClient) Normalize(ctx context.Context, phrases []string, schema string) (string, error) {
	key := c.APIKey
	if key == "" {
		key = os.Getenv("ANTHROPIC_API_KEY")
	}
	if key == "" {
		return "", ErrMissingAPIKey
	}

	model := c.Model
	if model == "" {
		model = DefaultModel
	}
	baseURL := c.BaseURL
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	httpc := c.HTTPClient
	if httpc == nil {
		httpc = &http.Client{Timeout: defaultTimeout}
	}

	var schemaObj map[string]any
	if err := json.Unmarshal([]byte(schema), &schemaObj); err != nil {
		return "", fmt.Errorf("normalize anthropic: schema is not valid JSON: %w", err)
	}

	body := anthropicRequest{
		Model:     model,
		MaxTokens: anthropicMaxTokens,
		Messages: []anthropicMessage{
			{Role: "user", Content: askForTool(BuildVocabPrompt(phrases), vocabToolName)},
		},
		Tools: []anthropicTool{
			{
				Name:        vocabToolName,
				Description: vocabToolDesc,
				InputSchema: schemaObj,
			},
		},
		ToolChoice: toolChoiceAuto,
	}

	return c.do(ctx, baseURL, key, httpc, body, vocabToolName)
}

// Paraphrase rewrites requirement prose into natural-language prose while
// preserving its normative meaning, via the messages API with the paraphrase
// tool offered. It is the paraphrase capability the interrogate
// independence check consumes, for the anthropic backend. Reuses the shared paraphrasePromptPrefix / paraphrase tool
// constants (defined in fireworks.go, same package), so the prompt and schema
// are identical across backends. The gold is NEVER passed in; meaning
// preservation is enforced downstream by re-lift -> ConstraintsAgree.
func (c *AnthropicClient) Paraphrase(ctx context.Context, prose string) (string, error) {
	key := c.APIKey
	if key == "" {
		key = os.Getenv("ANTHROPIC_API_KEY")
	}
	if key == "" {
		return "", ErrMissingAPIKey
	}

	model := c.Model
	if model == "" {
		model = DefaultModel
	}
	baseURL := c.BaseURL
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	httpc := c.HTTPClient
	if httpc == nil {
		httpc = &http.Client{Timeout: defaultTimeout}
	}

	var schemaObj map[string]any
	if err := json.Unmarshal([]byte(paraphraseSchema), &schemaObj); err != nil {
		return "", fmt.Errorf("paraphrase anthropic: schema is not valid JSON: %w", err)
	}

	body := anthropicRequest{
		Model:     model,
		MaxTokens: anthropicMaxTokens,
		Messages: []anthropicMessage{
			{Role: "user", Content: askForTool(paraphrasePromptPrefix+prose, paraphraseToolName)},
		},
		Tools: []anthropicTool{
			{
				Name:        paraphraseToolName,
				Description: paraphraseToolDesc,
				InputSchema: schemaObj,
			},
		},
		ToolChoice: toolChoiceAuto,
	}

	raw, err := c.do(ctx, baseURL, key, httpc, body, paraphraseToolName)
	if err != nil {
		return "", err
	}
	var outObj struct {
		Paraphrase string `json:"paraphrase"`
	}
	if err := json.Unmarshal([]byte(raw), &outObj); err != nil {
		return "", fmt.Errorf("paraphrase anthropic: decode structured output: %w; raw=%s", err, truncate(raw, 256))
	}
	if outObj.Paraphrase == "" {
		return "", fmt.Errorf("paraphrase anthropic: empty paraphrase in structured output; raw=%s", truncate(raw, 256))
	}
	return outObj.Paraphrase, nil
}

// do executes the messages-API request with one 5xx retry and parses
// the tool_use block whose name matches toolNameWanted. Shared between
// Lift and Normalize.
func (c *AnthropicClient) do(ctx context.Context, baseURL, key string, httpc *http.Client, body anthropicRequest, toolNameWanted string) (string, error) {
	reqBytes, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("anthropic: marshal request: %w", err)
	}
	url := baseURL + "/v1/messages"

	// One retry on 5xx with a fixed backoff. Anything more sophisticated
	// (jittered exponential, idempotency keys) is overkill for the current
	// shape; revisit if production traffic shows transient failures.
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
			return "", fmt.Errorf("anthropic: build request: %w", err)
		}
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", anthropicVer)
		req.Header.Set("content-type", "application/json")

		resp, err := httpc.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("anthropic: http: %w", err)
			continue
		}
		out, classification, err := handleResponseFor(resp, toolNameWanted)
		if err == nil {
			return out, nil
		}
		switch classification {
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

// BuildVocabPrompt assembles the LLM instruction for the vocabulary
// build step. The model is asked to produce a (variable, value) pair
// for each phrase, choosing terse snake_case names and grouping
// synonymous phrases under the same variable.
//
// Exported, symmetric with BuildPrompt.
func BuildVocabPrompt(phrases []string) string {
	var b bytes.Buffer
	b.WriteString(`You are normalising antecedent phrases from a specification into a
canonical vocabulary. For each phrase below, produce a (variable, value)
pair such that synonymous phrases collapse onto the same variable.

Use terse snake_case variable names. Examples:
- "in production mode" / "if the deployment is in production" → variable=environment, value=production
- "when the cache is full" → variable=cache_state, value=full

Phrases:
`)
	for _, p := range phrases {
		fmt.Fprintf(&b, "- %q\n", p)
	}
	return b.String()
}

type responseClass int

const (
	classOK responseClass = iota
	classRetry
	classTerminal
)

// handleResponseFor reads and classifies the HTTP response, extracting
// the tool_use block whose name matches toolNameWanted. Two callers
// (Lift and Normalize) parameterise the same retry/parse loop.
func handleResponseFor(resp *http.Response, toolNameWanted string) (string, responseClass, error) {
	defer resp.Body.Close()
	bodyBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if readErr != nil {
		return "", classTerminal, fmt.Errorf("anthropic: read response: %w", readErr)
	}
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return parseToolUseResponseFor(bodyBytes, toolNameWanted)
	case resp.StatusCode >= 500:
		return "", classRetry, fmt.Errorf("anthropic: server error %d: %s", resp.StatusCode, string(bodyBytes))
	default:
		return "", classTerminal, newBackendRefused("anthropic", resp.StatusCode, bodyBytes)
	}
}

func parseToolUseResponseFor(body []byte, toolNameWanted string) (string, responseClass, error) {
	var resp anthropicResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", classTerminal, fmt.Errorf("anthropic: decode response: %w; body=%s", err, truncate(string(body), 512))
	}
	for _, block := range resp.Content {
		if block.Type == "tool_use" && block.Name == toolNameWanted {
			out, err := json.Marshal(block.Input)
			if err != nil {
				return "", classTerminal, fmt.Errorf("anthropic: marshal tool input: %w", err)
			}
			return string(out), classOK, nil
		}
	}
	return "", classTerminal, fmt.Errorf("anthropic: no tool_use block named %q in response; body=%s", toolNameWanted, truncate(string(body), 512))
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "...[truncated]"
}

// Request and response shapes covering the subset of the messages API
// Nomos actually uses. Anthropic's API has more fields; we deliberately
// omit them so the request stays small and unambiguous.

type anthropicRequest struct {
	Model      string              `json:"model"`
	MaxTokens  int                 `json:"max_tokens"`
	Messages   []anthropicMessage  `json:"messages"`
	Tools      []anthropicTool     `json:"tools"`
	ToolChoice anthropicToolChoice `json:"tool_choice"`
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type anthropicTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"input_schema"`
}

type anthropicToolChoice struct {
	Type                   string `json:"type"`
	DisableParallelToolUse bool   `json:"disable_parallel_tool_use,omitempty"`
}

// toolChoiceAuto lets the model decide whether to call the tool, and allows
// at most one call. Current models reject a request that forces a tool call
// (tool_choice "tool" or "any" is an HTTP 400), so each request asks for the
// call in its prompt instead (askForTool) and a reply without one is a
// failed request.
var toolChoiceAuto = anthropicToolChoice{Type: "auto", DisableParallelToolUse: true}

// anthropicMaxTokens bounds one reply. Models that think before answering
// count that thinking against the bound, so it is well above the size of the
// largest tool input.
const anthropicMaxTokens = 16000

// askForTool appends the instruction to answer by calling the named tool.
func askForTool(prompt, tool string) string {
	return prompt + "\n\nAnswer by calling the " + tool + " tool exactly once. Do not answer in plain text.\n"
}

type anthropicResponse struct {
	Content []anthropicContentBlock `json:"content"`
}

type anthropicContentBlock struct {
	Type  string          `json:"type"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`
	Text  string          `json:"text,omitempty"`
}
