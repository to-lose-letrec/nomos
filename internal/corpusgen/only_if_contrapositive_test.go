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

// onlyIfOpts forces only the opt-in only_if_contrapositive contradiction flavor.
func onlyIfOpts() Options {
	return Options{
		DefectMix:            map[string]int{KindContradiction: 1},
		ContradictionFlavors: []string{flavorOnlyIfContrapositive},
		MinFiller:            0,
		MaxFiller:            3,
	}
}

// onlyIfCleanOpts forces only CLEAN specs with the four only-if must-not-fire
// precision tripwires turned on.
func onlyIfCleanOpts() Options {
	return Options{
		DefectMix:                    map[string]int{KindClean: 1},
		OnlyIfContrapositiveControls: true,
		MinFiller:                    0,
		MaxFiller:                    3,
	}
}

// TestOnlyIfIsOptInOnly pins that the flavor is NEVER in the default eligible
// set: it exercises the contrapositive derivation and must be reachable only via
// ContradictionFlavors so the default mix stays only-if-free until a
// caller opts in.
func TestOnlyIfIsOptInOnly(t *testing.T) {
	for _, f := range allFlavors {
		if f == flavorOnlyIfContrapositive {
			t.Fatalf("flavorOnlyIfContrapositive must not be in allFlavors: %v", allFlavors)
		}
	}
	for _, s := range Generate(99, 10, onlyIfOpts()) {
		if s.Kind != KindContradiction {
			t.Fatalf("expected contradiction, got %s", s.Kind)
		}
	}
}

// TestOnlyIfDeterministic proves the seeded reproducibility guarantee: the same
// (seed, count, opts) yields deep-equal Specs; a different seed differs (the
// filler placement varies).
func TestOnlyIfDeterministic(t *testing.T) {
	a := Generate(2024, 16, onlyIfOpts())
	b := Generate(2024, 16, onlyIfOpts())
	if !reflect.DeepEqual(a, b) {
		t.Fatal("only_if_contrapositive flavor is not deterministic for seed 2024")
	}
	c := Generate(2025, 16, onlyIfOpts())
	if reflect.DeepEqual(a, c) {
		t.Fatal("only_if_contrapositive flavor produced identical specs for different seeds")
	}
}

// TestOnlyIfPlantShape proves the load-bearing structure: an only-if obligation
// (OnlyIf=true, conditional) on oiAct plus a plain conditional obligation on the
// SAME act, gated on INDEPENDENT variables so ¬C∧D is reachable. The gold cites
// BOTH paragraphs.
func TestOnlyIfPlantShape(t *testing.T) {
	specs := Generate(99, 16, onlyIfOpts())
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
		if a.Kind != dsl.KindObligation || b.Kind != dsl.KindObligation {
			t.Errorf("spec %s: both halves must be obligations, got %s / %s", s.Doc.SourceFile, a.Kind, b.Kind)
		}
		// Exactly ONE half carries the only-if tag (the necessity half).
		if a.OnlyIf == b.OnlyIf {
			t.Errorf("spec %s: exactly one half must be OnlyIf, got %v / %v", s.Doc.SourceFile, a.OnlyIf, b.OnlyIf)
		}
		if a.Actor != b.Actor {
			t.Errorf("spec %s: actors differ: %q vs %q", s.Doc.SourceFile, a.Actor, b.Actor)
		}
		if dsl.CanonicalizeAction(a.Action) != dsl.CanonicalizeAction(b.Action) {
			t.Errorf("spec %s: acts must align to one canonical surface, got %q / %q", s.Doc.SourceFile, a.Action, b.Action)
		}
		// The two antecedents must range over DIFFERENT variables so ¬C∧D is
		// reachable (independent variables, the ssh shape).
		if a.When == nil || b.When == nil {
			t.Fatalf("spec %s: both halves must be conditional, got %+v / %+v", s.Doc.SourceFile, a.When, b.When)
		}
		if a.When.Variable == b.When.Variable {
			t.Errorf("spec %s: halves must gate on DIFFERENT variables for ¬C∧D reachability, both %q", s.Doc.SourceFile, a.When.Variable)
		}
	}
}

// TestOnlyIfProseRendersOnlyIf proves the surface realization goes through
// dsl.Pretty: the only-if half renders "<actor> shall <act> only if <when>" in
// the generated paragraph prose.
func TestOnlyIfProseRendersOnlyIf(t *testing.T) {
	c := dsl.Constraint{
		Kind: dsl.KindObligation, Actor: "the server", Action: oiAct,
		When: &dsl.Condition{Variable: oiVarReply, Op: dsl.OpEq, Value: oiValReply}, OnlyIf: true,
	}
	got := dsl.Pretty(c)
	want := "the server shall respond to the peer only if reply_requested == true."
	if got != want {
		t.Errorf("only-if rendering mismatch:\n got %q\nwant %q", got, want)
	}
}

// TestOnlyIfControlsAreOptIn pins that the four only-if tripwires are NOT planted
// by default: a plain clean spec must not carry the control acts.
func TestOnlyIfControlsAreOptIn(t *testing.T) {
	def := Generate(5, 12, Options{DefectMix: map[string]int{KindClean: 1}, MinFiller: 0, MaxFiller: 2})
	for _, s := range def {
		if specHasAction(s, "flush the buffer") || specHasAction(s, "emit a heartbeat") {
			t.Fatalf("spec %s: default clean spec must not carry an only-if tripwire act", s.Doc.SourceFile)
		}
	}
	on := Generate(5, 12, onlyIfCleanOpts())
	saw := false
	for _, s := range on {
		if specHasAction(s, "emit a heartbeat") {
			saw = true
		}
	}
	if !saw {
		t.Fatal("OnlyIfContrapositiveControls produced no tripwire act; test vacuous")
	}
}

// TestOnlyIfControlsShape proves the four must-not-fire shapes are present and
// carry empty gold: (a) plain-conditional (OnlyIf false), (b) mutex-antecedent
// only-if, (c) lone only-if, (d) permission mis-tagged only_if.
func TestOnlyIfControlsShape(t *testing.T) {
	specs := Generate(5, 12, onlyIfCleanOpts())
	checked := 0
	for _, s := range specs {
		if s.Kind != KindClean {
			continue
		}
		checked++
		if len(s.Expected) != 0 {
			t.Errorf("spec %s: only-if controls must carry empty gold, got %+v", s.Doc.SourceFile, s.Expected)
		}

		var (
			sawPlainConditional bool // (a) oiAct, OnlyIf false, conditional
			sawMutexOnlyIf      bool // (b) flush the buffer with OnlyIf true
			sawLoneOnlyIf       bool // (c) emit a heartbeat with OnlyIf true
			sawPermMisTagged    bool // (d) cache the token permission with only_if dropped
		)
		for _, p := range s.Doc.Paragraphs {
			for _, c := range p.Constraints {
				switch c.Action {
				case oiAct:
					if c.Kind == dsl.KindObligation && c.When != nil && !c.OnlyIf {
						sawPlainConditional = true
					}
				case "flush the buffer":
					if c.OnlyIf {
						sawMutexOnlyIf = true
					}
				case "emit a heartbeat":
					if c.OnlyIf {
						sawLoneOnlyIf = true
					}
				case "cache the token":
					// NormalizeOnlyIf must have dropped only_if on the permission:
					// the serialized constraint carries OnlyIf=false even though the
					// plant requested it.
					if c.Kind == dsl.KindPermission {
						sawPermMisTagged = true
						if c.NormalizeOnlyIf().OnlyIf {
							t.Errorf("spec %s: NormalizeOnlyIf must drop only_if on a permission", s.Doc.SourceFile)
						}
					}
				}
			}
		}
		if !sawPlainConditional {
			t.Errorf("spec %s: missing plain-conditional control (a)", s.Doc.SourceFile)
		}
		if !sawMutexOnlyIf {
			t.Errorf("spec %s: missing mutex-antecedent only-if control (b)", s.Doc.SourceFile)
		}
		if !sawLoneOnlyIf {
			t.Errorf("spec %s: missing lone-only-if control (c)", s.Doc.SourceFile)
		}
		if !sawPermMisTagged {
			t.Errorf("spec %s: missing permission mis-tagged only_if control (d)", s.Doc.SourceFile)
		}
	}
	if checked == 0 {
		t.Fatal("no clean specs generated; test vacuous")
	}
}

// TestOnlyIfSelfConsistencyGate is the load-bearing, z3-gated proof: across
// several seeds, EVERY planted only_if_contrapositive pair lowers (through the
// real Lower->solve->Classify path) to a detected contradiction (recall == 1.0 —
// the derived ¬C→¬act genuinely collides with the plain half's D→act under the
// reachable ¬C∧D), AND the four must-not-fire controls stay SAT (0 FP). A pair
// that did NOT lower to a reported contradiction would surface here as a self-
// inconsistency; the fix is the plant, never a weaker assertion.
func TestOnlyIfSelfConsistencyGate(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the only_if self-consistency gate needs the live solver")
	}

	for _, seed := range []int64{1, 7, 42, 99, 2024, 2025} {
		// Plants: every only-if pair must lower to a reported contradiction.
		specs := Generate(seed, 32, onlyIfOpts())
		rep := Score(specs, "")
		if rep.SkippedZ3 {
			t.Skip("z3 unavailable mid-run")
		}
		if rep.Unscored != 0 {
			t.Fatalf("seed %d: %d specs went unscored (solver error)", seed, rep.Unscored)
		}
		cc := rep.ByKind[KindContradiction]
		if cc.TP+cc.FN == 0 {
			t.Fatalf("seed %d: ZERO planted contradiction gold — flavor stopped planting; the gate would be vacuous", seed)
		}
		if r := rep.Overall.Recall(); r != 1.0 {
			t.Errorf("seed %d: planted recall %.3f != 1.0 (TP=%d FN=%d) — a contrapositive pair did NOT lower to a reported contradiction", seed, r, rep.Overall.TP, rep.Overall.FN)
		}
		if rep.Overall.FP != 0 {
			t.Errorf("seed %d: planted batch produced %d FP", seed, rep.Overall.FP)
		}

		// Controls: all four shapes must stay SAT (0 FP).
		clean := Generate(seed, 32, onlyIfCleanOpts())
		crep := Score(clean, "")
		if crep.Unscored != 0 {
			t.Fatalf("seed %d: %d clean specs went unscored (solver error)", seed, crep.Unscored)
		}
		if crep.Overall.FP != 0 {
			t.Errorf("seed %d: only-if controls drew %d FP (a false contrapositive)", seed, crep.Overall.FP)
		}
	}
}

// TestOnlyIfEndToEnd is the z3-gated no-circularity proof for ONE seed: the
// genuine plant lowers to a fired PairProbe and the detector independently
// classifies a KindContradiction citing the planted paragraphs; each control
// draws no defect. Skips when z3 is absent.
func TestOnlyIfEndToEnd(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the only_if end-to-end proof needs the live solver")
	}

	plant := Generate(2024, 1, onlyIfOpts())[0]
	script := lower.Lower(plant.Doc.Paragraphs)
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if err != nil {
		t.Fatalf("plant solve error: %v", err)
	}
	fired := false
	for _, p := range res.PairProbes {
		if p.Sat {
			fired = true
		}
	}
	if !fired {
		t.Fatalf("plant emitted no firing PairProbe (Sat): %+v", res.PairProbes)
	}
	contras := filterKind(defect.Classify(plant.Doc, res, script), defect.KindContradiction)
	if len(contras) != 1 {
		t.Fatalf("plant: want 1 detected contradiction, got %d", len(contras))
	}
	goldHashes := plant.Expected[0].planted(plant)
	detHashes := append([]string(nil), contras[0].ParagraphHashes...)
	sort.Strings(goldHashes)
	sort.Strings(detHashes)
	if !reflect.DeepEqual(goldHashes, detHashes) {
		t.Errorf("plant: gold paragraphs %v != detected %v", goldHashes, detHashes)
	}

	// Clean controls: the detector must report nothing.
	clean := Generate(2024, 1, onlyIfCleanOpts())[0]
	cscript := lower.Lower(clean.Doc.Paragraphs)
	cres, err := solve.Check(context.Background(), cscript, solve.Options{})
	if err != nil {
		t.Fatalf("control solve error: %v", err)
	}
	if det := defect.Classify(clean.Doc, cres, cscript); len(det) != 0 {
		t.Fatalf("control: only-if tripwires drew defects %+v", det)
	}
}
