package answers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeTemp writes content to a fresh temp file under t.TempDir() and returns its
// path. The body is the answers JSON the loader will parse.
func writeTemp(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write temp answers file: %v", err)
	}
	return path
}

// TestLoadValidRoundTrips proves a well-formed answers file loads to a map whose
// every id maps to its recorded decision — one of the fixed vocabulary values.
func TestLoadValidRoundTrips(t *testing.T) {
	path := writeTemp(t, "answers.json", `{
		"q_aaaa1111bbbb2222": "confirm",
		"q_cccc3333dddd4444": "distinguish",
		"q_eeee5555ffff6666": "reword"
	}`)

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load valid file: unexpected error: %v", err)
	}
	want := map[string]string{
		"q_aaaa1111bbbb2222": "confirm",
		"q_cccc3333dddd4444": "distinguish",
		"q_eeee5555ffff6666": "reword",
	}
	if len(got) != len(want) {
		t.Fatalf("loaded %d entries, want %d: %+v", len(got), len(want), got)
	}
	for id, dec := range want {
		if got[id] != dec {
			t.Errorf("id %q: loaded decision %q, want %q", id, got[id], dec)
		}
	}
}

// TestLoadRejectsUnknownDecision is the validation contract: an out-of-vocabulary
// decision value is rejected at LOAD time (not silently carried), with an error
// naming BOTH the offending id and the bad value so the operator can fix the file.
func TestLoadRejectsUnknownDecision(t *testing.T) {
	const badID = "q_deadbeefdeadbeef"
	const badValue = "approve" // not in {confirm, distinguish, reword}
	path := writeTemp(t, "bad.json", `{"`+badID+`": "`+badValue+`"}`)

	_, err := Load(path)
	if err == nil {
		t.Fatal("Load must reject an unknown decision value, got nil error")
	}
	if !strings.Contains(err.Error(), badID) {
		t.Errorf("error must name the offending id %q: %v", badID, err)
	}
	if !strings.Contains(err.Error(), badValue) {
		t.Errorf("error must name the offending value %q: %v", badValue, err)
	}
}

// TestLoadMissingFileErrors proves a non-existent path is an error (a bad --answers
// path must surface, never silently read as "no answers").
func TestLoadMissingFileErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist.json")
	if _, err := Load(missing); err == nil {
		t.Fatal("Load of a missing file must error, got nil")
	}
}

// TestLoadMalformedJSONErrors proves a syntactically invalid file is a parse error,
// not a silent empty map.
func TestLoadMalformedJSONErrors(t *testing.T) {
	path := writeTemp(t, "malformed.json", `{"q_x": "confirm"`) // missing closing brace
	if _, err := Load(path); err == nil {
		t.Fatal("Load of malformed JSON must error, got nil")
	}
}

// TestLoadEmptyObject proves an empty {} file loads to a non-error, empty Answers
// (a file with no recorded decisions is valid — every question reads as unanswered).
func TestLoadEmptyObject(t *testing.T) {
	path := writeTemp(t, "empty.json", `{}`)
	a, err := Load(path)
	if err != nil {
		t.Fatalf("Load of empty object: unexpected error: %v", err)
	}
	if len(a) != 0 {
		t.Errorf("empty object must load to zero entries, got %d: %+v", len(a), a)
	}
	if a.Decision("q_anything") != "" {
		t.Errorf("Decision on an empty answers map must be \"\", got %q", a.Decision("q_anything"))
	}
}

// TestLoadTopLevelNullYieldsNilMapNoPanic covers a top-level null: a top-level
// JSON `null` unmarshals to a nil Answers map; Load must NOT error (null is not an
// invalid decision — the validation loop ranges over zero entries), and Decision on
// the nil map must return "" without panicking.
func TestLoadTopLevelNullYieldsNilMapNoPanic(t *testing.T) {
	path := writeTemp(t, "null.json", `null`)
	a, err := Load(path)
	if err != nil {
		t.Fatalf("Load of top-level null must not error: %v", err)
	}
	if a != nil {
		t.Errorf("top-level null must yield a nil Answers map, got %+v", a)
	}
	// The load-bearing assertion: no panic on a nil-map lookup, and "" is returned.
	if got := a.Decision("q_whatever"); got != "" {
		t.Errorf("Decision on a nil answers map must be \"\", got %q", got)
	}
}

// TestDecisionKnownVsAbsent locks the lookup contract: a recorded id returns its
// decision; an absent id returns "" (the unanswered case the gate treats as block).
func TestDecisionKnownVsAbsent(t *testing.T) {
	a := Answers{"q_known": "distinguish"}

	if got := a.Decision("q_known"); got != "distinguish" {
		t.Errorf("Decision for a known id = %q, want \"distinguish\"", got)
	}
	if got := a.Decision("q_absent"); got != "" {
		t.Errorf("Decision for an absent id = %q, want \"\" (unanswered)", got)
	}
}
