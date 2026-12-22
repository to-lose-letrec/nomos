package lift

import (
	"context"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// The held-out probe fixture testdata/real/probe-objdrift-synthetic.{md,expected.json}
// claims to be a GENUINE object-granularity drift case: its gold is a
// contradiction, but that contradiction is reachable ONLY once the two halves are
// canonicalized onto one action signature. This file proves that claim
// DETERMINISTICALLY — with no model — by lowering the two constructed forms of
// the fixture through the real lower→solve→defect pipeline and asserting the
// asymmetry the gold depends on:
//
//   - ALIGNED form (both halves authored onto the canonical signature
//     "set session-ticket lifetime", opposed Kinds): exactly ONE
//     KindContradiction. The gold is sound.
//   - DRIFTED form (the two halves on their DIFFERENT as-written surfaces):
//     ZERO defects. dsl.CanonicalizeAction folds only articles/determiners and
//     reject/refuse→deny; it does NOT fold the content qualifiers apart, so the
//     two as-written acts key DISTINCT Bools and never collide.
//
// The asymmetry (aligned=1, drifted=0) is exactly what makes the fixture a
// genuine drift case rather than a trivially-detected one: it REQUIRES the
// canonicalization convention the probe measures. If a future canon change
// made the drifted surfaces collide on their own, drifted would go to 1 and this
// test would fail — correctly flagging that the fixture no longer isolates the
// drift axis.

const (
	probeActor          = "tls_server"
	probeAlignedAction  = "set session-ticket lifetime"
	probeDriftObligAct  = "include session-ticket lifetime hint in NewSessionTicket message"
	probeDriftProhibAct = "advertise ticket lifetime to client"
)

// probeDoc builds the two-paragraph fixture document with the given action
// surface on each half. obligationAct is on paragraph line 3, prohibitionAct on
// line 5 — mirroring testdata/real/probe-objdrift-synthetic.md. Both halves share
// the actor and carry no antecedent (an unconditional MUST vs MUST NOT), exactly
// like the gold.
func probeDoc(obligationAct, prohibitionAct string) dsl.Document {
	return dsl.Document{
		SourceFile: "probe-objdrift-synthetic.md",
		Paragraphs: []dsl.Paragraph{
			{
				SourceFile: "probe-objdrift-synthetic.md", StartLine: 3, EndLine: 3,
				Constraints: []dsl.Constraint{
					{ID: "p3:0", Kind: dsl.KindObligation, Actor: probeActor, Action: obligationAct},
				},
			},
			{
				SourceFile: "probe-objdrift-synthetic.md", StartLine: 5, EndLine: 5,
				Constraints: []dsl.Constraint{
					{ID: "p5:0", Kind: dsl.KindProhibition, Actor: probeActor, Action: prohibitionAct},
				},
			},
		},
	}
}

// classifyProbe lowers→solves→classifies a document and returns the defects.
func classifyProbe(t *testing.T, doc dsl.Document) []defect.Defect {
	t.Helper()
	script := lower.Lower(doc.Paragraphs)
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if err != nil {
		t.Fatalf("solve error: %v", err)
	}
	return defect.Classify(doc, res, script)
}

// countContradictions reports how many of the defects are KindContradiction.
func countContradictions(defects []defect.Defect) int {
	n := 0
	for _, d := range defects {
		if d.Kind == defect.KindContradiction {
			n++
		}
	}
	return n
}

// TestProbeFixtureAlignedFormCollides is the gold-soundness half: the ALIGNED
// form (both halves on the one canonical signature, opposed Kinds) must yield
// EXACTLY one KindContradiction — proving the fixture's gold (one contradiction
// citing both paragraphs) is correct once canonicalization has converged the
// surfaces.
func TestProbeFixtureAlignedFormCollides(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the drift proof needs the live solver")
	}
	defects := classifyProbe(t, probeDoc(probeAlignedAction, probeAlignedAction))
	if got := countContradictions(defects); got != 1 {
		t.Fatalf("aligned form must yield exactly 1 KindContradiction, got %d (defects: %+v)", got, defects)
	}
}

// TestProbeFixtureDriftedFormDoesNotCollide is the genuine-drift half: the
// DRIFTED form (the two halves on their DIFFERENT as-written surfaces) must yield
// ZERO defects, because the two surfaces canonicalize to DISTINCT keys and never
// collide. This is what makes the fixture a real drift case: detecting its
// contradiction REQUIRES the canonicalization convention; the as-written prose
// alone does not surface it.
func TestProbeFixtureDriftedFormDoesNotCollide(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the drift proof needs the live solver")
	}
	defects := classifyProbe(t, probeDoc(probeDriftObligAct, probeDriftProhibAct))
	if len(defects) != 0 {
		t.Fatalf("drifted form must yield 0 defects (the surfaces do not collide as-written), got %d (defects: %+v)", len(defects), defects)
	}
}

// TestProbeFixtureDriftSurfacesAreDistinctKeys pins the MECHANISM behind the
// asymmetry, independent of the solver: the two as-written action surfaces
// canonicalize (the same two-stage fold lower.ensureBoolAct keys on) to DISTINCT
// representatives, while the aligned signature is one shared representative. This
// is the precise reason the drifted form cannot collide and the aligned form
// must. It also guards the fixture against silent drift: if a canon change ever
// folded the two as-written surfaces together, this test fails first.
func TestProbeFixtureDriftSurfacesAreDistinctKeys(t *testing.T) {
	oblKey, _ := dsl.ResolveAntonym(dsl.CanonicalizeAction(probeDriftObligAct))
	prohKey, _ := dsl.ResolveAntonym(dsl.CanonicalizeAction(probeDriftProhibAct))
	if oblKey == prohKey {
		t.Fatalf("drifted surfaces must canonicalize to DISTINCT keys (else the fixture is not a drift case): both = %q", oblKey)
	}
	alignedKey, _ := dsl.ResolveAntonym(dsl.CanonicalizeAction(probeAlignedAction))
	if alignedKey == oblKey || alignedKey == prohKey {
		t.Fatalf("aligned signature %q must differ from each as-written drifted key (%q, %q) — the convention rewrites BOTH halves to a third, shared surface", alignedKey, oblKey, prohKey)
	}
}
