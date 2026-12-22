package actionidentity

import (
	"context"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interrogate"
)

// Claim projects a surfaced action-identity question back to the interrogate
// ConflictClaim the author is affirming when they answer "confirm" (same act).
// It UNIFIES both sides onto ONE shared action — the producer's UnifiedAction (the
// canonical act Probe already proved the near-miss against) — so re-proving the
// claim asks the production detector the SAME question Probe asked: do the two
// guards co-satisfy into a real contradiction once the surfaces are the one act?
// Each side keeps its OWN disposition + guard (Side.When); only the action surface
// is collapsed to UnifiedAction. This mirrors interrogate.ConflictQuestion.Claim:
// the same claim is re-proven (ProveClash) and written (Affirm).
//
// The unification is FAITHFUL: the proven clash is the one the question describes —
// required(actor, unifiedAct) when guard_A ∧ forbidden(actor, unifiedAct) when
// guard_B — not an artifact. Side order is the deterministic Probe order (the
// obligation is side A), so claimSide(0)/claimSide(1) carry the original
// dispositions; ProveClash is guard-determined, so the shared unified surface
// never manufactures a clash the un-unified prose did not license.
func (q Question) Claim() interrogate.ConflictClaim {
	return interrogate.ConflictClaim{
		Actor: q.ActorCanonical,
		A:     q.claimSide(0),
		B:     q.claimSide(1),
	}
}

// claimSide builds the interrogate ClaimSide for side i, unifying its action onto
// the question's UnifiedAction while keeping that side's own paragraph hash,
// disposition, and guard. The disposition string is the same vocabulary
// interrogate.Disposition uses (Probe wrote it via disposition(c.Kind)); an
// unknown disposition maps through kindOf to the empty kind downstream, which the
// detector ignores — so a malformed side can never prove (fail-closed, exactly as
// ProveClash/Affirm fail-close).
func (q Question) claimSide(i int) interrogate.ClaimSide {
	s := q.Sides[i]
	return interrogate.ClaimSide{
		ParagraphHash: s.ParagraphHash,
		Disposition:   interrogate.Disposition(s.Disposition),
		Action:        q.UnifiedAction,
		When:          s.When,
	}
}

// MaterializeConfirmed turns each author-confirmed action-identity question into a
// z3-PROVEN defect written onto doc, never a free one (the
// "confirm" row + the no-free-defect invariant). For each confirmed question it
// re-derives the claim (q.Claim), RE-PROVES it through the production detector
// (interrogate.ProveClash — lower→solve→classify, AllDecided), and ONLY on a proof
// affirms it into the document (interrogate.Affirm), so the re-checked doc carries a
// real contradiction the CI gate fails on. A non-provable confirm materializes
// NOTHING — it is dropped silently (the human's "confirm" cannot smuggle in an
// unproven defect; the proof, not the answer, is the authority). A ProveClash error
// (e.g. an unusable z3 binary) is propagated with no partial materialization.
//
// It is pure given its arguments + z3: it reuses interrogate end to end (never
// re-implementing lower/solve/classify), and it does not mutate doc — Affirm returns
// a deep copy and each proven confirm threads that copy into the next, so the
// returned document is the only thing changed. z3 is the solver path ("" = the
// default `z3` lookup), the SAME contract as ProveClash/Probe.
func MaterializeConfirmed(ctx context.Context, doc dsl.Document, confirmed []Question, z3 string) (dsl.Document, error) {
	for _, q := range confirmed {
		claim := q.Claim()
		proven, _, err := interrogate.ProveClash(ctx, claim, z3)
		if err != nil {
			return doc, err
		}
		if !proven {
			continue // no-free-defect: an unprovable confirm materializes nothing.
		}
		doc = interrogate.Affirm(doc, claim)
	}
	return doc, nil
}
