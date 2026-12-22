// Package canon builds a canonical antecedent vocabulary for a spec by
// extracting antecedent phrases via the EARS regex pre-pass, deduping
// them, and asking a Normalizer to produce a unified (variable, value)
// mapping that downstream lift prompts can use.
//
// The motivating failure is the stress-test finding A: paragraphs that
// share a real-world concept (e.g. "production mode" / "in production"
// / "deployment is in production") lift to different variable names
// when the LLM has no shared vocabulary across the run. Independent
// variables in the SMT lowering mean the cross-paragraph contradiction
// check never sees the conflict. The vocabulary built here is fed back
// into the lift prompt so all paragraphs share canonical names.
//
// One Normalize call is made per spec on cache miss. The result is
// cached by content hash (BuildCached) so subsequent runs over
// unchanged spec text never re-invoke the Normalizer.
package canon

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/to-lose-letrec/nomos/internal/ears"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// CanonRef is one canonical (variable, value) pair the LLM-side
// Normalizer assigned to a free-form antecedent phrase.
type CanonRef struct {
	Variable string `json:"variable"`
	Value    string `json:"value"`
}

// Vocab maps free-form antecedent phrases to canonical references.
// The mapping is many-to-few: many phrasings collapse onto a single
// (variable, value) pair.
type Vocab map[string]CanonRef

// Clone returns a DEEP COPY of the vocab: a fresh map whose entries are copied
// by value. CanonRef holds only strings (value types), so copying the map's
// entries is a complete deep copy — the result shares no mutable state with the
// receiver. A nil receiver clones to a nil Vocab. This exists so the session
// layer can freeze a pin that can never be aliased to a live build.
func (v Vocab) Clone() Vocab {
	if v == nil {
		return nil
	}
	cp := make(Vocab, len(v))
	for phrase, ref := range v {
		cp[phrase] = ref
	}
	return cp
}

// Normalizer is the contract for the LLM-side vocabulary build step.
// Given a deduplicated list of antecedent phrases, the Normalizer
// returns a JSON document conforming to NormalizerSchema:
//
//	{"aliases": [{"phrase": "...", "variable": "...", "value": "..."}, ...]}
//
// Implementations may call an API, run a local model, or replay
// fixtures keyed by the hash of the joined phrase list.
type Normalizer interface {
	Normalize(ctx context.Context, phrases []string, schema string) (string, error)
}

// NormalizerIdentifier is the optional contract a Normalizer implements
// so BuildCached can fold the normalizer's identity into the vocab cache
// key. The Normalizer that produces a cached vocab IS the LLM (the lift
// clients implement both LLMClient and Normalizer), so a vocab built by
// one model must not be served to a run using a different model. The
// returned string must uniquely identify everything about the normalizer
// that can change the vocab it emits: model slug, backend/endpoint,
// structured-output interface, prompt options, and sampling temperature.
//
// The lift clients already expose exactly this via LiftIdentity() (added
// for the sibling lift-cache defect); reusing the same method here
// means the Fireworks and Anthropic clients satisfy this interface with
// no new code, and the two caches stay keyed on one identical identity
// string. canon cannot import lift (lift imports canon), so this is a
// canon-local interface, not a reference to lift.LiftIdentifier — but the
// method name is shared deliberately so one accessor serves both.
//
// A Normalizer that does NOT implement this interface contributes the
// empty identity, landing in a single deterministic bucket (mirrors the
// lift StubClient's empty-identity handling). Production normalizers are
// only the Fireworks and Anthropic clients, both of which implement it;
// the empty bucket exists for forward-compatible/test normalizers.
type NormalizerIdentifier interface {
	LiftIdentity() string
}

// NormalizerSchema is the JSON Schema (Draft 2020-12) that bounds the
// Normalizer's response. Hand-written; if you add a field, also update
// the parsing in Build so the new field is consumed.
const NormalizerSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "title": "nomos.canon.Aliases",
  "type": "object",
  "additionalProperties": false,
  "required": ["aliases"],
  "properties": {
    "aliases": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["phrase", "variable", "value"],
        "properties": {
          "phrase": {"type": "string"},
          "variable": {"type": "string"},
          "value": {"type": "string"}
        }
      }
    }
  }
}`

// normalizerResponse is the in-memory shape of NormalizerSchema.
type normalizerResponse struct {
	Aliases []struct {
		Phrase   string `json:"phrase"`
		Variable string `json:"variable"`
		Value    string `json:"value"`
	} `json:"aliases"`
}

// ReasonNeedsClassification is the Diagnostic.Reason emitted when a
// chunk fails to match any EARS pattern. Surfacing these diagnostics
// makes EARS coverage gaps visible — the anti-Trap-1 measure described
// in the (X3) goal: operators see how much of their spec falls outside
// the deterministic backbone and can decide whether to rewrite, accept
// the gap, or request a future LLM-fallback pass.
const ReasonNeedsClassification = "needs_classification"

// Diagnostic is a per-paragraph note from the canon pre-pass. Currently it emits
// only ReasonNeedsClassification, but the type is general so future
// reasons (e.g. ambiguous-classification once an LLM-fallback ships)
// can use the same shape.
type Diagnostic struct {
	ParagraphHash string `json:"paragraph_hash"`
	StartLine     int    `json:"start_line"`
	EndLine       int    `json:"end_line"`
	Reason        string `json:"reason"`
	Detail        string `json:"detail,omitempty"`
}

// Build collects antecedent phrases from chunks (via classifier.Classify),
// dedupes them, and asks the normalizer once for a canonical vocabulary.
// Chunks that don't EARS-match yield a Diagnostic with
// ReasonNeedsClassification so coverage gaps are visible to operators.
// Returns an empty Vocab (and no Normalizer call) when no antecedents
// are found.
func Build(ctx context.Context, chunks []parse.Chunk, classifier *ears.Registry, normalizer Normalizer) (Vocab, []Diagnostic, error) {
	phrases, diags := collectAntecedentsAndDiagnostics(chunks, classifier)
	if len(phrases) == 0 {
		return Vocab{}, diags, nil
	}
	raw, err := normalizer.Normalize(ctx, phrases, NormalizerSchema)
	if err != nil {
		return nil, diags, fmt.Errorf("canon: normalize: %w", err)
	}
	var resp normalizerResponse
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		return nil, diags, fmt.Errorf("canon: parse normalizer response: %w", err)
	}
	vocab := make(Vocab, len(resp.Aliases))
	for _, a := range resp.Aliases {
		vocab[a.Phrase] = CanonRef{Variable: a.Variable, Value: a.Value}
	}
	return vocab, diags, nil
}

// collectAntecedentsAndDiagnostics runs each chunk through the EARS
// classifier and returns (a) a sorted, deduplicated list of non-empty
// antecedent phrases, and (b) a Diagnostic per chunk that failed to
// EARS-classify. Ubiquitous matches (which carry an empty antecedent
// legitimately) are NOT flagged — they're a successful classification
// of an unconditional rule, not a coverage gap.
func collectAntecedentsAndDiagnostics(chunks []parse.Chunk, classifier *ears.Registry) ([]string, []Diagnostic) {
	seen := map[string]bool{}
	var diags []Diagnostic
	for _, c := range chunks {
		slots, ok := classifier.Classify(c.Text)
		if !ok {
			diags = append(diags, Diagnostic{
				ParagraphHash: c.Hash,
				StartLine:     c.StartLine,
				EndLine:       c.EndLine,
				Reason:        ReasonNeedsClassification,
				Detail:        "paragraph did not match any EARS pattern",
			})
			continue
		}
		if slots.Antecedent == "" {
			continue
		}
		seen[slots.Antecedent] = true
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, diags
}
