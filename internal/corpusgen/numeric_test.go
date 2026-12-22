package corpusgen

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// numericOpts forces only the opt-in value-domain contradiction flavor.
func numericOpts() Options {
	return Options{
		DefectMix:            map[string]int{KindContradiction: 1},
		ContradictionFlavors: []string{flavorNumericRangeClash},
		MinFiller:            0,
		MaxFiller:            2,
	}
}

// numericCleanOpts forces only CLEAN specs with the value-domain must-not-fire
// precision tripwires turned on.
func numericCleanOpts() Options {
	return Options{
		DefectMix:            map[string]int{KindClean: 1},
		NumericCleanControls: true,
		MinFiller:            0,
		MaxFiller:            2,
	}
}

// TestNumericIsOptInOnly pins that the value-domain flavor is NEVER in the
// default eligible set: it exercises the new value-domain Kind and must be
// reachable only via ContradictionFlavors so the default mix stays domain-free
// until a caller opts in.
func TestNumericIsOptInOnly(t *testing.T) {
	for _, f := range allFlavors {
		if f == flavorNumericRangeClash {
			t.Fatalf("flavorNumericRangeClash must not be in allFlavors: %v", allFlavors)
		}
	}
	for _, s := range Generate(99, 10, numericOpts()) {
		if s.Kind != KindContradiction {
			t.Fatalf("expected contradiction, got %s", s.Kind)
		}
	}
}

// TestNumericDeterministic proves the seeded reproducibility guarantee for the
// new flavor: the same (seed, count, opts) yields deep-equal Specs, and a
// different seed yields different Specs.
func TestNumericDeterministic(t *testing.T) {
	a := Generate(2024, 16, numericOpts())
	b := Generate(2024, 16, numericOpts())
	if !reflect.DeepEqual(a, b) {
		t.Fatal("numeric flavor is not deterministic for seed 2024")
	}
	c := Generate(2025, 16, numericOpts())
	if reflect.DeepEqual(a, c) {
		t.Fatal("numeric flavor produced identical specs for different seeds")
	}
}

// TestNumericPlantShape proves the load-bearing structure: each plant is two
// KindValueDomain halves carrying a DomainBound, the gold cites BOTH paragraphs,
// and BOTH variants (single-var and ratio) are exercised across the corpus.
func TestNumericPlantShape(t *testing.T) {
	specs := Generate(99, 24, numericOpts())
	sawSingleVar, sawRatio := false, false
	for _, s := range specs {
		if len(s.Expected) != 1 || s.Expected[0].Kind != KindContradiction {
			t.Fatalf("spec %s: want one contradiction gold, got %+v", s.Doc.SourceFile, s.Expected)
		}
		if n := len(s.Expected[0].SourceSpans); n != 2 {
			t.Fatalf("spec %s: gold must cite both paragraphs, got %d span(s)", s.Doc.SourceFile, n)
		}
		assertSpansMatchPlantedParagraphs(t, s)

		halves := plantedConstraints(t, s)
		if len(halves) != 2 {
			t.Fatalf("spec %s: expected 2 planted constraints, got %d", s.Doc.SourceFile, len(halves))
		}
		a, b := halves[0], halves[1]
		if a.Kind != dsl.KindValueDomain || b.Kind != dsl.KindValueDomain {
			t.Errorf("spec %s: both halves must be value-domain, got %s / %s", s.Doc.SourceFile, a.Kind, b.Kind)
		}
		if a.Bound == nil || b.Bound == nil {
			t.Fatalf("spec %s: both halves must carry a DomainBound, got %+v / %+v", s.Doc.SourceFile, a.Bound, b.Bound)
		}
		// The two bounds must name the SAME canonicalized quantity — that shared
		// quantity is what makes the pair a genuine clash across paragraphs.
		if dsl.CanonicalizeQuantity(a.Bound.Var) != dsl.CanonicalizeQuantity(b.Bound.Var) {
			t.Errorf("spec %s: halves bound distinct quantities %q / %q", s.Doc.SourceFile, a.Bound.Var, b.Bound.Var)
		}
		switch {
		case a.Bound.Op == dsl.OpGe && b.Bound.Op == dsl.OpLe && a.Bound.Value == "1" && b.Bound.Value == "0":
			sawSingleVar = true
		case a.Bound.Op == dsl.OpLe && b.Bound.Op == dsl.OpEq:
			sawRatio = true
		default:
			t.Errorf("spec %s: unrecognised numeric plant shape %+v / %+v", s.Doc.SourceFile, a.Bound, b.Bound)
		}
	}
	if !sawSingleVar {
		t.Error("no single-var variant planted across the corpus")
	}
	if !sawRatio {
		t.Error("no ratio variant planted across the corpus")
	}
}

// TestNumericProseRendersBound proves the surface realization goes through
// dsl.Pretty: each domain half renders "<var> must be <op> <value>" into the
// generated paragraph prose (the corpusgen pipeline's normal path).
func TestNumericProseRendersBound(t *testing.T) {
	specs := Generate(99, 8, numericOpts())
	saw := false
	for _, s := range specs {
		for _, p := range s.Doc.Paragraphs {
			for _, c := range p.Constraints {
				if c.Kind != dsl.KindValueDomain || c.Bound == nil {
					continue
				}
				want := dsl.Pretty(c)
				if want == "" {
					t.Fatalf("spec %s: domain constraint rendered empty prose", s.Doc.SourceFile)
				}
				if !strings.Contains(p.Text, strings.Join(strings.Fields(want), " ")) {
					t.Errorf("spec %s: paragraph text %q omits domain rendering %q", s.Doc.SourceFile, p.Text, want)
				}
				saw = true
			}
		}
	}
	if !saw {
		t.Fatal("no value-domain constraint rendered; test vacuous")
	}
}

// TestNumericControlsAreOptIn pins that the value-domain tripwires are NOT
// planted by default: a plain clean spec must not carry the control quantity,
// and the opt-in flag must actually produce one.
func TestNumericControlsAreOptIn(t *testing.T) {
	def := Generate(5, 12, Options{DefectMix: map[string]int{KindClean: 1}, MinFiller: 0, MaxFiller: 2})
	for _, s := range def {
		if specHasDomainVar(s, numericRatioVar) {
			t.Fatalf("spec %s: default clean spec must not carry a value-domain tripwire", s.Doc.SourceFile)
		}
	}
	on := Generate(5, 12, numericCleanOpts())
	saw := false
	for _, s := range on {
		if specHasDomainVar(s, numericRatioVar) {
			saw = true
		}
	}
	if !saw {
		t.Fatal("NumericCleanControls produced no tripwire; test vacuous")
	}
}

// TestNumericControlsShape proves the four must-not-fire shapes are present and
// carry empty gold: (1) compatible domains, (2) different-quantity look-alike,
// (3) ratio-SAT, (4) ratio-boundary.
func TestNumericControlsShape(t *testing.T) {
	specs := Generate(5, 12, numericCleanOpts())
	checked := 0
	for _, s := range specs {
		if s.Kind != KindClean {
			continue
		}
		checked++
		if len(s.Expected) != 0 {
			t.Errorf("spec %s: numeric controls must carry empty gold, got %+v", s.Doc.SourceFile, s.Expected)
		}
		bounds := map[string]bool{} // "<var>|<op>|<value>" set
		for _, p := range s.Doc.Paragraphs {
			for _, c := range p.Constraints {
				if c.Kind == dsl.KindValueDomain && c.Bound != nil {
					bounds[c.Bound.Var+"|"+string(c.Bound.Op)+"|"+c.Bound.Value] = true
				}
			}
		}
		want := []string{
			numericQuantity + "|>=|0",                       // (1) compatible
			numericQuantityAlt + "|>=|1",                    // (1)+(2)
			numericQuantityDistinct + "|<=|0",               // (2) different-quantity
			numericRatioVar + "|<=|" + numericRatioCeil,     // (3)/(4) ceiling
			numericRatioVar + "|==|" + numericRatioOK,       // (3) ratio-SAT
			numericRatioVar + "|==|" + numericRatioBoundary, // (4) ratio-boundary
		}
		for _, w := range want {
			if !bounds[w] {
				t.Errorf("spec %s: missing numeric control bound %q", s.Doc.SourceFile, w)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no clean specs generated; test vacuous")
	}
}

// specHasDomainVar reports whether any constraint in the spec is a value-domain
// bound on the given variable.
func specHasDomainVar(s Spec, varName string) bool {
	for _, p := range s.Doc.Paragraphs {
		for _, c := range p.Constraints {
			if c.Kind == dsl.KindValueDomain && c.Bound != nil && c.Bound.Var == varName {
				return true
			}
		}
	}
	return false
}

// firstSpecWith returns the first generated spec whose planted pair matches the
// predicate over its two DomainBounds, generating up to count specs from seed.
func firstSpecWith(t *testing.T, seed int64, count int, pred func(a, b *dsl.DomainBound) bool) Spec {
	t.Helper()
	for _, s := range Generate(seed, count, numericOpts()) {
		h := plantedConstraints(t, s)
		if len(h) == 2 && h[0].Bound != nil && h[1].Bound != nil && pred(h[0].Bound, h[1].Bound) {
			return s
		}
	}
	t.Fatalf("no matching numeric plant in %d specs from seed %d", count, seed)
	return Spec{}
}

// TestNumericEndToEnd is the z3-gated no-circularity proof: ONE single-var plant
// and ONE ratio plant each independently lower+solve to a detected
// KindContradiction citing the planted paragraphs, and a clean control draws no
// defect. Skips when z3 is absent.
func TestNumericEndToEnd(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the numeric end-to-end proof needs the live solver")
	}

	singleVar := firstSpecWith(t, 2024, 32, func(a, b *dsl.DomainBound) bool {
		return a.Op == dsl.OpGe && a.Value == "1" && b.Op == dsl.OpLe && b.Value == "0"
	})
	ratio := firstSpecWith(t, 2024, 32, func(a, b *dsl.DomainBound) bool {
		return a.Op == dsl.OpLe && b.Op == dsl.OpEq
	})

	for _, plant := range []Spec{singleVar, ratio} {
		script := lower.Lower(plant.Doc.Paragraphs)
		res, err := solve.Check(context.Background(), script, solve.Options{})
		if err != nil {
			t.Fatalf("%s: plant solve error: %v", plant.Doc.SourceFile, err)
		}
		contras := filterKind(defect.Classify(plant.Doc, res, script), defect.KindContradiction)
		if len(contras) != 1 {
			t.Fatalf("%s: want 1 detected contradiction, got %d", plant.Doc.SourceFile, len(contras))
		}
		goldHashes := plant.Expected[0].planted(plant)
		detHashes := append([]string(nil), contras[0].ParagraphHashes...)
		sort.Strings(goldHashes)
		sort.Strings(detHashes)
		if !reflect.DeepEqual(goldHashes, detHashes) {
			t.Errorf("%s: gold paragraphs %v != detected %v", plant.Doc.SourceFile, goldHashes, detHashes)
		}
	}

	// Clean control: no DomainProbe may fire and the detector must report nothing.
	clean := Generate(2024, 1, numericCleanOpts())[0]
	cscript := lower.Lower(clean.Doc.Paragraphs)
	cres, err := solve.Check(context.Background(), cscript, solve.Options{})
	if err != nil {
		t.Fatalf("control solve error: %v", err)
	}
	for _, p := range cres.DomainProbes {
		if !p.Sat {
			t.Fatalf("control: a numeric tripwire fired a ratio probe (false positive): %+v", p)
		}
	}
	if det := defect.Classify(clean.Doc, cres, cscript); len(det) != 0 {
		t.Fatalf("control: numeric tripwires drew defects %+v", det)
	}
}
