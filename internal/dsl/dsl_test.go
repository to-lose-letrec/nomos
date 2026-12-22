package dsl

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNormalizeUnit(t *testing.T) {
	cases := []struct {
		value int
		unit  string
		want  int
		ok    bool
	}{
		{30, "s", 30, true},
		{500, "ms", 0, true}, // truncates; sub-second timings collapse to 0
		{2, "min", 120, true},
		{1, "h", 3600, true},
		{1, "d", 86400, true},
		{7, "days", 7 * 86400, true},
		{1, "fortnight", 0, false},
	}
	for _, c := range cases {
		got, ok := NormalizeUnit(c.value, c.unit)
		if ok != c.ok || got != c.want {
			t.Errorf("NormalizeUnit(%d, %q) = (%d, %v); want (%d, %v)", c.value, c.unit, got, ok, c.want, c.ok)
		}
	}
}

func TestPrettyObligationWithTiming(t *testing.T) {
	thirty := 30
	c := Constraint{
		ID:     "p1:0",
		Kind:   KindObligation,
		Actor:  "the system",
		Action: "issue a token",
		When:   &Condition{Variable: "user_signed_in", Op: OpEq, Value: "true"},
		Timing: &Timing{Bound: BoundWithin, MaxSec: &thirty, Trigger: "sign-in"},
	}
	got := Pretty(c)
	want := "When user_signed_in == true, the system shall issue a token within 30 seconds of sign-in."
	if got != want {
		t.Errorf("Pretty(...) = %q; want %q", got, want)
	}
}

func TestPrettyProhibition(t *testing.T) {
	c := Constraint{
		ID:     "p2:0",
		Kind:   KindProhibition,
		Actor:  "the system",
		Action: "log the password",
	}
	got := Pretty(c)
	want := "the system shall not log the password."
	if got != want {
		t.Errorf("Pretty(...) = %q; want %q", got, want)
	}
}

func TestPrettyPermission(t *testing.T) {
	c := Constraint{
		ID:     "p3:0",
		Kind:   KindPermission,
		Actor:  "the server",
		Action: "advertise the extension",
		When:   &Condition{Variable: "negotiated", Op: OpEq, Value: "true"},
	}
	got := Pretty(c)
	want := "When negotiated == true, the server may advertise the extension."
	if got != want {
		t.Errorf("Pretty(...) = %q; want %q", got, want)
	}
}

// TestPermissionRoundTrip ensures a permission constraint survives a JSON
// round-trip with its Kind and shared fields intact. Permission adds no
// fields of its own — it reuses Actor/Action/When exactly as obligation and
// prohibition do — so this guards the new Kind tag against drift.
func TestPermissionRoundTrip(t *testing.T) {
	c := Constraint{
		ID:     "perm.md:0:0",
		Kind:   KindPermission,
		Actor:  "the client",
		Action: "request compression",
		When:   &Condition{Variable: "supported", Op: OpEq, Value: "true"},
	}
	bytes, err := json.Marshal(c)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got Constraint
	if err := json.Unmarshal(bytes, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Kind != KindPermission {
		t.Errorf("kind lost in round-trip: got %q, want %q", got.Kind, KindPermission)
	}
	if got.Actor != c.Actor || got.Action != c.Action {
		t.Errorf("actor/action drift: %+v", got)
	}
	if got.When == nil || got.When.Variable != "supported" {
		t.Errorf("when lost in round-trip: %+v", got.When)
	}
}

func TestPrettyValueDomain(t *testing.T) {
	c := Constraint{
		ID:    "p4:0",
		Kind:  KindValueDomain,
		Bound: &DomainBound{Var: "serialNumber", Op: OpGe, Value: "1"},
	}
	got := Pretty(c)
	want := "serialNumber must be >= 1."
	if got != want {
		t.Errorf("Pretty(...) = %q; want %q", got, want)
	}
}

// TestValueDomainRoundTrip ensures a domain constraint survives a JSON
// round-trip with its Kind and DomainBound (carried under the json:"bound" tag)
// intact. This guards the new Kind tag and the dedicated bound carrier against
// drift.
func TestValueDomainRoundTrip(t *testing.T) {
	c := Constraint{
		ID:    "pkix.md:0:0",
		Kind:  KindValueDomain,
		Bound: &DomainBound{Var: "serialNumber", Op: OpGe, Value: "1"},
	}
	bytes, err := json.Marshal(c)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(bytes), `"bound"`) {
		t.Errorf("bound field not serialized under json tag %q: %s", "bound", bytes)
	}
	var got Constraint
	if err := json.Unmarshal(bytes, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Kind != KindValueDomain {
		t.Errorf("kind lost in round-trip: got %q, want %q", got.Kind, KindValueDomain)
	}
	if got.Bound == nil {
		t.Fatalf("bound lost in round-trip: %+v", got)
	}
	if got.Bound.Var != c.Bound.Var || got.Bound.Op != c.Bound.Op || got.Bound.Value != c.Bound.Value {
		t.Errorf("bound payload drift: got %+v, want %+v", got.Bound, c.Bound)
	}
}

func TestPrettyDuration(t *testing.T) {
	cases := []struct {
		sec  int
		want string
	}{
		{30, "30 seconds"},
		{120, "2 minutes"},
		{3600, "1 hour"},
		{86400, "1 day"},
		{90, "90 seconds"}, // not a whole minute
	}
	for _, c := range cases {
		if got := prettyDuration(c.sec); got != c.want {
			t.Errorf("prettyDuration(%d) = %q; want %q", c.sec, got, c.want)
		}
	}
}

// TestDocumentRoundTrip ensures the Document type round-trips through JSON
// without losing fields. This guards against accidental json:"-" or missing
// tags after edits.
func TestDocumentRoundTrip(t *testing.T) {
	thirty := 30
	doc := Document{
		SchemaVersion: SchemaVersion,
		SourceFile:    "spec.md",
		Paragraphs: []Paragraph{
			{
				Hash:       "abc123",
				SourceFile: "spec.md",
				StartLine:  1,
				EndLine:    3,
				Text:       "When a user signs in, the system shall issue a token within 30 seconds.",
				Constraints: []Constraint{
					{
						ID:     "abc123:0",
						Kind:   KindObligation,
						Actor:  "the system",
						Action: "issue a token",
						When:   &Condition{Variable: "user_signed_in", Op: OpEq, Value: "true"},
						Timing: &Timing{Bound: BoundWithin, MaxSec: &thirty, Trigger: "sign-in"},
					},
				},
			},
		},
	}
	bytes, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got Document
	if err := json.Unmarshal(bytes, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.SchemaVersion != SchemaVersion {
		t.Errorf("schema version lost: %q", got.SchemaVersion)
	}
	if len(got.Paragraphs) != 1 || len(got.Paragraphs[0].Constraints) != 1 {
		t.Fatalf("structural drift in round-trip: %+v", got)
	}
	if got.Paragraphs[0].SourceFile != "spec.md" {
		t.Errorf("paragraph SourceFile lost in round-trip: %q", got.Paragraphs[0].SourceFile)
	}
	c := got.Paragraphs[0].Constraints[0]
	if c.Kind != KindObligation || c.Timing == nil || c.Timing.MaxSec == nil || *c.Timing.MaxSec != 30 {
		t.Errorf("constraint payload lost: %+v", c)
	}
}

func TestJSONSchemaIsValidJSON(t *testing.T) {
	// We don't validate the schema semantically here — that requires a JSON
	// Schema validator library. We just ensure it parses, which catches the
	// common mistake of breaking the schema string with a bad edit.
	var v any
	if err := json.Unmarshal([]byte(JSONSchema()), &v); err != nil {
		t.Fatalf("JSONSchema does not parse: %v", err)
	}
}

// TestNormalizeOnlyIf pins the dsl-boundary normalization (design resolution 4):
// OnlyIf is kept ONLY on a conditional (When != nil) obligation/prohibition and
// dropped for every other Kind and whenever When == nil, so a stray only_if:true
// can never reach the lowering and manufacture a false contrapositive.
func TestNormalizeOnlyIf(t *testing.T) {
	when := &Condition{Variable: "c", Op: OpEq, Value: "true"}
	cases := []struct {
		name string
		in   Constraint
		want bool
	}{
		{"obligation+when kept", Constraint{Kind: KindObligation, When: when, OnlyIf: true}, true},
		{"prohibition+when dropped (obligation-only)", Constraint{Kind: KindProhibition, When: when, OnlyIf: true}, false},
		{"obligation no-when dropped", Constraint{Kind: KindObligation, OnlyIf: true}, false},
		{"permission dropped", Constraint{Kind: KindPermission, When: when, OnlyIf: true}, false},
		{"timing dropped", Constraint{Kind: KindTiming, When: when, OnlyIf: true}, false},
		{"mutex dropped", Constraint{Kind: KindMutualExclusion, When: when, OnlyIf: true}, false},
		{"domain dropped", Constraint{Kind: KindValueDomain, When: when, OnlyIf: true}, false},
		{"already-false untouched", Constraint{Kind: KindObligation, When: when, OnlyIf: false}, false},
	}
	for _, c := range cases {
		if got := c.in.NormalizeOnlyIf().OnlyIf; got != c.want {
			t.Errorf("%s: NormalizeOnlyIf().OnlyIf = %v; want %v", c.name, got, c.want)
		}
		// Idempotent: normalizing twice is the same as once.
		once := c.in.NormalizeOnlyIf()
		if once.NormalizeOnlyIf().OnlyIf != once.OnlyIf {
			t.Errorf("%s: NormalizeOnlyIf is not idempotent", c.name)
		}
	}
}

// TestOnlyIfRoundTrip proves only_if survives JSON marshal/unmarshal and is
// omitted when false (the omitempty contract).
func TestOnlyIfRoundTrip(t *testing.T) {
	c := Constraint{
		ID: "x", Kind: KindObligation, Actor: "server", Action: "respond",
		When: &Condition{Variable: "want_reply", Op: OpEq, Value: "true"}, OnlyIf: true,
	}
	bs, err := json.Marshal(c)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(bs), `"only_if":true`) {
		t.Errorf("marshalled constraint missing only_if:true: %s", bs)
	}
	var back Constraint
	if err := json.Unmarshal(bs, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !back.OnlyIf {
		t.Errorf("only_if did not round-trip: %+v", back)
	}

	// omitempty: a false OnlyIf is omitted entirely.
	c.OnlyIf = false
	bs, _ = json.Marshal(c)
	if strings.Contains(string(bs), "only_if") {
		t.Errorf("only_if:false must be omitted (omitempty): %s", bs)
	}
}

// condsEqual compares two condition slices by value (nil and empty are equal).
func condsEqual(a, b []Condition) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestNormalizeWhenAll pins each WhenAll dsl-boundary rule:
// When+WhenAll mutual exclusion (fold When into WhenAll), kind-gating, dedup,
// and the 1-element→When / 0-element→nil collapse that keeps single-condition
// paths byte-identical.
func TestNormalizeWhenAll(t *testing.T) {
	a := Condition{Variable: "size", Op: OpLt, Value: "1048576"}
	b := Condition{Variable: "cache_control", Op: OpNe, Value: "no_store"}
	when := Condition{Variable: "trigger", Op: OpEq, Value: "true"}

	cases := []struct {
		name        string
		in          Constraint
		wantWhen    *Condition  // expected When after normalization (nil if none)
		wantWhenAll []Condition // expected WhenAll after normalization (nil/empty if none)
	}{
		{
			name:        "two-atom obligation kept as WhenAll",
			in:          Constraint{Kind: KindObligation, WhenAll: []Condition{a, b}},
			wantWhen:    nil,
			wantWhenAll: []Condition{a, b},
		},
		{
			name:        "two-atom prohibition kept as WhenAll",
			in:          Constraint{Kind: KindProhibition, WhenAll: []Condition{a, b}},
			wantWhen:    nil,
			wantWhenAll: []Condition{a, b},
		},
		{
			name:        "single-element WhenAll collapses to When",
			in:          Constraint{Kind: KindObligation, WhenAll: []Condition{a}},
			wantWhen:    &a,
			wantWhenAll: nil,
		},
		{
			name:        "empty WhenAll becomes nil",
			in:          Constraint{Kind: KindObligation, WhenAll: []Condition{}},
			wantWhen:    nil,
			wantWhenAll: nil,
		},
		{
			name:        "duplicate atoms deduped",
			in:          Constraint{Kind: KindObligation, WhenAll: []Condition{a, b, a}},
			wantWhen:    nil,
			wantWhenAll: []Condition{a, b},
		},
		{
			name:        "all-duplicate atoms collapse to single When",
			in:          Constraint{Kind: KindObligation, WhenAll: []Condition{a, a, a}},
			wantWhen:    &a,
			wantWhenAll: nil,
		},
		{
			name:        "When+WhenAll folds When into WhenAll[0]",
			in:          Constraint{Kind: KindObligation, When: &when, WhenAll: []Condition{a, b}},
			wantWhen:    nil,
			wantWhenAll: []Condition{when, a, b},
		},
		{
			name:        "When+WhenAll where fold dedups back to single When",
			in:          Constraint{Kind: KindObligation, When: &a, WhenAll: []Condition{a}},
			wantWhen:    &a,
			wantWhenAll: nil,
		},
		{
			name:        "permission drops WhenAll",
			in:          Constraint{Kind: KindPermission, WhenAll: []Condition{a, b}},
			wantWhen:    nil,
			wantWhenAll: nil,
		},
		{
			name:        "timing drops WhenAll",
			in:          Constraint{Kind: KindTiming, WhenAll: []Condition{a, b}},
			wantWhen:    nil,
			wantWhenAll: nil,
		},
		{
			name:        "mutex drops WhenAll",
			in:          Constraint{Kind: KindMutualExclusion, WhenAll: []Condition{a, b}},
			wantWhen:    nil,
			wantWhenAll: nil,
		},
		{
			name:        "domain drops WhenAll",
			in:          Constraint{Kind: KindValueDomain, WhenAll: []Condition{a, b}},
			wantWhen:    nil,
			wantWhenAll: nil,
		},
		{
			name:        "permission with When+WhenAll: fold then kind-drop loses both",
			in:          Constraint{Kind: KindPermission, When: &when, WhenAll: []Condition{a}},
			wantWhen:    nil,
			wantWhenAll: nil,
		},
		{
			name:        "no antecedent untouched",
			in:          Constraint{Kind: KindObligation},
			wantWhen:    nil,
			wantWhenAll: nil,
		},
		{
			name:        "plain When (no WhenAll) untouched",
			in:          Constraint{Kind: KindObligation, When: &when},
			wantWhen:    &when,
			wantWhenAll: nil,
		},
	}

	for _, c := range cases {
		got := c.in.NormalizeWhenAll()
		// Compare When by value (pointer identity is irrelevant).
		switch {
		case got.When == nil && c.wantWhen != nil:
			t.Errorf("%s: When = nil; want %+v", c.name, *c.wantWhen)
		case got.When != nil && c.wantWhen == nil:
			t.Errorf("%s: When = %+v; want nil", c.name, *got.When)
		case got.When != nil && c.wantWhen != nil && *got.When != *c.wantWhen:
			t.Errorf("%s: When = %+v; want %+v", c.name, *got.When, *c.wantWhen)
		}
		if !condsEqual(got.WhenAll, c.wantWhenAll) {
			t.Errorf("%s: WhenAll = %+v; want %+v", c.name, got.WhenAll, c.wantWhenAll)
		}

		// Idempotent: normalizing the result again changes nothing.
		twice := got.NormalizeWhenAll()
		if !condsEqual(twice.WhenAll, got.WhenAll) {
			t.Errorf("%s: NormalizeWhenAll not idempotent (WhenAll): %+v vs %+v", c.name, twice.WhenAll, got.WhenAll)
		}
		switch {
		case (twice.When == nil) != (got.When == nil):
			t.Errorf("%s: NormalizeWhenAll not idempotent (When presence)", c.name)
		case twice.When != nil && got.When != nil && *twice.When != *got.When:
			t.Errorf("%s: NormalizeWhenAll not idempotent (When value): %+v vs %+v", c.name, *twice.When, *got.When)
		}
	}
}

// TestWhenAllRoundTrip proves when_all survives JSON marshal/unmarshal and is
// omitted when empty (the omitempty contract), so a single-condition constraint
// carrying no WhenAll serializes byte-identically to before this field existed.
func TestWhenAllRoundTrip(t *testing.T) {
	c := Constraint{
		ID: "x", Kind: KindObligation, Actor: "gateway", Action: "cache",
		WhenAll: []Condition{
			{Variable: "size", Op: OpLt, Value: "1048576"},
			{Variable: "cache_control", Op: OpNe, Value: "no_store"},
		},
	}
	bs, err := json.Marshal(c)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(bs), `"when_all":`) {
		t.Errorf("marshalled constraint missing when_all: %s", bs)
	}
	var back Constraint
	if err := json.Unmarshal(bs, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !condsEqual(back.WhenAll, c.WhenAll) {
		t.Errorf("when_all did not round-trip: %+v", back.WhenAll)
	}

	// omitempty: an empty/nil WhenAll is omitted entirely.
	c.WhenAll = nil
	bs, _ = json.Marshal(c)
	if strings.Contains(string(bs), "when_all") {
		t.Errorf("nil when_all must be omitted (omitempty): %s", bs)
	}
}
