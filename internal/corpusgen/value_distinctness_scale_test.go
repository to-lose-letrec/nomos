package corpusgen

import (
	"context"
	"sort"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// value_distinctness_scale_test.go is the self-consistency / scale proof for the
// value-distinctness capability. It mirrors
// the structure of permission_vs_obligation_scale_test.go (now a clean-at-scale
// precision proof after the permission-collision reversal): the genuine plant is
// detected at recall 1.0 over many seeds (N=scaleN each), and EVERY must-not-fire
// control produces 0 false positives. It drives the SAME shipped normalization (canon.NormalizeActors
// -> lower.Lower -> solve.Check) the Score path uses, attributing every miss/FP to
// the exact (seed, source file). Skips cleanly when z3 is absent.

// valueDistinctnessOpts forces only the value-distinctness flavor.
func valueDistinctnessOpts() Options {
	return Options{
		DefectMix:            map[string]int{KindContradiction: 1},
		ContradictionFlavors: []string{flavorValueDistinctness},
		MinFiller:            0,
		MaxFiller:            2,
	}
}

// mandateProbeFirings returns the firing mandate probes (Check1Sat && !Check2Sat)
// for a document, lowering through the shipped normalization Score uses.
func mandateProbeFirings(t *testing.T, doc dsl.Document) []solve.MandateProbe {
	t.Helper()
	nd := canon.NormalizeActors(doc)
	script := lower.Lower(nd.Paragraphs)
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if err != nil {
		t.Fatalf("spec %s: solve error: %v", doc.SourceFile, err)
	}
	var firing []solve.MandateProbe
	for _, p := range res.MandateProbes {
		if p.Check1Sat && !p.Check2Sat {
			firing = append(firing, p)
		}
	}
	return firing
}

// TestValueDistinctnessFireRecallAtScale drives the GENUINE plant (two mandates on
// one outcome, different values, independent reachable triggers) at N=scaleN over
// every seed and asserts recall == 1.0 PER SEED: every plant must lower to a FIRED
// MandateProbe AND a detected KindContradiction citing both planted paragraphs. A
// single miss fails NAMING the seed and source file. Skips when z3 is absent.
func TestValueDistinctnessFireRecallAtScale(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the value-distinctness fire proof needs the live solver")
	}
	for _, seed := range scaleSeeds {
		specs := Generate(seed, scaleN, valueDistinctnessOpts())
		if len(specs) != scaleN {
			t.Fatalf("seed %d: expected %d specs, got %d", seed, scaleN, len(specs))
		}
		for _, s := range specs {
			// NON-VACUITY: the plant must carry exactly two obligation mandates on
			// ONE outcome (same canonical actor+attribute) with DIFFERENT values over
			// INDEPENDENT triggers. Without that shape a recall reading is hollow.
			halves := plantedConstraints(t, s)
			if len(halves) != 2 {
				t.Fatalf("seed %d spec %s: plant must carry 2 halves, got %d", seed, s.Doc.SourceFile, len(halves))
			}
			a, b := halves[0], halves[1]
			if a.Kind != dsl.KindObligation || b.Kind != dsl.KindObligation || a.Mandate == nil || b.Mandate == nil {
				t.Fatalf("seed %d spec %s: both halves must be obligation mandates, got %s(%v) / %s(%v)", seed, s.Doc.SourceFile, a.Kind, a.Mandate, b.Kind, b.Mandate)
			}
			keyA := dsl.CanonicalizeActor(a.Actor) + "|" + dsl.CanonicalizeAttribute(a.Mandate.Attribute)
			keyB := dsl.CanonicalizeActor(b.Actor) + "|" + dsl.CanonicalizeAttribute(b.Mandate.Attribute)
			if keyA != keyB {
				t.Fatalf("seed %d spec %s: halves must share ONE outcome key, got %q vs %q", seed, s.Doc.SourceFile, keyA, keyB)
			}
			if dsl.CanonicalizeValue(a.Mandate.Value) == dsl.CanonicalizeValue(b.Mandate.Value) {
				t.Fatalf("seed %d spec %s: halves must carry DIFFERENT values, both %q", seed, s.Doc.SourceFile, a.Mandate.Value)
			}
			if a.When == nil || b.When == nil || a.When.Variable == b.When.Variable {
				t.Fatalf("seed %d spec %s: halves must gate on INDEPENDENT triggers, got %+v / %+v", seed, s.Doc.SourceFile, a.When, b.When)
			}

			// SOLVER LAYER: the pair must produce a FIRING MandateProbe.
			if n := len(mandateProbeFirings(t, s.Doc)); n == 0 {
				t.Errorf("seed %d spec %s: genuine value-distinctness plant fired NO MandateProbe (lower.emitMandateProbeBlocks).", seed, s.Doc.SourceFile)
			}

			// DETECTOR LAYER: exactly one contradiction citing BOTH paragraphs.
			det := scoreOneSpec(t, s)
			contras := filterKind(det, defect.KindContradiction)
			if len(contras) != 1 {
				t.Errorf("seed %d spec %s: want 1 detected contradiction, got %d: %+v", seed, s.Doc.SourceFile, len(contras), det)
				continue
			}
			goldHashes := s.Expected[0].planted(s)
			detHashes := append([]string(nil), contras[0].ParagraphHashes...)
			sort.Strings(goldHashes)
			sort.Strings(detHashes)
			if len(goldHashes) != 2 || len(detHashes) != 2 {
				t.Errorf("seed %d spec %s: contradiction must cite both paragraphs; gold=%v detected=%v", seed, s.Doc.SourceFile, goldHashes, detHashes)
			}
		}
	}
}

// TestValueDistinctnessControlsNoFalsePositiveAtScale drives the must-not-fire
// controls directly (not through the stacked clean batch, so any firing is
// unambiguously attributable to the capability), N=scaleN per seed:
//
//	(C1) SAME VALUE — same outcome, SAME value. Not paired (equal value constant).
//	(C2) DIFFERENT ATTRIBUTE — same value, distinct attributes. Distinct outcomes.
//	(C3) MUTEX TRIGGERS — same outcome, different values, mutually-exclusive
//	     triggers. Check1 UNSAT.
//	(C4) LONE MANDATE — a single mandate, no partner.
//
// For EVERY spec it inspects every MandateProbe: any firing (Check1Sat &&
// !Check2Sat) IS the false positive and fails LOUDLY naming the seed and probe.
// It also asserts the detector reports zero defects. Skips when z3 is absent.
func TestValueDistinctnessControlsNoFalsePositiveAtScale(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the value-distinctness control proof needs the live solver")
	}

	// A rotation of distinct (actor, attribute, value-pair, trigger) surfaces so the
	// proof is not anchored to one shape.
	shapes := []struct {
		actor, attr, val1, val2, tv1, tvv1, tv2, tvv2 string
	}{
		{"the server", "alert", "illegal_parameter", "unsupported_extension", "ext", "bad", "phase", "negotiation"},
		{"the gateway", "status_code", "conflict", "gone", "method", "delete", "scope", "global"},
		{"the proxy", "disposition", "drop", "queue", "load", "high", "policy", "strict"},
		{"the daemon", "verdict", "allow_once", "deny_always", "rule", "matched", "tier", "gold"},
	}

	mandate := func(file string, para int, actor, attr, val string, when *dsl.Condition) dsl.Constraint {
		return dsl.Constraint{
			ID: cid(file, para, 0), Kind: dsl.KindObligation, Actor: actor,
			Mandate: &dsl.ValueMandate{Attribute: attr, Value: val}, When: cloneCond(when),
		}
	}
	para := func(line int, c dsl.Constraint) dsl.Paragraph {
		return dsl.Paragraph{Hash: c.ID, StartLine: line, EndLine: line, Constraints: []dsl.Constraint{c}}
	}
	noFP := func(label string, seed int64, i int, doc dsl.Document) {
		if firing := mandateProbeFirings(t, doc); len(firing) != 0 {
			t.Fatalf("%s VIOLATED (seed %d, iter %d): a control FIRED a mandate probe %+v — this is a value-distinctness false positive.", label, seed, i, firing)
		}
		if det := scoreOneSpec(t, Spec{Doc: doc, Kind: KindClean}); len(det) != 0 {
			t.Fatalf("%s VIOLATED (seed %d, iter %d): control drew %d defect(s) — must be 0: %+v", label, seed, i, len(det), det)
		}
	}

	for _, seed := range scaleSeeds {
		offset := int(seed % int64(len(shapes)))
		for i := 0; i < scaleN; i++ {
			sh := shapes[(i+offset)%len(shapes)]
			w1 := &dsl.Condition{Variable: sh.tv1, Op: dsl.OpEq, Value: sh.tvv1}
			w2 := &dsl.Condition{Variable: sh.tv2, Op: dsl.OpEq, Value: sh.tvv2}

			// (C1) same value.
			noFP("C1/same-value", seed, i, dsl.Document{SourceFile: "vd-c1.md", Paragraphs: []dsl.Paragraph{
				para(1, mandate("vd-c1.md", 0, sh.actor, sh.attr, sh.val1, w1)),
				para(3, mandate("vd-c1.md", 1, sh.actor, sh.attr, sh.val1, w2)),
			}})

			// (C2) different attribute (guarded: must not over-canonicalize).
			if dsl.CanonicalizeAttribute(sh.attr) != dsl.CanonicalizeAttribute(sh.attr+"_secondary") {
				noFP("C2/different-attribute", seed, i, dsl.Document{SourceFile: "vd-c2.md", Paragraphs: []dsl.Paragraph{
					para(1, mandate("vd-c2.md", 0, sh.actor, sh.attr, sh.val1, w1)),
					para(3, mandate("vd-c2.md", 1, sh.actor, sh.attr+"_secondary", sh.val2, w2)),
				}})
			}

			// (C3) mutually-exclusive triggers (one variable, two values).
			mx0 := &dsl.Condition{Variable: sh.tv1, Op: dsl.OpEq, Value: "open"}
			mx1 := &dsl.Condition{Variable: sh.tv1, Op: dsl.OpEq, Value: "closed"}
			noFP("C3/mutex-trigger", seed, i, dsl.Document{SourceFile: "vd-c3.md", Paragraphs: []dsl.Paragraph{
				para(1, mandate("vd-c3.md", 0, sh.actor, sh.attr, sh.val1, mx0)),
				para(3, mandate("vd-c3.md", 1, sh.actor, sh.attr, sh.val2, mx1)),
			}})

			// (C4) lone mandate.
			noFP("C4/lone-mandate", seed, i, dsl.Document{SourceFile: "vd-c4.md", Paragraphs: []dsl.Paragraph{
				para(1, mandate("vd-c4.md", 0, sh.actor, sh.attr, sh.val1, w1)),
			}})
		}
	}
}

// TestValueDistinctnessSeparatorOnlyVarianceCollidesAtScale is the RECALL guard at
// scale: two mandates whose attributes differ ONLY by separator/case and whose
// VALUES are genuinely different MUST still fire. A regression that stopped folding
// separators would key two outcome vars and silently miss. Skips when z3 is absent.
func TestValueDistinctnessSeparatorOnlyVarianceCollidesAtScale(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the separator-fold recall proof needs the live solver")
	}
	shapes := []struct {
		actor, attrSnake, attrCamel, val1, val2 string
	}{
		{"the server", "alert_code", "alertCode", "illegal_parameter", "unsupported_extension"},
		{"the gateway", "status_field", "statusField", "conflict", "gone"},
		{"the proxy", "fault_kind", "faultKind", "soft", "hard"},
	}
	for _, seed := range scaleSeeds {
		offset := int(seed % int64(len(shapes)))
		for i := 0; i < scaleN; i++ {
			sh := shapes[(i+offset)%len(shapes)]
			if dsl.CanonicalizeAttribute(sh.attrSnake) != dsl.CanonicalizeAttribute(sh.attrCamel) {
				t.Fatalf("seed %d iter %d: %q and %q must canonicalize together; attribute canon changed", seed, i, sh.attrSnake, sh.attrCamel)
			}
			doc := dsl.Document{SourceFile: "vd-sep.md", Paragraphs: []dsl.Paragraph{
				{Hash: "a", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{{
					ID: "a:0", Kind: dsl.KindObligation, Actor: sh.actor,
					Mandate: &dsl.ValueMandate{Attribute: sh.attrSnake, Value: sh.val1},
					When:    &dsl.Condition{Variable: "trig_a", Op: dsl.OpEq, Value: "yes"},
				}}},
				{Hash: "b", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{{
					ID: "b:0", Kind: dsl.KindObligation, Actor: sh.actor,
					Mandate: &dsl.ValueMandate{Attribute: sh.attrCamel, Value: sh.val2},
					When:    &dsl.Condition{Variable: "trig_b", Op: dsl.OpEq, Value: "go"},
				}}},
			}}
			if firing := mandateProbeFirings(t, doc); len(firing) == 0 {
				t.Fatalf("separator-fold recall VIOLATED (seed %d, iter %d, %q/%q): a different-value pair with separator-variant attributes did NOT fire — the attribute fold or the lowering regressed.", seed, i, sh.attrSnake, sh.attrCamel)
			}
		}
	}
}
