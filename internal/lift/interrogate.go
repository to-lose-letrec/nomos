package lift

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interrogate"
)

// This file makes *AnthropicClient satisfy interrogate.Interrogator (the gauntlet's
// model capability): CrossExamine proposes a conflict from two paragraphs' prose, and
// Disposition re-reads one requirement's stance under a scenario (used over a paraphrase
// for the independence cross-check). Both force a tool so the output is structured.
// Paraphrase already lives in anthropic.go. The lift package depends on interrogate only
// for these small request/response types (no cycle: interrogate imports neither lift nor
// any package that imports lift).
//
// SOUNDNESS NOTE: these are GENERATIVE only. Nothing they return is trusted — the
// gauntlet (interrogate.Probe) materializes the proposal and lets z3 decide, and surfaces
// only as an author-adjudicated question. A wrong proposal costs a declined question, never
// a false defect.

const crossExamineSchema = `{
  "type": "object",
  "properties": {
    "conflict": {"type": "boolean", "description": "true iff a concrete reachable scenario forces the same actor to handle the same action in opposite ways"},
    "actor": {"type": "string"},
    "side_a": {"type": "object", "properties": {
      "disposition": {"type": "string", "enum": ["required", "forbidden", "permitted", "unconstrained"]},
      "action": {"type": "string", "description": "the action as side A states it (verb may be the antonym of side B's)"},
      "condition_variable": {"type": "string", "description": "the single condition variable under which side A applies; omit if unconditional"},
      "condition_value": {"type": "string"}
    }, "required": ["disposition", "action"]},
    "side_b": {"type": "object", "properties": {
      "disposition": {"type": "string", "enum": ["required", "forbidden", "permitted", "unconstrained"]},
      "action": {"type": "string"},
      "condition_variable": {"type": "string"},
      "condition_value": {"type": "string"}
    }, "required": ["disposition", "action"]}
  },
  "required": ["conflict", "actor", "side_a", "side_b"]
}`

const dispositionSchema = `{
  "type": "object",
  "properties": {
    "disposition": {"type": "string", "enum": ["required", "forbidden", "permitted", "unconstrained"]}
  },
  "required": ["disposition"]
}`

const crossExaminePrompt = `You are auditing a technical specification for INTERNAL CONTRADICTIONS. Two requirement statements (A and B) from the same spec follow.

Decide whether there is a CONCRETE, REACHABLE scenario — a specific assignment of the conditions they mention — under which A and B require the SAME actor to handle the SAME action in OPPOSITE ways (one requires or permits it, the other forbids it or requires its negation). Be rigorous: same actor, same action, a scenario BOTH apply to, dispositions genuinely contradictory (not merely different topics or different actions). For each side give its disposition of the action, the action as that side states it (the verb may be the antonym of the other side's), and the SINGLE condition (variable + value) under which that side applies — omit the condition if that side is unconditional.

A: %s

B: %s`

const dispositionPrompt = `Read the single requirement below. Under the condition %s, does it REQUIRE, FORBID, or leave UNCONSTRAINED the actor %q performing the action %q? Answer with exactly one disposition (required / forbidden / permitted / unconstrained).

Requirement: %s`

const (
	crossExamineToolName = "report_conflict"
	dispositionToolName  = "report_disposition"
	crossExamineToolDesc = "Return the structured conflict proposal for the two requirements."
	dispositionToolDesc  = "Return the requirement's disposition toward the action under the scenario."
)

type crossExamineOut struct {
	Conflict bool   `json:"conflict"`
	Actor    string `json:"actor"`
	SideA    struct {
		Disposition       string `json:"disposition"`
		Action            string `json:"action"`
		ConditionVariable string `json:"condition_variable"`
		ConditionValue    string `json:"condition_value"`
	} `json:"side_a"`
	SideB struct {
		Disposition       string `json:"disposition"`
		Action            string `json:"action"`
		ConditionVariable string `json:"condition_variable"`
		ConditionValue    string `json:"condition_value"`
	} `json:"side_b"`
}

// CrossExamine asks the model whether the two paragraphs contradict and, if so, for the
// structured proposal. Errors propagate to the caller (Probe counts them as unprobed —
// fail-closed). See interrogate.Interrogator.
func (c *AnthropicClient) CrossExamine(ctx context.Context, proseA, proseB string) (interrogate.Proposal, error) {
	raw, err := c.toolCall(ctx, crossExamineToolName, crossExamineSchema,
		fmt.Sprintf(crossExaminePrompt, proseA, proseB))
	if err != nil {
		return interrogate.Proposal{}, err
	}
	return decodeProposal(raw)
}

// Disposition re-reads one requirement's stance on (actor, action) under a scenario.
// Used over a PARAPHRASE for the independence cross-check.
func (c *AnthropicClient) Disposition(ctx context.Context, prose, actor, action string, when *dsl.Condition) (interrogate.Disposition, error) {
	raw, err := c.toolCall(ctx, dispositionToolName, dispositionSchema,
		fmt.Sprintf(dispositionPrompt, dispositionScenario(when), actor, action, prose))
	if err != nil {
		return "", err
	}
	return decodeDisposition(raw)
}

// decodeProposal maps the cross-examine structured output (the same crossExamineOut
// schema every provider returns) to an interrogate.Proposal. Shared by AnthropicClient
// and FireworksClient — only the underlying structured-call primitive differs (Anthropic's
// forced tool vs Fireworks's Complete); the decode is provider-independent.
func decodeProposal(raw string) (interrogate.Proposal, error) {
	var out crossExamineOut
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return interrogate.Proposal{}, fmt.Errorf("cross-examine: decode: %w; raw=%s", err, truncate(raw, 256))
	}
	return interrogate.Proposal{
		Conflict: out.Conflict,
		Actor:    out.Actor,
		A:        proposalSide(out.SideA.Disposition, out.SideA.Action, out.SideA.ConditionVariable, out.SideA.ConditionValue),
		B:        proposalSide(out.SideB.Disposition, out.SideB.Action, out.SideB.ConditionVariable, out.SideB.ConditionValue),
	}, nil
}

// decodeDisposition maps the disposition structured output to an interrogate.Disposition.
// Shared across providers (see decodeProposal).
func decodeDisposition(raw string) (interrogate.Disposition, error) {
	var out struct {
		Disposition string `json:"disposition"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return "", fmt.Errorf("disposition: decode: %w; raw=%s", err, truncate(raw, 256))
	}
	return interrogate.Disposition(out.Disposition), nil
}

// dispositionScenario renders a When condition as the scenario phrase the disposition
// prompt expects ("all conditions" when unconditional). Shared across providers.
func dispositionScenario(when *dsl.Condition) string {
	if when == nil {
		return "all conditions"
	}
	return when.Variable + "=" + when.Value
}

// proposalSide builds an interrogate.ProposalSide, mapping an omitted condition variable
// to a nil When (unconditional).
func proposalSide(disp, action, condVar, condVal string) interrogate.ProposalSide {
	var when *dsl.Condition
	if condVar != "" {
		when = &dsl.Condition{Variable: condVar, Op: dsl.OpEq, Value: condVal}
	}
	return interrogate.ProposalSide{
		Disposition: interrogate.Disposition(disp),
		Action:      action,
		When:        when,
	}
}

// toolCall runs a single forced-tool messages request and returns the tool input JSON.
// A thin wrapper over `do` that resolves key/model/baseURL/http like the other methods.
func (c *AnthropicClient) toolCall(ctx context.Context, toolName, schema, prompt string) (string, error) {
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
		return "", fmt.Errorf("anthropic toolCall %s: schema invalid: %w", toolName, err)
	}
	body := anthropicRequest{
		Model:      model,
		MaxTokens:  anthropicMaxTokens,
		Messages:   []anthropicMessage{{Role: "user", Content: askForTool(prompt, toolName)}},
		Tools:      []anthropicTool{{Name: toolName, Description: "Return the structured result.", InputSchema: schemaObj}},
		ToolChoice: toolChoiceAuto,
	}
	return c.do(ctx, baseURL, key, httpc, body, toolName)
}

var _ interrogate.Interrogator = (*AnthropicClient)(nil)
