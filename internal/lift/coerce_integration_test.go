package lift

import (
	"context"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// sloppyClient is an LLMClient that emits llama-style SLOPPY-BUT-COERCIBLE
// JSON on every Lift call: integer fields encoded as numeric strings and the
// constraints array delivered as a JSON-string-encoded blob. The VALUES are
// correct; only the JSON TYPES are wrong — exactly the class coerce.go
// rescues. It implements ONLY LLMClient (no LiftRepair) so these tests prove
// coercion alone, wired through sampleAndAgree, rescues the lift without ever
// reaching the layer-3 repair path.
type sloppyClient struct {
	response string
	calls    int
}

func (s *sloppyClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	_ = vocab
	s.calls++
	return s.response, nil
}

// sloppyObligationLog is a single-obligation paragraph as a weak model would
// emit it: start_line/end_line as strings, constraints as a stringified array.
// Coercing this must yield the identical structs a clean obligation("log")
// lift produces, so it canonical-agrees with itself across N samples.
const sloppyObligationLog = `{
	"hash": "p1",
	"start_line": "1",
	"end_line": "1",
	"text": "The system shall log.",
	"constraints": "[{\"id\":\"p1:0\",\"kind\":\"obligation\",\"actor\":\"system\",\"action\":\"log\"}]"
}`

// TestCoerceIntegration_SloppyJSONLiftsSuccessfully drives the full Lift ->
// sampleAndAgree -> unmarshalLiftedParagraph path with a mock client emitting
// sloppy-but-coercible JSON across the default N=3 samples. The paragraph must
// LIFT SUCCESSFULLY (coercion rescues it): constraints land in the document,
// the samples canonical-agree to a unanimous grade, and NO diagnostic is
// emitted — in particular no llm_response_unparseable.
func TestCoerceIntegration_SloppyJSONLiftsSuccessfully(t *testing.T) {
	fc := &sloppyClient{response: sloppyObligationLog}
	opts := Options{CacheDir: t.TempDir(), LLMClient: fc}

	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	doc := res.Document
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 0 {
		t.Fatalf("coercion should rescue sloppy-but-coercible JSON with no diagnostic, got %+v", diags)
	}
	if fc.calls != 3 {
		t.Errorf("expected 3 LLM calls (one per sample), got %d", fc.calls)
	}
	p := doc.Paragraphs[0]
	if len(p.Constraints) != 1 {
		t.Fatalf("expected the rescued constraint to land in the document, got %+v", p.Constraints)
	}
	c := p.Constraints[0]
	if c.Action != "log" || string(c.Kind) != "obligation" || c.Actor != "system" {
		t.Errorf("coerced constraint wrong: %+v", c)
	}
	// All three coerced samples are structurally identical → unanimous grade.
	if p.Agreement == nil || p.Agreement.Ratio != 1.0 || p.Agreement.Agreed != 3 || p.Agreement.Samples != 3 {
		t.Errorf("expected unanimous grade over coerced samples, got %+v", p.Agreement)
	}
}

// TestCoerceIntegration_SloppyAndCleanSamplesAgree proves coercion is
// value-preserving at the agreement gate: a sloppy-but-coercible sample and a
// byte-clean sample of the SAME constraint must canonical-agree (no
// disagreement diagnostic, unanimous grade). If coercion altered the decoded
// structs in any way, these would split into two plurality groups.
func TestCoerceIntegration_SloppyAndCleanSamplesAgree(t *testing.T) {
	clean := paragraphJSON("p1", []dsl.Constraint{obligationOn("log")})
	fc := &sequentialClient{responses: []string{sloppyObligationLog, clean, sloppyObligationLog}}
	opts := Options{CacheDir: t.TempDir(), LLMClient: fc}

	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	doc := res.Document
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 0 {
		t.Fatalf("coerced and clean encodings of the same constraint must agree, got %+v", diags)
	}
	p := doc.Paragraphs[0]
	if p.Agreement == nil || p.Agreement.Ratio != 1.0 || p.Agreement.Agreed != 3 || p.Agreement.Samples != 3 {
		t.Errorf("expected unanimous grade across mixed sloppy/clean samples, got %+v", p.Agreement)
	}
	if len(p.Constraints) != 1 || p.Constraints[0].Action != "log" {
		t.Errorf("expected the agreed log constraint, got %+v", p.Constraints)
	}
}

// TestCoerceIntegration_UncoercibleSloppyDropsUnparseable is the negative
// boundary for the coercion rescue at the integration level: a sample whose
// constraints field is a STRING but whose body is not a JSON array is NOT
// unambiguously coercible, so coercion leaves it alone and the lift drops with
// the unchanged llm_response_unparseable diagnostic (no constraints). Confirms
// coercion rescues only the sloppy-but-coercible class and does not mask a real
// parse failure end-to-end.
func TestCoerceIntegration_UncoercibleSloppyDropsUnparseable(t *testing.T) {
	uncoercible := `{
		"hash": "p1",
		"start_line": "1",
		"end_line": "1",
		"text": "x",
		"constraints": "this is not an array"
	}`
	fc := &sloppyClient{response: uncoercible}
	opts := Options{CacheDir: t.TempDir(), LLMClient: fc, SampleCount: 1}

	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	doc := res.Document
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 1 || diags[0].Reason != "llm_response_unparseable" {
		t.Fatalf("expected llm_response_unparseable for uncoercible sloppy JSON, got %+v", diags)
	}
	if len(doc.Paragraphs[0].Constraints) != 0 {
		t.Errorf("a dropped lift must carry no constraints, got %+v", doc.Paragraphs[0].Constraints)
	}
}

// --- Layered fallthrough: coercion miss -> bounded repair -> coercion of the
//     repaired output (Layer 2 + Layer 3 together). ---

// coerceRepairClient emits, on Lift, JSON that coercion CANNOT rescue (so the
// sample reaches the layer-3 repair hook), and on LiftRepair emits
// SLOPPY-BUT-COERCIBLE JSON. This exercises the combined path that the
// isolated layer-3 tests do not: the repaired output is itself decoded through
// unmarshalLiftedParagraph (agreement.go line ~94), so coercion must rescue
// the repair before the sample counts as successful.
type coerceRepairClient struct {
	liftJSON    string
	repairJSON  string
	liftCalls   int
	repairCalls int
}

func (c *coerceRepairClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	c.liftCalls++
	return c.liftJSON, nil
}

func (c *coerceRepairClient) LiftRepair(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string, priorOutput string, validationErr string) (string, error) {
	c.repairCalls++
	return c.repairJSON, nil
}

// TestLayeredFallthrough_RepairOutputIsItselfCoerced: the Lift output is
// hard-unparseable (coercion cannot help), so layer 3 fires exactly one
// LiftRepair; the repair returns sloppy-but-coercible JSON, which coercion
// then rescues. The paragraph lifts successfully with no diagnostic, proving
// layers 2 and 3 compose: coercion runs on both the original and the repaired
// sample.
func TestLayeredFallthrough_RepairOutputIsItselfCoerced(t *testing.T) {
	rc := &coerceRepairClient{
		liftJSON:   "{not json at all",
		repairJSON: sloppyObligationLog,
	}
	opts := Options{CacheDir: t.TempDir(), LLMClient: rc, SampleCount: 1}

	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	doc := res.Document
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 0 {
		t.Fatalf("repair returning coercible JSON should rescue the lift, got %+v", diags)
	}
	p := doc.Paragraphs[0]
	if len(p.Constraints) != 1 || p.Constraints[0].Action != "log" {
		t.Errorf("expected the coerced-repair constraint (action=log), got %+v", p.Constraints)
	}
	if rc.liftCalls != 1 {
		t.Errorf("expected exactly 1 Lift call (SampleCount=1), got %d", rc.liftCalls)
	}
	if rc.repairCalls != 1 {
		t.Errorf("repair must fire exactly once for the unparseable sample, got %d", rc.repairCalls)
	}
}

// TestLayeredFallthrough_CoercibleSampleSkipsRepair: the inverse guard — when
// the Lift output is sloppy-but-coercible, coercion rescues it inline and the
// repair hook must NOT be invoked. Proves layer 2 short-circuits layer 3 so no
// wasted repair call is made for a sample coercion can already handle.
func TestLayeredFallthrough_CoercibleSampleSkipsRepair(t *testing.T) {
	rc := &coerceRepairClient{
		liftJSON:   sloppyObligationLog,
		repairJSON: sloppyObligationLog,
	}
	opts := Options{CacheDir: t.TempDir(), LLMClient: rc, SampleCount: 1}

	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 0 {
		t.Fatalf("coercion should rescue inline with no diagnostic, got %+v", diags)
	}
	if rc.repairCalls != 0 {
		t.Errorf("coercible sample must not trigger the repair hook, got %d repair calls", rc.repairCalls)
	}
}

// TestLayeredFallthrough_RepairAlsoUncoercibleEndsInDiagnostic: the terminal
// branch of the layered path — Lift is hard-unparseable AND the single bounded
// repair returns JSON coercion also cannot rescue. The sample drops with
// llm_response_unparseable and the repair is still bounded to exactly one
// attempt.
func TestLayeredFallthrough_RepairAlsoUncoercibleEndsInDiagnostic(t *testing.T) {
	rc := &coerceRepairClient{
		liftJSON:   "{not json at all",
		repairJSON: `{"start_line":"not-a-number","constraints":[]}`, // uncoercible: non-numeric int string
	}
	opts := Options{CacheDir: t.TempDir(), LLMClient: rc, SampleCount: 1}

	res, err := Lift(context.Background(), []parse.Chunk{chunkOne()}, opts)
	doc := res.Document
	diags := res.Diagnostics
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(diags) != 1 || diags[0].Reason != "llm_response_unparseable" {
		t.Fatalf("expected llm_response_unparseable when repair is also uncoercible, got %+v", diags)
	}
	if !strings.Contains(diags[0].Detail, "sample 1") {
		t.Errorf("expected diagnostic to cite the sample, got %q", diags[0].Detail)
	}
	if rc.repairCalls != 1 {
		t.Errorf("repair must be bounded to one attempt even when it fails, got %d", rc.repairCalls)
	}
	if len(doc.Paragraphs[0].Constraints) != 0 {
		t.Errorf("dropped lift must carry no constraints, got %+v", doc.Paragraphs[0].Constraints)
	}
}
