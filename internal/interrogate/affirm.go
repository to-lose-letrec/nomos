package interrogate

import "github.com/to-lose-letrec/nomos/internal/dsl"

// Affirm is the author-confirm → repair bridge. When the author CONFIRMS
// a ConflictQuestion ("yes, this reading of the two requirements is correct"), Affirm
// writes the question's two grounded constraints — the author-confirmed, z3-proven
// CORRECTED lift of those paragraphs — into a deep copy of the document. The corrected
// document then re-enters the PRODUCTION gate (lower→solve→classify), where the
// now-aligned acts collide and z3 fires the contradiction as a REAL defect, which the
// existing repair loop (loop.Converge / repair.Enumerate) resolves.
//
// This closes the propose-then-validate loop at the lift-correction layer: the gauntlet
// PROPOSED the grounded structure the under-lift missed, the author VALIDATED the reading
// (the question), z3 PROVED the clash (ProveClash, and again on the re-check), and the
// repair loop RESOLVES it. Nothing reaches defects[] without z3 deriving it on the
// corrected structure AND the author having affirmed the reading — the
// no-unverified-authoring fence holds.
//
// The grounded constraints are ADDED, never replacing the paragraph's existing
// constraints (which include unrelated requirements the under-lift got right — e.g.
// dhcpv6 p0's discard-Solicit/Confirm/Rebind). An exact-duplicate of an existing
// constraint is skipped (the under-lift may already carry the corrected form on one
// side). A side whose paragraph hash is absent from the doc gets a fresh paragraph (a
// defensive path; in the normal flow the hashes match the lifted doc's, which preserves
// the parse-chunk hashes the gauntlet ran on).
func Affirm(doc dsl.Document, claim ConflictClaim) dsl.Document {
	// Accumulate per hash (NOT a map literal): if both sides cite the SAME paragraph
	// (a self-pair — the gauntlet never produces one, but a wire caller could), BOTH
	// constraints must land in that paragraph, never silently drop one to a last-key-wins
	// map literal. (The wire affirm path additionally REJECTS self-pairs; this keeps the
	// function itself robust regardless of caller.)
	add := map[string][]dsl.Constraint{}
	add[claim.A.ParagraphHash] = append(add[claim.A.ParagraphHash], affirmedConstraint(affirmedID(claim.A.ParagraphHash, "A"), claim.Actor, claim.A))
	add[claim.B.ParagraphHash] = append(add[claim.B.ParagraphHash], affirmedConstraint(affirmedID(claim.B.ParagraphHash, "B"), claim.Actor, claim.B))

	out := dsl.Document{SchemaVersion: doc.SchemaVersion, SourceFile: doc.SourceFile}
	present := map[string]bool{}
	for _, p := range doc.Paragraphs {
		np := p
		np.Constraints = append([]dsl.Constraint(nil), p.Constraints...)
		for _, c := range add[p.Hash] {
			if !hasEquivalentConstraint(np.Constraints, c) {
				np.Constraints = append(np.Constraints, c)
			}
		}
		present[p.Hash] = true
		out.Paragraphs = append(out.Paragraphs, np)
	}
	// Defensive: a side whose paragraph is not in the doc (hash mismatch) gets a fresh
	// paragraph so the affirmed contradiction still materializes rather than silently
	// vanishing.
	for hash, cs := range add {
		if present[hash] {
			continue
		}
		out.Paragraphs = append(out.Paragraphs, dsl.Paragraph{Hash: hash, Constraints: cs})
	}
	return out
}

// affirmedID builds a UNIQUE, deterministic constraint id for one affirmed side. It
// embeds the side's own paragraph hash (truncated for readability) so that two affirms
// citing DISTINCT paragraph pairs cannot collide on a shared id — the stateful MCP
// session loop accumulates affirms across revisions onto the persisted document, and a
// fixed "affirmed:A"/"affirmed:B" pair would reuse the same ids, making the
// constraint-id-keyed defect pairing cross-link unrelated affirmed acts. The recognizable
// "affirmed:" prefix is preserved (and the hash component stays short) so demo.go's
// shortConstraintID — which cuts on the first ":" and passes short prefixes through —
// renders these ids unchanged. No time, no randomness: same claim → same id.
func affirmedID(paragraphHash, side string) string {
	h := paragraphHash
	if len(h) > 8 {
		h = h[:8]
	}
	return "affirmed:" + h + ":" + side
}

// affirmedConstraint builds the dsl.Constraint for one affirmed side. The Kind comes
// from the disposition (kindOf); an "unconstrained" disposition maps to the empty kind,
// which the detector ignores — so affirming a hedged side adds nothing and cannot
// manufacture a contradiction (fail-closed, consistent with ProveClash).
func affirmedConstraint(id, actor string, s ClaimSide) dsl.Constraint {
	return dsl.Constraint{
		ID:     id,
		Kind:   kindOf(s.Disposition),
		Actor:  actor,
		Action: s.Action,
		When:   s.When,
	}
}

// hasEquivalentConstraint reports whether cs already contains a constraint with the same
// (Kind, canonical Actor, canonical Action, When) as c — so an under-lift that already
// produced the corrected form on one side is not duplicated.
//
// Actor and Action are compared under dsl.CanonicalizeActor / dsl.CanonicalizeAction —
// the SAME folds the lowering keys acts by (lower.go: CanonicalizeActor + "|" +
// CanonicalizeAction). A grounded side carries the canonical UnifiedAction ("revoke
// token") while the author's original constraint may carry the surface form ("revoke
// the token"); the detector already treats those as one act (which is why the clash
// fires), so the dedup must too — otherwise Affirm grounds a redundant copy of a side
// the doc already expresses and the re-check reports the SAME conflict twice (once
// against the original, once against the grounded duplicate).
func hasEquivalentConstraint(cs []dsl.Constraint, c dsl.Constraint) bool {
	cActor := dsl.CanonicalizeActor(c.Actor)
	cAction := dsl.CanonicalizeAction(c.Action)
	for _, x := range cs {
		if x.Kind == c.Kind && dsl.CanonicalizeActor(x.Actor) == cActor &&
			dsl.CanonicalizeAction(x.Action) == cAction && condEqual(x.When, c.When) {
			return true
		}
	}
	return false
}

// condEqual reports value-equality of two optional conditions.
func condEqual(a, b *dsl.Condition) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Variable == b.Variable && a.Op == b.Op && a.Value == b.Value
}
