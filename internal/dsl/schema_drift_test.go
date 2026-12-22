package dsl

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// TestSchemaStructDriftGuard enforces parity between the hand-written
// JSONSchema() string and the reflective view of dsl.Paragraph and
// dsl.Constraint (with nested Condition and Timing). Any field added to
// the structs without a matching schema property — or any schema
// property that has no corresponding struct field — fails the test.
//
// This is a substitute for full schema autogeneration: no runtime
// dependency, but drift is caught at test time. When a real LLM gets
// wired in, this guard is what stops a silently-unconstrained field
// from leaking into structured-output prompts.
func TestSchemaStructDriftGuard(t *testing.T) {
	schema := map[string]any{}
	if err := json.Unmarshal([]byte(JSONSchema()), &schema); err != nil {
		t.Fatalf("JSONSchema parse: %v", err)
	}

	// Top-level: schema describes a Paragraph. Walk its properties.
	paragraphSchema := schemaPropertyNames(t, schema, []string{"properties"})
	paragraphStruct := jsonTagsOf(reflect.TypeOf(Paragraph{}))

	assertSameSet(t, "Paragraph", paragraphStruct, paragraphSchema)

	// Constraint nested under .properties.constraints.items.properties.
	constraintSchema := schemaPropertyNames(t, schema, []string{"properties", "constraints", "items", "properties"})
	constraintStruct := jsonTagsOf(reflect.TypeOf(Constraint{}))

	assertSameSet(t, "Constraint", constraintStruct, constraintSchema)

	// Condition nested under Constraint.when.properties.
	conditionSchema := schemaPropertyNames(t, schema, []string{"properties", "constraints", "items", "properties", "when", "properties"})
	conditionStruct := jsonTagsOf(reflect.TypeOf(Condition{}))

	assertSameSet(t, "Condition", conditionStruct, conditionSchema)

	// Timing nested under Constraint.timing.properties.
	timingSchema := schemaPropertyNames(t, schema, []string{"properties", "constraints", "items", "properties", "timing", "properties"})
	timingStruct := jsonTagsOf(reflect.TypeOf(Timing{}))

	assertSameSet(t, "Timing", timingStruct, timingSchema)
}

// TestSchemaKindEnum pins the schema's constraint `kind` enum to the exact
// set of Kind constants the package defines. Adding a Kind without widening
// the schema enum (or vice versa) fails here — the strict schema is what
// gates which kinds the LLM lift may emit, so the two must stay in lockstep.
func TestSchemaKindEnum(t *testing.T) {
	schema := map[string]any{}
	if err := json.Unmarshal([]byte(JSONSchema()), &schema); err != nil {
		t.Fatalf("JSONSchema parse: %v", err)
	}
	cur := any(schema)
	for _, seg := range []string{"properties", "constraints", "items", "properties", "kind"} {
		m, ok := cur.(map[string]any)
		if !ok {
			t.Fatalf("schema path to kind: segment %q is not an object", seg)
		}
		cur = m[seg]
	}
	enum, ok := cur.(map[string]any)["enum"].([]any)
	if !ok {
		t.Fatalf("kind.enum is not an array")
	}
	got := map[string]bool{}
	for _, v := range enum {
		got[v.(string)] = true
	}
	want := map[string]bool{
		string(KindObligation): true, string(KindProhibition): true,
		string(KindMutualExclusion): true, string(KindTiming): true,
		string(KindPermission): true, string(KindValueDomain): true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("schema kind enum drift: got %v, want %v", got, want)
	}
}

// TestSchemaBoundObject pins the schema's value-domain `bound` object: its
// property set must match the DomainBound struct exactly, it must be strict
// (additionalProperties:false), and its op enum must match the Op vocabulary.
// This is the value-domain analogue of the Condition/Timing drift checks above.
func TestSchemaBoundObject(t *testing.T) {
	schema := map[string]any{}
	if err := json.Unmarshal([]byte(JSONSchema()), &schema); err != nil {
		t.Fatalf("JSONSchema parse: %v", err)
	}

	boundSchema := schemaPropertyNames(t, schema,
		[]string{"properties", "constraints", "items", "properties", "bound", "properties"})
	boundStruct := jsonTagsOf(reflect.TypeOf(DomainBound{}))
	assertSameSet(t, "DomainBound", boundStruct, boundSchema)

	// additionalProperties:false on the bound object.
	cur := any(schema)
	for _, seg := range []string{"properties", "constraints", "items", "properties", "bound"} {
		cur = cur.(map[string]any)[seg]
	}
	boundObj := cur.(map[string]any)
	if ap, ok := boundObj["additionalProperties"].(bool); !ok || ap {
		t.Errorf("bound object must set additionalProperties:false; got %v", boundObj["additionalProperties"])
	}

	// op enum matches the Op vocabulary.
	opEnum, ok := boundObj["properties"].(map[string]any)["op"].(map[string]any)["enum"].([]any)
	if !ok {
		t.Fatalf("bound.op.enum is not an array")
	}
	gotOps := map[string]bool{}
	for _, v := range opEnum {
		gotOps[v.(string)] = true
	}
	wantOps := map[string]bool{
		string(OpEq): true, string(OpNe): true, string(OpLt): true,
		string(OpLe): true, string(OpGt): true, string(OpGe): true,
	}
	if !reflect.DeepEqual(gotOps, wantOps) {
		t.Errorf("bound op enum drift: got %v, want %v", gotOps, wantOps)
	}
}

// jsonTagsOf returns the set of json-tag names declared on the exported
// fields of t. Fields tagged json:"-" or with no json tag are skipped.
// The `omitempty` suffix is stripped before comparison.
func jsonTagsOf(t reflect.Type) map[string]bool {
	out := map[string]bool{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		raw := f.Tag.Get("json")
		if raw == "" || raw == "-" {
			continue
		}
		name := strings.Split(raw, ",")[0]
		if name == "" {
			continue
		}
		out[name] = true
	}
	return out
}

// schemaPropertyNames walks down the schema object following the path
// segments and returns the set of property names at the final
// `.properties` object. Fails the test if any path segment is missing
// or has an unexpected type.
func schemaPropertyNames(t *testing.T, schema map[string]any, path []string) map[string]bool {
	t.Helper()
	cur := any(schema)
	for i, seg := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			t.Fatalf("schema path %q: segment %d (%q) is not an object; got %T", strings.Join(path, "."), i, seg, cur)
		}
		next, ok := m[seg]
		if !ok {
			t.Fatalf("schema path %q: segment %d (%q) missing", strings.Join(path, "."), i, seg)
		}
		cur = next
	}
	final, ok := cur.(map[string]any)
	if !ok {
		t.Fatalf("schema path %q does not end at an object: %T", strings.Join(path, "."), cur)
	}
	out := map[string]bool{}
	for k := range final {
		out[k] = true
	}
	return out
}

func assertSameSet(t *testing.T, label string, structSet, schemaSet map[string]bool) {
	t.Helper()
	missingFromSchema := setDiff(structSet, schemaSet)
	missingFromStruct := setDiff(schemaSet, structSet)
	if len(missingFromSchema) > 0 {
		t.Errorf("%s: struct fields missing from JSONSchema(): %v", label, missingFromSchema)
	}
	if len(missingFromStruct) > 0 {
		t.Errorf("%s: schema properties missing from struct: %v", label, missingFromStruct)
	}
}

func setDiff(a, b map[string]bool) []string {
	var out []string
	for k := range a {
		if !b[k] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}
