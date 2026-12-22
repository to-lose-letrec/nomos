// Package actionidentity holds the read-only action-identity near-miss prober
// and its plausibility filter (plausible.go). Probe is a SIBLING to
// interpret.Probe: a separate question channel that NEVER writes defects or
// touches verdicts. It surfaces pairs of opposing requirements over the same
// actor whose actions are DIFFERENT surfaces but plausibly the SAME act — a
// "did you mean the same act?" question the user adjudicates inside the
// interactive escalation workflow.
//
// SOUNDNESS GATE (same error asymmetry as interrogate/interpret): a near-miss
// is surfaced ONLY when interrogate.ProveClash returns (true, defect, nil) — i.e.
// IF the two actions were unified into one canonical act, the production detector
// (lower→solve→classify, AllDecided) would emit a REAL z3-proven contradiction
// linking both sides. No proof → no question. Plausibility alone never fires; it
// is only the candidate pre-filter. z3 absent → no proof possible → return nil,
// gating exactly like interpret.Probe.
package actionidentity

import (
	"context"
	"sort"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interrogate"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// Side is one requirement's contribution to a surfaced near-miss: where it came
// from, which constraint, the action AS THAT SIDE STATES IT (the un-unified
// surface), its disposition ("required" / "forbidden"), and the single guard
// under which that side applies (nil = unconditional). When is carried so the
// confirm-materialization path (claim.go) can re-prove the SAME guarded clash
// Probe proved — required(actor, unifiedAct) when guard_A ∧ forbidden(actor,
// unifiedAct) when guard_B — from the Question alone, mirroring
// interrogate.ConflictQuestion holding the full ClaimSide.When.
type Side struct {
	ParagraphHash string
	ConstraintID  string
	Action        string
	Disposition   string
	When          *dsl.Condition
}

// Question is the internal carrier for one action-identity near-miss (the report
// layer maps it to the contract shape). PairKey is the deterministic dedup key;
// ActorCanonical is the shared canonical actor; UnifiedAction is the canonical
// action both sides were unified to for the proof; Sides are the two opposing
// requirements in deterministic order.
type Question struct {
	PairKey        string
	ActorCanonical string
	UnifiedAction  string
	Sides          [2]Side
}

// pairConstraint pairs a constraint with its owning paragraph hash so candidate
// enumeration carries provenance without re-walking the document.
type pairConstraint struct {
	hash string
	c    dsl.Constraint
}

// Probe returns the action-identity near-miss questions for doc. It is pure,
// deterministic, and READ-ONLY: it never mutates doc and never produces a defect
// or verdict. z3 is the solver binary path ("" = the default `z3` lookup).
//
// SCOPED LIMITATION: only single-When constraints are considered. WhenAll
// (multi-atom conjunctive antecedents) and unconditional-vs-conditional edge
// cases are skipped — the proof core's ClaimSide carries a single When, so those
// shapes cannot be materialized soundly here and are a named deferral.
func Probe(ctx context.Context, doc dsl.Document, z3 string) []Question {
	// z3 must be reachable to PROVE a near-miss. Mirror interpret.Probe's
	// contract: an EMPTY z3 means "use the default `z3` PATH lookup" (NOT "no
	// solver") — so only skip when the default solver is genuinely absent. A
	// non-empty z3 is an explicit binary path; let ProveClash validate it (it
	// returns false, no question, if it is unusable). Without this distinction
	// the prober was dead on the common default-solver run (opts.SolveBinary == "").
	if z3 == "" && !solve.Available() {
		return nil
	}

	// Flatten to candidate constraints: same single-When obligation/prohibition
	// pool the pairing scans. Order follows document order for determinism.
	var pool []pairConstraint
	actionsByPara := map[string][]string{}
	for _, p := range doc.Paragraphs {
		for _, c := range p.Constraints {
			// Every constraint's action feeds the document-generic token census
			// (structural scaffolding recurs across all kinds, not just candidates).
			if c.Action != "" {
				actionsByPara[p.Hash] = append(actionsByPara[p.Hash], c.Action)
			}
			if !candidate(c) {
				continue
			}
			pool = append(pool, pairConstraint{hash: p.Hash, c: c})
		}
	}
	// Document-generic scaffolding tokens (e.g. "header"/"field") are excluded from
	// object-overlap so a near-miss must coincide on DISTINCTIVE tokens, not on
	// recurring boilerplate.
	docGeneric := DocGenericTokens(actionsByPara)

	seen := map[string]bool{}
	var out []Question
	for i := 0; i < len(pool); i++ {
		for j := i + 1; j < len(pool); j++ {
			a, b := pool[i], pool[j]
			// (a) same canonical actor.
			if dsl.CanonicalizeActor(a.c.Actor) != dsl.CanonicalizeActor(b.c.Actor) {
				continue
			}
			// (b) opposing modality: exactly one obligation and one prohibition.
			if !opposing(a.c.Kind, b.c.Kind) {
				continue
			}
			// (c) different surfaces, plausibly the same act (object-overlap on
			// distinctive tokens, document-generic scaffolding excluded).
			if !PlausiblySameAct(a.c.Action, b.c.Action, docGeneric) {
				continue
			}

			// Normalize so side A is always the OBLIGATION: the UnifiedAction and
			// side order then depend only on modality, not document position. The
			// i<j sweep already visits each pair once, so this is purely for
			// deterministic provenance — ProveClash is guard-determined
			// (contradiction ⟺ guardA∧guardB SAT, independent of the unified action
			// string), so the choice of unified surface never changes the proof.
			if a.c.Kind == dsl.KindProhibition {
				a, b = b, a
			}

			// SOUNDNESS GATE: unify both sides onto side A's canonical action and
			// ask the production detector whether the guards co-satisfy into a real
			// contradiction. Only a (true, defect, nil) proof surfaces a question.
			unified := dsl.CanonicalizeAction(a.c.Action)
			claim := interrogate.ConflictClaim{
				Actor: dsl.CanonicalizeActor(a.c.Actor),
				A:     side(a, unified),
				B:     side(b, unified),
			}
			proven, _, err := interrogate.ProveClash(ctx, claim, z3)
			if err != nil || !proven {
				continue
			}

			key := pairKey(a, b)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, Question{
				PairKey:        key,
				ActorCanonical: dsl.CanonicalizeActor(a.c.Actor),
				UnifiedAction:  unified,
				Sides: [2]Side{
					{ParagraphHash: a.hash, ConstraintID: a.c.ID, Action: a.c.Action, Disposition: disposition(a.c.Kind), When: a.c.When},
					{ParagraphHash: b.hash, ConstraintID: b.c.ID, Action: b.c.Action, Disposition: disposition(b.c.Kind), When: b.c.When},
				},
			})
		}
	}
	return out
}

// candidate reports whether c is in scope: a single-When obligation or
// prohibition. WhenAll constraints are skipped (a current scoped limitation); an
// unconditional constraint (no When) is also skipped — pairing a guarded side
// against an unconditional one is the deferred edge case.
func candidate(c dsl.Constraint) bool {
	if len(c.WhenAll) > 0 || c.When == nil {
		return false
	}
	return c.Kind == dsl.KindObligation || c.Kind == dsl.KindProhibition
}

// opposing reports whether the two kinds are exactly one obligation and one
// prohibition (the modality that clashes once the act is unified).
func opposing(a, b dsl.Kind) bool {
	return (a == dsl.KindObligation && b == dsl.KindProhibition) ||
		(a == dsl.KindProhibition && b == dsl.KindObligation)
}

// disposition maps a dsl kind to interrogate's disposition vocabulary.
func disposition(k dsl.Kind) string {
	if k == dsl.KindObligation {
		return string(interrogate.DispRequired)
	}
	return string(interrogate.DispForbidden)
}

// side builds a proof ClaimSide that UNIFIES the action onto the canonical
// `unified`, keeping its own disposition and When.
func side(pc pairConstraint, unified string) interrogate.ClaimSide {
	return interrogate.ClaimSide{
		ParagraphHash: pc.hash,
		Disposition:   interrogate.Disposition(disposition(pc.c.Kind)),
		Action:        unified,
		When:          pc.c.When,
	}
}

// pairKey is a deterministic dedup key over the two sides' (paragraph-hash,
// constraint-id), sorted so order of discovery does not change the key.
func pairKey(a, b pairConstraint) string {
	x := a.hash + "\x00" + a.c.ID
	y := b.hash + "\x00" + b.c.ID
	pair := []string{x, y}
	sort.Strings(pair)
	return pair[0] + "\x01" + pair[1]
}
