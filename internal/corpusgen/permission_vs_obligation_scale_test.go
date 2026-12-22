package corpusgen

import (
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// permission_vs_obligation_scale_test.go is the LOAD-BEARING precision proof for
// the permission-collision REVERSAL. The permission-vs-prohibition /
// permission-vs-opposite-obligation class certifies CLEAN: a permission is a
// liberty that is never *violated* by a co-applicable prohibition or
// opposite-sense obligation (the holder simply declines to exercise it;
// permission(X) ∧ prohibition(X) is always satisfiable). The monotonicity
// argument carries it across the whole class — a guarded prohibition fires in
// strictly FEWER states, so it cannot be MORE contradictory than the unguarded
// case, which certifies clean — anchored by the user's baseline decision.
//
// This file STANDS as the scale tripwire: over many seeds, NO
// permission∧opposite-modal spec — guarded, unguarded, mutex, opposite-sense, or
// dead permission — may yield ANY KindContradiction. A single false positive
// fails LOUDLY naming the shape. It reuses the scale harness (scaleN, scaleSeeds,
// scoreOneSpec) so the methodology stays consistent with the other scale proofs.

// TestPermClassCleanAtScale drives every permission∧opposite-modal shape the
// reversal certifies clean at N=scaleN over every seed and asserts ZERO
// contradictions PER SEED. A single false positive fails NAMING the seed, iter,
// and shape, so any regression that re-introduced a permission contradiction
// cannot hide in an average. It covers:
//
//	(unguarded)      permission(X) + prohibition(X), same act, no guards — the
//	                 baseline the reversal anchors on.
//	(guarded co-sat) permission(store when public==v0) + prohibition(store when
//	                 no_store==v1), distinct INDEPENDENT vars — the exact
//	                 FP cause.
//	(opp-obligation) permission(accept when A) + obligation(deny when B), the
//	                 antonym opposite-sense shape with distinct guards.
//	(mutex)          permission(X when var==v0) + prohibition(X when var==v1),
//	                 mutually-exclusive antecedents on one var.
//	(dead permission) permission(X when public==v0 ∧ no_store==v1) +
//	                 prohibition(X when no_store==v1): G_p ⇒ G_q (granted ⇒
//	                 forbidden in every granted state). Intentionally clean.
//
// Skips when z3 is absent.
func TestPermClassCleanAtScale(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the permission-clean-at-scale proof needs the live solver")
	}

	// A small rotation of distinct (actor, act) surfaces so the proof is not
	// anchored to one shape. The seed selects the rotation offset.
	shapes := []struct{ actor, act string }{
		{"the server", "split the extensions"},
		{"the gateway", "release the lock"},
		{"the proxy", "rotate the key"},
		{"the controller", "flush the buffer"},
		{"the daemon", "emit a heartbeat"},
	}

	assertClean := func(t *testing.T, label string, doc dsl.Document) {
		if det := scoreOneSpec(t, Spec{Doc: doc, Kind: KindClean}); len(det) != 0 {
			t.Fatalf("PERMISSION REVERSAL VIOLATED (%s): drew %d defect(s) — the permission-collision class must certify CLEAN: %+v", label, len(det), det)
		}
	}

	for _, seed := range scaleSeeds {
		offset := int(seed % int64(len(shapes)))
		for i := 0; i < scaleN; i++ {
			sh := shapes[(i+offset)%len(shapes)]

			// (unguarded) permission(X) + prohibition(X), no guards.
			assertClean(t, "unguarded", dsl.Document{
				SourceFile: "perm-unguarded.md",
				Paragraphs: []dsl.Paragraph{
					{Hash: "a", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{{
						ID: "a:0", Kind: dsl.KindPermission, Actor: sh.actor, Action: sh.act}}},
					{Hash: "b", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{{
						ID: "b:0", Kind: dsl.KindProhibition, Actor: sh.actor, Action: sh.act}}},
				},
			})

			// (guarded co-satisfiable) the FP cause: distinct,
			// jointly-reachable guards over INDEPENDENT vars.
			assertClean(t, "guarded co-satisfiable", dsl.Document{
				SourceFile: "perm-guarded-cosat.md",
				Paragraphs: []dsl.Paragraph{
					{Hash: "a", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{{
						ID: "a:0", Kind: dsl.KindPermission, Actor: sh.actor, Action: sh.act,
						When: &dsl.Condition{Variable: "public", Op: dsl.OpEq, Value: "true"}}}},
					{Hash: "b", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{{
						ID: "b:0", Kind: dsl.KindProhibition, Actor: sh.actor, Action: sh.act,
						When: &dsl.Condition{Variable: "no_store", Op: dsl.OpEq, Value: "true"}}}},
				},
			})

			// (opposite-sense obligation) permission(accept) + obligation(deny),
			// distinct guards.
			assertClean(t, "opposite-sense obligation", dsl.Document{
				SourceFile: "perm-opp-obl.md",
				Paragraphs: []dsl.Paragraph{
					{Hash: "a", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{{
						ID: "a:0", Kind: dsl.KindPermission, Actor: sh.actor, Action: permAntonymMay,
						When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}}},
					{Hash: "b", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{{
						ID: "b:0", Kind: dsl.KindObligation, Actor: sh.actor, Action: permAntonymPro,
						When: &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "maintenance"}}}},
				},
			})

			// (mutex) mutually-exclusive antecedents on one var.
			assertClean(t, "mutex antecedents", dsl.Document{
				SourceFile: "perm-mutex.md",
				Paragraphs: []dsl.Paragraph{
					{Hash: "a", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{{
						ID: "a:0", Kind: dsl.KindPermission, Actor: sh.actor, Action: sh.act,
						When: &dsl.Condition{Variable: "state", Op: dsl.OpEq, Value: "open"}}}},
					{Hash: "b", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{{
						ID: "b:0", Kind: dsl.KindProhibition, Actor: sh.actor, Action: sh.act,
						When: &dsl.Condition{Variable: "state", Op: dsl.OpEq, Value: "closed"}}}},
				},
			})

			// (dead permission) G_p ⇒ G_q: the permission's guard is a conjunction
			// that subsumes the prohibition's guard, so granted ⇒ forbidden in every
			// granted state. Intentionally clean.
			assertClean(t, "dead permission (G_p ⇒ G_q)", dsl.Document{
				SourceFile: "perm-dead.md",
				Paragraphs: []dsl.Paragraph{
					{Hash: "a", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{{
						ID: "a:0", Kind: dsl.KindPermission, Actor: sh.actor, Action: sh.act,
						WhenAll: []dsl.Condition{
							{Variable: "public", Op: dsl.OpEq, Value: "true"},
							{Variable: "no_store", Op: dsl.OpEq, Value: "true"},
						}}}},
					{Hash: "b", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{{
						ID: "b:0", Kind: dsl.KindProhibition, Actor: sh.actor, Action: sh.act,
						When: &dsl.Condition{Variable: "no_store", Op: dsl.OpEq, Value: "true"}}}},
				},
			})
		}
	}
}
