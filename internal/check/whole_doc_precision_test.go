package check

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// TestWholeDocPrecisionCleanSpecs is the precision-at-scale regression for the
// FP-hunting corpus. Each testdata/real/whole/*.cleanlifts.json is the FULL
// reference lift of a clean, well-regarded published spec section (recorded once via
// the BYOM agent-lifter); a published spec is reviewed into consistency, so any
// contradiction the production detector emits over its lift is a FALSE POSITIVE —
// cry-wolf. The test runs each through lower -> solve -> classify and asserts ZERO
// contradictions, locking the precision-at-scale claim against regression.
//
// Adding a new clean spec to the corpus is just dropping another *.cleanlifts.json
// (a dsl.Document) here — the test discovers it. Specs with a KNOWN historical FP
// shape are pinned separately by their own replay tests
// (rfc7234_whole_fp_replay_test.go, rfc7232_onlyif_fp_replay_test.go).
func TestWholeDocPrecisionCleanSpecs(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; whole-doc precision needs the live solver")
	}

	fixtures, err := filepath.Glob(filepath.Join("..", "..", "testdata", "real", "whole", "*.cleanlifts.json"))
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	if len(fixtures) == 0 {
		t.Fatal("no *.cleanlifts.json fixtures found — the precision-at-scale corpus is empty")
	}

	for _, path := range fixtures {
		t.Run(filepath.Base(path), func(t *testing.T) {
			bs, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			var doc dsl.Document
			if err := json.Unmarshal(bs, &doc); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}

			// Non-vacuity: the fixture must actually carry lifted constraints, or a
			// "0 contradictions" reading proves nothing about precision.
			var nCons int
			for _, p := range doc.Paragraphs {
				nCons += len(p.Constraints)
			}
			if nCons == 0 {
				t.Fatalf("%s lifted 0 constraints — a clean reading would be vacuous", filepath.Base(path))
			}

			script := lower.Lower(doc.Paragraphs)
			result, err := solve.Check(context.Background(), script, solve.Options{})
			if err != nil {
				t.Fatalf("solve: %v", err)
			}
			if !result.AllDecided {
				t.Fatalf("solve did not fully decide; a clean reading would be unsound")
			}

			defects := defect.Classify(doc, result, script)
			for _, d := range defects {
				if d.Kind == defect.KindContradiction {
					t.Errorf("FALSE POSITIVE on clean spec %s (%d constraints): %s",
						filepath.Base(path), nCons, d.Explanation)
				}
			}
		})
	}
}
