package actionidentity

import (
	"context"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interrogate"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// claim_test.go covers the confirm→materialize bridge: Question.Claim (the
// unification projection) and MaterializeConfirmed (the ProveClash-gated,
// no-free-defect materialization). The materialization tests are gated on the live
// solver (z3OrSkip) because MaterializeConfirmed re-proves through ProveClash.

// nearMissQuestion builds the Question Probe would surface for the canonical amber
// near-miss: an obligation "pulse the amber signal" (side A) and a prohibition
// "blink the amber phase" (side B) over the same actor under co-satisfiable guards,
// already unified onto the obligation's canonical action.
func nearMissQuestion(unified string, whenA, whenB *dsl.Condition) Question {
	return Question{
		PairKey:        "k",
		ActorCanonical: dsl.CanonicalizeActor(aiActor),
		UnifiedAction:  unified,
		Sides: [2]Side{
			{ParagraphHash: "hashOblig", ConstraintID: "O.1", Action: "pulse the amber signal", Disposition: "required", When: whenA},
			{ParagraphHash: "hashProhib", ConstraintID: "P.1", Action: "blink the amber phase", Disposition: "forbidden", When: whenB},
		},
	}
}

// TestClaimUnifiesSidesPreservingGuardAndDisposition is the projection contract:
// Claim() collapses BOTH sides' action surfaces onto the question's UnifiedAction
// while preserving each side's own paragraph hash, disposition, and guard (When).
// This is what makes a re-proof ask the SAME guarded clash Probe proved.
func TestClaimUnifiesSidesPreservingGuardAndDisposition(t *testing.T) {
	unified := dsl.CanonicalizeAction("pulse the amber signal")
	guardA := when("mode", "normal")
	guardB := when("mode", "normal")
	q := nearMissQuestion(unified, guardA, guardB)

	claim := q.Claim()

	if claim.Actor != dsl.CanonicalizeActor(aiActor) {
		t.Errorf("claim actor = %q, want %q (the question's canonical actor)", claim.Actor, dsl.CanonicalizeActor(aiActor))
	}

	// BOTH sides' action surfaces are collapsed to the one UnifiedAction — that is
	// the unification the proof turns on.
	if claim.A.Action != unified {
		t.Errorf("side A action = %q, want unified %q", claim.A.Action, unified)
	}
	if claim.B.Action != unified {
		t.Errorf("side B action = %q, want unified %q", claim.B.Action, unified)
	}

	// Each side keeps its OWN disposition (modal force) — A required, B forbidden.
	if claim.A.Disposition != interrogate.DispRequired {
		t.Errorf("side A disposition = %q, want %q (preserved)", claim.A.Disposition, interrogate.DispRequired)
	}
	if claim.B.Disposition != interrogate.DispForbidden {
		t.Errorf("side B disposition = %q, want %q (preserved)", claim.B.Disposition, interrogate.DispForbidden)
	}

	// Each side keeps its OWN paragraph-hash provenance (so a proven defect's
	// hashes match the real source paragraphs).
	if claim.A.ParagraphHash != "hashOblig" || claim.B.ParagraphHash != "hashProhib" {
		t.Errorf("side hashes = %q/%q, want hashOblig/hashProhib (preserved)", claim.A.ParagraphHash, claim.B.ParagraphHash)
	}

	// Each side keeps its OWN guard (the same *Condition pointer the Side carried),
	// so the re-proof is the guard-determined clash the prose licensed — not an
	// unguarded artifact.
	if claim.A.When != guardA {
		t.Errorf("side A When was not preserved: got %+v, want %+v", claim.A.When, guardA)
	}
	if claim.B.When != guardB {
		t.Errorf("side B When was not preserved: got %+v, want %+v", claim.B.When, guardB)
	}
}

// reclassify runs the production lower→solve→classify chain over doc and returns its
// defects, so a test can assert what `nomos check` would report on the materialized
// structure. It uses the default `z3` lookup, matching the CLI.
func reclassify(t *testing.T, doc dsl.Document) []defect.Defect {
	t.Helper()
	script := lower.Lower(doc.Paragraphs)
	result, err := solve.Check(context.Background(), script, solve.Options{Binary: ""})
	if err != nil {
		t.Fatalf("solve: %v", err)
	}
	return defect.Classify(doc, result, script)
}

// hasContradictionLinking reports whether defects contains a contradiction whose
// paragraph set covers BOTH hashes — the materialized A↔B clash.
func hasContradictionLinking(defects []defect.Defect, hashA, hashB string) bool {
	for _, d := range defects {
		if d.Kind != defect.KindContradiction {
			continue
		}
		var a, b bool
		for _, h := range d.ParagraphHashes {
			if h == hashA {
				a = true
			}
			if h == hashB {
				b = true
			}
		}
		if a && b {
			return true
		}
	}
	return false
}

// TestMaterializeConfirmedProvableYieldsContradiction is the confirm→defect path:
// a near-miss whose unified claim z3-PROVES (co-satisfiable guards) → the returned
// document, re-classified through the production chain, carries the A↔B
// contradiction. The human's "confirm" became a real, z3-derived defect.
func TestMaterializeConfirmedProvableYieldsContradiction(t *testing.T) {
	z3OrSkip(t)
	// The starting document is the un-unified lift: an obligation and a prohibition
	// over the same actor, plausibly the same act, under co-satisfiable guards. The
	// pre-confirm doc has NO contradiction (the surfaces differ), so any clash in the
	// output is the materialization's doing.
	d := doc(
		para("hashOblig", 1, obl("O.1", "pulse the amber signal", when("mode", "normal"))),
		para("hashProhib", 3, pro("P.1", "blink the amber phase", when("mode", "normal"))),
	)
	if hasContradictionLinking(reclassify(t, d), "hashOblig", "hashProhib") {
		t.Fatal("pre-confirm document must NOT already contradict (the surfaces differ); the test would be vacuous")
	}

	q := nearMissQuestion(dsl.CanonicalizeAction("pulse the amber signal"), when("mode", "normal"), when("mode", "normal"))

	out, err := MaterializeConfirmed(context.Background(), d, []Question{q}, "")
	if err != nil {
		t.Fatalf("MaterializeConfirmed: %v", err)
	}

	if !hasContradictionLinking(reclassify(t, out), "hashOblig", "hashProhib") {
		t.Errorf("a provable confirm must materialize a contradiction linking both sides; re-classified defects: %+v", reclassify(t, out))
	}
}

// TestMaterializeConfirmedYieldsSingleContradiction is the dedup regression: a
// confirmed near-miss must surface the clash EXACTLY ONCE, not twice. The unified
// action is the CANONICAL form ("pulse amber signal"), which differs from the
// author's surface action ("pulse the amber signal"); Affirm grounds side A on the
// canonical form, and unless hasEquivalentConstraint compares CANONICALLY it fails to
// dedup that grounded copy against the original obligation, producing a second,
// redundant contradiction (original∧affirmedB AND affirmedA∧affirmedB). The detector
// already treats the two surfaces as one act, so the dedup must too.
func TestMaterializeConfirmedYieldsSingleContradiction(t *testing.T) {
	z3OrSkip(t)
	d := doc(
		para("hashOblig", 1, obl("O.1", "pulse the amber signal", when("mode", "normal"))),
		para("hashProhib", 3, pro("P.1", "blink the amber phase", when("mode", "normal"))),
	)
	q := nearMissQuestion(dsl.CanonicalizeAction("pulse the amber signal"), when("mode", "normal"), when("mode", "normal"))

	out, err := MaterializeConfirmed(context.Background(), d, []Question{q}, "")
	if err != nil {
		t.Fatalf("MaterializeConfirmed: %v", err)
	}

	n := 0
	for _, df := range reclassify(t, out) {
		if df.Kind == defect.KindContradiction {
			n++
		}
	}
	if n != 1 {
		t.Errorf("a confirmed near-miss must materialize exactly ONE contradiction, got %d (a grounded side duplicating the author's constraint under a canonical-surface divergence is the dedup regression)", n)
	}
}

// TestMaterializeConfirmedUnprovableMaterializesNothing is the no-free-defect
// invariant: a confirm whose claim does NOT prove (mutually-exclusive guards on the
// same variable — the would-be clash is not jointly reachable) materializes NOTHING.
// The returned document re-classifies to no new contradiction: the proof, not the
// human's answer, is the authority.
func TestMaterializeConfirmedUnprovableMaterializesNothing(t *testing.T) {
	z3OrSkip(t)
	// mode==normal vs mode==emergency: the guards cannot co-satisfy, so unifying the
	// acts yields no reachable contradiction and ProveClash rejects.
	d := doc(
		para("hashOblig", 1, obl("O.1", "pulse the amber signal", when("mode", "normal"))),
		para("hashProhib", 3, pro("P.1", "blink the amber phase", when("mode", "emergency"))),
	)
	q := nearMissQuestion(dsl.CanonicalizeAction("pulse the amber signal"), when("mode", "normal"), when("mode", "emergency"))

	out, err := MaterializeConfirmed(context.Background(), d, []Question{q}, "")
	if err != nil {
		t.Fatalf("MaterializeConfirmed: %v", err)
	}

	if hasContradictionLinking(reclassify(t, out), "hashOblig", "hashProhib") {
		t.Error("an UNPROVABLE confirm must materialize nothing (no-free-defect); a contradiction surfaced")
	}
}

// TestMaterializeConfirmedDoesNotMutateInput proves MaterializeConfirmed is pure:
// it threads Affirm's deep copy and never mutates the caller's document — the input
// paragraph's constraint count is unchanged after a materializing call.
func TestMaterializeConfirmedDoesNotMutateInput(t *testing.T) {
	z3OrSkip(t)
	d := doc(
		para("hashOblig", 1, obl("O.1", "pulse the amber signal", when("mode", "normal"))),
		para("hashProhib", 3, pro("P.1", "blink the amber phase", when("mode", "normal"))),
	)
	beforeA := len(d.Paragraphs[0].Constraints)
	beforeB := len(d.Paragraphs[1].Constraints)

	q := nearMissQuestion(dsl.CanonicalizeAction("pulse the amber signal"), when("mode", "normal"), when("mode", "normal"))
	if _, err := MaterializeConfirmed(context.Background(), d, []Question{q}, ""); err != nil {
		t.Fatalf("MaterializeConfirmed: %v", err)
	}

	if len(d.Paragraphs[0].Constraints) != beforeA || len(d.Paragraphs[1].Constraints) != beforeB {
		t.Errorf("MaterializeConfirmed mutated the input document: para constraint counts %d/%d, want %d/%d",
			len(d.Paragraphs[0].Constraints), len(d.Paragraphs[1].Constraints), beforeA, beforeB)
	}
}

// TestMaterializeConfirmedEmptyIsIdentity proves the inert case: with no confirmed
// questions, MaterializeConfirmed returns the document unchanged and no error (the
// gate calls it only when len(confirmed)>0, but the function must be safe regardless).
func TestMaterializeConfirmedEmptyIsIdentity(t *testing.T) {
	d := doc(para("h", 1, obl("O.1", "pulse the amber signal", when("mode", "normal"))))
	out, err := MaterializeConfirmed(context.Background(), d, nil, "")
	if err != nil {
		t.Fatalf("MaterializeConfirmed(nil): %v", err)
	}
	if len(out.Paragraphs) != len(d.Paragraphs) {
		t.Errorf("empty confirm set must return the document unchanged: got %d paragraphs, want %d", len(out.Paragraphs), len(d.Paragraphs))
	}
}
