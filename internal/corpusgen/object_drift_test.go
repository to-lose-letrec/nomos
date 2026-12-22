package corpusgen

import (
	"context"
	"reflect"
	"sort"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// objectDriftOpts forces only the opt-in object_drift contradiction flavor.
func objectDriftOpts() Options {
	return Options{
		DefectMix:            map[string]int{KindContradiction: 1},
		ContradictionFlavors: []string{flavorObjectDrift},
		MinFiller:            0,
		MaxFiller:            2,
	}
}

// objectDriftCleanOpts forces only CLEAN specs with the distinctness
// must-not-over-canonicalize tripwire turned on.
func objectDriftCleanOpts() Options {
	return Options{
		DefectMix:                map[string]int{KindClean: 1},
		ObjectDriftCleanControls: true,
		MinFiller:                0,
		MaxFiller:                2,
	}
}

// TestObjectDriftIsOptInOnly pins that the object_drift flavor is NEVER in the
// default eligible set: it exercises the recognition inversion and must be
// reachable only via ContradictionFlavors so the default mix stays
// object-drift-free until a caller opts in.
func TestObjectDriftIsOptInOnly(t *testing.T) {
	for _, f := range allFlavors {
		if f == flavorObjectDrift {
			t.Fatalf("flavorObjectDrift must not be in allFlavors: %v", allFlavors)
		}
	}
	for _, s := range Generate(99, 10, objectDriftOpts()) {
		if s.Kind != KindContradiction {
			t.Fatalf("expected contradiction, got %s", s.Kind)
		}
	}
}

// TestObjectDriftDeterministic proves the seeded reproducibility guarantee: the
// same (seed, count, opts) yields deep-equal Specs; different seeds differ (the
// filler placement varies even though the plant surfaces are fixed).
func TestObjectDriftDeterministic(t *testing.T) {
	a := Generate(2024, 16, objectDriftOpts())
	b := Generate(2024, 16, objectDriftOpts())
	if !reflect.DeepEqual(a, b) {
		t.Fatal("object_drift flavor is not deterministic for seed 2024")
	}
	c := Generate(2025, 16, objectDriftOpts())
	if reflect.DeepEqual(a, c) {
		t.Fatal("object_drift flavor produced identical specs for different seeds")
	}
}

// TestObjectDriftInversion proves the load-bearing recognition mechanic: the two
// planted paragraphs carry DIFFERENT drifted Text (the user-turn source) but the
// SAME canonical Constraint.Action AFTER dsl.CanonicalizeAction (the lift target).
// This is the drift->align mapping the flavor exercises.
func TestObjectDriftInversion(t *testing.T) {
	specs := Generate(99, 16, objectDriftOpts())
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

		// Opposed modalities: obligation vs prohibition.
		if !((a.Kind == dsl.KindObligation && b.Kind == dsl.KindProhibition) ||
			(a.Kind == dsl.KindProhibition && b.Kind == dsl.KindObligation)) {
			t.Errorf("spec %s: halves must be obligation/prohibition, got %s / %s", s.Doc.SourceFile, a.Kind, b.Kind)
		}
		// Shared actor.
		if a.Actor != b.Actor || a.Actor != objectDriftActor {
			t.Errorf("spec %s: both halves must share actor %q, got %q / %q", s.Doc.SourceFile, objectDriftActor, a.Actor, b.Actor)
		}
		// THE ALIGNMENT: both Constraint.Actions canonicalize to ONE surface.
		ca := dsl.CanonicalizeAction(a.Action)
		cb := dsl.CanonicalizeAction(b.Action)
		if ca != cb {
			t.Errorf("spec %s: aligned constraints must canonicalize to ONE action, got %q vs %q", s.Doc.SourceFile, ca, cb)
		}
		if ca != dsl.CanonicalizeAction(objectDriftCanonAct) {
			t.Errorf("spec %s: canonical action %q != expected %q", s.Doc.SourceFile, ca, objectDriftCanonAct)
		}

		// THE DRIFT: the two paragraph Texts (the user-turn source) DIFFER, and
		// neither equals the canonical action — the inversion that breaks the
		// round-trip identity by design.
		lineToText := map[int]string{}
		for _, p := range s.Doc.Paragraphs {
			lineToText[p.StartLine] = p.Text
		}
		ta := lineToText[s.Expected[0].SourceSpans[0].StartLine]
		tb := lineToText[s.Expected[0].SourceSpans[1].StartLine]
		if ta == tb {
			t.Errorf("spec %s: the two drifted Texts must DIFFER, both = %q", s.Doc.SourceFile, ta)
		}
		if ta == a.Action || tb == b.Action {
			t.Errorf("spec %s: drifted Text must NOT equal its aligned Action (inversion broken)", s.Doc.SourceFile)
		}
	}
}

// TestObjectDriftControlsAreOptIn pins that the distinctness tripwire is NOT
// planted by default: a plain clean spec must not carry the control acts.
func TestObjectDriftControlsAreOptIn(t *testing.T) {
	def := Generate(5, 12, Options{DefectMix: map[string]int{KindClean: 1}, MinFiller: 0, MaxFiller: 2})
	for _, s := range def {
		if specHasAction(s, objectDriftCleanActLen) || specHasAction(s, objectDriftCleanActType) {
			t.Fatalf("spec %s: default clean spec must not carry an object-drift tripwire act", s.Doc.SourceFile)
		}
	}
	on := Generate(5, 12, objectDriftCleanOpts())
	saw := false
	for _, s := range on {
		if specHasAction(s, objectDriftCleanActLen) && specHasAction(s, objectDriftCleanActType) {
			saw = true
		}
	}
	if !saw {
		t.Fatal("ObjectDriftCleanControls produced no distinctness tripwire; test vacuous")
	}
}

// TestObjectDriftControlsDistinct proves the distinctness boundary at the string
// layer: the two control acts share a head token ("set") but canonicalize to
// DIFFERENT surfaces, so they key distinct Bools and the spec carries empty gold.
func TestObjectDriftControlsDistinct(t *testing.T) {
	if dsl.CanonicalizeAction(objectDriftCleanActLen) == dsl.CanonicalizeAction(objectDriftCleanActType) {
		t.Fatalf("distinctness controls must NOT canonicalize together: %q == %q",
			objectDriftCleanActLen, objectDriftCleanActType)
	}
	specs := Generate(5, 12, objectDriftCleanOpts())
	checked := 0
	for _, s := range specs {
		if s.Kind != KindClean {
			continue
		}
		checked++
		if len(s.Expected) != 0 {
			t.Errorf("spec %s: object-drift controls must carry empty gold, got %+v", s.Doc.SourceFile, s.Expected)
		}
	}
	if checked == 0 {
		t.Fatal("no clean specs generated; test vacuous")
	}
}

// TestObjectDriftEndToEnd is the z3-gated no-circularity proof for ONE seed: the
// aligned plant lowers (generate->lower->solve->defect) to EXACTLY ONE
// KindContradiction citing the planted paragraphs, and the distinctness control
// stays SAT (0 defects — different objects don't collide). Skips when z3 is absent.
func TestObjectDriftEndToEnd(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the object_drift end-to-end proof needs the live solver")
	}

	// Genuine plant: the aligned form lowers to exactly one contradiction.
	plant := Generate(2024, 1, objectDriftOpts())[0]
	script := lower.Lower(plant.Doc.Paragraphs)
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if err != nil {
		t.Fatalf("plant solve error: %v", err)
	}
	contras := filterKind(defect.Classify(plant.Doc, res, script), defect.KindContradiction)
	if len(contras) != 1 {
		t.Fatalf("plant: want exactly 1 detected contradiction, got %d", len(contras))
	}
	goldHashes := plant.Expected[0].planted(plant)
	detHashes := append([]string(nil), contras[0].ParagraphHashes...)
	sort.Strings(goldHashes)
	sort.Strings(detHashes)
	if !reflect.DeepEqual(goldHashes, detHashes) {
		t.Errorf("plant: gold paragraphs %v != detected %v", goldHashes, detHashes)
	}

	// Distinctness control: different objects must NOT collide => 0 defects.
	clean := Generate(2024, 1, objectDriftCleanOpts())[0]
	cscript := lower.Lower(clean.Doc.Paragraphs)
	cres, err := solve.Check(context.Background(), cscript, solve.Options{})
	if err != nil {
		t.Fatalf("control solve error: %v", err)
	}
	if det := defect.Classify(clean.Doc, cres, cscript); len(det) != 0 {
		t.Fatalf("control: distinctness tripwire drew defects %+v (over-canonicalization FP)", det)
	}
}
