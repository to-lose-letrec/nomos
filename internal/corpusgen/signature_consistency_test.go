package corpusgen

import (
	"reflect"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// sigConOpts forces only the opt-in signature_consistency contradiction flavor.
func sigConOpts() Options {
	return Options{
		DefectMix:            map[string]int{KindContradiction: 1},
		ContradictionFlavors: []string{flavorSignatureConsistency},
		MinFiller:            0,
		MaxFiller:            3,
	}
}

// sigConCleanOpts forces only CLEAN specs with the distinctness over-alignment
// tripwire turned on.
func sigConCleanOpts() Options {
	return Options{
		DefectMix:                    map[string]int{KindClean: 1},
		SignatureConsistencyControls: true,
		MinFiller:                    0,
		MaxFiller:                    3,
	}
}

// TestSignatureConsistencyIsOptInOnly pins that the flavor is NEVER in the default
// eligible set: it exercises the surface-invariant-lift inversion and must be
// reachable only via ContradictionFlavors so the default mix stays
// signature-consistency-free until a caller opts in.
func TestSignatureConsistencyIsOptInOnly(t *testing.T) {
	for _, f := range allFlavors {
		if f == flavorSignatureConsistency {
			t.Fatalf("flavorSignatureConsistency must not be in allFlavors: %v", allFlavors)
		}
	}
	for _, s := range Generate(99, 10, sigConOpts()) {
		if s.Kind != KindContradiction {
			t.Fatalf("expected contradiction, got %s", s.Kind)
		}
	}
}

// TestSignatureConsistencyDeterministic proves the seeded reproducibility
// guarantee: the same (seed, count, opts) yields deep-equal Specs; different seeds
// differ (the per-half surface variant draws AND the filler placement vary).
func TestSignatureConsistencyDeterministic(t *testing.T) {
	a := Generate(2024, 16, sigConOpts())
	b := Generate(2024, 16, sigConOpts())
	if !reflect.DeepEqual(a, b) {
		t.Fatal("signature_consistency flavor is not deterministic for seed 2024")
	}
	c := Generate(2025, 16, sigConOpts())
	if reflect.DeepEqual(a, c) {
		t.Fatal("signature_consistency flavor produced identical specs for different seeds")
	}
}

// TestSignatureConsistencyObjectVariantsFold is the build-time SELF-CONSISTENCY
// gate at the string layer: EVERY object casing/separator variant the plant may
// draw MUST canonicalize (via the ACTUAL dsl.CanonicalizeAction, which runs
// splitIdentifierSurface) to the ONE canonical action the gold asserts. A variant
// that failed to fold would teach a collision the detector cannot reproduce — it is
// caught here as a build failure, never shipped.
func TestSignatureConsistencyObjectVariantsFold(t *testing.T) {
	want := dsl.CanonicalizeAction(sigConCanonAct)
	if want == "" {
		t.Fatalf("canonical action canonicalizes to empty: %q", sigConCanonAct)
	}
	for _, v := range sigConObjectVariants {
		if got := dsl.CanonicalizeAction(v); got != want {
			t.Errorf("object variant %q canonicalizes to %q, want %q (does not fold to the gold key)", v, got, want)
		}
	}
	// The distinctness control's two objects must NOT canon-merge, else the control
	// would be UNSAT and manufacture a false negative for the over-alignment test.
	if dsl.CanonicalizeAction(sigConDistinctActA) == dsl.CanonicalizeAction(sigConDistinctActB) {
		t.Fatalf("distinctness controls must NOT canonicalize together: %q == %q",
			sigConDistinctActA, sigConDistinctActB)
	}
}

// TestSignatureConsistencyInversion proves the load-bearing recognition mechanic on
// the structured plant: opposed modalities on ONE shared (actor, canonical action,
// when), the gold cites both paragraphs, AND the paragraph Text is genuine DRIFT
// (Text != the canonical constraint's rendered form). It also asserts the
// SELF-CONSISTENCY of the gold directly: the two halves' VARIANT actions/actors
// canonicalize (CanonicalizeAction/CanonicalizeActor, + NormalizeActors for blank)
// to the SAME (actor, action) key — so the planted collision is detector-reproducible.
func TestSignatureConsistencyInversion(t *testing.T) {
	specs := Generate(99, 24, sigConOpts())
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

		// SINGLE-ACTOR by construction: the document names exactly one distinct actor,
		// so NormalizeActors can fold any blanked half. (At least one constraint must
		// be non-blank for the fold to have an anchor.)
		named := map[string]bool{}
		for _, p := range s.Doc.Paragraphs {
			for _, c := range p.Constraints {
				if c.Actor != "" {
					named[c.Actor] = true
				}
			}
		}
		if len(named) != 1 {
			t.Errorf("spec %s: signature_consistency must be single-actor, got %d distinct actors %v", s.Doc.SourceFile, len(named), named)
		}

		// THE GOLD KEY: both halves' Constraint.Action is the ALIGNED canonical
		// surface, so they canonicalize to ONE action.
		ca := dsl.CanonicalizeAction(a.Action)
		cb := dsl.CanonicalizeAction(b.Action)
		if ca != cb {
			t.Errorf("spec %s: aligned constraints must canonicalize to ONE action, got %q vs %q", s.Doc.SourceFile, ca, cb)
		}
		if ca != dsl.CanonicalizeAction(sigConCanonAct) {
			t.Errorf("spec %s: canonical action %q != expected %q", s.Doc.SourceFile, ca, sigConCanonAct)
		}

		// SELF-CONSISTENCY of the actor axis through the REAL fold: after
		// NormalizeActors defaults any blank actor to the document's single named
		// actor, both halves' actor surfaces canonicalize to the SAME key — so the
		// planted (actor, action) collision is reproducible by the detector.
		folded := canon.NormalizeActors(s.Doc)
		fa := plantedConstraintsFromDoc(t, folded, s.Expected[0])
		if len(fa) != 2 {
			t.Fatalf("spec %s: expected 2 folded constraints, got %d", s.Doc.SourceFile, len(fa))
		}
		ka := dsl.CanonicalizeActor(fa[0].Actor)
		kb := dsl.CanonicalizeActor(fa[1].Actor)
		if ka == "" || kb == "" {
			t.Errorf("spec %s: NormalizeActors must fold every blank actor (single-actor doc), got %q / %q", s.Doc.SourceFile, fa[0].Actor, fa[1].Actor)
		}
		if ka != kb {
			t.Errorf("spec %s: folded actors must canonicalize to ONE key, got %q vs %q", s.Doc.SourceFile, ka, kb)
		}

		// THE DRIFT: each planted paragraph's Text (the user-turn source) must NOT
		// equal its half's canonical constraint render — the inversion that breaks the
		// round-trip identity by design.
		lineToText := map[int]string{}
		for _, p := range s.Doc.Paragraphs {
			lineToText[p.StartLine] = p.Text
		}
		ta := lineToText[s.Expected[0].SourceSpans[0].StartLine]
		tb := lineToText[s.Expected[0].SourceSpans[1].StartLine]
		if ta == renderConstraints([]dsl.Constraint{a}) {
			t.Errorf("spec %s: drifted Text A must NOT equal its canonical render (inversion broken): %q", s.Doc.SourceFile, ta)
		}
		if tb == renderConstraints([]dsl.Constraint{b}) {
			t.Errorf("spec %s: drifted Text B must NOT equal its canonical render (inversion broken): %q", s.Doc.SourceFile, tb)
		}
	}
}

// TestSignatureConsistencyControlsDistinct proves the over-alignment distinctness
// boundary at the string layer: the two control acts share incidental surface (head
// verb "set", actor, When) but canonicalize to DIFFERENT actions, so they key
// distinct Bools and the spec carries empty gold.
func TestSignatureConsistencyControlsDistinct(t *testing.T) {
	specs := Generate(5, 12, sigConCleanOpts())
	checked := 0
	saw := false
	for _, s := range specs {
		if s.Kind != KindClean {
			continue
		}
		checked++
		if len(s.Expected) != 0 {
			t.Errorf("spec %s: signature-consistency controls must carry empty gold, got %+v", s.Doc.SourceFile, s.Expected)
		}
		if specHasAction(s, sigConDistinctActA) && specHasAction(s, sigConDistinctActB) {
			saw = true
		}
	}
	if checked == 0 {
		t.Fatal("no clean specs generated; test vacuous")
	}
	if !saw {
		t.Fatal("SignatureConsistencyControls produced no distinctness tripwire; test vacuous")
	}
}

// TestSignatureConsistencyControlsAreOptIn pins that the distinctness tripwire is
// NOT planted by default: a plain clean spec must not carry the control acts.
func TestSignatureConsistencyControlsAreOptIn(t *testing.T) {
	def := Generate(5, 12, Options{DefectMix: map[string]int{KindClean: 1}, MinFiller: 0, MaxFiller: 2})
	for _, s := range def {
		if specHasAction(s, sigConDistinctActB) {
			t.Fatalf("spec %s: default clean spec must not carry a signature-consistency tripwire act", s.Doc.SourceFile)
		}
	}
}

// TestSignatureConsistencySelfConsistencyGate is the load-bearing, z3-gated proof:
// across several seeds, EVERY planted signature_consistency pair lowers (through the
// real NormalizeActors->Lower->solve->Classify path) to a detected contradiction
// (recall == 1.0 — the canonical constraints genuinely collide regardless of the
// per-half surface variant), AND the distinctness over-alignment controls stay SAT
// (0 FP). A variant that did NOT fold to UNSAT would surface here as a self-
// inconsistency; the fix is the variant generation, never a weaker assertion.
func TestSignatureConsistencySelfConsistencyGate(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the signature_consistency self-consistency gate needs the live solver")
	}

	for _, seed := range []int64{1, 7, 42, 99, 2024, 2025} {
		// Plants: every canonical pair must lower to UNSAT and be detected.
		specs := Generate(seed, 32, sigConOpts())
		rep := Score(specs, "")
		if rep.SkippedZ3 {
			t.Skip("z3 unavailable mid-run")
		}
		if rep.Unscored != 0 {
			t.Fatalf("seed %d: %d specs went unscored (solver error)", seed, rep.Unscored)
		}
		if r := rep.Overall.Recall(); r != 1.0 {
			t.Errorf("seed %d: planted recall %.3f != 1.0 (TP=%d FN=%d) — a surface variant did NOT lower to UNSAT", seed, r, rep.Overall.TP, rep.Overall.FN)
		}
		if rep.Overall.FP != 0 {
			t.Errorf("seed %d: planted batch produced %d FP", seed, rep.Overall.FP)
		}

		// Distinctness controls: genuinely-different objects must stay SAT (0 FP).
		clean := Generate(seed, 32, sigConCleanOpts())
		crep := Score(clean, "")
		if crep.Unscored != 0 {
			t.Fatalf("seed %d: %d clean specs went unscored (solver error)", seed, crep.Unscored)
		}
		if crep.Overall.FP != 0 {
			t.Errorf("seed %d: distinctness controls drew %d FP (over-alignment)", seed, crep.Overall.FP)
		}
	}
}

// TestSignatureConsistencySelfConsistencyGateAtScale is the AT-SCALE escalation of
// TestSignatureConsistencySelfConsistencyGate (192 specs) to 200+ planted pairs AND
// 200+ distinctness controls, spread across MANY independent seed streams. It proves
// the load-bearing self-consistency property holds not as a small-N coincidence but
// across the full surface-variant cross-product (object casing/separator × actor
// named<->blank × clause order, drawn independently per half): EVERY planted
// signature_consistency pair lowers (NormalizeActors->Lower->solve->Classify) to a
// detected UNSAT contradiction (aggregate recall == 1.0, ZERO FN — no row teaches a
// collision the detector cannot reproduce), AND EVERY distinctness over-alignment
// control stays SAT (ZERO FP — no over-alignment on the shared "set" surface).
//
// It EXTENDS rather than duplicates the small-N gate: the small gate pins the
// per-seed invariant tightly; this one aggregates wide so a variant-draw that folds
// at small N but breaks on a rarer surface combination is still caught, and it
// reports the exact (pairs, controls) tallies the self-consistency claim rests on.
// A single SAT plant (a self-inconsistent row) or a single FP control (over-alignment)
// fails here with the exact aggregate, naming the regression.
func TestSignatureConsistencySelfConsistencyGateAtScale(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the signature_consistency at-scale self-consistency gate needs the live solver")
	}

	// 8 independent seed streams × 32 specs = 256 planted pairs and 256 controls,
	// comfortably above the 200+ floor and wide enough to exercise the surface
	// cross-product many times over.
	seeds := []int64{3, 11, 23, 64, 128, 777, 4096, 31337}
	const perSeed = 32

	var (
		plantTP, plantFN, plantFP int // planted pairs: want every gold a TP, 0 FN, 0 FP
		ctrlSpecs, ctrlFP         int // controls: want 0 FP across all
		plantSpecs                int
	)

	for _, seed := range seeds {
		// Planted pairs — every canonical pair must lower to UNSAT and be detected.
		specs := Generate(seed, perSeed, sigConOpts())
		rep := Score(specs, "")
		if rep.SkippedZ3 {
			t.Skip("z3 unavailable mid-run")
		}
		if rep.Unscored != 0 {
			t.Fatalf("seed %d: %d planted specs went unscored (solver error)", seed, rep.Unscored)
		}
		// Anti-vacuity: each batch must actually carry planted contradiction gold,
		// else a recall of 1.0 would be the no-gold convention, not a real catch.
		cc := rep.ByKind[KindContradiction]
		if cc.TP+cc.FN == 0 {
			t.Fatalf("seed %d: ZERO planted contradiction gold — flavor stopped planting; the at-scale gate would be vacuous", seed)
		}
		plantSpecs += rep.Specs
		plantTP += rep.Overall.TP
		plantFN += rep.Overall.FN
		plantFP += rep.Overall.FP

		// Distinctness controls — genuinely-different objects must stay SAT.
		clean := Generate(seed, perSeed, sigConCleanOpts())
		crep := Score(clean, "")
		if crep.Unscored != 0 {
			t.Fatalf("seed %d: %d clean specs went unscored (solver error)", seed, crep.Unscored)
		}
		ctrlSpecs += crep.Specs
		ctrlFP += crep.Overall.FP
	}

	if plantSpecs < 200 {
		t.Fatalf("at-scale gate ran only %d planted specs; want >= 200", plantSpecs)
	}
	if ctrlSpecs < 200 {
		t.Fatalf("at-scale gate ran only %d control specs; want >= 200", ctrlSpecs)
	}

	// RECALL 1.0 at scale: every planted pair lowered to UNSAT (no SAT plant — no
	// self-inconsistent row that teaches a collision the detector will not make).
	if plantFN != 0 {
		t.Errorf("AT SCALE: %d planted signature_consistency pair(s) did NOT lower to UNSAT (FN!=0) — a surface variant failed to fold to the gold key; recall %.4f (TP=%d FN=%d). FIX the variant generation, never the assertion.",
			plantFN, float64(plantTP)/float64(plantTP+plantFN), plantTP, plantFN)
	}
	if plantFP != 0 {
		t.Errorf("AT SCALE: planted batch produced %d false positive(s)", plantFP)
	}
	// 0 FP at scale: every distinctness control stayed SAT (no over-alignment on the
	// shared "set" surface across genuinely-different objects).
	if ctrlFP != 0 {
		t.Errorf("AT SCALE: %d distinctness control(s) drew an FP (over-alignment on the shared surface)", ctrlFP)
	}

	t.Logf("signature_consistency self-consistency AT SCALE: %d planted pairs ALL UNSAT (recall 1.0, TP=%d FN=%d FP=%d); %d distinctness controls ALL SAT (FP=%d)",
		plantSpecs, plantTP, plantFN, plantFP, ctrlSpecs, ctrlFP)
}

// plantedConstraintsFromDoc returns the constraints of the gold-cited paragraphs of
// a (possibly transformed) document, resolved by start line. It is the
// transformed-document analogue of plantedConstraints, used to inspect the
// post-NormalizeActors form of a planted pair.
func plantedConstraintsFromDoc(t *testing.T, doc dsl.Document, gold GoldDefect) []dsl.Constraint {
	t.Helper()
	lineToPara := map[int]dsl.Paragraph{}
	for _, p := range doc.Paragraphs {
		lineToPara[p.StartLine] = p
	}
	var out []dsl.Constraint
	for _, sp := range gold.SourceSpans {
		p, ok := lineToPara[sp.StartLine]
		if !ok {
			t.Fatalf("gold span at line %d has no paragraph", sp.StartLine)
		}
		out = append(out, p.Constraints...)
	}
	return out
}
