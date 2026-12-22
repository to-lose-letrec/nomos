package main

import (
	"context"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/actionidentity"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interpret"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// materialize_or_block_test.go locks the LOAD-BEARING soundness rule: a confirmed question that
// does NOT yield a materialized contradiction must REMAIN pending — it must never
// reach exit 0. The exit ladder (main.go) turns a non-zero pending count into exit 5
// under the default --fail-on-questions, so asserting "an unmaterialized confirm is
// re-added to pending" is asserting the exit-5 outcome.
//
// These are UNIT tests against materializedInterpret / materializedAction and
// newContradictionDefects directly, NOT end-to-end CLI runs. That is deliberate and
// necessary: both probers (interpret.Probe, actionidentity.Probe) surface a question
// ONLY when the clash is already provable (set_only_if re-collides / ProveClash
// returns proven=true). The natural CLI flow therefore cannot emit a confirmable
// question that fails to re-collide — the non-re-colliding / z3-absent arms exist
// purely as the soundness backstop in the call-site accounting, so they are tested
// where they live: the predicate + the new-defect collector.

// ---------------------------------------------------------------------------
// (b′) interpret confirm whose flip does NOT re-collide → NOT materialized.
// ---------------------------------------------------------------------------

// TestMaterializedInterpretRequiresFlippedParagraphCited is case (b′): a
// confirmed interpret question is materialized ONLY when a NEW contradiction cites the
// flipped paragraph. A new-defect set that does not cite q.ParagraphHash (the flip did
// not re-collide on this paragraph) is NOT a materialization → the question stays
// pending (exit 5), never exit 0.
func TestMaterializedInterpretRequiresFlippedParagraphCited(t *testing.T) {
	q := interpret.Question{
		ParagraphHash:    "hashFlipped",
		WouldYieldHashes: []string{"hashPartner"},
	}
	// A new contradiction that cites OTHER paragraphs only — the flip did not collide
	// on hashFlipped, so this confirm did not materialize.
	newDefects := []defect.Defect{
		{Kind: defect.KindContradiction, ParagraphHashes: []string{"hashOther", "hashPartner"}},
	}

	if materializedInterpret(q, newDefects) {
		t.Error("(b′) a new contradiction NOT citing the flipped paragraph must NOT count as materialized (else an unproven confirm reaches exit 0)")
	}
}

// TestMaterializedInterpretRequiresAWouldYieldPartner is the second half of (b′): even
// when the flipped paragraph IS cited, a question with declared would-yield partners is
// materialized only if the new contradiction also cites at least one of them. A clash
// on the flipped paragraph with an unrelated partner is not the would-be defect.
func TestMaterializedInterpretRequiresAWouldYieldPartner(t *testing.T) {
	q := interpret.Question{
		ParagraphHash:    "hashFlipped",
		WouldYieldHashes: []string{"hashPartner"},
	}
	// Cites the flipped paragraph but pairs it with an UNDECLARED partner only.
	newDefects := []defect.Defect{
		{Kind: defect.KindContradiction, ParagraphHashes: []string{"hashFlipped", "hashUnrelated"}},
	}

	if materializedInterpret(q, newDefects) {
		t.Error("(b′) a clash citing the flipped paragraph but none of its would-yield partners must NOT count as materialized")
	}
}

// TestMaterializedInterpretMatchesFlippedPlusPartner is the positive control: the interpret
// predicate IS satisfied when a new contradiction cites the flipped paragraph PLUS a
// declared would-yield partner. (Pins the predicate is not vacuously false — without
// this, the negatives above could pass for the wrong reason.)
func TestMaterializedInterpretMatchesFlippedPlusPartner(t *testing.T) {
	q := interpret.Question{
		ParagraphHash:    "hashFlipped",
		WouldYieldHashes: []string{"hashPartner"},
	}
	newDefects := []defect.Defect{
		{Kind: defect.KindContradiction, ParagraphHashes: []string{"hashFlipped", "hashPartner"}},
	}

	if !materializedInterpret(q, newDefects) {
		t.Error("the flipped paragraph plus a declared would-yield partner MUST count as materialized")
	}
}

// TestMaterializedInterpretSelfContradictoryNeedsOnlyTheFlipped is the no-partner arm
// of the interpret predicate: a self-contradictory only-if reading carries an empty WouldYieldHashes, so a
// new contradiction citing the flipped paragraph alone is enough to materialize it.
func TestMaterializedInterpretSelfContradictoryNeedsOnlyTheFlipped(t *testing.T) {
	q := interpret.Question{ParagraphHash: "hashFlipped", WouldYieldHashes: nil}
	newDefects := []defect.Defect{
		{Kind: defect.KindContradiction, ParagraphHashes: []string{"hashFlipped"}},
	}

	if !materializedInterpret(q, newDefects) {
		t.Error("a self-contradictory (no-partner) only-if reading citing the flipped paragraph alone MUST materialize")
	}
}

// TestMaterializedInterpretEmptyNewDefectsStaysPending is the (b)/(b′) backstop in its
// purest form: when NO new contradiction was collected at all — the case that
// arises for z3 absent (newContradictionDefects swallows the solver error to an Unknown
// solve and returns nothing) AND for a present-but-non-re-colliding flip — the predicate
// is false, so the confirm is re-added to pending and the build blocks (exit 5).
func TestMaterializedInterpretEmptyNewDefectsStaysPending(t *testing.T) {
	q := interpret.Question{ParagraphHash: "hashFlipped", WouldYieldHashes: []string{"hashPartner"}}

	if materializedInterpret(q, nil) {
		t.Error("(b) with no new contradiction collected, the confirm must NOT be materialized → it stays pending → exit 5, never 0")
	}
}

// TestMaterializedInterpretIgnoresNonContradictionDefects guards the Kind filter: a new
// GAP defect that happens to cite the flipped paragraph and a partner is NOT a
// materialization — only a contradiction retires a confirm.
func TestMaterializedInterpretIgnoresNonContradictionDefects(t *testing.T) {
	q := interpret.Question{ParagraphHash: "hashFlipped", WouldYieldHashes: []string{"hashPartner"}}
	newDefects := []defect.Defect{
		{Kind: defect.KindGap, ParagraphHashes: []string{"hashFlipped", "hashPartner"}},
	}

	if materializedInterpret(q, newDefects) {
		t.Error("a non-contradiction (gap) new defect must NOT count as materializing a confirm")
	}
}

// ---------------------------------------------------------------------------
// (c) action confirm whose clash does NOT re-prove (proven=false) → re-pend.
// ---------------------------------------------------------------------------

// TestMaterializedActionRequiresBothSidesCited is case (c) — the symmetric
// action-path fix and the REAL exit-0 hole: z3 is PRESENT but the affirmed action does
// not re-collide (ProveClash returns proven=false → MaterializeConfirmed materializes
// nothing → newDefects does not cite both sides). A near-miss is a two-side clash, so a
// new contradiction must cite BOTH sides to materialize the confirm; anything short of
// that leaves the confirm pending (exit 5), NOT exit 0.
func TestMaterializedActionRequiresBothSidesCited(t *testing.T) {
	q := actionidentity.Question{
		Sides: [2]actionidentity.Side{
			{ParagraphHash: "hashA"},
			{ParagraphHash: "hashB"},
		},
	}
	// proven=false models: no new contradiction links BOTH sides. A defect citing only
	// one side (or neither) is not the materialized near-miss.
	newDefects := []defect.Defect{
		{Kind: defect.KindContradiction, ParagraphHashes: []string{"hashA", "hashOther"}},
	}

	if materializedAction(q, newDefects) {
		t.Error("(c) a new contradiction citing only ONE side must NOT count as materialized — the confirm must stay pending (exit 5)")
	}
}

// TestMaterializedActionEmptyNewDefectsStaysPending is the proven=false core: when the
// affirmed action re-proves NOTHING (MaterializeConfirmed hits its continue, no new
// contradiction), the predicate is false → the confirm is re-added to pending. Against
// code without the fix (where the confirm was unconditionally removed from
// pending) this is the assertion that would catch the regression.
func TestMaterializedActionEmptyNewDefectsStaysPending(t *testing.T) {
	q := actionidentity.Question{
		Sides: [2]actionidentity.Side{{ParagraphHash: "hashA"}, {ParagraphHash: "hashB"}},
	}

	if materializedAction(q, nil) {
		t.Error("(c) a proven=false action confirm (no new contradiction) must NOT be materialized → it stays pending → exit 5, never 0")
	}
}

// TestMaterializedActionMatchesBothSides is the positive control: the predicate IS
// satisfied when a new contradiction cites BOTH sides — pins the negatives above are
// not vacuously true.
func TestMaterializedActionMatchesBothSides(t *testing.T) {
	q := actionidentity.Question{
		Sides: [2]actionidentity.Side{{ParagraphHash: "hashA"}, {ParagraphHash: "hashB"}},
	}
	newDefects := []defect.Defect{
		{Kind: defect.KindContradiction, ParagraphHashes: []string{"hashA", "hashB"}},
	}

	if !materializedAction(q, newDefects) {
		t.Error("a new contradiction citing BOTH sides MUST count as materialized")
	}
}

// TestMaterializedActionIgnoresNonContradictionDefects guards the Kind filter on the
// action channel: a gap citing both sides is not a near-miss materialization.
func TestMaterializedActionIgnoresNonContradictionDefects(t *testing.T) {
	q := actionidentity.Question{
		Sides: [2]actionidentity.Side{{ParagraphHash: "hashA"}, {ParagraphHash: "hashB"}},
	}
	newDefects := []defect.Defect{
		{Kind: defect.KindGap, ParagraphHashes: []string{"hashA", "hashB"}},
	}

	if materializedAction(q, newDefects) {
		t.Error("a non-contradiction (gap) new defect must NOT count as materializing an action confirm")
	}
}

// ---------------------------------------------------------------------------
// (b′) integration: a confirmed interpret flip that does NOT re-collide under a
// PRESENT solver collects NO new contradiction → materializedInterpret is false.
// ---------------------------------------------------------------------------

// TestInterpretConfirmFlipDoesNotRecollideStaysPending wires the real production chain
// for case (b′): take a doc where setting only_if on a constraint produces NO new
// contradiction (the flipped obligation has no opposing partner), apply the rewrite,
// run newContradictionDefects under a PRESENT z3, and confirm it returns nothing — so
// the predicate is false and the synthetic confirm stays pending (would block, exit 5).
// This is the present-solver, non-re-colliding arm, exercised end-to-end
// through ApplyRewrite + newContradictionDefects rather than mocked.
func TestInterpretConfirmFlipDoesNotRecollideStaysPending(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; this exercises the PRESENT-solver non-re-colliding arm")
	}
	// A lone conditional obligation with NO opposing partner: flipping it to only_if
	// cannot re-collide with anything, so no new contradiction can materialize.
	flipped := dsl.Paragraph{
		Hash: "hashLoneObligation",
		Constraints: []dsl.Constraint{
			{ID: "O.1", Kind: dsl.KindObligation, Actor: "recipient", Action: "respond",
				When: &dsl.Condition{Variable: "unrecognized", Op: dsl.OpEq, Value: "true"}},
		},
	}
	other := dsl.Paragraph{
		Hash: "hashUnrelated",
		Constraints: []dsl.Constraint{
			{ID: "O.2", Kind: dsl.KindObligation, Actor: "system", Action: "log_audit",
				When: &dsl.Condition{Variable: "idle", Op: dsl.OpEq, Value: "true"}},
		},
	}
	doc := dsl.Document{Paragraphs: []dsl.Paragraph{flipped, other}}

	// Establish the baseline (plain reading) defect set, then apply the only-if flip.
	prior := newContradictionDefects(context.Background(), doc, nil, "")
	q := interpret.Question{
		ParagraphHash:    "hashLoneObligation",
		ConstraintID:     "O.1",
		Rewrite:          interpret.Rewrite{Kind: interpret.RewriteSetOnlyIf, ConstraintID: "O.1"},
		WouldYieldHashes: []string{"hashUnrelated"},
	}
	materialized := interpret.ApplyRewrite(doc, q.Rewrite)
	newDefects := newContradictionDefects(context.Background(), materialized, prior, "")

	if len(newDefects) != 0 {
		t.Fatalf("(b′) flipping a lone obligation to only_if must NOT collect a new contradiction, got %d: %+v", len(newDefects), newDefects)
	}
	if materializedInterpret(q, newDefects) {
		t.Error("(b′) a confirm whose flip does not re-collide MUST stay pending (exit 5), never materialize to exit 0")
	}

	// Sanity: the flip is real (only_if was set), so the empty result is the chain's
	// verdict, not a no-op rewrite.
	if !onlyIfWasSet(materialized, "O.1") {
		t.Fatal("ApplyRewrite did not set only_if on O.1; the (b′) chain proves nothing")
	}
}

// onlyIfWasSet reports whether the named constraint has OnlyIf=true in doc.
func onlyIfWasSet(doc dsl.Document, constraintID string) bool {
	for _, p := range doc.Paragraphs {
		for _, c := range p.Constraints {
			if c.ID == constraintID {
				return c.OnlyIf
			}
		}
	}
	return false
}
