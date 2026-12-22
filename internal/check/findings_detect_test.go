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

// TestFindingsDetectRealErrataContradictions is the track-record regression behind
// docs/findings.md: each testdata/real/findings/*.detectlifts.json is the colliding lift
// (recorded from a ceiling-quality run) of a REAL contradiction in a published RFC
// that the IETF itself later confirmed via an erratum. The test runs each through
// the production detection chain (lower -> solve -> classify) and asserts nomos
// reports a contradiction — so every "nomos detects this real-standards bug" claim
// in docs/findings.md is reproducible against the current binary, not asserted.
//
// These are DETECTION fixtures (assert a contradiction), the dual of the
// *.cleanlifts.json precision fixtures (assert zero). A claim only lands here after
// the lift is verified to collide; lift-bounded misses (e.g. tls13's two alert
// mandates lift with divergent actors) are NOT listed — see docs/findings.md.
// dns-ttl's signed/unsigned conflict detects via the symbolic-domain single-
// valuedness path and is covered by its own test (project symbolic_domain).
func TestFindingsDetectRealErrataContradictions(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; detection needs the live solver")
	}

	fixtures, err := filepath.Glob(filepath.Join("..", "..", "testdata", "real", "findings", "*.detectlifts.json"))
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	if len(fixtures) == 0 {
		t.Fatal("no *.detectlifts.json fixtures found — the findings track-record corpus is empty")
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

			script := lower.Lower(doc.Paragraphs)
			result, err := solve.Check(context.Background(), script, solve.Options{})
			if err != nil {
				t.Fatalf("solve: %v", err)
			}
			if !result.AllDecided {
				t.Fatalf("solve did not fully decide; a sound contradiction needs an AllDecided solve")
			}

			var contradictions int
			for _, d := range defect.Classify(doc, result, script) {
				if d.Kind == defect.KindContradiction {
					contradictions++
				}
			}
			if contradictions == 0 {
				t.Errorf("%s: expected nomos to DETECT the errata-confirmed contradiction, got 0 — a track-record claim in docs/findings.md has regressed", filepath.Base(path))
			}
		})
	}
}
