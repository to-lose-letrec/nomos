package lift

import (
	"context"
	"fmt"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interrogate"
)

// This file makes *FireworksClient satisfy interrogate.Interrogator (the gauntlet's
// model capability), the same surface AnthropicClient implements in interrogate.go — so a
// caller (e.g. `nomos demo --live`) can drive the cross-examine→prove→affirm loop against
// any OpenAI-compatible provider, not only Anthropic. CrossExamine and Disposition reuse
// the SHARED prompts/schemas/decoders defined in interrogate.go (crossExaminePrompt,
// decodeProposal, …); the only difference from the Anthropic path is the structured-call
// primitive: Fireworks's Complete (which honours this client's ForceToolCall vs
// response_format mode) instead of Anthropic's forced tool. Paraphrase already lives in
// fireworks.go, completing the interface.
//
// SOUNDNESS NOTE: identical to interrogate.go — these are GENERATIVE only. Nothing they
// return is trusted; the gauntlet materializes the proposal and lets z3 decide
// (interrogate.ProveClash runs the production detector), so a wrong proposal costs a
// declined question, never a false defect. Swapping the proposing model cannot weaken the
// soundness contract because the model never gets the last word.

// CrossExamine asks the Fireworks-hosted model whether the two paragraphs contradict and,
// if so, for the structured proposal. See AnthropicClient.CrossExamine /
// interrogate.Interrogator.
func (c *FireworksClient) CrossExamine(ctx context.Context, proseA, proseB string) (interrogate.Proposal, error) {
	raw, err := c.Complete(ctx, fmt.Sprintf(crossExaminePrompt, proseA, proseB),
		crossExamineToolName, crossExamineToolDesc, crossExamineSchema)
	if err != nil {
		return interrogate.Proposal{}, err
	}
	return decodeProposal(raw)
}

// Disposition re-reads one requirement's stance on (actor, action) under a scenario, over a
// PARAPHRASE — the independence cross-check. See AnthropicClient.Disposition.
func (c *FireworksClient) Disposition(ctx context.Context, prose, actor, action string, when *dsl.Condition) (interrogate.Disposition, error) {
	raw, err := c.Complete(ctx, fmt.Sprintf(dispositionPrompt, dispositionScenario(when), actor, action, prose),
		dispositionToolName, dispositionToolDesc, dispositionSchema)
	if err != nil {
		return "", err
	}
	return decodeDisposition(raw)
}

var _ interrogate.Interrogator = (*FireworksClient)(nil)
