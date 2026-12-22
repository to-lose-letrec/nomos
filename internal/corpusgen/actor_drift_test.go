package corpusgen

import (
	"context"
	"reflect"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// actorDriftOpts forces only the opt-in actor-drift contradiction flavor.
func actorDriftOpts() Options {
	return Options{
		DefectMix:            map[string]int{KindContradiction: 1},
		ContradictionFlavors: []string{flavorActorDrift},
		MinFiller:            0,
		MaxFiller:            2,
	}
}

// TestActorDriftIsOptInOnly pins that the actor-drift flavor is NEVER in the
// default eligible set: on current code it plants a contradiction the detector
// MISSES (the blank-actor half keys on a different Bool), so seeding it into the
// default mix would silently inject false negatives. It is reachable only via
// ContradictionFlavors.
func TestActorDriftIsOptInOnly(t *testing.T) {
	for _, f := range allFlavors {
		if f == flavorActorDrift {
			t.Fatalf("flavorActorDrift must not be in allFlavors: %v", allFlavors)
		}
	}
	for _, s := range Generate(99, 10, actorDriftOpts()) {
		if s.Kind != KindContradiction {
			t.Fatalf("expected contradiction, got %s", s.Kind)
		}
	}
}

// TestActorDriftPlantShape proves the load-bearing structure: the two planted
// halves share an IDENTICAL Action and an IDENTICAL When (antecedent) and carry
// OPPOSED modalities (obligation vs prohibition), while exactly ONE half's Actor
// is BLANKED (actorDriftBlank == "") and the other names the domain's single
// actor A. The gold is one contradiction citing BOTH paragraphs.
func TestActorDriftPlantShape(t *testing.T) {
	specs := Generate(99, 16, actorDriftOpts())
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

		// Opposed modalities — a genuine obligation-vs-prohibition contradiction.
		if !((a.Kind == dsl.KindObligation && b.Kind == dsl.KindProhibition) ||
			(a.Kind == dsl.KindProhibition && b.Kind == dsl.KindObligation)) {
			t.Errorf("spec %s: halves must be opposed modalities, got %s / %s", s.Doc.SourceFile, a.Kind, b.Kind)
		}
		// Action IDENTICAL on both halves.
		if a.Action != b.Action {
			t.Errorf("spec %s: actions differ: %q vs %q", s.Doc.SourceFile, a.Action, b.Action)
		}
		// When IDENTICAL and non-nil on both halves.
		if !reflect.DeepEqual(a.When, b.When) {
			t.Errorf("spec %s: When differs: %+v vs %+v", s.Doc.SourceFile, a.When, b.When)
		}
		if a.When == nil {
			t.Errorf("spec %s: actor-drift plant must carry a shared antecedent", s.Doc.SourceFile)
		}
		// Exactly ONE half is blanked; the other names a non-blank actor.
		blanks, named := 0, 0
		for _, h := range []dsl.Constraint{a, b} {
			if h.Actor == actorDriftBlank {
				blanks++
			} else {
				named++
			}
		}
		if blanks != 1 || named != 1 {
			t.Errorf("spec %s: exactly one half must be blanked (blanks=%d named=%d): %q / %q", s.Doc.SourceFile, blanks, named, a.Actor, b.Actor)
		}
		// The named half must carry a non-blank actor (the document's single
		// actor A — the anchor actor defaulting defaults the blank half to).
		namedActor := a.Actor
		if a.Actor == actorDriftBlank {
			namedActor = b.Actor
		}
		if namedActor == "" {
			t.Errorf("spec %s: named half must carry a non-blank actor", s.Doc.SourceFile)
		}
	}
}

// TestActorDriftBlankIsDSLNoActor pins that the blanked half uses the DSL's
// representation of "no actor" — the empty string — which is exactly what a
// dropped-actor lift produces and what lower.ensureBoolAct keys distinctly.
func TestActorDriftBlankIsDSLNoActor(t *testing.T) {
	if actorDriftBlank != "" {
		t.Fatalf("actorDriftBlank must be the empty string (DSL no-actor), got %q", actorDriftBlank)
	}
	specs := Generate(99, 8, actorDriftOpts())
	for _, s := range specs {
		halves := plantedConstraints(t, s)
		sawBlank := false
		for _, h := range halves {
			if h.Actor == "" {
				sawBlank = true
			}
		}
		if !sawBlank {
			t.Fatalf("spec %s: actor-drift plant must blank one half's Actor", s.Doc.SourceFile)
		}
	}
}

// TestActorDriftBandRecoveredByActorDefaulting is the actor defaulting slice (1) RECALL gate
// (repurposed from the FN-baseline TestActorDriftScoresAsMissOnCurrentCode,
// exactly as the antonym sign-fold repurposed its baseline into TestAntonymBandRecoveredByAntonymFold).
// BEFORE actor defaulting this band scored recall 0.000: the blank-actor half keyed on
// "|action" while the named half keyed on "A|action" — DISTINCT Bools, no
// collision — so every plant solved SAT and scored a MISS. actor defaulting's
// single-document actor defaulting (canon.NormalizeActors, applied
// post-lift/pre-lower in the shipped pipeline AND in the scorer for parity)
// fills the blank half's actor with the document's single named actor A, so
// both opposed halves key on "A|action" under the shared antecedent: the block
// is UNSAT and the model-free scorer records every plant as a TRUE POSITIVE.
//
// The flip this test pins: recall 0.000 → 1.000, FP stays 0. Skips when z3 is
// absent.
func TestActorDriftBandRecoveredByActorDefaulting(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the recall gate needs the live solver")
	}
	specs := Generate(2024, 16, actorDriftOpts())
	rep := Score(specs, "")
	if rep.Specs == 0 || rep.Unscored != 0 {
		t.Fatalf("expected all specs scored, got %+v", rep)
	}
	c := rep.ByKind[KindContradiction]
	// Every plant is now RECOVERED: actor defaulting closes the gap.
	if c.TP != len(specs) {
		t.Errorf("actor-drift band must score TP=%d after actor defaulting, got TP=%d (%+v)", len(specs), c.TP, c)
	}
	if c.FN != 0 {
		t.Errorf("no actor-drift plant may MISS after actor defaulting (FN=%d), want 0 (%+v)", c.FN, c)
	}
	if c.FP != 0 {
		t.Errorf("actor-drift band must still draw 0 FP, got FP=%d (%+v)", c.FP, c)
	}
	if r := c.Recall(); r != 1.0 {
		t.Errorf("actor-drift-band recall must be 1.000 after actor defaulting, got %.3f (%+v)", r, c)
	}
	// Per-spec, the solver must confirm every plant now solves UNSAT once the
	// blank actor is defaulted — the contradiction is recovered, not latent.
	// Lower the NORMALIZED document, mirroring the scorer's post-lift/pre-lower
	// placement.
	for _, s := range specs {
		script := lower.Lower(canon.NormalizeActors(s.Doc).Paragraphs)
		res, err := solve.Check(context.Background(), script, solve.Options{})
		if err != nil {
			t.Fatalf("spec %s: solve error: %v", s.Doc.SourceFile, err)
		}
		if res.Status != solve.StatusUnsat {
			t.Fatalf("spec %s: actor-drift plant solved %s, want unsat after actor defaulting", s.Doc.SourceFile, res.Status)
		}
	}
}

// actorDriftCleanOpts forces only CLEAN specs with the actor-drift precision
// tripwires turned on.
func actorDriftCleanOpts() Options {
	return Options{
		DefectMix:               map[string]int{KindClean: 1},
		ActorDriftCleanControls: true,
		MinFiller:               0,
		MaxFiller:               2,
	}
}

// TestActorDriftCleanControlsAreOptIn pins that the actor-drift tripwires are
// NOT planted by default: a plain clean spec must not carry the control actors,
// while a spec generated with ActorDriftCleanControls must.
func TestActorDriftCleanControlsAreOptIn(t *testing.T) {
	def := Generate(5, 12, Options{DefectMix: map[string]int{KindClean: 1}, MinFiller: 0, MaxFiller: 2})
	for _, s := range def {
		if specHasActor(s, actorDriftActorA) || specHasActor(s, actorDriftActorB) {
			t.Fatalf("spec %s: default clean spec must not carry actor-drift tripwire actors", s.Doc.SourceFile)
		}
	}
	on := Generate(5, 12, actorDriftCleanOpts())
	saw := false
	for _, s := range on {
		if specHasActor(s, actorDriftActorA) && specHasActor(s, actorDriftActorB) {
			saw = true
		}
	}
	if !saw {
		t.Fatal("ActorDriftCleanControls produced no tripwire actors; test vacuous")
	}
}

// TestActorDriftCleanControlsShape proves the three tripwire shapes actor defaulting must
// never fire on: (a) cross-actor (two distinct named actors), (b) multi-actor-
// with-blank (a blank half plus >1 distinct named actor), and (c) all-blank
// (every actor blank, on opposed antecedents).
func TestActorDriftCleanControlsShape(t *testing.T) {
	specs := Generate(5, 12, actorDriftCleanOpts())
	checked := 0
	for _, s := range specs {
		if s.Kind != KindClean {
			continue
		}
		checked++

		// Shape (a): two distinct NAMED actors, opposing modalities, same action
		// (actorDriftActionA) and a non-nil shared When.
		var aOblActor, aProActor string
		// Shape (b): a blank obligation and a named prohibition on actorDriftActionB,
		// plus a second distinct named actor present in the document.
		sawBlankOblB, sawNamedProB := false, false
		// Shape (c): blank obligation + blank prohibition on actorDriftActionC with
		// OPPOSED antecedents.
		var cOblWhen, cProWhen *dsl.Condition
		sawBlankOblC, sawBlankProC := false, false
		namedActors := map[string]bool{}

		for _, p := range s.Doc.Paragraphs {
			for _, c := range p.Constraints {
				if c.Actor != actorDriftBlank {
					namedActors[c.Actor] = true
				}
				switch c.Action {
				case actorDriftActionA:
					if c.Kind == dsl.KindObligation {
						aOblActor = c.Actor
					}
					if c.Kind == dsl.KindProhibition {
						aProActor = c.Actor
					}
				case actorDriftActionB:
					if c.Kind == dsl.KindObligation && c.Actor == actorDriftBlank {
						sawBlankOblB = true
					}
					if c.Kind == dsl.KindProhibition && c.Actor == actorDriftActorA {
						sawNamedProB = true
					}
				case actorDriftActionC:
					if c.Actor != actorDriftBlank {
						t.Errorf("spec %s: all-blank control %q must carry a blank actor, got %q", s.Doc.SourceFile, actorDriftActionC, c.Actor)
					}
					switch c.Kind {
					case dsl.KindObligation:
						sawBlankOblC = true
						cOblWhen = c.When
					case dsl.KindProhibition:
						sawBlankProC = true
						cProWhen = c.When
					}
				}
			}
		}

		// (a) cross-actor: both halves named, DISTINCT, neither blank.
		if aOblActor == "" || aProActor == "" {
			t.Errorf("spec %s: cross-actor control must name BOTH halves, got obl=%q pro=%q", s.Doc.SourceFile, aOblActor, aProActor)
		}
		if aOblActor == aProActor {
			t.Errorf("spec %s: cross-actor control actors must DIFFER, both = %q", s.Doc.SourceFile, aOblActor)
		}

		// (b) multi-actor-with-blank: blank obligation + named prohibition present,
		// AND the document names >1 distinct actor.
		if !sawBlankOblB || !sawNamedProB {
			t.Errorf("spec %s: multi-actor-with-blank control missing (blankObl=%v namedPro=%v)", s.Doc.SourceFile, sawBlankOblB, sawNamedProB)
		}
		if len(namedActors) < 2 {
			t.Errorf("spec %s: multi-actor control requires >1 distinct named actor, got %v", s.Doc.SourceFile, namedActors)
		}

		// (c) all-blank: both halves blank, OPPOSED antecedents.
		if !sawBlankOblC || !sawBlankProC {
			t.Errorf("spec %s: all-blank control missing (blankObl=%v blankPro=%v)", s.Doc.SourceFile, sawBlankOblC, sawBlankProC)
		}
		if cOblWhen == nil || cProWhen == nil {
			t.Fatalf("spec %s: all-blank control halves must both be conditional", s.Doc.SourceFile)
		}
		if cOblWhen.Variable != cProWhen.Variable || cOblWhen.Value != cProWhen.Value {
			t.Errorf("spec %s: all-blank antecedents must gate one (variable,value): %+v vs %+v", s.Doc.SourceFile, cOblWhen, cProWhen)
		}
		if !((cOblWhen.Op == dsl.OpEq && cProWhen.Op == dsl.OpNe) || (cOblWhen.Op == dsl.OpNe && cProWhen.Op == dsl.OpEq)) {
			t.Errorf("spec %s: all-blank antecedents must be OPPOSED (== / !=): %s vs %s", s.Doc.SourceFile, cOblWhen.Op, cProWhen.Op)
		}

		// The control plants NO gold — it is a clean spec.
		if len(s.Expected) != 0 {
			t.Errorf("spec %s: actor-drift-clean control must carry empty gold, got %+v", s.Doc.SourceFile, s.Expected)
		}
	}
	if checked == 0 {
		t.Fatal("no clean specs generated; test vacuous")
	}
}

// TestActorDriftCleanControlsScoreZeroFP is the precision guarantee: with the
// actor-drift tripwires turned on, the detector must record ZERO false positives
// (and, being clean specs, zero TP and zero FN) on CURRENT code. This is the
// 0-FP baseline actor defaulting must preserve: a cross-paragraph actor-defaulting
// normalizer must NOT fire on a cross-actor, multi-actor-with-blank, or
// all-blank shape. Skips when z3 is absent.
func TestActorDriftCleanControlsScoreZeroFP(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the precision baseline needs the live solver")
	}
	specs := Generate(2024, 24, actorDriftCleanOpts())
	rep := Score(specs, "")
	if rep.Specs == 0 || rep.Unscored != 0 {
		t.Fatalf("expected all specs scored, got %+v", rep)
	}
	if rep.Overall.FP != 0 {
		t.Errorf("actor-drift-clean controls must score 0 FP on current code, got FP=%d (%+v)", rep.Overall.FP, rep.Overall)
	}
	if rep.Overall.TP != 0 || rep.Overall.FN != 0 {
		t.Errorf("clean controls carry no gold: want TP=0 FN=0, got TP=%d FN=%d", rep.Overall.TP, rep.Overall.FN)
	}
	// Each spec must independently solve SAT and draw no defect — THROUGH the
	// normalizer, so the cross-actor, multi-actor-with-blank, and all-blank
	// shapes are proven to survive actor defaulting unchanged. NormalizeActors is a no-op
	// on all three (0 or >1 distinct named actor), so they stay SAT.
	for _, s := range specs {
		doc := canon.NormalizeActors(s.Doc)
		script := lower.Lower(doc.Paragraphs)
		res, err := solve.Check(context.Background(), script, solve.Options{})
		if err != nil {
			t.Fatalf("spec %s: solve error: %v", s.Doc.SourceFile, err)
		}
		if res.Status != solve.StatusSat {
			t.Errorf("spec %s: actor-drift-clean control solved %s, want sat", s.Doc.SourceFile, res.Status)
		}
		if det := defect.Classify(doc, res, script); len(det) != 0 {
			t.Errorf("spec %s: actor-drift-clean control drew defects %+v", s.Doc.SourceFile, det)
		}
	}
}

// specHasActor reports whether any constraint in the spec carries the given
// actor surface.
func specHasActor(s Spec, actor string) bool {
	for _, p := range s.Doc.Paragraphs {
		for _, c := range p.Constraints {
			if c.Actor == actor {
				return true
			}
		}
	}
	return false
}
