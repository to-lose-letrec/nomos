package lift

import (
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

func TestBuildPromptWithoutVocab(t *testing.T) {
	chunk := parse.Chunk{SourceFile: "spec.md", Hash: "h1", StartLine: 1, EndLine: 1, Text: "The system shall log."}
	out := BuildPrompt(chunk, nil, true, false)
	if strings.Contains(out, "Canonical antecedent vocabulary") {
		t.Errorf("empty vocab should not emit the vocabulary section, got:\n%s", out)
	}
	if !strings.Contains(out, "shall log.") {
		t.Errorf("paragraph text missing from prompt: %s", out)
	}
	// The base kind enumeration must name "permission" so the model is told
	// to emit it; this lives in the shared BuildPrompt body so both interface
	// modes (response_format and tool-call) see the identical addition.
	if !strings.Contains(out, "permission") {
		t.Errorf("base kind enumeration missing 'permission':\n%s", out)
	}
	// The base kind enumeration must also name "domain" and the dedicated
	// "bound" carrier so the model knows the value-domain kind is emitted via a
	// bound object, not a when clause. Same shared-BuildPrompt body.
	if !strings.Contains(out, "domain") {
		t.Errorf("base kind enumeration missing 'domain':\n%s", out)
	}
	if !strings.Contains(out, "bound") {
		t.Errorf("base kind enumeration missing the 'bound' carrier mention:\n%s", out)
	}
}

func TestBuildPromptIncludesFewShotExamples(t *testing.T) {
	chunk := parse.Chunk{SourceFile: "spec.md", Hash: "h1", StartLine: 1, EndLine: 1, Text: "The system shall log."}
	out := BuildPrompt(chunk, nil, true, false)

	if !strings.Contains(out, "Example") {
		t.Errorf("few-shot example section marker missing from prompt:\n%s", out)
	}
	// Each worked example must demonstrate a valid dsl kind.
	for _, kind := range []string{"obligation", "prohibition", "timing", "permission", "domain"} {
		if !strings.Contains(out, `"kind": "`+kind+`"`) {
			t.Errorf("few-shot examples missing a %q-kind example:\n%s", kind, out)
		}
	}
	// The value-domain example must show the dedicated `bound` object carrying
	// var/op/value — NOT a `when` clause (a domain claim is unconditional).
	if !strings.Contains(out, `"bound":`) || !strings.Contains(out, `"var":`) {
		t.Errorf("few-shot examples missing a `bound` object example:\n%s", out)
	}
	// The conditional/timing example must show the when and timing shapes.
	if !strings.Contains(out, `"when":`) {
		t.Errorf("few-shot examples missing a `when` clause example:\n%s", out)
	}
	if !strings.Contains(out, `"timing":`) || !strings.Contains(out, `"within"`) {
		t.Errorf("few-shot examples missing a `timing` clause example:\n%s", out)
	}
	// LOAD-BEARING: the example must show the full PARAGRAPH object (a
	// "constraints" array inside an object), not a bare constraint or array — an
	// earlier bare-constraint example led a prompt-driven model to emit a bare,
	// markdown-fenced constraints array the parser rejected.
	if !strings.Contains(out, `"constraints": [`) {
		t.Errorf("few-shot example must show the paragraph wrapper with a constraints array:\n%s", out)
	}
	if !strings.Contains(out, "bare array") || !strings.Contains(out, "markdown fences") {
		t.Errorf("few-shot example must explicitly forbid bare arrays and markdown fences:\n%s", out)
	}
	// The example must precede the actual paragraph text.
	if idxEx, idxPara := strings.Index(out, "Example"), strings.Index(out, "Paragraph:"); idxEx < 0 || idxEx > idxPara {
		t.Errorf("expected example before the paragraph; example at %d, paragraph at %d", idxEx, idxPara)
	}
}

func TestBuildPromptOmitsFewShotWhenDisabled(t *testing.T) {
	chunk := parse.Chunk{SourceFile: "spec.md", Hash: "h1", StartLine: 1, EndLine: 1, Text: "The system shall log."}
	out := BuildPrompt(chunk, nil, false, false)

	// The worked example marker and its constraint kinds must be absent.
	if strings.Contains(out, "EXAMPLEHASH0") {
		t.Errorf("few-shot example must be omitted when includeFewShot=false:\n%s", out)
	}
	if strings.Contains(out, `"constraints": [`) {
		t.Errorf("few-shot worked example must be omitted when includeFewShot=false:\n%s", out)
	}
	// The actual paragraph text and the base instruction must still be present.
	if !strings.Contains(out, "shall log.") {
		t.Errorf("paragraph text missing from prompt: %s", out)
	}
	if !strings.Contains(out, "structured-output extractor") {
		t.Errorf("base instruction missing from prompt: %s", out)
	}
}

// mandateOutcomeMarkers are short substrings unique to the single-valued-outcome
// clause (--lift-mandate-outcome). They
// are the lift-recognition instruction the shared prompt MUST carry when the
// mandate-outcome toggle is on, regardless of interface mode or few-shot setting.
var mandateOutcomeMarkers = []string{
	"Single-valued outcomes",
	`"mandate" object`,
	"Do NOT bake the value into the action surface",
	"NOT licence to split incidental qualifiers",
}

// TestBuildPromptIncludesMandateOutcomeAcrossFewShotModes proves the
// single-valued-outcome clause is present whenever includeMandateOutcome is
// true, independent of the includeFewShot setting — the prompt-level half of the
// model-agnostic guarantee (same text in either few-shot mode).
func TestBuildPromptIncludesMandateOutcomeAcrossFewShotModes(t *testing.T) {
	chunk := parse.Chunk{SourceFile: "spec.md", Hash: "h1", StartLine: 1, EndLine: 1, Text: "The endpoint shall abort the handshake."}
	for _, fewShot := range []bool{true, false} {
		out := BuildPrompt(chunk, nil, fewShot, true)
		for _, marker := range mandateOutcomeMarkers {
			if !strings.Contains(out, marker) {
				t.Errorf("includeFewShot=%v: mandate-outcome clause %q missing from prompt:\n%s", fewShot, marker, out)
			}
		}
	}
}

// TestBuildPromptOmitsMandateOutcomeWhenDisabled proves the mandate-outcome
// clause is absent when includeMandateOutcome is false, in either few-shot mode.
func TestBuildPromptOmitsMandateOutcomeWhenDisabled(t *testing.T) {
	chunk := parse.Chunk{SourceFile: "spec.md", Hash: "h1", StartLine: 1, EndLine: 1, Text: "The endpoint shall abort the handshake."}
	for _, fewShot := range []bool{true, false} {
		out := BuildPrompt(chunk, nil, fewShot, false)
		for _, marker := range mandateOutcomeMarkers {
			if strings.Contains(out, marker) {
				t.Errorf("includeFewShot=%v: mandate-outcome clause %q must be omitted when disabled:\n%s", fewShot, marker, out)
			}
		}
	}
}

// TestBuildPromptCensusIncludesMandateOutcomeWhenOn proves the clause reaches the
// census-assembler path too (the surface the API clients call): with the third
// toggle ON the mandate-outcome markers appear, even alongside a non-empty census.
func TestBuildPromptCensusIncludesMandateOutcomeWhenOn(t *testing.T) {
	chunk := parse.Chunk{SourceFile: "spec.md", Hash: "h1", StartLine: 1, EndLine: 1, Text: "The endpoint shall abort the handshake."}
	out := BuildPromptCensus(chunk, nil, censusFixture(), true, true)
	for _, marker := range mandateOutcomeMarkers {
		if !strings.Contains(out, marker) {
			t.Errorf("census path: mandate-outcome clause %q missing when toggle on:\n%s", marker, out)
		}
	}
}

// censusFixture is a non-empty census exercising all three axis tables, an
// actor with aliases, and an act carrying a Distinguish boundary — the
// http-content-length shape.
func censusFixture() canon.Census {
	return canon.Census{
		Actors: []canon.CensusActor{
			{Canonical: "certificate_authority", Aliases: []string{"CA", "the CA"}, Support: 2},
		},
		Acts: []canon.CensusAct{
			{Canonical: "send Content-Length on a 204 response", Aliases: []string{"set Content-Length"}, Distinguish: []string{"Content-Type"}, Support: 2},
		},
		Quantities: []canon.CensusQuantity{
			{Canonical: "serialNumber", Aliases: []string{"serial number", "serial"}, Support: 2},
		},
	}
}

// censusMarkers are substrings unique to the census offer-blocks. They are the
// canonical-vocabulary surfaces the shared assembler MUST carry when the census
// is non-empty, regardless of the few-shot/mandate-outcome toggles.
var censusMarkers = []string{
	"Document-level canonical vocabulary",
	"certificate_authority",
	"aka: CA, the CA",
	"send Content-Length on a 204 response",
	"serialNumber",
}

// TestBuildPromptCensusIncludesOfferBlocks proves a non-empty census renders
// the offer-blocks in the SHARED assembler, present across every combination of
// the few-shot and mandate-outcome toggles — the prompt-level guarantee
// that both interface modes (Tools and response_format), which route through
// this one assembler, see byte-identical census text.
func TestBuildPromptCensusIncludesOfferBlocks(t *testing.T) {
	chunk := parse.Chunk{SourceFile: "spec.md", Hash: "h1", StartLine: 1, EndLine: 1, Text: "The CA shall send Content-Length."}
	for _, fewShot := range []bool{true, false} {
		for _, mandate := range []bool{true, false} {
			out := BuildPromptCensus(chunk, nil, censusFixture(), fewShot, mandate)
			for _, marker := range censusMarkers {
				if !strings.Contains(out, marker) {
					t.Errorf("fewShot=%v mandate=%v: census marker %q missing:\n%s", fewShot, mandate, marker, out)
				}
			}
		}
	}
}

// TestBuildPromptCensusRendersDistinguishBoundary proves the distinctness
// safeguard reaches the prompt: an act's Distinguish tokens are surfaced as a
// "distinct from acts mentioning: …" line so the model is warned away from
// over-merging genuinely-distinct objects (it is told the boundary, not asked
// to erase it). Also pins the OFFER, NEVER COMMAND wording.
func TestBuildPromptCensusRendersDistinguishBoundary(t *testing.T) {
	chunk := parse.Chunk{SourceFile: "spec.md", Hash: "h1", StartLine: 1, EndLine: 1, Text: "The CA shall send Content-Length."}
	out := BuildPromptCensus(chunk, nil, censusFixture(), true, false)
	if !strings.Contains(out, "distinct from acts mentioning: Content-Type") {
		t.Errorf("Distinguish boundary line missing:\n%s", out)
	}
	// OFFER, never COMMAND: the model MAY use the surface and decides for itself.
	if !strings.Contains(out, "you MAY use these canonical surfaces") {
		t.Errorf("offer (not command) framing missing:\n%s", out)
	}
	if !strings.Contains(out, "do not merge genuinely distinct objects") {
		t.Errorf("over-merge warning missing:\n%s", out)
	}
}

// TestBuildPromptCensusEmptyIsByteIdenticalBase is the load-bearing do-no-harm proof:
// a nil/empty census renders NOTHING, so the assembled prompt is
// BYTE-IDENTICAL to the base BuildPrompt. The census-absent path and every
// non-census run are completely unaffected. Asserted across the full toggle
// matrix, and against both nil-zero and explicitly-empty-slice censuses, with
// and without vocab.
func TestBuildPromptCensusEmptyIsByteIdenticalBase(t *testing.T) {
	chunk := parse.Chunk{SourceFile: "spec.md", Hash: "h1", StartLine: 1, EndLine: 1, Text: "The system shall log."}
	vocab := canon.Vocab{"the cache is full": canon.CanonRef{Variable: "cache_state", Value: "full"}}
	empties := []canon.Census{
		{}, // nil-zero
		{Actors: []canon.CensusActor{}, Acts: []canon.CensusAct{}, Quantities: []canon.CensusQuantity{}}, // explicit empty slices
	}
	for _, v := range []canon.Vocab{nil, vocab} {
		for _, fewShot := range []bool{true, false} {
			for _, mandate := range []bool{true, false} {
				want := BuildPrompt(chunk, v, fewShot, mandate)
				for i, empty := range empties {
					got := BuildPromptCensus(chunk, v, empty, fewShot, mandate)
					if got != want {
						t.Errorf("empties[%d] vocab=%v fewShot=%v mandate=%v: empty census must be byte-identical to base; diff:\nwant:\n%q\ngot:\n%q", i, v != nil, fewShot, mandate, want, got)
					}
				}
			}
		}
	}
}

// TestBuildPromptWrapperByteIdenticalToCensusEmpty pins that the BuildPrompt
// wrapper is exactly BuildPromptCensus with an empty census — so every existing
// caller (anthropic, fireworks), which calls BuildPrompt unchanged,
// is provably unaffected by the census surface.
func TestBuildPromptWrapperByteIdenticalToCensusEmpty(t *testing.T) {
	chunk := parse.Chunk{SourceFile: "spec.md", Hash: "h1", StartLine: 1, EndLine: 1, Text: "The system shall log."}
	if BuildPrompt(chunk, nil, true, true) != BuildPromptCensus(chunk, nil, canon.Census{}, true, true) {
		t.Error("BuildPrompt must equal BuildPromptCensus with an empty census")
	}
	if BuildPrompt(chunk, nil, true, false) != BuildPromptCensus(chunk, nil, canon.Census{}, true, false) {
		t.Error("BuildPrompt must equal the empty-census assembler with mandate-outcome off")
	}
}

func TestBuildPromptWithVocabIncludesEntries(t *testing.T) {
	chunk := parse.Chunk{SourceFile: "spec.md", Hash: "h1", StartLine: 1, EndLine: 1, Text: "When the cache is full, the system shall evict."}
	vocab := canon.Vocab{
		"the cache is full": canon.CanonRef{Variable: "cache_state", Value: "full"},
		"in production":     canon.CanonRef{Variable: "environment", Value: "production"},
	}
	out := BuildPrompt(chunk, vocab, true, false)
	if !strings.Contains(out, "Canonical antecedent vocabulary") {
		t.Errorf("vocab section missing: %s", out)
	}
	if !strings.Contains(out, `"the cache is full"`) || !strings.Contains(out, "cache_state") {
		t.Errorf("cache_state entry missing from prompt: %s", out)
	}
	if !strings.Contains(out, `"in production"`) || !strings.Contains(out, "environment") {
		t.Errorf("environment entry missing from prompt: %s", out)
	}
	// Entries should be sorted by phrase for stable output.
	idxCache := strings.Index(out, `"the cache is full"`)
	idxProd := strings.Index(out, `"in production"`)
	if idxProd > idxCache {
		t.Errorf("expected phrase-sorted order; got cache at %d, production at %d", idxCache, idxProd)
	}
}
