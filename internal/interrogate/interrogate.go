// Package interrogate is the adversarial consistency search (the "gauntlet"):
// after a would-be certificate (a defects==0, AllDecided solve), it actively tries
// to BREAK the certificate by cross-examining requirement pairs with a model, then
// PROVING any proposed clash with z3 before surfacing it. It is the dual of the
// repair loop — repair drives defects→0; the gauntlet attacks the certificate.
//
// SOUNDNESS CONTRACT (the
// error asymmetry pinned as a tested invariant):
//
//   - The model is GENERATIVE (it proposes a ConflictClaim); z3 is the SOLE
//     AUTHORITY (ProveClash materializes the claim and runs the PRODUCTION detector —
//     lower→solve→classify — so a "proven" clash is a real contradiction defect on a
//     fully-decided solve, never a model assertion).
//   - A missed clash degrades to an honestly-bounded warrant (never false certainty);
//     an invented clash degrades to a DECLINABLE QUESTION (never a false defect). The
//     gauntlet NEVER writes defects[]: its only outputs are questions + the certificate
//     warrant. Errors cost coverage/attention, structurally never truth.
//
// This file is the PROOF CORE, testable without the live model. The
// model cross-examination + paraphrase-independence pass (which produces ConflictClaims)
// and the converge wiring ride on top of it.
package interrogate

import (
	"context"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// Disposition is what a requirement demands of an action: an obligation to perform
// it (required), a prohibition (forbidden), or a permission (permitted). These map
// 1:1 to the dsl modal kinds; the production detector's antonym resolution decides
// which pairs clash. Only MANDATORY pairs clash on the SAME canonical act:
// required-vs-forbidden (directly, or via an antonym fold). A PERMISSION never
// clashes — required-vs-permitted and permitted-vs-forbidden are both consistent
// and must NOT prove: a permission is a liberty that is never *violated* by a
// co-applicable mandate (the holder simply declines to exercise it). This is the
// permission-collision reversal.
type Disposition string

const (
	DispRequired  Disposition = "required"
	DispForbidden Disposition = "forbidden"
	DispPermitted Disposition = "permitted"
)

// kindOf maps a disposition to its dsl modal kind. An unknown disposition maps to
// the empty kind, which materializes to a constraint the detector ignores (so a
// malformed claim can never prove — fail-closed).
func kindOf(d Disposition) dsl.Kind {
	switch d {
	case DispRequired:
		return dsl.KindObligation
	case DispForbidden:
		return dsl.KindProhibition
	case DispPermitted:
		return dsl.KindPermission
	default:
		return ""
	}
}

// ClaimSide is one requirement's contribution to a proposed conflict: the paragraph
// it came from (provenance, and the defect-identity hashes), its disposition of the
// action, the action AS THAT SIDE STATES IT (the verb may be the antonym of the
// other side's — the detector's ResolveAntonym folds them), and the single condition
// under which that side applies (nil = unconditional). When is a SINGLE condition by
// design: a side whose applicability genuinely needs ≥2 conjoined conditions is the
// ~2/17 conjunctive-When case the prevalence probe found and is out of
// reach (it cannot be materialized and so cannot prove — fail-closed, an honest miss).
type ClaimSide struct {
	ParagraphHash string
	Disposition   Disposition
	Action        string
	When          *dsl.Condition
}

// ConflictClaim is a model-proposed contradiction between two requirements over one
// actor: side A and side B dispose of the (possibly antonym-paired) action in
// opposite ways under a jointly-reachable scenario. It is a PROPOSAL — nothing about
// it is trusted until ProveClash runs the production detector over its materialization.
type ConflictClaim struct {
	Actor string
	A, B  ClaimSide
}

// Materialize renders a claim as a two-paragraph dsl.Document — one constraint per
// side, both over the same actor, each carrying its stated action + disposition +
// condition. The paragraph hashes are the sides' provenance hashes so a proven
// defect's ParagraphHashes match the real source paragraphs (defect identity is
// preserved for dedup against the interpret prober and for the repair loop). It performs NO analysis;
// ProveClash runs the detector over the result.
func Materialize(claim ConflictClaim) dsl.Document {
	mk := func(id string, s ClaimSide) dsl.Paragraph {
		return dsl.Paragraph{
			Hash:      s.ParagraphHash,
			StartLine: 0,
			EndLine:   0,
			Constraints: []dsl.Constraint{{
				ID:     id,
				Kind:   kindOf(s.Disposition),
				Actor:  claim.Actor,
				Action: s.Action,
				When:   s.When,
			}},
		}
	}
	return dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		SourceFile:    "interrogate.synthetic",
		Paragraphs:    []dsl.Paragraph{mk("A", claim.A), mk("B", claim.B)},
	}
}

// ProveClash is the core: it materializes the claim and runs the PRODUCTION
// detection chain (lower → solve → classify) over it. A clash is PROVEN iff the solve
// is fully decided (AllDecided — a z3-absent/Unknown solve can never prove, mirroring
// the repair/loop gates) AND classify emits a contradiction defect linking side A's
// and side B's paragraphs. The returned defect carries the real paragraph hashes
// (identity preserved). z3 is the solver path ("" = the default `z3` lookup).
//
// Soundness: because this IS the production detector, a proven clash is exactly what
// `nomos check` would report had the lift produced this structure — the model only
// supplied candidate structure; z3 decided. A consistent pair (e.g. required-vs-
// permitted on the same act, or an unreachable scenario) yields no defect → not proven.
func ProveClash(ctx context.Context, claim ConflictClaim, z3 string) (bool, *defect.Defect, error) {
	doc := Materialize(claim)
	script := lower.Lower(doc.Paragraphs)
	result, err := solve.Check(ctx, script, solve.Options{Binary: z3})
	if err != nil {
		return false, nil, err
	}
	if !result.AllDecided {
		return false, nil, nil
	}
	defects := defect.Classify(doc, result, script)
	for i := range defects {
		d := defects[i]
		if d.Kind == defect.KindContradiction && linksBothSides(d, claim) {
			return true, &d, nil
		}
	}
	return false, nil, nil
}

// linksBothSides reports whether a defect's paragraph set covers BOTH sides' source
// paragraphs — so a proven clash is the A↔B contradiction the claim proposed, never an
// incidental same-paragraph artifact. (The two sides always have distinct hashes in a
// real cross-paragraph claim; an equal-hash claim is rejected upstream.)
func linksBothSides(d defect.Defect, claim ConflictClaim) bool {
	var a, b bool
	for _, h := range d.ParagraphHashes {
		if h == claim.A.ParagraphHash {
			a = true
		}
		if h == claim.B.ParagraphHash {
			b = true
		}
	}
	return a && b
}
