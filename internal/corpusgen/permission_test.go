package corpusgen

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// permissionOpts forces only the (now reversed) permission flavor. Post the
// permission-collision reversal these specs are CLEAN (Kind == KindClean, empty
// gold): the permission(X) + prohibition(X) shape is no longer a contradiction.
func permissionOpts() Options {
	return Options{
		DefectMix:            map[string]int{KindContradiction: 1},
		ContradictionFlavors: []string{flavorObligationVsPermission},
		MinFiller:            0,
		MaxFiller:            2,
	}
}

// permissionVsObligationOpts forces only the reversed opposite-obligation flavor:
// permission(accept) vs conditional obligation(deny). Also CLEAN post-reversal.
func permissionVsObligationOpts() Options {
	return Options{
		DefectMix:            map[string]int{KindContradiction: 1},
		ContradictionFlavors: []string{flavorPermissionVsObligation},
		MinFiller:            0,
		MaxFiller:            2,
	}
}

// TestPermissionVsObligationPlantShape proves the structure of the reversed
// opposite-obligation shape survives as a clean spec: a permission half (antonym
// "accept") and a CONDITIONAL obligation half (antonym "deny") on the SAME actor,
// folding to ONE act Bool with OPPOSITE sense, over INDEPENDENT antecedents. The
// spec is CLEAN (Kind == KindClean, no gold) — the reversal certified the class.
func TestPermissionVsObligationPlantShape(t *testing.T) {
	specs := Generate(7, 16, permissionVsObligationOpts())
	for _, s := range specs {
		if s.Kind != KindClean || len(s.Expected) != 0 {
			t.Fatalf("spec %s: reversed permission_vs_obligation must be a CLEAN spec with no gold, got Kind=%s Expected=%+v", s.Doc.SourceFile, s.Kind, s.Expected)
		}
		// The planted permission half is the single permission (filler is all
		// unconditional obligations); the obligation half is the conditional
		// obligation whose act folds to the SAME representative (antonym fold).
		perm := singlePermission(t, s)
		permRep, _ := dsl.ResolveAntonym(dsl.CanonicalizeAction(perm.Action))
		obl := oppositeModalPartner(t, s, dsl.KindObligation, permRep)
		if perm.Actor != obl.Actor {
			t.Errorf("spec %s: actors differ: %q vs %q", s.Doc.SourceFile, perm.Actor, obl.Actor)
		}
		// Independent antecedents (different variables) — jointly reachable.
		if perm.When == nil || obl.When == nil {
			t.Fatalf("spec %s: both halves must carry an antecedent, got %+v / %+v", s.Doc.SourceFile, perm.When, obl.When)
		}
		if perm.When.Variable == obl.When.Variable {
			t.Errorf("spec %s: antecedents must be over INDEPENDENT variables (jointly reachable), both %q", s.Doc.SourceFile, perm.When.Variable)
		}
	}
}

// TestPermissionVsObligationCertifiesClean is the z3-gated proof for the reversed
// opposite-obligation shape: the genuine shape lowers to NO permission probe and
// the detector reports ZERO contradictions (certifies clean). Skips when z3 is
// absent.
func TestPermissionVsObligationCertifiesClean(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the permission-vs-obligation clean proof needs the live solver")
	}
	plant := Generate(7, 1, permissionVsObligationOpts())[0]
	script := lower.Lower(plant.Doc.Paragraphs)
	if strings.Contains(script.Source, "<<CHECK:perm|") {
		t.Errorf("reversed permission_vs_obligation must emit NO perm probe:\n%s", script.Source)
	}
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if err != nil {
		t.Fatalf("plant solve error: %v", err)
	}
	contras := filterKind(defect.Classify(plant.Doc, res, script), defect.KindContradiction)
	if len(contras) != 0 {
		t.Fatalf("reversed permission_vs_obligation must yield ZERO contradictions, got %d: %+v", len(contras), contras)
	}
}

// permissionCleanOpts forces only CLEAN specs with the permission must-not-fire
// precision tripwires turned on.
func permissionCleanOpts() Options {
	return Options{
		DefectMix:               map[string]int{KindClean: 1},
		PermissionCleanControls: true,
		MinFiller:               0,
		MaxFiller:               2,
	}
}

// TestPermissionIsOptInOnly pins that the permission flavor is NEVER in the
// default eligible set: it is reachable only via ContradictionFlavors. Post the
// reversal the elected flavor produces a CLEAN spec (no contradiction).
func TestPermissionIsOptInOnly(t *testing.T) {
	for _, f := range allFlavors {
		if f == flavorObligationVsPermission {
			t.Fatalf("flavorObligationVsPermission must not be in allFlavors: %v", allFlavors)
		}
	}
	for _, s := range Generate(99, 10, permissionOpts()) {
		if s.Kind != KindClean {
			t.Fatalf("reversed permission flavor must yield a CLEAN spec, got %s", s.Kind)
		}
		if len(s.Expected) != 0 {
			t.Fatalf("reversed permission flavor must carry empty gold, got %+v", s.Expected)
		}
	}
}

// TestPermissionDeterministic proves the seeded reproducibility guarantee for the
// reversed flavor: the same (seed, count, opts) yields deep-equal Specs.
func TestPermissionDeterministic(t *testing.T) {
	a := Generate(2024, 16, permissionOpts())
	b := Generate(2024, 16, permissionOpts())
	if !reflect.DeepEqual(a, b) {
		t.Fatal("permission flavor is not deterministic for seed 2024")
	}
	c := Generate(2025, 16, permissionOpts())
	if reflect.DeepEqual(a, c) {
		t.Fatal("permission flavor produced identical specs for different seeds")
	}
}

// TestPermissionPlantShape proves the structure of the reversed permission shape
// survives as a clean spec: two halves share an IDENTICAL actor, an IDENTICAL
// Action, and an IDENTICAL When, with OPPOSED Kinds — permission vs prohibition.
// The spec is CLEAN (no gold) post-reversal.
func TestPermissionPlantShape(t *testing.T) {
	specs := Generate(99, 16, permissionOpts())
	for _, s := range specs {
		if s.Kind != KindClean || len(s.Expected) != 0 {
			t.Fatalf("spec %s: reversed permission must be a CLEAN spec with no gold, got Kind=%s Expected=%+v", s.Doc.SourceFile, s.Kind, s.Expected)
		}
		// The planted permission is the single permission (filler is unconditional
		// obligations); its partner is the prohibition on the SAME permAct.
		perm := singlePermission(t, s)
		if perm.Action != permAct {
			t.Errorf("spec %s: planted permission action = %q, want %q", s.Doc.SourceFile, perm.Action, permAct)
		}
		prohib := oppositeModalPartner(t, s, dsl.KindProhibition, "")
		if prohib.Action != permAct {
			t.Errorf("spec %s: planted prohibition action = %q, want %q", s.Doc.SourceFile, prohib.Action, permAct)
		}
		if perm.Actor != prohib.Actor {
			t.Errorf("spec %s: actors differ: %q vs %q", s.Doc.SourceFile, perm.Actor, prohib.Actor)
		}
		if perm.When == nil || prohib.When == nil || !reflect.DeepEqual(perm.When, prohib.When) {
			t.Errorf("spec %s: both halves must share an IDENTICAL antecedent, got %+v / %+v", s.Doc.SourceFile, perm.When, prohib.When)
		}
	}
}

// TestPermissionProseRendersMay proves the surface realization goes through
// dsl.Pretty: the permission half renders as "<actor> may <act>" in the
// generated paragraph prose (the corpusgen pipeline's normal path).
func TestPermissionProseRendersMay(t *testing.T) {
	specs := Generate(99, 8, permissionOpts())
	saw := false
	for _, s := range specs {
		for _, p := range s.Doc.Paragraphs {
			for _, c := range p.Constraints {
				if c.Kind == dsl.KindPermission && c.Action == permAct {
					want := dsl.Pretty(c)
					if want == "" {
						t.Fatalf("spec %s: permission rendered empty prose", s.Doc.SourceFile)
					}
					// Paragraph.Text is the single source of truth, rendered via Pretty
					// (collapsed to a single line by renderConstraints).
					if !strings.Contains(p.Text, strings.Join(strings.Fields(want), " ")) {
						t.Errorf("spec %s: paragraph text %q omits permission rendering %q", s.Doc.SourceFile, p.Text, want)
					}
					saw = true
				}
			}
		}
	}
	if !saw {
		t.Fatal("no permission constraint rendered; test vacuous")
	}
}

// TestPermissionControlsAreOptIn pins that the permission tripwires are NOT
// planted by default: a plain clean spec must not carry the control acts.
func TestPermissionControlsAreOptIn(t *testing.T) {
	def := Generate(5, 12, Options{DefectMix: map[string]int{KindClean: 1}, MinFiller: 0, MaxFiller: 2})
	for _, s := range def {
		if specHasAction(s, permAntonymMay) || specHasAction(s, "rotate the key") {
			t.Fatalf("spec %s: default clean spec must not carry a permission tripwire act", s.Doc.SourceFile)
		}
	}
	on := Generate(5, 12, permissionCleanOpts())
	saw := false
	for _, s := range on {
		if specHasAction(s, "rotate the key") {
			saw = true
		}
	}
	if !saw {
		t.Fatal("PermissionCleanControls produced no tripwire act; test vacuous")
	}
}

// TestPermissionControlsShape proves the must-not-fire shapes are present and
// carry empty gold: (1) permission+obligation, (2) the cross-Kind antonym pair,
// (3) a lone permission, (4) permission+prohibition on mutually-exclusive
// antecedents over one act, (5) the GUARDED co-satisfiable shape,
// (6) the guarded opposite-obligation shape, and (7) the DEAD-PERMISSION shape
// (G_p ⇒ G_q, guard-subsumed conjunction). (5)–(7) are the reversal's headline
// controls — the live FP cause and the dead-permission limiting case.
func TestPermissionControlsShape(t *testing.T) {
	specs := Generate(5, 12, permissionCleanOpts())
	checked := 0
	for _, s := range specs {
		if s.Kind != KindClean {
			continue
		}
		checked++
		if len(s.Expected) != 0 {
			t.Errorf("spec %s: permission controls must carry empty gold, got %+v", s.Doc.SourceFile, s.Expected)
		}
		kinds := map[dsl.Kind]map[string]bool{}
		// deadPermGuards records the WhenAll guard atoms on the dead-permission
		// control's permission half (control 7) so we can assert subsumption.
		var deadPermGuards []dsl.Condition
		for _, p := range s.Doc.Paragraphs {
			for _, c := range p.Constraints {
				if kinds[c.Kind] == nil {
					kinds[c.Kind] = map[string]bool{}
				}
				kinds[c.Kind][c.Action] = true
				if c.Kind == dsl.KindPermission && c.Action == "cache the response" && len(c.WhenAll) > 0 {
					deadPermGuards = c.WhenAll
				}
			}
		}
		// (1) permission + obligation on permAct.
		if !kinds[dsl.KindPermission][permAct] || !kinds[dsl.KindObligation][permAct] {
			t.Errorf("spec %s: missing permission+obligation control on %q", s.Doc.SourceFile, permAct)
		}
		// (2) cross-Kind antonym pair.
		if !kinds[dsl.KindPermission][permAntonymMay] || !kinds[dsl.KindProhibition][permAntonymPro] {
			t.Errorf("spec %s: missing cross-Kind antonym control", s.Doc.SourceFile)
		}
		// (3) lone permission.
		if !kinds[dsl.KindPermission]["emit a warning"] {
			t.Errorf("spec %s: missing lone-permission control", s.Doc.SourceFile)
		}
		// (4) mutually-exclusive permission/prohibition over one act.
		if !kinds[dsl.KindPermission]["rotate the key"] || !kinds[dsl.KindProhibition]["rotate the key"] {
			t.Errorf("spec %s: missing mutually-exclusive permission/prohibition control", s.Doc.SourceFile)
		}
		// (5) guarded co-satisfiable permission/prohibition on "store the response".
		if !kinds[dsl.KindPermission]["store the response"] || !kinds[dsl.KindProhibition]["store the response"] {
			t.Errorf("spec %s: missing guarded co-satisfiable control (5)", s.Doc.SourceFile)
		}
		// (7) dead-permission control: the permission's guard is a CONJUNCTION that
		// subsumes the prohibition's guard atom (no_store==true), i.e. G_p ⇒ G_q.
		if !kinds[dsl.KindPermission]["cache the response"] || !kinds[dsl.KindProhibition]["cache the response"] {
			t.Errorf("spec %s: missing dead-permission control (7)", s.Doc.SourceFile)
		}
		if len(deadPermGuards) < 2 {
			t.Errorf("spec %s: dead-permission control (7) must guard the permission with a CONJUNCTION (G_p ⇒ G_q), got WhenAll=%+v", s.Doc.SourceFile, deadPermGuards)
		} else {
			sawProhibAtom := false
			for _, g := range deadPermGuards {
				if g.Variable == "no_store" {
					sawProhibAtom = true
				}
			}
			if !sawProhibAtom {
				t.Errorf("spec %s: dead-permission permission guard must INCLUDE the prohibition's guard atom (no_store) to be guard-subsumed, got %+v", s.Doc.SourceFile, deadPermGuards)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no clean specs generated; test vacuous")
	}
}

// TestPermissionCleanControlsCertifyClean is the z3-gated proof that the
// permission clean-control batch — including the guarded co-satisfiable (5),
// opposite-obligation (6) and dead-permission (7) shapes — draws ZERO defects.
// Skips when z3 is absent.
func TestPermissionCleanControlsCertifyClean(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the permission clean-control proof needs the live solver")
	}
	clean := Generate(2024, 1, permissionCleanOpts())[0]
	cscript := lower.Lower(clean.Doc.Paragraphs)
	if strings.Contains(cscript.Source, "<<CHECK:perm|") {
		t.Errorf("permission clean controls must emit NO perm probe:\n%s", cscript.Source)
	}
	cres, err := solve.Check(context.Background(), cscript, solve.Options{})
	if err != nil {
		t.Fatalf("control solve error: %v", err)
	}
	if det := defect.Classify(clean.Doc, cres, cscript); len(det) != 0 {
		t.Fatalf("control: permission tripwires drew defects %+v", det)
	}
}

// singlePermission returns the spec's single planted permission constraint. The
// single-flavor permission specs carry exactly one permission (filler is all
// unconditional obligations), so this unambiguously locates the planted half
// without relying on a gold (the reversed clean specs no longer carry one).
func singlePermission(t *testing.T, s Spec) dsl.Constraint {
	t.Helper()
	var found []dsl.Constraint
	for _, p := range s.Doc.Paragraphs {
		for _, c := range p.Constraints {
			if c.Kind == dsl.KindPermission {
				found = append(found, c)
			}
		}
	}
	if len(found) != 1 {
		t.Fatalf("spec %s: expected exactly one planted permission, got %d", s.Doc.SourceFile, len(found))
	}
	return found[0]
}

// oppositeModalPartner returns the spec's planted opposite-modal partner of the
// given Kind. When actRep is non-empty it requires the partner's act to fold to
// that representative (the antonym-fold partner, distinguishing the planted
// conditional obligation from unconditional filler obligations). When actRep is
// empty it requires the partner to be conditional (filler obligations are
// unconditional), which uniquely selects the planted prohibition.
func oppositeModalPartner(t *testing.T, s Spec, kind dsl.Kind, actRep string) dsl.Constraint {
	t.Helper()
	var found []dsl.Constraint
	for _, p := range s.Doc.Paragraphs {
		for _, c := range p.Constraints {
			if c.Kind != kind || c.When == nil {
				continue
			}
			if actRep != "" {
				rep, _ := dsl.ResolveAntonym(dsl.CanonicalizeAction(c.Action))
				if rep != actRep {
					continue
				}
			}
			found = append(found, c)
		}
	}
	if len(found) != 1 {
		t.Fatalf("spec %s: expected exactly one planted %s partner (actRep=%q), got %d", s.Doc.SourceFile, kind, actRep, len(found))
	}
	return found[0]
}
