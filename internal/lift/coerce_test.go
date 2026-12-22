package lift

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

func intp(v int) *int { return &v }

// mustParagraph unmarshals via the coercing decode and fails the test on error.
func mustParagraph(t *testing.T, raw string) dsl.Paragraph {
	t.Helper()
	var p dsl.Paragraph
	if err := unmarshalLiftedParagraph([]byte(raw), &p); err != nil {
		t.Fatalf("unmarshalLiftedParagraph: %v\ninput: %s", err, raw)
	}
	return p
}

func TestCoerce_IntAsString(t *testing.T) {
	p := mustParagraph(t, `{
		"hash": "h",
		"start_line": "5",
		"end_line": "12",
		"text": "t",
		"constraints": []
	}`)
	if p.StartLine != 5 || p.EndLine != 12 {
		t.Fatalf("got start=%d end=%d, want 5/12", p.StartLine, p.EndLine)
	}
}

func TestCoerce_StringifiedConstraintsArray(t *testing.T) {
	p := mustParagraph(t, `{
		"hash": "h",
		"start_line": 1,
		"end_line": 2,
		"text": "t",
		"constraints": "[{\"id\":\"c0\",\"kind\":\"obligation\",\"actor\":\"sys\",\"action\":\"log\"}]"
	}`)
	if len(p.Constraints) != 1 {
		t.Fatalf("got %d constraints, want 1", len(p.Constraints))
	}
	c := p.Constraints[0]
	if c.ID != "c0" || c.Kind != dsl.KindObligation || c.Actor != "sys" || c.Action != "log" {
		t.Fatalf("constraint not coerced correctly: %+v", c)
	}
}

func TestCoerce_StringifiedWhenObject(t *testing.T) {
	p := mustParagraph(t, `{
		"hash": "h",
		"start_line": 1,
		"end_line": 2,
		"text": "t",
		"constraints": [
			{"id":"c0","kind":"obligation","actor":"sys","action":"log",
			 "when":"{\"variable\":\"mode\",\"op\":\"==\",\"value\":\"on\"}"}
		]
	}`)
	c := p.Constraints[0]
	if c.When == nil {
		t.Fatal("when was not coerced; got nil")
	}
	if c.When.Variable != "mode" || c.When.Op != dsl.OpEq || c.When.Value != "on" {
		t.Fatalf("when coerced wrong: %+v", *c.When)
	}
}

func TestCoerce_StringifiedTimingObjectAndNestedInts(t *testing.T) {
	p := mustParagraph(t, `{
		"hash": "h",
		"start_line": 1,
		"end_line": 2,
		"text": "t",
		"constraints": [
			{"id":"c0","kind":"timing","actor":"sys","action":"ack",
			 "timing":"{\"bound\":\"within\",\"min_sec\":\"3\",\"max_sec\":\"10\"}"}
		]
	}`)
	c := p.Constraints[0]
	if c.Timing == nil {
		t.Fatal("timing was not coerced; got nil")
	}
	if c.Timing.Bound != dsl.BoundWithin {
		t.Fatalf("timing bound wrong: %q", c.Timing.Bound)
	}
	if c.Timing.MinSec == nil || *c.Timing.MinSec != 3 {
		t.Fatalf("min_sec not coerced: %v", c.Timing.MinSec)
	}
	if c.Timing.MaxSec == nil || *c.Timing.MaxSec != 10 {
		t.Fatalf("max_sec not coerced: %v", c.Timing.MaxSec)
	}
}

func TestCoerce_StringifiedExcludesArray(t *testing.T) {
	p := mustParagraph(t, `{
		"hash": "h",
		"start_line": 1,
		"end_line": 2,
		"text": "t",
		"constraints": [
			{"id":"c0","kind":"mutual_exclusion","actor":"sys","action":"open",
			 "excludes":"[\"close\",\"reset\"]"}
		]
	}`)
	c := p.Constraints[0]
	if !reflect.DeepEqual(c.Excludes, []string{"close", "reset"}) {
		t.Fatalf("excludes not coerced: %#v", c.Excludes)
	}
}

func TestCoerce_AgreementObjectAndInts(t *testing.T) {
	p := mustParagraph(t, `{
		"hash": "h",
		"start_line": 1,
		"end_line": 2,
		"text": "t",
		"constraints": [],
		"agreement": "{\"ratio\":0.5,\"agreed\":\"2\",\"samples\":\"3\"}"
	}`)
	if p.Agreement == nil {
		t.Fatal("agreement was not coerced; got nil")
	}
	if p.Agreement.Agreed != 2 || p.Agreement.Samples != 3 || p.Agreement.Ratio != 0.5 {
		t.Fatalf("agreement coerced wrong: %+v", *p.Agreement)
	}
}

// A combination of every wrong-type case in one document, as llama-3.1-8b
// emitted them, must round-trip to the same structs a clean encoding would.
func TestCoerce_AllWrongTypesTogether(t *testing.T) {
	got := mustParagraph(t, `{
		"hash": "h",
		"start_line": "5",
		"end_line": "9",
		"text": "t",
		"constraints": "[{\"id\":\"c0\",\"kind\":\"timing\",\"actor\":\"sys\",\"action\":\"ack\",\"when\":\"{\\\"variable\\\":\\\"mode\\\",\\\"op\\\":\\\"==\\\",\\\"value\\\":\\\"on\\\"}\",\"timing\":\"{\\\"bound\\\":\\\"within\\\",\\\"max_sec\\\":\\\"4\\\"}\"}]"
	}`)
	want := dsl.Paragraph{
		Hash:      "h",
		StartLine: 5,
		EndLine:   9,
		Text:      "t",
		Constraints: []dsl.Constraint{{
			ID:     "c0",
			Kind:   dsl.KindTiming,
			Actor:  "sys",
			Action: "ack",
			When:   &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "on"},
			Timing: &dsl.Timing{Bound: dsl.BoundWithin, MaxSec: intp(4)},
		}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("coerced paragraph mismatch:\n got: %+v\nwant: %+v", got, want)
	}
}

// An already-valid JSON document must produce the same result the plain
// json.Unmarshal would, with the coercion path a transparent pass-through.
func TestCoerce_ValidPassthrough(t *testing.T) {
	raw := `{
		"hash": "h",
		"start_line": 5,
		"end_line": 9,
		"text": "t",
		"constraints": [
			{"id":"c0","kind":"prohibition","actor":"sys","action":"delete",
			 "when":{"variable":"role","op":"!=","value":"admin"}}
		]
	}`
	var coerced, plain dsl.Paragraph
	if err := unmarshalLiftedParagraph([]byte(raw), &coerced); err != nil {
		t.Fatalf("coercing decode failed on valid input: %v", err)
	}
	if err := json.Unmarshal([]byte(raw), &plain); err != nil {
		t.Fatalf("plain decode failed on valid input: %v", err)
	}
	if !reflect.DeepEqual(coerced, plain) {
		t.Fatalf("coercion altered a valid document:\n coerced: %+v\n   plain: %+v", coerced, plain)
	}
}

// A genuinely-malformed value (a non-numeric string where an int is required)
// is NOT unambiguously coercible, so it must be left untouched and the decode
// must still fail. We surface real errors; we do not mask them.
func TestCoerce_MalformedStillFails(t *testing.T) {
	raw := `{
		"hash": "h",
		"start_line": "not-a-number",
		"end_line": 9,
		"text": "t",
		"constraints": []
	}`
	var p dsl.Paragraph
	if err := unmarshalLiftedParagraph([]byte(raw), &p); err == nil {
		t.Fatalf("expected decode to fail on non-numeric start_line, got nil (masked a real error)")
	}
}

// A constraints value that is a string but whose body is not a JSON array is
// left as-is, so the decode still fails rather than silently producing an empty
// constraint set.
func TestCoerce_MalformedStringifiedArrayStillFails(t *testing.T) {
	raw := `{
		"hash": "h",
		"start_line": 1,
		"end_line": 2,
		"text": "t",
		"constraints": "this is not an array"
	}`
	var p dsl.Paragraph
	if err := unmarshalLiftedParagraph([]byte(raw), &p); err == nil {
		t.Fatalf("expected decode to fail on non-array stringified constraints, got nil")
	}
}

// Top-level non-object input falls through to the plain decode and surfaces its
// error rather than being silently swallowed.
func TestCoerce_NonObjectFallsThrough(t *testing.T) {
	if _, ok := coerceLiftJSON([]byte(`["not","an","object"]`)); ok {
		t.Fatal("coerceLiftJSON reported success on a non-object input")
	}
	var p dsl.Paragraph
	if err := unmarshalLiftedParagraph([]byte(`12345`), &p); err == nil {
		t.Fatal("expected decode to fail on non-object input")
	}
}

// --- harness hardening: reasoning/fence/prose wrapper extraction ---

func TestExtractJSONObjectThinkWrapped(t *testing.T) {
	// qwen3-style: chain-of-thought (containing its own braces) THEN the answer.
	raw := []byte("<think>\nLet me build {the object} carefully...\n</think>\n{\"hash\":\"h\",\"constraints\":[]}")
	got, ok := extractJSONObject(raw)
	if !ok || string(got) != `{"hash":"h","constraints":[]}` {
		t.Fatalf("think-wrapped extract = %q, ok=%v; want the post-think object", got, ok)
	}
}

func TestExtractJSONObjectFenced(t *testing.T) {
	raw := []byte("```json\n{\"hash\":\"h\",\"constraints\":[]}\n```")
	got, ok := extractJSONObject(raw)
	if !ok || string(got) != `{"hash":"h","constraints":[]}` {
		t.Fatalf("fenced extract = %q, ok=%v", got, ok)
	}
}

func TestExtractJSONObjectProseWrapped(t *testing.T) {
	raw := []byte("Here is the lift: {\"hash\":\"h\",\"constraints\":[]}. Hope that helps!")
	got, ok := extractJSONObject(raw)
	if !ok || string(got) != `{"hash":"h","constraints":[]}` {
		t.Fatalf("prose-wrapped extract = %q, ok=%v", got, ok)
	}
}

func TestExtractJSONObjectStringWithBraces(t *testing.T) {
	// Braces INSIDE a JSON string must not terminate the object early.
	raw := []byte(`{"hash":"h","constraints":[{"action":"emit {x} and }y{"}]}`)
	got, ok := extractJSONObject(raw)
	if !ok || string(got) != string(raw) {
		t.Fatalf("string-brace extract = %q, ok=%v; want whole object intact", got, ok)
	}
}

func TestExtractJSONObjectCleanPassthrough(t *testing.T) {
	raw := []byte(`{"hash":"h","constraints":[]}`)
	got, ok := extractJSONObject(raw)
	if !ok || string(got) != string(raw) {
		t.Fatalf("clean extract = %q, ok=%v; want identity", got, ok)
	}
}

func TestExtractJSONObjectNoJSONFallsThrough(t *testing.T) {
	raw := []byte("I could not produce a lift.")
	got, ok := extractJSONObject(raw)
	if ok || string(got) != string(raw) {
		t.Fatalf("no-json extract = %q, ok=%v; want (raw,false) so the real error surfaces", got, ok)
	}
}

// TestUnmarshalReasoningWrappedRecovers is the load-bearing harness test: a
// reasoning model's <think>...</think>{paragraph} output, previously dropped to
// llm_response_unparseable, now decodes to the real paragraph + constraints.
func TestUnmarshalReasoningWrappedRecovers(t *testing.T) {
	raw := []byte(`<think>The controller must derate; this is an obligation under discharging.</think>
{"hash":"abc","start_line":1,"end_line":1,"constraints":[{"id":"c0","kind":"obligation","actor":"controller","action":"derate the charge current","when":{"variable":"pack_mode","op":"==","value":"discharging"}}]}`)
	var p dsl.Paragraph
	if err := unmarshalLiftedParagraph(raw, &p); err != nil {
		t.Fatalf("reasoning-wrapped paragraph must decode, got error: %v", err)
	}
	if p.Hash != "abc" || len(p.Constraints) != 1 || p.Constraints[0].Action != "derate the charge current" {
		t.Fatalf("decoded paragraph wrong: hash=%q constraints=%d", p.Hash, len(p.Constraints))
	}
}
