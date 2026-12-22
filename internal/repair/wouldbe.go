package repair

import (
	"context"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// WouldBeRepairs answers a hypothetical: IF the two named constraints were
// unified onto a single shared Action (unifiedAction), and that unification
// PROVABLY creates a contradiction across their two paragraphs, what is the
// VERIFIED repair menu for that would-be contradiction?
//
// It is the counterfactual companion to Enumerate. The caller proposes a
// unification (the lift-canonicalization layer suspects two prose statements
// describe the SAME act under different surface vocabulary); this function
// MATERIALIZES that unification on a clone and runs the PRODUCTION detection
// chain (lower → solve → classify, mirroring interrogate.ProveClash) to confirm
// the unified pair actually clashes before deriving any repairs. It does NOT
// call interrogate.Affirm and does NOT call check.Check — it is pure and
// deterministic given its arguments and the z3 binary path.
//
// The input doc is NEVER mutated: the clone copies the Paragraphs slice and each
// Paragraph's Constraints slice before changing the two constraints' Action
// (a value string field — no pointer aliasing), so the would-be edit is confined
// to the clone, whose constraint IDs are preserved for Enumerate to key off.
//
// Returns nil when z3 is unavailable / the clone is not AllDecided, or when no
// classified contradiction spans BOTH aHash and bHash (the unification did not
// create the suspected clash, or created an unrelated one).
func WouldBeRepairs(ctx context.Context, doc dsl.Document, aHash, aID, bHash, bID, unifiedAction, z3 string) []Repair {
	// Clone via the package's own cloneDocument (the same deep-copy discipline
	// repair.Apply uses: every paragraph's Constraints slice is duplicated) so the
	// caller's doc is never aliased or mutated. unifyAction overwrites only Action,
	// a string — like the repair transforms, it never writes through the shared
	// When pointer, which cloneConstraints intentionally aliases by convention.
	clone := cloneDocument(doc)

	// Unify: set Action = unifiedAction on (aHash,aID) and (bHash,bID).
	unifyAction(clone, aHash, aID, unifiedAction)
	unifyAction(clone, bHash, bID, unifiedAction)

	// Detect on the clone with the production chain (mirror ProveClash).
	script := lower.Lower(clone.Paragraphs)
	result, err := solve.Check(ctx, script, solve.Options{Binary: z3})
	if err != nil || !result.AllDecided {
		return nil
	}
	defects := defect.Classify(clone, result, script)

	// Pick the contradiction whose paragraph set spans BOTH unified sides — the
	// would-be clash this unification created. Ignore unrelated defects.
	for i := range defects {
		d := defects[i]
		if d.Kind == defect.KindContradiction && spansBoth(d, aHash, bHash) {
			// The verified repair menu over the (clone's) original constraints,
			// whose IDs the clone preserved.
			return Enumerate(clone, d, z3)
		}
	}
	return nil
}

// unifyAction sets Action = action on the constraint with the given ID in the
// paragraph with the given Hash, within an already-cloned document. It mutates
// only that one Action string; the slices are the clone's own (the caller copied
// them), so the original doc is never touched.
func unifyAction(clone dsl.Document, hash, id, action string) {
	for pi := range clone.Paragraphs {
		if clone.Paragraphs[pi].Hash != hash {
			continue
		}
		cs := clone.Paragraphs[pi].Constraints
		for ci := range cs {
			if cs[ci].ID == id {
				cs[ci].Action = action
				return
			}
		}
	}
}

// spansBoth reports whether a defect's paragraph set contains BOTH hashes — so
// the would-be contradiction is the A↔B clash the unification proposed, not an
// incidental same-paragraph or unrelated artifact.
func spansBoth(d defect.Defect, aHash, bHash string) bool {
	var a, b bool
	for _, h := range d.ParagraphHashes {
		if h == aHash {
			a = true
		}
		if h == bHash {
			b = true
		}
	}
	return a && b
}
