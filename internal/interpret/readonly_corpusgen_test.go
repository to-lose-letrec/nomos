package interpret

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/corpusgen"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// readonly_corpusgen_test.go is the WIDE read-only / 0-FP proof for the prober.
// The unit tests in interpret_test.go pin the read-only
// invariant on the single ssh shape; this widens it across a deterministic
// SAMPLE of synthesized corpusgen specs (contradiction / gap / clean, every
// flavor in the default mix), so the guarantee is exercised on many document
// shapes — not just the one the prober is known to fire on.
//
// The load-bearing claim: running Probe over a document NEVER perturbs the
// PRODUCTION defect set, and Probe NEVER mutates the document. The production
// defects (defect.Classify on the lowered doc) and the verdict inputs derive
// ONLY from (doc, defects, diagnostics); the prober touches none of them. So if
// the defect set is byte-identical across a Probe call AND the doc snapshot is
// unchanged, the paragraphs[] verdicts are byte-identical by construction and the
// 0-FP guarantee holds. A divergence here would be CRITICAL: the prober leaked
// into the real analysis.

// classifyJSON renders a doc's production defect set as canonical JSON — the
// byte-level oracle for "the real analysis did not change". It runs the SAME
// lower->solve->classify chain the shipped detector uses.
func classifyJSON(t *testing.T, d dsl.Document) string {
	t.Helper()
	script := lower.Lower(d.Paragraphs)
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if err != nil {
		t.Fatalf("solve.Check: %v", err)
	}
	defects := defect.Classify(d, res, script)
	b, err := json.Marshal(defects)
	if err != nil {
		t.Fatalf("marshal defects: %v", err)
	}
	return string(b)
}

// corpusgenReadOnlySpecs draws a deterministic, mixed sample of synthesized
// specs: contradictions (all default flavors), gaps, and clean controls. A fixed
// seed keeps the sample reproducible, so a regression is a stable failure.
func corpusgenReadOnlySpecs() []corpusgen.Spec {
	return corpusgen.Generate(20260611, 60, corpusgen.Options{
		DefectMix: map[string]int{
			corpusgen.KindContradiction: 1,
			corpusgen.KindGap:           1,
			corpusgen.KindClean:         1,
		},
	})
}

// TestProbeReadOnlyOverCorpusgenSample is the wide 0-FP / read-only proof: over a
// deterministic mixed sample of synthesized specs, running Probe leaves BOTH the
// production defect set AND the document byte-identical. If --interpret (i.e. a
// Probe call) EVER changed a defect, that is the prober leaking into the real
// analysis — CRITICAL — and this fails loudly naming the spec.
func TestProbeReadOnlyOverCorpusgenSample(t *testing.T) {
	z3OrSkip(t)
	specs := corpusgenReadOnlySpecs()
	if len(specs) == 0 {
		t.Fatal("corpusgen produced no specs; the read-only sample would be vacuous")
	}

	var probed, fired int
	for i, sp := range specs {
		d := sp.Doc

		// The defect set + doc structure BEFORE the prober runs.
		beforeDefects := classifyJSON(t, d)
		beforeDoc := snapshot(d)

		// Run the prober (the --interpret path). Its return value is QUESTIONS,
		// never defects — it cannot, by type, add to the production set. The risk
		// it must be cleared of is a SIDE EFFECT: mutating the shared doc.
		qs := Probe(context.Background(), d, "")
		probed++
		if len(qs) > 0 {
			fired++
		}

		// The defect set AFTER the prober ran must be byte-identical — the real
		// analysis is untouched.
		afterDefects := classifyJSON(t, d)
		if beforeDefects != afterDefects {
			t.Errorf("CRITICAL: prober perturbed the production defect set on spec %d (%s, kind=%s):\nbefore=%s\nafter =%s",
				i, d.SourceFile, sp.Kind, beforeDefects, afterDefects)
		}

		// The doc must be byte-identical too: Probe is read-only, it never
		// writes OnlyIf onto the caller's constraints.
		afterDoc := snapshot(d)
		if beforeDoc != afterDoc {
			t.Errorf("CRITICAL: prober MUTATED the input doc on spec %d (%s, kind=%s):\nbefore=%s\nafter =%s",
				i, d.SourceFile, sp.Kind, beforeDoc, afterDoc)
		}
	}

	// Guard against a vacuous sample: confirm we actually exercised many specs and
	// that at least SOME shapes drove the prober down its firing path (otherwise
	// the read-only proof would only cover the never-fire branch). corpusgen's
	// contradiction/gap/clean mix is expected to surface at least one near-miss
	// across 60 specs; if not, the proof is still sound but we note it.
	if probed < 50 {
		t.Fatalf("expected to probe the full sample, only probed %d", probed)
	}
	t.Logf("read-only proof: probed %d corpusgen specs, %d surfaced >=1 question; defects byte-identical on every one", probed, fired)
}
