package actionidentity

import (
	"context"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// z3OrSkip gates the firing tests on the live solver, mirroring interpret/interrogate:
// Probe's soundness gate is ProveClash, which needs z3. The z3-absent BEHAVIOUR is
// proven separately (TestProbeNoSolverReturnsNil), without skipping.
func z3OrSkip(t *testing.T) {
	t.Helper()
	if !solve.Available() {
		t.Skip("z3 not on PATH; action-identity firing tests need the live solver")
	}
}

const aiActor = "the controller"

// when builds a single-When equality condition.
func when(variable, val string) *dsl.Condition {
	return &dsl.Condition{Variable: variable, Op: dsl.OpEq, Value: val}
}

// obl/pro build a single-When obligation/prohibition on the shared actor.
func obl(id, action string, c *dsl.Condition) dsl.Constraint {
	return dsl.Constraint{ID: id, Kind: dsl.KindObligation, Actor: aiActor, Action: action, When: c}
}

func pro(id, action string, c *dsl.Condition) dsl.Constraint {
	return dsl.Constraint{ID: id, Kind: dsl.KindProhibition, Actor: aiActor, Action: action, When: c}
}

func para(hash string, line int, cs ...dsl.Constraint) dsl.Paragraph {
	return dsl.Paragraph{Hash: hash, StartLine: line, EndLine: line, Constraints: cs}
}

func doc(paras ...dsl.Paragraph) dsl.Document {
	return dsl.Document{SchemaVersion: dsl.SchemaVersion, SourceFile: "fixture.md", Paragraphs: paras}
}

// TestProbeRecallSurfacesNearMiss is the headline RECALL test: same actor, an
// obligation "pulse the amber signal" and a prohibition "blink the amber phase"
// under CO-SATISFIABLE single-When guards (both when mode==normal). The actions are
// different surfaces but plausibly the same act, and unifying them yields a real
// z3-proven obligation∧prohibition contradiction — so Probe surfaces exactly ONE
// question whose two Sides are those constraints and whose UnifiedAction is the
// obligation's canonical action.
func TestProbeRecallSurfacesNearMiss(t *testing.T) {
	z3OrSkip(t)
	d := doc(
		para("hashOblig", 1, obl("O.1", "pulse the amber signal", when("mode", "normal"))),
		para("hashProhib", 3, pro("P.1", "blink the amber phase", when("mode", "normal"))),
	)

	qs := Probe(context.Background(), d, "z3")
	if len(qs) != 1 {
		t.Fatalf("want exactly one near-miss question, got %d: %+v", len(qs), qs)
	}
	q := qs[0]

	// UnifiedAction is the OBLIGATION's canonical action (side A is normalized to the
	// obligation regardless of document order).
	if want := dsl.CanonicalizeAction("pulse the amber signal"); q.UnifiedAction != want {
		t.Errorf("UnifiedAction = %q, want %q (the obligation's canonical action)", q.UnifiedAction, want)
	}
	if q.ActorCanonical != dsl.CanonicalizeActor(aiActor) {
		t.Errorf("ActorCanonical = %q, want %q", q.ActorCanonical, dsl.CanonicalizeActor(aiActor))
	}

	// The two Sides are exactly the two constraints. Side A is the obligation
	// (normalized), side B the prohibition, each citing its own un-unified surface.
	sideA, sideB := q.Sides[0], q.Sides[1]
	if sideA.ConstraintID != "O.1" || sideA.ParagraphHash != "hashOblig" {
		t.Errorf("side A = %q/%q, want O.1/hashOblig (the obligation)", sideA.ConstraintID, sideA.ParagraphHash)
	}
	if sideA.Action != "pulse the amber signal" || sideA.Disposition != "required" {
		t.Errorf("side A action/disposition = %q/%q, want 'pulse the amber signal'/required", sideA.Action, sideA.Disposition)
	}
	if sideB.ConstraintID != "P.1" || sideB.ParagraphHash != "hashProhib" {
		t.Errorf("side B = %q/%q, want P.1/hashProhib (the prohibition)", sideB.ConstraintID, sideB.ParagraphHash)
	}
	if sideB.Action != "blink the amber phase" || sideB.Disposition != "forbidden" {
		t.Errorf("side B action/disposition = %q/%q, want 'blink the amber phase'/forbidden", sideB.Action, sideB.Disposition)
	}
}

// TestProbeRecallOrderIndependent locks that side-normalization (side A = obligation)
// holds regardless of which constraint appears first in document order, so the
// surfaced question identity is determined by modality, not position.
func TestProbeRecallOrderIndependent(t *testing.T) {
	z3OrSkip(t)
	// Prohibition first this time.
	d := doc(
		para("hashProhib", 1, pro("P.1", "blink the amber phase", when("mode", "normal"))),
		para("hashOblig", 3, obl("O.1", "pulse the amber signal", when("mode", "normal"))),
	)
	qs := Probe(context.Background(), d, "z3")
	if len(qs) != 1 {
		t.Fatalf("want exactly one question, got %d: %+v", len(qs), qs)
	}
	if qs[0].Sides[0].ConstraintID != "O.1" {
		t.Errorf("side A = %q, want O.1 (obligation normalized first regardless of doc order)", qs[0].Sides[0].ConstraintID)
	}
}

// TestProbePrecisionDistinctActs is PRECISION control A: an obligation and a
// prohibition over the same actor under co-satisfiable guards but DISTINCT acts (no
// shared content token) → PlausiblySameAct rejects → ZERO questions.
func TestProbePrecisionDistinctActs(t *testing.T) {
	z3OrSkip(t)
	d := doc(
		para("hashA", 1, obl("O.1", "cache the object", when("mode", "normal"))),
		para("hashB", 3, pro("P.1", "encrypt the file", when("mode", "normal"))),
	)
	if qs := Probe(context.Background(), d, "z3"); len(qs) != 0 {
		t.Fatalf("distinct acts must surface zero questions, got %d: %+v", len(qs), qs)
	}
}

// TestProbePrecisionMutuallyExclusiveGuards is PRECISION control B (the ProveClash
// gate): the actions ARE plausibly the same, but the guards are MUTUALLY EXCLUSIVE
// (mode==normal vs mode==emergency on the same variable). The would-be contradiction
// is not jointly reachable, so ProveClash must reject and Probe surfaces ZERO
// questions — plausibility alone never fires.
func TestProbePrecisionMutuallyExclusiveGuards(t *testing.T) {
	z3OrSkip(t)
	d := doc(
		para("hashA", 1, obl("O.1", "pulse the amber signal", when("mode", "normal"))),
		para("hashB", 3, pro("P.1", "blink the amber phase", when("mode", "emergency"))),
	)
	if qs := Probe(context.Background(), d, "z3"); len(qs) != 0 {
		t.Fatalf("mutually-exclusive guards are not co-satisfiable; ProveClash must reject (zero questions), got %d: %+v", len(qs), qs)
	}
}

// TestProbeNoSolverReturnsNil is the SOUNDNESS gate: with z3="" there is no proof
// possible, so Probe returns nil for a document that WOULD otherwise fire (the
// recall fixture). This is asserted WITHOUT a skip — it is the z3-absent contract.
func TestProbeNoSolverReturnsNil(t *testing.T) {
	d := doc(
		para("hashOblig", 1, obl("O.1", "pulse the amber signal", when("mode", "normal"))),
		para("hashProhib", 3, pro("P.1", "blink the amber phase", when("mode", "normal"))),
	)
	// An explicit but UNUSABLE solver path cannot yield a (true,_,nil) proof, so
	// ProveClash returns false per pair and no question is surfaced soundly. (Empty
	// z3 is a DIFFERENT case — the default PATH lookup — see TestProbeEmptyZ3UsesDefaultLookup.)
	if qs := Probe(context.Background(), d, "/nonexistent/no-z3-here\x00invalid"); qs != nil {
		// Defensive: even a bogus path must not yield a (true,_,nil) proof, so no
		// question can be surfaced soundly.
		t.Fatalf("a solver that cannot prove must surface no questions, got %d: %+v", len(qs), qs)
	}
}

// TestProbeEmptyZ3UsesDefaultLookup pins the CORRECTED contract: z3=="" means the
// default `z3` PATH lookup (like interpret.Probe / solve.Options.Binary), NOT "no
// solver". On a solver-available host it must FIRE on the planted near-miss exactly
// as an explicit "z3" path does. The prior z3=="" short-circuit silently disabled the
// feature on the default-solver run (opts.SolveBinary == "").
func TestProbeEmptyZ3UsesDefaultLookup(t *testing.T) {
	z3OrSkip(t)
	d := doc(
		para("hashOblig", 1, obl("O.1", "pulse the amber signal", when("mode", "normal"))),
		para("hashProhib", 3, pro("P.1", "blink the amber phase", when("mode", "normal"))),
	)
	if qs := Probe(context.Background(), d, ""); len(qs) != 1 {
		t.Fatalf("z3=\"\" (default lookup) must fire like an explicit path, got %d: %+v", len(qs), qs)
	}
}

// TestProbeIntraParagraphPairSound is the intra-paragraph case: TWO constraints in
// ONE paragraph (equal hash) sharing a plausible action under co-satisfiable guards.
// Probe must behave soundly — one question or zero, NEVER a panic and never a
// spurious defect (Probe has no defect path at all; it returns []Question only).
func TestProbeIntraParagraphPairSound(t *testing.T) {
	z3OrSkip(t)
	d := doc(
		para("hashShared", 1,
			obl("O.1", "pulse the amber signal", when("mode", "normal")),
			pro("P.1", "blink the amber phase", when("mode", "normal")),
		),
	)
	qs := Probe(context.Background(), d, "z3") // must not panic
	if len(qs) > 1 {
		t.Fatalf("intra-paragraph pair must surface at most one question, got %d: %+v", len(qs), qs)
	}
	if len(qs) == 1 {
		// If it fires, both sides must reference the shared paragraph hash and the
		// two distinct constraints — a sound, non-spurious shape.
		q := qs[0]
		if q.Sides[0].ParagraphHash != "hashShared" || q.Sides[1].ParagraphHash != "hashShared" {
			t.Errorf("both sides must cite the shared paragraph hash, got %q/%q", q.Sides[0].ParagraphHash, q.Sides[1].ParagraphHash)
		}
		if q.Sides[0].ConstraintID == q.Sides[1].ConstraintID {
			t.Errorf("the two sides must be DISTINCT constraints, both = %q", q.Sides[0].ConstraintID)
		}
	}
}

// TestProbeIsReadOnly asserts Probe never mutates the input document: its only
// output channel is []Question, with no defect/verdict path to touch (the
// read-only sibling contract). We compare the document's constraints before and
// after a firing run.
func TestProbeIsReadOnly(t *testing.T) {
	z3OrSkip(t)
	d := doc(
		para("hashOblig", 1, obl("O.1", "pulse the amber signal", when("mode", "normal"))),
		para("hashProhib", 3, pro("P.1", "blink the amber phase", when("mode", "normal"))),
	)
	// Snapshot load-bearing fields before the probe.
	beforeAction := d.Paragraphs[0].Constraints[0].Action
	beforeHash := d.Paragraphs[1].Hash
	beforeLen := len(d.Paragraphs)

	_ = Probe(context.Background(), d, "z3")

	if d.Paragraphs[0].Constraints[0].Action != beforeAction {
		t.Errorf("Probe mutated a constraint action: %q != %q", d.Paragraphs[0].Constraints[0].Action, beforeAction)
	}
	if d.Paragraphs[1].Hash != beforeHash {
		t.Errorf("Probe mutated a paragraph hash: %q != %q", d.Paragraphs[1].Hash, beforeHash)
	}
	if len(d.Paragraphs) != beforeLen {
		t.Errorf("Probe mutated the paragraph count: %d != %d", len(d.Paragraphs), beforeLen)
	}
}
