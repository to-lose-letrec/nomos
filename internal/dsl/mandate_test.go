package dsl

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestCanonicalizeAttributeSeparatorFold pins the CanonicalizeActor contract on
// the attribute axis: separator/case/whitespace fold ONLY, no synonym/stop-word
// strip. Surface variants of one attribute fold; genuinely different attributes
// stay distinct.
func TestCanonicalizeAttributeSeparatorFold(t *testing.T) {
	cases := []struct{ in, want string }{
		{"alert", "alert"},
		{"alert_code", "alert code"},
		{"alertCode", "alert code"},
		{"alert code", "alert code"},
		{"  Alert   Code  ", "alert code"},
		{"", ""},
	}
	for _, c := range cases {
		if got := CanonicalizeAttribute(c.in); got != c.want {
			t.Errorf("CanonicalizeAttribute(%q) = %q; want %q", c.in, got, c.want)
		}
	}
	if CanonicalizeAttribute("alert_code") != CanonicalizeAttribute("alertCode") {
		t.Error("separator-variant attributes must fold together")
	}
	// Distinct attributes must NOT fold (no synonym strip).
	if CanonicalizeAttribute("alert") == CanonicalizeAttribute("status") {
		t.Error("genuinely distinct attributes must stay distinct")
	}
}

// TestCanonicalizeValueSeparatorFold pins the value canon: separator (incl.
// hyphen) / case fold only. Separator-variant codes fold; distinct codes never.
func TestCanonicalizeValueSeparatorFold(t *testing.T) {
	cases := []struct{ in, want string }{
		{"illegal_parameter", "illegal parameter"},
		{"illegal-parameter", "illegal parameter"},
		{"illegalParameter", "illegal parameter"},
		{"illegal parameter", "illegal parameter"},
		{"", ""},
	}
	for _, c := range cases {
		if got := CanonicalizeValue(c.in); got != c.want {
			t.Errorf("CanonicalizeValue(%q) = %q; want %q", c.in, got, c.want)
		}
	}
	if CanonicalizeValue("illegal_parameter") != CanonicalizeValue("illegal-parameter") {
		t.Error("hyphen/underscore value surfaces must fold together")
	}
	// Two distinct alert codes must NEVER fold (the soundness-critical guard:
	// folding would MISS the contradiction).
	if CanonicalizeValue("illegal_parameter") == CanonicalizeValue("unsupported_extension") {
		t.Error("distinct alert codes must stay distinct")
	}
}

// TestNormalizeMandateDropsOnNonObligation proves the dsl-boundary guard: a
// mandate is meaningful only on an obligation; it is dropped on any other kind.
func TestNormalizeMandateDropsOnNonObligation(t *testing.T) {
	m := &ValueMandate{Attribute: "alert", Value: "illegal_parameter"}

	// Kept on an obligation.
	obl := Constraint{ID: "a", Kind: KindObligation, Mandate: m}
	if got := obl.NormalizeMandate(); got.Mandate == nil {
		t.Error("NormalizeMandate must keep a mandate on an obligation")
	}

	// Dropped on every other kind.
	for _, k := range []Kind{KindProhibition, KindPermission, KindTiming, KindMutualExclusion, KindValueDomain} {
		c := Constraint{ID: "a", Kind: k, Mandate: m}
		if got := c.NormalizeMandate(); got.Mandate != nil {
			t.Errorf("NormalizeMandate must drop a stray mandate on kind %q", k)
		}
	}

	// Idempotent and pure: nil mandate is a no-op; the input is not mutated.
	plain := Constraint{ID: "a", Kind: KindProhibition}
	if got := plain.NormalizeMandate(); got.Mandate != nil {
		t.Error("NormalizeMandate on a nil-mandate constraint must stay nil")
	}
	if obl.Mandate == nil {
		t.Error("NormalizeMandate must not mutate the receiver's Mandate pointer")
	}
}

// TestPrettyMandate pins the value-distinctness rendering: "<actor> must set
// <attribute> to <value> [when <when>]".
func TestPrettyMandate(t *testing.T) {
	uncond := Constraint{
		ID: "a", Kind: KindObligation, Actor: "the server",
		Mandate: &ValueMandate{Attribute: "alert", Value: "illegal_parameter"},
	}
	if got, want := Pretty(uncond), "the server must set alert to illegal_parameter."; got != want {
		t.Errorf("Pretty(unconditional mandate) = %q; want %q", got, want)
	}

	cond := Constraint{
		ID: "b", Kind: KindObligation, Actor: "the server",
		Mandate: &ValueMandate{Attribute: "alert", Value: "unsupported_extension"},
		When:    &Condition{Variable: "phase", Op: OpEq, Value: "negotiation"},
	}
	if got, want := Pretty(cond), "the server must set alert to unsupported_extension when phase == negotiation."; got != want {
		t.Errorf("Pretty(conditional mandate) = %q; want %q", got, want)
	}

	// Blank actor defaults to "the system" like the other kinds.
	blank := Constraint{
		ID: "c", Kind: KindObligation,
		Mandate: &ValueMandate{Attribute: "alert", Value: "illegal_parameter"},
	}
	if got, want := Pretty(blank), "the system must set alert to illegal_parameter."; got != want {
		t.Errorf("Pretty(blank-actor mandate) = %q; want %q", got, want)
	}
}

// TestSchemaMandateObject pins the schema's mandate object: its property set
// must match ValueMandate exactly and it must be strict
// (additionalProperties:false). The value-distinctness analogue of
// TestSchemaBoundObject.
func TestSchemaMandateObject(t *testing.T) {
	schema := map[string]any{}
	if err := json.Unmarshal([]byte(JSONSchema()), &schema); err != nil {
		t.Fatalf("JSONSchema parse: %v", err)
	}
	mandateSchema := schemaPropertyNames(t, schema,
		[]string{"properties", "constraints", "items", "properties", "mandate", "properties"})
	mandateStruct := jsonTagsOf(reflect.TypeOf(ValueMandate{}))
	assertSameSet(t, "ValueMandate", mandateStruct, mandateSchema)

	cur := any(schema)
	for _, seg := range []string{"properties", "constraints", "items", "properties", "mandate"} {
		cur = cur.(map[string]any)[seg]
	}
	mandateObj := cur.(map[string]any)
	if ap, ok := mandateObj["additionalProperties"].(bool); !ok || ap {
		t.Errorf("mandate object must set additionalProperties:false; got %v", mandateObj["additionalProperties"])
	}
}
