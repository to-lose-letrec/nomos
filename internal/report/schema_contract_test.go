package report

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

// schemaPaths walks a Go type that is serialized to JSON and returns the sorted
// set of dotted json-tag paths it produces (a slice element is marked "[]", a map
// value "{}"). It is the structural fingerprint of the wire contract: a renamed,
// added, or removed field changes the set. json:"-" fields are skipped;
// json.RawMessage and []byte are treated as opaque leaves.
func schemaPaths(t reflect.Type) []string {
	seen := map[reflect.Type]bool{}
	var out []string
	var walk func(t reflect.Type, prefix string)
	walk = func(t reflect.Type, prefix string) {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		switch t.Kind() {
		case reflect.Struct:
			if seen[t] {
				return
			}
			seen[t] = true
			defer delete(seen, t)
			for i := 0; i < t.NumField(); i++ {
				f := t.Field(i)
				if f.PkgPath != "" { // unexported
					continue
				}
				tag := f.Tag.Get("json")
				name := strings.Split(tag, ",")[0]
				if name == "-" {
					continue
				}
				if name == "" {
					name = f.Name
				}
				path := name
				if prefix != "" {
					path = prefix + "." + name
				}
				ft := f.Type
				// json.RawMessage / []byte are opaque leaves, not arrays of bytes.
				if ft == reflect.TypeOf([]byte(nil)) {
					out = append(out, path)
					continue
				}
				walk(ft, path)
			}
		case reflect.Slice, reflect.Array:
			elem := t.Elem()
			if elem.Kind() == reflect.Struct || elem.Kind() == reflect.Pointer {
				walk(elem, prefix+"[]")
			} else {
				out = append(out, prefix+"[]")
			}
		case reflect.Map:
			walk(t.Elem(), prefix+"{}")
		default:
			out = append(out, prefix)
		}
	}
	walk(t, "")
	sort.Strings(out)
	return out
}

// wantSchemaV1 is the FROZEN schema-v1 wire contract: the complete set of
// json-tag paths the /check (and /sessions) envelope emits. It is the public API
// integrators depend on (documented in docs/contract.md).
//
// CHANGING THIS LIST IS A DELIBERATE CONTRACT CHANGE. If this test fails:
//   - You ADDED a field: schema v1 is additive — a new ALWAYS-present field or an
//     omitempty addition is allowed within v1; add it here and to docs/contract.md.
//   - You RENAMED or REMOVED a field, or changed a type's shape: that BREAKS
//     existing consumers — bump SchemaVersion and document the migration in
//     docs/contract.md before updating this list.
//
// Never silence the test by blindly pasting the new set.
var wantSchemaV1 = []string{
	// all_decided + z3_present (below, sorted last): DELIBERATE ADDITIVE contract
	// extension within v1 (fields z3_present, all_decided) — 85 → 87 paths. Both
	// are ALWAYS-present booleans: the run's solver availability and whether every
	// solver check returned a definitive verdict. Additive per the policy above;
	// no consumer-visible field changed shape.
	"all_decided",
	"coverage_loss.distinct_dropped",
	"coverage_loss.high",
	"coverage_loss.threshold",
	"coverage_loss.total_paragraphs",
	"defects[].agreement_ratio",
	"defects[].confidence",
	"defects[].conflation",
	"defects[].conflation_reason",
	"defects[].constraint_ids[]",
	"defects[].defect_id",
	"defects[].explanation",
	"defects[].kind",
	"defects[].lifted_dsl[].action",
	"defects[].lifted_dsl[].actor",
	"defects[].lifted_dsl[].bound.op",
	"defects[].lifted_dsl[].bound.value",
	"defects[].lifted_dsl[].bound.var",
	"defects[].lifted_dsl[].excludes[]",
	"defects[].lifted_dsl[].id",
	"defects[].lifted_dsl[].kind",
	"defects[].lifted_dsl[].mandate.attribute",
	"defects[].lifted_dsl[].mandate.value",
	"defects[].lifted_dsl[].only_if",
	"defects[].lifted_dsl[].timing.bound",
	"defects[].lifted_dsl[].timing.max_sec",
	"defects[].lifted_dsl[].timing.min_sec",
	"defects[].lifted_dsl[].timing.trigger",
	"defects[].lifted_dsl[].when_all[].op",
	"defects[].lifted_dsl[].when_all[].value",
	"defects[].lifted_dsl[].when_all[].variable",
	"defects[].lifted_dsl[].when.op",
	"defects[].lifted_dsl[].when.value",
	"defects[].lifted_dsl[].when.variable",
	"defects[].paragraph_hashes[]",
	"defects[].source_spans[].end_line",
	"defects[].source_spans[].file",
	"defects[].source_spans[].start_line",
	"diagnostics[].advisory",
	"diagnostics[].detail",
	"diagnostics[].end_line",
	"diagnostics[].paragraph_hash",
	"diagnostics[].reason",
	"diagnostics[].source_file",
	"diagnostics[].start_line",
	"generated_at",
	"paragraphs[].advisory",
	"paragraphs[].detail",
	"paragraphs[].end_line",
	"paragraphs[].paragraph_hash",
	"paragraphs[].reason",
	"paragraphs[].source_file",
	"paragraphs[].start_line",
	"paragraphs[].verdict",
	"questions[].class",
	"questions[].constraint_id",
	"questions[].id",
	"questions[].kind",
	"questions[].options[].consequence",
	"questions[].options[].id",
	"questions[].options[].label",
	"questions[].options[].preview.changes[].after",
	"questions[].options[].preview.changes[].after_rendered",
	"questions[].options[].preview.changes[].before",
	"questions[].options[].preview.changes[].change_kind",
	"questions[].options[].preview.changes[].end_line",
	"questions[].options[].preview.changes[].file",
	"questions[].options[].preview.changes[].label",
	"questions[].options[].preview.changes[].start_line",
	"questions[].options[].resolution.move",
	"questions[].paragraph_hash",
	"questions[].rewrite.constraint_id",
	"questions[].rewrite.kind",
	"questions[].sides[].action",
	"questions[].sides[].constraint_id",
	"questions[].sides[].line",
	"questions[].sides[].paragraph_hash",
	"questions[].sides[].source_span.end_line",
	"questions[].sides[].source_span.file",
	"questions[].sides[].source_span.start_line",
	"questions[].source_spans[].end_line",
	"questions[].source_spans[].file",
	"questions[].source_spans[].start_line",
	"questions[].text",
	"questions[].would_yield_hashes[]",
	"schema_version",
	"z3_present",
}

// TestEnvelopeSchemaContract pins the schema-v1 wire contract: the JSONEnvelope's
// full field structure must match wantSchemaV1 exactly. Any drift is caught here
// so a schema change is a conscious, reviewed, version-gated decision rather than
// an accidental break of every downstream consumer.
func TestEnvelopeSchemaContract(t *testing.T) {
	got := schemaPaths(reflect.TypeOf(JSONEnvelope{}))
	want := append([]string(nil), wantSchemaV1...)
	sort.Strings(want)

	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("envelope schema drifted from the frozen v1 contract.\n"+
			"This BREAKS downstream consumers unless handled. See docs/contract.md and the\n"+
			"doc on wantSchemaV1 before updating.\n\n=== got (%d paths) ===\n%s\n",
			len(got), strings.Join(got, "\n"))
	}
}
