package report

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func fixedNow() func() time.Time {
	return func() time.Time { return time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC) }
}

// TestJSONCleanRunDiagnostics asserts that a run with no diagnostics still
// carries the additive partiality channels: diagnostics marshals as [] (NOT
// null) and coverage_loss is a zeroed summary. A consumer reading the
// envelope by key needn't branch on presence.
func TestJSONCleanRunDiagnostics(t *testing.T) {
	var buf bytes.Buffer
	// Pass nil diagnostics to exercise the non-nil-empty-slice guard.
	if err := JSON(&buf, sampleDefects(), sampleDoc(), fixedNow(), nil, JSONCoverageLoss{}, nil, nil, nil, nil, nil, false, false); err != nil {
		t.Fatalf("JSON: %v", err)
	}
	raw := buf.String()

	// diagnostics must be [] not null in the raw bytes.
	if !strings.Contains(raw, `"diagnostics": []`) {
		t.Errorf("clean run: diagnostics should marshal as [], got: %s", raw)
	}
	if strings.Contains(raw, `"diagnostics": null`) {
		t.Errorf("clean run: diagnostics marshalled as null, must be []: %s", raw)
	}

	var env JSONEnvelope
	if err := json.Unmarshal(buf.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v\noutput: %s", err, raw)
	}
	if env.SchemaVersion != "v1" {
		t.Errorf("schema_version = %q, want v1", env.SchemaVersion)
	}
	if env.Diagnostics == nil {
		t.Errorf("diagnostics decoded as nil; want non-nil empty slice")
	}
	if len(env.Diagnostics) != 0 {
		t.Errorf("clean run: expected 0 diagnostics, got %d", len(env.Diagnostics))
	}
	// coverage_loss is zeroed on a clean run.
	want := JSONCoverageLoss{}
	if env.CoverageLoss != want {
		t.Errorf("clean run: coverage_loss = %+v, want zeroed %+v", env.CoverageLoss, want)
	}
	// The coverage_loss key is always present (never omitted).
	if !strings.Contains(raw, `"coverage_loss"`) {
		t.Errorf("clean run: coverage_loss key missing: %s", raw)
	}
	if !strings.Contains(raw, `"high": false`) {
		t.Errorf("clean run: coverage_loss.high should be false: %s", raw)
	}
}

// TestJSONMixedDiagnostics asserts that a genuine drop (advisory=false) and
// an advisory lift_incomplete (advisory=true) both marshal with all fields,
// and that a populated coverage_loss carries its four members.
func TestJSONMixedDiagnostics(t *testing.T) {
	diags := []JSONDiagnostic{
		{
			Reason:        "needs_classification",
			SourceFile:    "spec.md",
			StartLine:     7,
			EndLine:       9,
			Detail:        "no EARS pattern matched",
			ParagraphHash: "p3",
			Advisory:      false,
		},
		{
			Reason:        "lift_incomplete",
			SourceFile:    "spec.md",
			StartLine:     11,
			EndLine:       11,
			Detail:        "constraint partially lifted",
			ParagraphHash: "p4",
			Advisory:      true,
		},
	}
	cl := JSONCoverageLoss{
		TotalParagraphs: 4,
		DistinctDropped: 3,
		Threshold:       0.5,
		High:            true,
	}

	var buf bytes.Buffer
	if err := JSON(&buf, sampleDefects(), sampleDoc(), fixedNow(), diags, cl, nil, nil, nil, nil, nil, false, false); err != nil {
		t.Fatalf("JSON: %v", err)
	}
	raw := buf.String()

	var env JSONEnvelope
	if err := json.Unmarshal(buf.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v\noutput: %s", err, raw)
	}
	if len(env.Diagnostics) != 2 {
		t.Fatalf("expected 2 diagnostics, got %d", len(env.Diagnostics))
	}

	drop := env.Diagnostics[0]
	if drop.Reason != "needs_classification" || drop.SourceFile != "spec.md" ||
		drop.StartLine != 7 || drop.EndLine != 9 || drop.Detail != "no EARS pattern matched" ||
		drop.ParagraphHash != "p3" || drop.Advisory != false {
		t.Errorf("drop diagnostic round-tripped wrong: %+v", drop)
	}

	adv := env.Diagnostics[1]
	if adv.Reason != "lift_incomplete" || adv.Advisory != true || adv.StartLine != 11 || adv.EndLine != 11 {
		t.Errorf("advisory diagnostic round-tripped wrong: %+v", adv)
	}

	// All fields present in raw JSON for the drop entry.
	for _, frag := range []string{
		`"reason": "needs_classification"`,
		`"source_file": "spec.md"`,
		`"start_line": 7`,
		`"end_line": 9`,
		`"detail": "no EARS pattern matched"`,
		`"paragraph_hash": "p3"`,
		`"advisory": false`,
		`"advisory": true`,
	} {
		if !strings.Contains(raw, frag) {
			t.Errorf("raw JSON missing fragment %q: %s", frag, raw)
		}
	}

	// coverage_loss fully populated.
	if env.CoverageLoss != cl {
		t.Errorf("coverage_loss = %+v, want %+v", env.CoverageLoss, cl)
	}
	for _, frag := range []string{
		`"total_paragraphs": 4`,
		`"distinct_dropped": 3`,
		`"threshold": 0.5`,
		`"high": true`,
	} {
		if !strings.Contains(raw, frag) {
			t.Errorf("raw JSON missing coverage_loss fragment %q: %s", frag, raw)
		}
	}
}

// TestJSONDefectsBytesUnchanged is the BACK-COMPAT guard: for a fixed defects
// input, the bytes of the "defects" array are byte-identical whether or not
// the new diagnostics/coverage_loss channels carry data. The new keys are
// additive; they must not perturb the existing defects serialization.
func TestJSONDefectsBytesUnchanged(t *testing.T) {
	extractDefects := func(diags []JSONDiagnostic, cl JSONCoverageLoss) string {
		var buf bytes.Buffer
		if err := JSON(&buf, sampleDefects(), sampleDoc(), fixedNow(), diags, cl, nil, nil, nil, nil, nil, false, false); err != nil {
			t.Fatalf("JSON: %v", err)
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(buf.Bytes(), &raw); err != nil {
			t.Fatalf("unmarshal: %v\noutput: %s", err, buf.String())
		}
		d, ok := raw["defects"]
		if !ok {
			t.Fatalf("envelope missing defects key: %s", buf.String())
		}
		return string(d)
	}

	clean := extractDefects(nil, JSONCoverageLoss{})
	withDiags := extractDefects(
		[]JSONDiagnostic{{Reason: "needs_classification", StartLine: 1, EndLine: 1}},
		JSONCoverageLoss{TotalParagraphs: 2, DistinctDropped: 2, Threshold: 0.5, High: true},
	)
	if clean != withDiags {
		t.Errorf("defects bytes changed when diagnostics added:\nclean:     %s\nwithDiags: %s", clean, withDiags)
	}

	// And the defects array is non-empty for the fixture (guards the test
	// against trivially comparing two empty strings).
	if !strings.Contains(clean, `"kind": "contradiction"`) {
		t.Errorf("defects fixture unexpectedly empty: %s", clean)
	}
}
