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

// TestRFC7232OnlyIfProhibitionFalsePositiveStaysClean replays the real
// whole-document RFC 7232 false positive (FP-hunting corpus expansion) through the production detection chain
// and asserts ZERO contradictions.
//
// Provenance: testdata/real/whole/rfc7232-onlyif-fp-lifts.json is the exact
// reference lift of §3.1 (If-Match) and §3.4 (If-Unmodified-Since), which carry the
// IDENTICAL "MUST NOT send a validator ... unless ... a duplicate" rule. The
// lifter rendered both as prohibitions of the same act with only_if=true over
// divergent guard variables; the old prohibition only_if contrapositive
// (¬C → must-act) then manufactured a false contradiction. only_if is now
// obligation-only (dsl.NormalizeOnlyIf), so this certifies clean.
//
// The fixture deliberately KEEPS only_if=true on the prohibitions (the lifter's
// raw output); NormalizeOnlyIf drops it at the lowering boundary. A regression
// that re-admitted prohibition only_if would re-manufacture the contradiction and
// trip here against authentic data.
func TestRFC7232OnlyIfProhibitionFalsePositiveStaysClean(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the RFC 7232 only_if FP replay needs the live solver")
	}

	path := filepath.Join("..", "..", "testdata", "real", "whole", "rfc7232-onlyif-fp-lifts.json")
	bs, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var doc dsl.Document
	if err := json.Unmarshal(bs, &doc); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}

	// Non-vacuity: the fixture must carry the FP-causing shape — two prohibitions
	// of the SAME act, both only_if=true — or "0 contradictions" proves nothing.
	prohibOnlyIf := map[string]int{}
	for _, p := range doc.Paragraphs {
		for _, c := range p.Constraints {
			if c.Kind == dsl.KindProhibition && c.OnlyIf {
				prohibOnlyIf[dsl.CanonicalizeAction(c.Action)]++
			}
		}
	}
	var sawPair bool
	for _, n := range prohibOnlyIf {
		if n >= 2 {
			sawPair = true
		}
	}
	if !sawPair {
		t.Fatalf("fixture must carry >=2 only_if prohibitions on one act (the FP shape), else the clean assertion is vacuous; got %+v", prohibOnlyIf)
	}

	script := lower.Lower(doc.Paragraphs)
	result, err := solve.Check(context.Background(), script, solve.Options{})
	if err != nil {
		t.Fatalf("solve: %v", err)
	}
	if !result.AllDecided {
		t.Fatalf("solve did not fully decide; a clean reading would be unsound (AllDecided=false)")
	}

	defects := defect.Classify(doc, result, script)
	var contradictions int
	for _, d := range defects {
		if d.Kind == defect.KindContradiction {
			contradictions++
			t.Errorf("real RFC 7232 only_if prohibition FP regressed to a contradiction: %s", d.Explanation)
		}
	}
	if contradictions != 0 {
		t.Fatalf("expected 0 contradictions on the two only_if prohibitions of one act; got %d. The prohibition only_if contrapositive (unsound) has been re-admitted.", contradictions)
	}
}
