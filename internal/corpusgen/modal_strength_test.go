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

// modalStrengthOpts forces only the opt-in modal-strength contradiction flavor.
func modalStrengthOpts() Options {
	return Options{
		DefectMix:            map[string]int{KindContradiction: 1},
		ContradictionFlavors: []string{flavorModalStrength},
		MinFiller:            0,
		MaxFiller:            2,
	}
}

// modalStrengthCleanOpts forces only CLEAN specs with the two modal-strength
// must-not-fire precision tripwires turned on.
func modalStrengthCleanOpts() Options {
	return Options{
		DefectMix:                  map[string]int{KindClean: 1},
		ModalStrengthCleanControls: true,
		MinFiller:                  0,
		MaxFiller:                  2,
	}
}

// TestModalStrengthIsOptInOnly pins that the modal-strength flavor is NEVER in
// the default eligible set: it carries the omit-as-prohibition semantic frame
// and must be reachable only via ContradictionFlavors so the default mix stays
// modal-strength-free until a caller opts in AND the lift earns the
// polarity.
func TestModalStrengthIsOptInOnly(t *testing.T) {
	for _, f := range allFlavors {
		if f == flavorModalStrength {
			t.Fatalf("flavorModalStrength must not be in allFlavors: %v", allFlavors)
		}
	}
	for _, s := range Generate(99, 10, modalStrengthOpts()) {
		if s.Kind != KindContradiction {
			t.Fatalf("expected contradiction, got %s", s.Kind)
		}
	}
}

// TestModalStrengthDeterministic proves the seeded reproducibility guarantee for
// the new flavor: the same (seed, count, opts) yields deep-equal Specs, and a
// different seed yields different Specs.
func TestModalStrengthDeterministic(t *testing.T) {
	a := Generate(2024, 16, modalStrengthOpts())
	b := Generate(2024, 16, modalStrengthOpts())
	if !reflect.DeepEqual(a, b) {
		t.Fatal("modal-strength flavor is not deterministic for seed 2024")
	}
	c := Generate(2025, 16, modalStrengthOpts())
	if reflect.DeepEqual(a, c) {
		t.Fatal("modal-strength flavor produced identical specs for different seeds")
	}
}

// TestModalStrengthPlantShape proves the load-bearing structure: the two planted
// halves share an IDENTICAL actor, an IDENTICAL Action (act representative), and
// an IDENTICAL When (antecedent), with OPPOSED Kinds — obligation (the MUST pole)
// vs prohibition (the MAY-to-omit pole, re-poled to forbid-set). The identical
// verb is what forces ONE shared act Bool, so the prohibition's sense-flip yields
// D∧¬D through the existing fold. The gold is one contradiction citing BOTH
// paragraphs.
func TestModalStrengthPlantShape(t *testing.T) {
	specs := Generate(99, 16, modalStrengthOpts())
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
		// Opposed modalities — obligation (MUST) vs prohibition (omit pole).
		if !((a.Kind == dsl.KindObligation && b.Kind == dsl.KindProhibition) ||
			(a.Kind == dsl.KindProhibition && b.Kind == dsl.KindObligation)) {
			t.Errorf("spec %s: halves must be obligation/prohibition, got %s / %s", s.Doc.SourceFile, a.Kind, b.Kind)
		}
		if a.Actor != b.Actor {
			t.Errorf("spec %s: actors differ: %q vs %q", s.Doc.SourceFile, a.Actor, b.Actor)
		}
		// IDENTICAL verb on both poles is the load-bearing same-act guard: it keys
		// ONE shared Bool (no antonym fold), so the prohibition's sense-flip fires.
		if a.Action != b.Action || a.Action != modalStrengthAttrAct {
			t.Errorf("spec %s: actions must both be %q, got %q / %q", s.Doc.SourceFile, modalStrengthAttrAct, a.Action, b.Action)
		}
		if a.When == nil || b.When == nil || !reflect.DeepEqual(a.When, b.When) {
			t.Errorf("spec %s: both halves must share an IDENTICAL antecedent, got %+v / %+v", s.Doc.SourceFile, a.When, b.When)
		}
	}
}

// TestModalStrengthProseRendersModalConflict proves the surface realization goes
// through dsl.Pretty: the obligation pole renders "<actor> shall set..." (MUST)
// and the prohibition pole renders "<actor> shall not set..." (forbidden) on the
// SAME attribute act, so the paragraph prose reads as a modal-strength conflict —
// the attribute is mandatory in one place and forbidden-to-set in another.
func TestModalStrengthProseRendersModalConflict(t *testing.T) {
	specs := Generate(99, 8, modalStrengthOpts())
	sawObl, sawPro := false, false
	for _, s := range specs {
		for _, p := range s.Doc.Paragraphs {
			for _, c := range p.Constraints {
				if c.Action != modalStrengthAttrAct {
					continue
				}
				want := dsl.Pretty(c)
				if want == "" {
					t.Fatalf("spec %s: modal-strength pole rendered empty prose", s.Doc.SourceFile)
				}
				// Paragraph.Text is the single source of truth, rendered via Pretty.
				if !strings.Contains(p.Text, strings.Join(strings.Fields(want), " ")) {
					t.Errorf("spec %s: paragraph text %q omits pole rendering %q", s.Doc.SourceFile, p.Text, want)
				}
				switch c.Kind {
				case dsl.KindObligation:
					if !strings.Contains(want, "shall set") {
						t.Errorf("spec %s: MUST pole prose %q lacks the mandate surface", s.Doc.SourceFile, want)
					}
					sawObl = true
				case dsl.KindProhibition:
					if !strings.Contains(want, "shall not set") {
						t.Errorf("spec %s: omit pole prose %q lacks the forbid-set surface", s.Doc.SourceFile, want)
					}
					sawPro = true
				}
			}
		}
	}
	if !sawObl || !sawPro {
		t.Fatalf("expected both poles rendered (obligation=%v prohibition=%v); test vacuous", sawObl, sawPro)
	}
}

// TestModalStrengthControlsAreOptIn pins that the two modal-strength tripwires
// are NOT planted by default: a plain clean spec must not carry the control act,
// and the opt-in flag must actually produce one.
func TestModalStrengthControlsAreOptIn(t *testing.T) {
	def := Generate(5, 12, Options{DefectMix: map[string]int{KindClean: 1}, MinFiller: 0, MaxFiller: 2})
	for _, s := range def {
		if specHasAction(s, "include the l attribute") {
			t.Fatalf("spec %s: default clean spec must not carry a modal-strength tripwire act", s.Doc.SourceFile)
		}
	}
	on := Generate(5, 12, modalStrengthCleanOpts())
	saw := false
	for _, s := range on {
		if specHasAction(s, "include the l attribute") {
			saw = true
		}
	}
	if !saw {
		t.Fatal("ModalStrengthCleanControls produced no tripwire act; test vacuous")
	}
}

// TestModalStrengthControlsShape proves the two must-not-fire shapes are present
// and carry empty gold: (1) SHOULD+MUST — two obligations on the mandated act,
// and (2) the permission+obligation case — permission(include) + obligation(set).
func TestModalStrengthControlsShape(t *testing.T) {
	specs := Generate(5, 12, modalStrengthCleanOpts())
	checked := 0
	for _, s := range specs {
		if s.Kind != KindClean {
			continue
		}
		checked++
		if len(s.Expected) != 0 {
			t.Errorf("spec %s: modal-strength controls must carry empty gold, got %+v", s.Doc.SourceFile, s.Expected)
		}
		// Count obligations on the mandated act and the permission tripwire.
		oblOnAttr := 0
		permInclude := false
		for _, p := range s.Doc.Paragraphs {
			for _, c := range p.Constraints {
				if c.Kind == dsl.KindObligation && c.Action == modalStrengthAttrAct {
					oblOnAttr++
				}
				if c.Kind == dsl.KindPermission && c.Action == "include the l attribute" {
					permInclude = true
				}
			}
		}
		// (1) SHOULD+MUST control + (2) obligation half of the permission+obligation control =
		// three obligations on the mandated act.
		if oblOnAttr < 3 {
			t.Errorf("spec %s: want >=3 obligations on %q (SHOULD+MUST pair + permission-control obligation), got %d", s.Doc.SourceFile, modalStrengthAttrAct, oblOnAttr)
		}
		// (2) the permission half.
		if !permInclude {
			t.Errorf("spec %s: missing permission(include) permission+obligation control", s.Doc.SourceFile)
		}
	}
	if checked == 0 {
		t.Fatal("no clean specs generated; test vacuous")
	}
}

// TestModalStrengthEndToEnd is the z3-gated no-circularity proof for ONE seed:
// the genuine plant lowers+solves to UNSAT and the detector independently
// classifies exactly one KindContradiction citing the planted paragraphs — via
// the existing obligation/prohibition fold, NO probe; both clean controls draw
// no defect. Skips when z3 is absent.
func TestModalStrengthEndToEnd(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the modal-strength end-to-end proof needs the live solver")
	}

	// Genuine plant: the obligation/prohibition fold must go UNSAT and the
	// detector must report exactly one contradiction over both planted paragraphs.
	plant := Generate(2024, 1, modalStrengthOpts())[0]
	script := lower.Lower(plant.Doc.Paragraphs)
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if err != nil {
		t.Fatalf("plant solve error: %v", err)
	}
	if res.Status != solve.StatusUnsat {
		t.Fatalf("plant solved %s, want unsat (obligation/prohibition fold)", res.Status)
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

	// Clean control: both tripwires must stay SAT and draw no defect.
	clean := Generate(2024, 1, modalStrengthCleanOpts())[0]
	cscript := lower.Lower(clean.Doc.Paragraphs)
	cres, err := solve.Check(context.Background(), cscript, solve.Options{})
	if err != nil {
		t.Fatalf("control solve error: %v", err)
	}
	if cres.Status != solve.StatusSat {
		t.Fatalf("control solved %s, want sat (both modal-strength tripwires co-satisfiable)", cres.Status)
	}
	if det := defect.Classify(clean.Doc, cres, cscript); len(det) != 0 {
		t.Fatalf("control: modal-strength tripwires drew defects %+v", det)
	}
}
