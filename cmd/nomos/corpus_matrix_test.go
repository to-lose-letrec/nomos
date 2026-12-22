package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/corpusgen"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// matrixTestCount keeps the per-flavor batch small so the 12-flavor sweep stays
// fast under `go test`, while remaining large enough that recall/FP claims are
// not a one-spec artifact. The CLI shells out to the same FlavorMatrix the
// internal regression exercises at scale; here we assert the CLI WIRING (flags,
// formats, exit codes, surfacing) rather than re-proving detection soundness.
const matrixTestCount = 20

// TestCorpusMatrixTextSound runs `corpus matrix` in text mode over all flavors
// and, when z3 is present, asserts every flavor row reports recall 1.000 with 0
// FP / 0 FN on contradictions. Gated on solve.Available so it skips cleanly on a
// z3-less box rather than reading an all-unscored matrix as real soundness.
func TestCorpusMatrixTextSound(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the matrix text-soundness assertions need the live solver")
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{"corpus", "matrix",
		"--count=" + itoa(matrixTestCount),
		"--seed=1",
	}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("corpus matrix exit = %d, want %d; stderr:\n%s", code, exitOK, stderr.String())
	}

	out := stdout.String()
	if !strings.Contains(out, "precision") || !strings.Contains(out, "recall") {
		t.Fatalf("text matrix missing table header; got:\n%s", out)
	}
	// With z3 present no batch should be unscored, so the partial-scores note
	// must NOT appear — otherwise the rows below are not real 0/0-safe numbers.
	if strings.Contains(out, "z3 unavailable") {
		t.Fatalf("text matrix reports z3 unavailable but solve.Available() is true; got:\n%s", out)
	}

	// Parse each flavor row and assert recall 1.000 / 0 cFP / 0 cFN. The row
	// shape (formatCorpusMatrixText): label specs cTP cFP cFN precision recall
	// gTP gFP gFN.
	rows := parseMatrixTextRows(t, out)
	for _, flavor := range corpusgen.AllScorableFlavors {
		r, ok := rows[flavor]
		if !ok {
			t.Errorf("flavor %q missing a row in text output:\n%s", flavor, out)
			continue
		}
		if r.specs == 0 {
			t.Errorf("flavor %q: specs = 0 (batch left unscored?)", flavor)
		}
		if r.recall != "1.000" {
			t.Errorf("flavor %q: recall = %s, want 1.000 (row %+v)", flavor, r.recall, r)
		}
		if r.cFP != 0 {
			t.Errorf("flavor %q: contradiction FP = %d, want 0 (row %+v)", flavor, r.cFP, r)
		}
		if r.cFN != 0 {
			t.Errorf("flavor %q: contradiction FN = %d, want 0 (row %+v)", flavor, r.cFN, r)
		}
	}

	// And the OVERALL summary line must be present and equally sound.
	if o, ok := rows["OVERALL"]; !ok {
		t.Errorf("text matrix missing OVERALL summary row:\n%s", out)
	} else if o.recall != "1.000" || o.cFP != 0 || o.cFN != 0 {
		t.Errorf("OVERALL row not sound: recall=%s cFP=%d cFN=%d (want 1.000/0/0)", o.recall, o.cFP, o.cFN)
	}
}

// TestCorpusMatrixGatePasses asserts the release soundness gate (`--gate`) exits
// exitOK on the deterministic matrix (0 FP / 0 FN across all flavors) and prints
// the PASSED line to stderr. This pins the gate that CI/release scripts use to
// assert the detection-soundness invariant by exit code. Gated on z3, since the
// gate FAILS by design when the solver is absent (an unscored matrix cannot
// certify soundness — see corpusMatrixGate).
func TestCorpusMatrixGatePasses(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the soundness gate needs the live solver (it fails closed without it)")
	}
	var stdout, stderr bytes.Buffer
	code := run([]string{"corpus", "matrix", "--gate", "--count=" + itoa(matrixTestCount), "--seed=1"}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("corpus matrix --gate exit = %d, want %d (soundness regressed); stderr:\n%s", code, exitOK, stderr.String())
	}
	if !strings.Contains(stderr.String(), "soundness gate PASSED") {
		t.Errorf("expected the PASSED line on stderr, got:\n%s", stderr.String())
	}
}

// matrixTextRow is one parsed text-table row.
type matrixTextRow struct {
	flavor            string
	specs             int
	cTP, cFP, cFN     int
	precision, recall string
	gTP, gFP, gFN     int
}

// parseMatrixTextRows parses formatCorpusMatrixText output into a flavor->row
// map, skipping the header line. precision/recall are kept as the literal
// rendered strings ("1.000") so the test asserts the exact formatted value the
// operator reads, not a re-derived float.
func parseMatrixTextRows(t *testing.T, out string) map[string]matrixTextRow {
	t.Helper()
	rows := map[string]matrixTextRow{}
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		fields := strings.Fields(line)
		// header has non-numeric "specs"/"cTP" tokens; note lines start with
		// "note:". A data row has exactly 10 fields, field[0] the label.
		if len(fields) != 10 {
			continue
		}
		if fields[1] == "specs" {
			continue // header
		}
		rows[fields[0]] = matrixTextRow{
			flavor:    fields[0],
			specs:     atoiT(t, fields[1]),
			cTP:       atoiT(t, fields[2]),
			cFP:       atoiT(t, fields[3]),
			cFN:       atoiT(t, fields[4]),
			precision: fields[5],
			recall:    fields[6],
			gTP:       atoiT(t, fields[7]),
			gFP:       atoiT(t, fields[8]),
			gFN:       atoiT(t, fields[9]),
		}
	}
	return rows
}

// TestCorpusMatrixJSONRoundTrips decodes the emitted --format json and asserts
// it carries the snake_case flavor map (each with a contradiction confusion
// matrix + gap + skipped_z3) and an overall. This shape check needs no z3: the
// structure must be well-formed even when batches are unscored.
func TestCorpusMatrixJSONRoundTrips(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"corpus", "matrix",
		"--count=" + itoa(matrixTestCount),
		"--seed=1",
		"--format=json",
		"--flavors=modal,antonym",
	}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("corpus matrix --format json exit = %d, want %d; stderr:\n%s", code, exitOK, stderr.String())
	}

	// Decode into a typed mirror of corpusMatrixJSON to assert the keys exist
	// and are snake_case (json tags would error/zero if a key were renamed).
	type kind struct {
		TP        int     `json:"tp"`
		FP        int     `json:"fp"`
		FN        int     `json:"fn"`
		Precision float64 `json:"precision"`
		Recall    float64 `json:"recall"`
	}
	type flavor struct {
		Specs         int  `json:"specs"`
		Contradiction kind `json:"contradiction"`
		Gap           kind `json:"gap"`
		SkippedZ3     bool `json:"skipped_z3"`
	}
	var decoded struct {
		Flavors map[string]flavor `json:"flavors"`
		Overall flavor            `json:"overall"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
		t.Fatalf("emitted matrix JSON does not decode: %v\nraw:\n%s", err, stdout.String())
	}

	for _, want := range []string{"modal", "antonym"} {
		if _, ok := decoded.Flavors[want]; !ok {
			t.Errorf("flavors map missing %q; got keys %v", want, keysOf(decoded.Flavors))
		}
	}
	if len(decoded.Flavors) != 2 {
		t.Errorf("flavors map has %d entries, want 2 (--flavors subset not honoured): %v",
			len(decoded.Flavors), keysOf(decoded.Flavors))
	}

	// Guard against silent key drift: marshal back and assert the snake_case
	// keys are literally present in the raw bytes.
	raw := stdout.String()
	for _, key := range []string{`"flavors"`, `"overall"`, `"contradiction"`, `"gap"`, `"skipped_z3"`, `"precision"`, `"recall"`, `"tp"`, `"fp"`, `"fn"`} {
		if !strings.Contains(raw, key) {
			t.Errorf("matrix JSON missing expected snake_case key %s; raw:\n%s", key, raw)
		}
	}

	// Overall must aggregate the two flavors' spec counts.
	wantSpecs := decoded.Flavors["modal"].Specs + decoded.Flavors["antonym"].Specs
	if decoded.Overall.Specs != wantSpecs {
		t.Errorf("overall.specs = %d, want %d (sum of the two flavors)", decoded.Overall.Specs, wantSpecs)
	}

	// When z3 is present, assert the subset is actually sound (recall 1.0,
	// 0 FP). Skipped otherwise so the shape check above still runs everywhere.
	if solve.Available() {
		if decoded.Overall.SkippedZ3 {
			t.Fatalf("solve.Available() true but JSON overall.skipped_z3 set; raw:\n%s", raw)
		}
		for name, f := range decoded.Flavors {
			if f.Specs == 0 {
				t.Errorf("flavor %q: specs = 0 with z3 present", name)
			}
			if f.Contradiction.Recall != 1.0 {
				t.Errorf("flavor %q: contradiction recall = %v, want 1.0", name, f.Contradiction.Recall)
			}
			if f.Contradiction.FP != 0 || f.Gap.FP != 0 {
				t.Errorf("flavor %q: FP cFP=%d gFP=%d, want 0/0", name, f.Contradiction.FP, f.Gap.FP)
			}
			if f.Contradiction.FN != 0 {
				t.Errorf("flavor %q: contradiction FN = %d, want 0", name, f.Contradiction.FN)
			}
		}
	}
}

// TestCorpusMatrixFlavorSubset asserts a valid --flavors subset restricts the
// scored set to exactly those flavors (and no more). No z3 required: the flavor
// set is fixed by the CLI flag parse, independent of the solver.
func TestCorpusMatrixFlavorSubset(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"corpus", "matrix",
		"--count=" + itoa(matrixTestCount),
		"--format=json",
		"--flavors=modal,antonym",
	}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("corpus matrix subset exit = %d, want %d; stderr:\n%s", code, exitOK, stderr.String())
	}
	var decoded struct {
		Flavors map[string]json.RawMessage `json:"flavors"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
		t.Fatalf("decode: %v\nraw:\n%s", err, stdout.String())
	}
	got := keysOf(decoded.Flavors)
	if len(got) != 2 {
		t.Fatalf("subset scored %d flavors, want exactly 2: %v", len(got), got)
	}
	for _, want := range []string{"modal", "antonym"} {
		if _, ok := decoded.Flavors[want]; !ok {
			t.Errorf("subset missing requested flavor %q; got %v", want, got)
		}
	}
}

// TestCorpusMatrixInvalidFlavor asserts an unknown flavor name is a usage error
// (exit 2) rather than silently scoring nothing. Error path: no z3 needed.
func TestCorpusMatrixInvalidFlavor(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"corpus", "matrix", "--flavors=modal,bogusflavor"}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("invalid --flavors exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "unknown --flavors entry") {
		t.Errorf("stderr missing unknown-flavor message; got:\n%s", stderr.String())
	}
}

// TestCorpusMatrixEmptyFlavorList asserts a --flavors value that resolves to no
// valid flavors (e.g. all whitespace/commas) is a usage error, not an empty run.
func TestCorpusMatrixEmptyFlavorList(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"corpus", "matrix", "--flavors= , , "}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("empty --flavors exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "no valid flavors") {
		t.Errorf("stderr missing no-valid-flavors message; got:\n%s", stderr.String())
	}
}

// TestCorpusMatrixUnknownFormat asserts an unrecognized --format is a usage
// error (exit 2). Error path: no z3 needed.
func TestCorpusMatrixUnknownFormat(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"corpus", "matrix", "--format=yaml"}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("unknown --format exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "unknown --format") {
		t.Errorf("stderr missing unknown-format message; got:\n%s", stderr.String())
	}
}

// TestCorpusMatrixNegativeCount asserts a negative --count is a usage error
// (exit 2). Error path: no z3 needed.
func TestCorpusMatrixNegativeCount(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"corpus", "matrix", "--count=-1"}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("negative --count exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "invalid --count") {
		t.Errorf("stderr missing invalid-count message; got:\n%s", stderr.String())
	}
}

// TestCorpusMatrixZ3ParityNote asserts that passing --z3 (accepted only for
// parity with `corpus generate`) surfaces the explicit "ignored" note on stderr
// so an operator is never misled into thinking a custom z3 path was threaded.
// This is the surfacing-logic assertion for the z3 path: it does not require z3
// to run, because the parity note is emitted before any scoring.
func TestCorpusMatrixZ3ParityNote(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"corpus", "matrix",
		"--count=1",
		"--flavors=modal",
		"--z3=/nonexistent/z3",
	}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("corpus matrix --z3 exit = %d, want %d; stderr:\n%s", code, exitOK, stderr.String())
	}
	if !strings.Contains(stderr.String(), "--z3 is accepted for parity but ignored") {
		t.Errorf("stderr missing --z3 parity note; got:\n%s", stderr.String())
	}
}

// TestCorpusMatrixZ3UnavailableSurfaced asserts the SkippedZ3 surfacing is not
// silent: when z3 is unavailable the text report carries the "z3 unavailable"
// note and the JSON carries skipped_z3:true, so an all-zero matrix is never read
// as a real 0/0. When z3 IS present this asserts the negative — no false note —
// which the TextSound/JSON tests already cover, so here we only assert the
// surfacing path that can be exercised in this harness.
func TestCorpusMatrixZ3UnavailableSurfaced(t *testing.T) {
	if solve.Available() {
		// z3 cannot be stripped from the harness in-process; the absence
		// surfacing is asserted on a z3-less box. On a z3-present box we instead
		// confirm the inverse invariant: no spurious unavailable note / flag.
		var stdout, stderr bytes.Buffer
		code := run([]string{"corpus", "matrix", "--count=2", "--flavors=modal", "--format=json"}, &stdout, &stderr)
		if code != exitOK {
			t.Fatalf("exit = %d, want %d; stderr:\n%s", code, exitOK, stderr.String())
		}
		var decoded struct {
			Overall struct {
				SkippedZ3 bool `json:"skipped_z3"`
			} `json:"overall"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if decoded.Overall.SkippedZ3 {
			t.Fatalf("z3 present but overall.skipped_z3 is true; raw:\n%s", stdout.String())
		}
		return
	}

	// z3-absent path: text report must carry the unavailable note and the JSON
	// must set skipped_z3:true on every (unscored) flavor and the overall.
	var stdout, stderr bytes.Buffer
	code := run([]string{"corpus", "matrix", "--count=2", "--flavors=modal"}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("text exit = %d, want %d; stderr:\n%s", code, exitOK, stderr.String())
	}
	if !strings.Contains(stdout.String(), "z3 unavailable") {
		t.Errorf("z3 absent but text report lacks the 'z3 unavailable' note; got:\n%s", stdout.String())
	}

	var jstdout, jstderr bytes.Buffer
	jcode := run([]string{"corpus", "matrix", "--count=2", "--flavors=modal", "--format=json"}, &jstdout, &jstderr)
	if jcode != exitOK {
		t.Fatalf("json exit = %d, want %d; stderr:\n%s", jcode, exitOK, jstderr.String())
	}
	var decoded struct {
		Flavors map[string]struct {
			SkippedZ3 bool `json:"skipped_z3"`
		} `json:"flavors"`
		Overall struct {
			SkippedZ3 bool `json:"skipped_z3"`
		} `json:"overall"`
	}
	if err := json.Unmarshal(jstdout.Bytes(), &decoded); err != nil {
		t.Fatalf("decode: %v\nraw:\n%s", err, jstdout.String())
	}
	if !decoded.Overall.SkippedZ3 {
		t.Errorf("z3 absent but json overall.skipped_z3 is false; raw:\n%s", jstdout.String())
	}
	if f, ok := decoded.Flavors["modal"]; !ok || !f.SkippedZ3 {
		t.Errorf("z3 absent but json flavors.modal.skipped_z3 not set; raw:\n%s", jstdout.String())
	}
}

// keysOf returns the keys of a string-keyed map (test diagnostics only).
func keysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// atoiT parses an int field from the text table, failing the test on garbage.
func atoiT(t *testing.T, s string) int {
	t.Helper()
	n := 0
	neg := false
	for i, r := range s {
		if i == 0 && r == '-' {
			neg = true
			continue
		}
		if r < '0' || r > '9' {
			t.Fatalf("non-numeric table field %q", s)
		}
		n = n*10 + int(r-'0')
	}
	if neg {
		n = -n
	}
	return n
}
