package interrogate

import (
	"context"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/repair"
)

// Interrogator is the model capability the gauntlet drives. CrossExamine is the
// GENERATIVE step (propose a conflict from two paragraphs' prose); Disposition is the
// focused re-read used for the paraphrase-independence cross-check; Paraphrase rewords
// a paragraph so a disposition that depends on one surface wording can be caught
// wobbling (a DIFFERENT reading basis, not a same-prose polarity
// flip). A real implementation is the anthropic client; a stub backs the tests.
type Interrogator interface {
	CrossExamine(ctx context.Context, proseA, proseB string) (Proposal, error)
	Disposition(ctx context.Context, prose, actor, action string, when *dsl.Condition) (Disposition, error)
	Paraphrase(ctx context.Context, prose string) (string, error)
}

// Proposal is the model's cross-examination output: whether it found a conflict, the
// shared actor, and per side the disposition + action (verb as that side states it) +
// the single condition under which that side applies. A PROPOSAL only — nothing is
// trusted until ProveClash + the independence check.
type Proposal struct {
	Conflict bool
	Actor    string
	A, B     ProposalSide
}

// ProposalSide mirrors ClaimSide minus the paragraph hash (the prober supplies the
// hashes from the pair).
type ProposalSide struct {
	Disposition Disposition
	Action      string
	When        *dsl.Condition
}

// Pair is one candidate requirement pair to interrogate: the two paragraphs' prose +
// their provenance hashes (for defect identity).
type Pair struct {
	HashA, ProseA string
	HashB, ProseB string
}

// ConflictQuestion is a z3-PROVEN, independence-survived candidate contradiction the
// gauntlet surfaces for author adjudication. It is NEVER a defect (the error-asymmetry
// invariant): the author confirms the READING; z3 already proved the CLASH. DefectID is
// repair.IdentityOf the proven defect, so a gauntlet question can be deduped against an interpret
// question / a real defect and, once affirmed, routed into the repair loop by identity.
type ConflictQuestion struct {
	Actor    string
	A, B     ClaimSide
	DefectID string
	Text     string
}

// Claim projects a surfaced question back to the ConflictClaim the author is affirming
// (dropping the DefectID/Text rendering fields). Used by the affirm path: the same claim
// is re-proven (ProveClash) and written into the doc (Affirm).
func (q ConflictQuestion) Claim() ConflictClaim {
	return ConflictClaim{Actor: q.Actor, A: q.A, B: q.B}
}

// Warrant is the honest production-side coverage proxy: how hard the
// gauntlet tried. PairsProbed + PairsSkipped = total candidates; PairsSkipped counts
// pairs the model could not examine (an API error) — fail-closed: a skipped pair is NOT
// certified-clean, it is unprobed, and the warrant says so. Deduped counts proven
// conflicts SUPPRESSED because another channel (the interpret prober's only-if questions) already surfaced
// the same defect identity — they are real but not double-counted. A
// certificate's warrant reads "probed P pairs (S unprobed); F flagged (D already surfaced)."
type Warrant struct {
	PairsProbed  int
	PairsSkipped int
	Flagged      int
	Deduped      int
}

// Probe is the gauntlet over a candidate pair set. For each pair it makes up to
// `samples` cross-examination attempts (the generative step is non-deterministic — a
// single shot misses real conflicts intermittently); the FIRST attempt that proposes a
// conflict which z3 PROVES (cheap, local — drops non-clashes before any paraphrase
// spend) AND survives the paraphrase-independence check (precision-only) becomes a
// ConflictQuestion, and the pair stops sampling. The model is generative, z3 is the
// authority, the author adjudicates — the gauntlet emits questions + the warrant and
// touches nothing else (never defects[]). samples<1 is treated as 1.
//
// z3 is the solver path (""=default). It never returns an error: a pair whose every
// cross-examination attempt errors is counted in Warrant.PairsSkipped (fail-closed), not
// propagated — one unreachable pair must not abort the whole search.
//
// seen is the set of defect identities (repair.IdentityOf) ALREADY surfaced by another
// channel — the interpret prober's only-if questions. A proven flag whose DefectID is
// in seen is real but counted in Warrant.Deduped, not Flagged, and NOT re-emitted as a
// question (the author already has it). A nil/empty seen dedups nothing.
func Probe(ctx context.Context, pairs []Pair, llm Interrogator, z3 string, samples int, seen map[string]bool) ([]ConflictQuestion, Warrant) {
	if samples < 1 {
		samples = 1
	}
	var questions []ConflictQuestion
	var w Warrant

	for _, p := range pairs {
		if p.HashA == p.HashB {
			continue // a pair must be two DISTINCT paragraphs
		}
		examined := false
		for attempt := 0; attempt < samples; attempt++ {
			prop, err := llm.CrossExamine(ctx, p.ProseA, p.ProseB)
			if err != nil {
				continue // a flaky attempt; try again up to `samples`
			}
			examined = true
			if !prop.Conflict {
				continue
			}

			claim := ConflictClaim{
				Actor: prop.Actor,
				A:     ClaimSide{ParagraphHash: p.HashA, Disposition: prop.A.Disposition, Action: prop.A.Action, When: prop.A.When},
				B:     ClaimSide{ParagraphHash: p.HashB, Disposition: prop.B.Disposition, Action: prop.B.Action, When: prop.B.When},
			}

			// z3 first (cheap, local): a proposal z3 cannot prove is dropped before the
			// expensive paraphrase calls. The model proposed structure; z3 decides.
			proven, d, err := ProveClash(ctx, claim, z3)
			if err != nil || !proven || d == nil {
				continue
			}

			// Dedup: if another channel (the interpret prober's only-if questions) already
			// surfaced this exact defect identity, it is real but not double-counted —
			// suppress it (before the expensive paraphrase calls) and stop sampling.
			if seen[repair.IdentityOf(*d)] {
				w.Deduped++
				break
			}

			// Independence: re-derive each side's disposition from a PARAPHRASE of its
			// prose and require agreement (a reading that hinges on one surface wording
			// wobbles). A precision filter, not a soundness guarantee — the question
			// posture + z3 are the soundness. A paraphrase/disposition API error fails
			// CLOSED (drop, never a false surface).
			if !independenceHolds(ctx, llm, p.ProseA, prop.Actor, claim.A) ||
				!independenceHolds(ctx, llm, p.ProseB, prop.Actor, claim.B) {
				continue
			}

			questions = append(questions, ConflictQuestion{
				Actor:    prop.Actor,
				A:        claim.A,
				B:        claim.B,
				DefectID: repair.IdentityOf(*d),
				Text:     questionText(claim),
			})
			w.Flagged++
			break // a proven, independent flag for this pair — stop sampling it
		}
		if examined {
			w.PairsProbed++
		} else {
			w.PairsSkipped++ // every attempt errored — UNPROBED, never certified-clean
		}
	}
	return questions, w
}

// independenceHolds reports whether the side's proposed disposition SURVIVES a
// paraphrase of its prose: paraphrase the prose, re-derive the disposition over that
// reworded text, and require it to match. Any API error → false (fail-closed: an
// unverifiable reading is not surfaced).
func independenceHolds(ctx context.Context, llm Interrogator, prose, actor string, side ClaimSide) bool {
	para, err := llm.Paraphrase(ctx, prose)
	if err != nil {
		return false
	}
	got, err := llm.Disposition(ctx, para, actor, side.Action, side.When)
	if err != nil {
		return false
	}
	return got == side.Disposition
}

// questionText renders the author-facing adjudication prompt. It states the scenario
// and both dispositions and asks the author to confirm the READING (z3 already proved
// the clash). Never an assertion.
func questionText(claim ConflictClaim) string {
	scen := scenarioText(claim.A.When, claim.B.When)
	return "Possible contradiction (z3-confirmed under " + scen + "): \"" + claim.Actor + "\" is " +
		string(claim.A.Disposition) + " to \"" + claim.A.Action + "\" yet " +
		string(claim.B.Disposition) + " to \"" + claim.B.Action + "\". Is this reading of the two requirements correct?"
}

func scenarioText(a, b *dsl.Condition) string {
	parts := ""
	add := func(c *dsl.Condition) {
		if c == nil {
			return
		}
		if parts != "" {
			parts += " and "
		}
		parts += c.Variable + "=" + c.Value
	}
	add(a)
	add(b)
	if parts == "" {
		return "all conditions"
	}
	return parts
}
