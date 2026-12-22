package corpusgen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/parse"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// integration_test.go is the at-scale, end-to-end contract for the corpusgen
// harness: Generate a sizeable corpus at a FIXED seed, Emit it to disk, Score
// Nomos's OWN detection against the planted gold, and assert the full pipeline
// holds together. It is the first at-scale read on Nomos's detection decoupled
// from any lift model — the gold is CONSTRUCTED by the generator, never derived
// from detection (see corpusgen.go), so a missed plant is a true false negative
// and a flagged clean spec is a true false positive.
//
// Two halves, by dependency:
//   - DETERMINISM + EMIT-SHAPE assertions run UNCONDITIONALLY (no solver).
//   - DETECTION (Score) assertions are GUARDED on z3 availability and skip
//     cleanly when the solver is absent.

// The fixed corpus parameters. Pinned so the determinism assertions and the
// reported at-scale numbers are reproducible. 300 specs is large enough that
// each kind is well-represented (see the mix assertion below).
const (
	integSeed  = int64(20260531)
	integCount = 300
)

// integOpts is the balanced 1:1:1 mix with bounded filler — the same shape the
// CLI and the other tests use, so the integration corpus is representative.
func integOpts() Options {
	return Options{
		DefectMix: map[string]int{
			KindContradiction: 1,
			KindGap:           1,
			KindClean:         1,
		},
		MinFiller: 0,
		MaxFiller: 2,
	}
}

// TestIntegrationCorpusDeterministic proves the load-bearing reproducibility
// guarantee at scale and on disk: the same (seed, count, opts) yields
// deep-equal Specs AND byte-identical emitted files across two independent
// runs. Runs UNCONDITIONALLY — no solver involved.
func TestIntegrationCorpusDeterministic(t *testing.T) {
	a := Generate(integSeed, integCount, integOpts())
	b := Generate(integSeed, integCount, integOpts())
	if len(a) != integCount {
		t.Fatalf("Generate returned %d specs, want %d", len(a), integCount)
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatal("Generate is not deterministic at the fixed integration seed")
	}

	// Emit both corpora to separate temp dirs and compare every file byte for
	// byte. This pins determinism through the disk-rendering layer, not just the
	// in-memory Specs.
	d1, d2 := t.TempDir(), t.TempDir()
	if err := Emit(a, d1); err != nil {
		t.Fatalf("Emit d1: %v", err)
	}
	if err := Emit(b, d2); err != nil {
		t.Fatalf("Emit d2: %v", err)
	}
	for i, s := range a {
		name := EmitName(i, s.Kind)
		for _, suffix := range []string{".md", ".expected.json"} {
			b1, err := os.ReadFile(filepath.Join(d1, name+suffix))
			if err != nil {
				t.Fatalf("read %s%s from d1: %v", name, suffix, err)
			}
			b2, err := os.ReadFile(filepath.Join(d2, name+suffix))
			if err != nil {
				t.Fatalf("read %s%s from d2: %v", name, suffix, err)
			}
			if string(b1) != string(b2) {
				t.Errorf("%s%s differs across runs (corpus not deterministic on disk)", name, suffix)
			}
		}
	}
}

// TestIntegrationCorpusMixIsRepresentative guards the rest of the integration
// suite against vacuity: every planted kind must be well-represented at the
// fixed seed, so the recall/precision floors are actually exercised.
func TestIntegrationCorpusMixIsRepresentative(t *testing.T) {
	specs := Generate(integSeed, integCount, integOpts())
	seen := map[string]int{}
	for _, s := range specs {
		seen[s.Kind]++
	}
	for _, k := range []string{KindContradiction, KindGap, KindClean} {
		// A handful of each at minimum; with a 1:1:1 mix over 300 we expect ~100.
		if seen[k] < 20 {
			t.Errorf("kind %q under-represented at seed %d: %d specs (mix %v)", k, integSeed, seen[k], seen)
		}
	}
}

// TestIntegrationEmitSpansMatchExpectedJSONAndProse is the fresh-consumer
// contract, UNCONDITIONAL of the solver: after Emit, the .md physical line
// ranges line up with the .expected.json spans, AND a re-parse of the prose
// reproduces the generator's paragraph content hash (the prose IS the gold
// prose). A downstream consumer that reads the .md and the .expected.json
// independently would therefore agree with the gold byte-for-byte.
func TestIntegrationEmitSpansMatchExpectedJSONAndProse(t *testing.T) {
	dir := t.TempDir()
	specs := Generate(integSeed, integCount, integOpts())
	if err := Emit(specs, dir); err != nil {
		t.Fatalf("Emit: %v", err)
	}

	defectsSeen, hashChecks := 0, 0
	for i, s := range specs {
		name := EmitName(i, s.Kind)
		mdName := name + ".md"
		mdPath := filepath.Join(dir, mdName)

		raw, err := os.ReadFile(mdPath)
		if err != nil {
			t.Fatalf("read %s: %v", mdName, err)
		}

		// 1. Parse-back hash round-trip: the emitted prose re-parses to the same
		//    paragraph hashes the generator stamped — the .md is the gold prose.
		chunks, err := parse.Paragraphs(mdName, raw)
		if err != nil {
			t.Fatalf("%s: parse: %v", mdName, err)
		}
		if len(chunks) != len(s.Doc.Paragraphs) {
			t.Fatalf("%s: parsed %d paragraphs, generator has %d", name, len(chunks), len(s.Doc.Paragraphs))
		}
		// Map each parsed paragraph to its physical start line, keyed by hash, so
		// we can confirm the .expected.json spans land on real paragraph lines.
		parsedLineByHash := map[string]int{}
		for pi, ch := range chunks {
			gen := s.Doc.Paragraphs[pi]
			if ch.Hash != gen.Hash {
				t.Errorf("%s para %d: parsed hash %s != generator Hash %s (parsed %q vs %q)",
					name, pi, ch.Hash, gen.Hash, ch.Text, gen.Text)
			}
			parsedLineByHash[ch.Hash] = ch.StartLine
			hashChecks++
		}

		// 2. The on-disk gold's spans must match what the generator constructed,
		//    and each span must point at a real, non-blank paragraph line in the
		//    .md (the line a fresh consumer would resolve).
		goldRaw, err := os.ReadFile(filepath.Join(dir, name+".expected.json"))
		if err != nil {
			t.Fatalf("read gold %s: %v", name, err)
		}
		var gold goldFileJSON
		if err := json.Unmarshal(goldRaw, &gold); err != nil {
			t.Fatalf("%s: gold is not valid JSON: %v", name, err)
		}
		if len(gold.Defects) != len(s.Expected) {
			t.Fatalf("%s: on-disk gold has %d defects, constructed %d", name, len(gold.Defects), len(s.Expected))
		}

		mdLines := strings.Split(string(raw), "\n")
		for di, gd := range s.Expected {
			gj := gold.Defects[di]
			if gj.Kind != gd.Kind {
				t.Errorf("%s defect %d: on-disk kind %q != constructed %q", name, di, gj.Kind, gd.Kind)
			}
			if len(gj.SourceSpans) != len(gd.SourceSpans) {
				t.Fatalf("%s defect %d: on-disk %d spans != constructed %d", name, di, len(gj.SourceSpans), len(gd.SourceSpans))
			}
			for si, sp := range gd.SourceSpans {
				gs := gj.SourceSpans[si]
				defectsSeen++
				// On-disk span must equal the constructed span, with file == .md
				// basename so a fresh consumer resolves it against the right file.
				if gs.File != mdName {
					t.Errorf("%s defect %d span %d: file %q, want %q", name, di, si, gs.File, mdName)
				}
				if gs.StartLine != sp.StartLine || gs.EndLine != sp.EndLine {
					t.Errorf("%s defect %d span %d: on-disk (%d,%d) != constructed (%d,%d)",
						name, di, si, gs.StartLine, gs.EndLine, sp.StartLine, sp.EndLine)
				}
				// Single-line paragraphs under the layout contract.
				if gs.StartLine != gs.EndLine {
					t.Errorf("%s defect %d span %d: start %d != end %d", name, di, si, gs.StartLine, gs.EndLine)
				}
				// The span must point at a real, non-blank paragraph line in the
				// emitted .md (1-based -> 0-based index).
				idx := gs.StartLine - 1
				if idx < 0 || idx >= len(mdLines) || strings.TrimSpace(mdLines[idx]) == "" {
					t.Errorf("%s defect %d span %d: line %d is not a non-blank prose line", name, di, si, gs.StartLine)
					continue
				}
				// And a fresh PARSE of the prose must agree that some paragraph
				// actually starts on that line — the cross-check a consumer makes.
				foundParaOnLine := false
				for _, ln := range parsedLineByHash {
					if ln == gs.StartLine {
						foundParaOnLine = true
						break
					}
				}
				if !foundParaOnLine {
					t.Errorf("%s defect %d span %d: no parsed paragraph starts on line %d", name, di, si, gs.StartLine)
				}
			}
		}
	}
	if defectsSeen == 0 {
		t.Fatal("no gold spans exercised; test vacuous")
	}
	if hashChecks == 0 {
		t.Fatal("no paragraph hashes checked; test vacuous")
	}
}

// TestIntegrationScoreEndToEnd is the headline detection contract. It Generates
// the fixed corpus, runs the REAL detector (lower -> solve -> classify) via
// Score, and asserts the end-to-end recovery numbers. GUARDED on z3: skips
// cleanly when the solver is absent (the determinism + emit-shape contracts
// above cover the solver-free guarantees).
func TestIntegrationScoreEndToEnd(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; Score requires the live solver")
	}
	specs := Generate(integSeed, integCount, integOpts())

	// Determinism of the SCORE itself: the same corpus must score identically.
	rep := Score(specs, "")
	rep2 := Score(specs, "")
	if !reflect.DeepEqual(rep, rep2) {
		t.Errorf("ScoreReport is not deterministic for the same corpus:\n%s\nvs\n%s", rep.String(), rep2.String())
	}

	// Every spec must have been scored — z3 is available, so nothing may be
	// silently left unscored (which would let a detection that never ran
	// masquerade as clean).
	if rep.Specs != integCount {
		t.Errorf("scored %d of %d specs (Unscored=%d, SkippedZ3=%v)", rep.Specs, integCount, rep.Unscored, rep.SkippedZ3)
	}
	if rep.SkippedZ3 || rep.Unscored != 0 {
		t.Errorf("z3 available but %d specs were left unscored (SkippedZ3=%v)", rep.Unscored, rep.SkippedZ3)
	}

	// Per-kind tallies must fold exactly into Overall (no kind double-counted or
	// dropped).
	var sum KindCounts
	for _, kc := range rep.ByKind {
		sum.add(kc)
	}
	if sum != rep.Overall {
		t.Errorf("per-kind sum %+v != Overall %+v", sum, rep.Overall)
	}

	// --- CONTRADICTION: planted plants are genuinely UNSAT, so the detector
	// must recover all of them. Floor at perfect recall (proven UNSAT across the
	// flavor set in generate_test.go's no-circularity tests). ---
	con := rep.ByKind[KindContradiction]
	if con.TP+con.FN == 0 {
		t.Fatal("no contradiction gold in corpus; contradiction recall is vacuous")
	}
	if r := con.Recall(); r != 1.0 {
		t.Errorf("contradiction recall = %.4f, want 1.000 (planted contradictions are genuinely UNSAT): %+v", r, con)
	}
	if p := con.Precision(); p != 1.0 {
		t.Errorf("contradiction precision = %.4f, want 1.000: %+v", p, con)
	}

	// --- GAP: the gap detector is HEURISTIC, so this is the real at-scale read
	// on its coverage. The generator plants gaps that classifyGaps is designed to
	// catch (a lone conditional on a defined state), so recall should be high.
	// Floor conservatively at a high threshold so a genuine heuristic regression
	// is caught while leaving headroom for the heuristic's known limits. ---
	gap := rep.ByKind[KindGap]
	if gap.TP+gap.FN == 0 {
		t.Fatal("no gap gold in corpus; gap recall is vacuous")
	}
	if r := gap.Recall(); r < 0.95 {
		t.Errorf("gap recall = %.4f, want >= 0.95 (heuristic coverage regression?): %+v", r, gap)
	}
	if p := gap.Precision(); p != 1.0 {
		t.Errorf("gap precision = %.4f, want 1.000 (heuristic over-firing?): %+v", p, gap)
	}

	// --- PRECISION CONTROL: clean specs carry no gold, so any defect on them is
	// an FP. Overall FP across the whole corpus must be zero. ---
	if rep.Overall.FP != 0 {
		t.Errorf("corpus produced %d false positive(s); clean specs must stay clean: %+v", rep.Overall.FP, rep.Overall)
	}

	// Every per-kind precision/recall must be a valid probability in [0,1].
	for kind, c := range rep.ByKind {
		if p := c.Precision(); p < 0 || p > 1 {
			t.Errorf("kind %s: precision %.4f out of [0,1]", kind, p)
		}
		if r := c.Recall(); r < 0 || r > 1 {
			t.Errorf("kind %s: recall %.4f out of [0,1]", kind, r)
		}
	}

	// Surface the headline numbers in the test log for the record.
	t.Logf("at-scale detection (seed=%d, count=%d):\n%s", integSeed, integCount, rep.String())
}
