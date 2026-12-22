package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/solve"
)

// oodSpan and oodDefect capture just the fields the OOD harness compares on.
// Both the emitted JSON report (internal/report.JSONReport) and the on-disk
// *.expected.json gold files carry `defects[].kind` and
// `defects[].source_spans[].start_line`; unmarshalling each into oodDoc and
// keying on (kind, sorted start-line set) lets one comparator handle both.
type oodSpan struct {
	StartLine int `json:"start_line"`
}

type oodDefect struct {
	Kind        string    `json:"kind"`
	SourceSpans []oodSpan `json:"source_spans"`
}

type oodDoc struct {
	Defects []oodDefect `json:"defects"`
}

// defectKey renders a defect as "kind@l1,l2,..." — its kind plus the sorted
// set of source start-lines. Two defects match iff their keys are equal. This
// is the granularity the detector cares about: it distinguishes two
// independent contradictions kept separate (e.g. "contradiction@5,7" and
// "contradiction@9,11") from one merged mutex ("contradiction@13,15,17").
func defectKey(d oodDefect) string {
	lines := make([]int, 0, len(d.SourceSpans))
	for _, s := range d.SourceSpans {
		lines = append(lines, s.StartLine)
	}
	sort.Ints(lines)
	parts := make([]string, len(lines))
	for i, l := range lines {
		parts[i] = strconv.Itoa(l)
	}
	return d.Kind + "@" + strings.Join(parts, ",")
}

// keyCounts tallies defect keys into a multiset so duplicate (kind, line-set)
// defects are compared by count, not silently collapsed.
func keyCounts(defects []oodDefect) map[string]int {
	m := make(map[string]int, len(defects))
	for _, d := range defects {
		m[defectKey(d)]++
	}
	return m
}

// TestOODFixtures runs every on-disk out-of-distribution fixture through the
// stub-backed pipeline and asserts the emitted defect set matches the gold
// set exactly — zero false positives, zero false negatives — keyed on
// (kind, source-line set).
//
// A fixture is any testdata/ood-*.md that ships BOTH an <base>.expected.json
// and an <base>.stub-lifts/ directory of gold lifts. Fixtures lacking either
// (e.g. ood-elevator-control, which predates the gold-lift harness) are
// skipped. This is the regression guard for the detector out-of-distribution;
// the in-distribution corpus is covered by the hand-stubbed pipeline tests in
// main_test.go and the unit tests in internal/defect.
func TestOODFixtures(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; OOD pipeline eval requires the full solver")
	}
	expectedFiles, err := filepath.Glob("../../testdata/ood-*.expected.json")
	if err != nil {
		t.Fatalf("glob OOD fixtures: %v", err)
	}

	ran := 0
	for _, expPath := range expectedFiles {
		base := strings.TrimSuffix(expPath, ".expected.json")
		specPath := base + ".md"
		stubDir := base + ".stub-lifts"
		if !isDir(stubDir) || !isFile(specPath) {
			continue // not a runnable gold-lift fixture
		}
		ran++

		t.Run(filepath.Base(base), func(t *testing.T) {
			gold, err := os.ReadFile(expPath)
			if err != nil {
				t.Fatalf("read expected: %v", err)
			}
			var want oodDoc
			if err := json.Unmarshal(gold, &want); err != nil {
				t.Fatalf("parse expected JSON: %v", err)
			}

			var stdout, stderr bytes.Buffer
			// Isolate the lift cache per run: the default .nomos/lifts cache
			// is keyed by paragraph hash and would replay a stale result if a
			// stub-lift changed, masking exactly the drift this test guards
			// against (and polluting the repo cache as a side effect).
			code := run([]string{
				"check", "--format=json",
				"--cache-dir=" + t.TempDir(),
				"--stub-dir=" + stubDir,
				"--lift-samples=1",
				specPath,
			}, &stdout, &stderr)

			// Every gold OOD fixture carries defects, so the run must exit
			// with the defects code; a clean exit means the detector went
			// silent (mass false-negative) and the diff below would be
			// noisy, so assert the contract here first.
			wantCode := exitOK
			if len(want.Defects) > 0 {
				wantCode = exitDefects
			}
			if code != wantCode {
				t.Fatalf("exit = %d, want %d\nstderr: %s", code, wantCode, stderr.String())
			}

			var got oodDoc
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
				t.Fatalf("emitted output not valid JSON: %v\noutput: %s", err, stdout.String())
			}

			wantKeys := keyCounts(want.Defects)
			gotKeys := keyCounts(got.Defects)

			var fn, fp []string // false negatives (missed), false positives (spurious)
			for k, n := range wantKeys {
				if gotKeys[k] < n {
					fn = append(fn, k)
				}
			}
			for k, n := range gotKeys {
				if wantKeys[k] < n {
					fp = append(fp, k)
				}
			}
			sort.Strings(fn)
			sort.Strings(fp)
			if len(fn) > 0 || len(fp) > 0 {
				t.Errorf("defect set mismatch (keyed on kind@line-set)\n  false negatives (expected, not emitted): %v\n  false positives  (emitted, not expected): %v\n  want: %v\n  got:  %v",
					fn, fp, sortedKeys(wantKeys), sortedKeys(gotKeys))
			}
		})
	}

	if ran == 0 {
		t.Fatal("no runnable OOD fixtures discovered under testdata/ood-*.expected.json with a matching .stub-lifts/ dir")
	}
}

func sortedKeys(m map[string]int) []string {
	ks := make([]string, 0, len(m))
	for k, n := range m {
		for i := 0; i < n; i++ {
			ks = append(ks, k)
		}
	}
	sort.Strings(ks)
	return ks
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

func isFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}
