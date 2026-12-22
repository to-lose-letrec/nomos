// Package interpret is the read-only interpretation-question prober. It is the v4 inversion: a
// lift-failure class the 0-false-positive rule FORBIDS the model from resolving
// becomes a QUESTION the system asks the author, rather than a defect it asserts.
//
// The only question class so far is the only-if sub-question. For each PLAIN
// conditional obligation/prohibition (OnlyIf==false && When!=nil) on a CHECKED
// paragraph, the prober hypothetically reads the "if" as "only if" — it sets
// OnlyIf=true on THAT ONE constraint in a deep COPY of the document, re-lowers,
// re-solves, and re-classifies. If a NEW contradiction (one absent from an
// AllDecided baseline, by defect identity) appears, that only-if reading is
// SOLVER-PROVEN to create a conflict the plain reading does not. The prober
// cannot ASSERT that reading (the plain "if" is the precise lift), so it emits a
// Question the author adjudicates.
//
// THE 0-FP INVARIANT IS UNTOUCHED. Probe NEVER adds to the production defect set;
// questions are a SEPARATE channel. Result.Defects and the paragraphs[] verdicts
// are byte-identical with or without the prober. A question fires ONLY when the
// hypothetical contradiction is solver-proven on an AllDecided solve — never a
// heuristic — so every question names a real, verified would-be conflict.
//
// The spine reuses internal/repair's read-only discipline almost verbatim: the
// transform/cloneConstraints deep-copy, the solveDecided AllDecided gate, and the
// (Kind, sorted ParagraphHash set) defect identity. The binding soundness/precision
// rules are pinned inline below.
package interpret

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// Class names the interpretation-question class. There is currently exactly one.
const (
	// ClassOnlyIf is the only-if question (design class 4a): "does this plain
	// 'if' mean 'only if'?" — the contrapositive-collision sub-question.
	ClassOnlyIf = "only_if"

	// RewriteSetOnlyIf is the drafted edit a Question carries: set OnlyIf=true on
	// the named constraint. It is exactly ApplyRewrite's transform.
	RewriteSetOnlyIf = "set_only_if"
)

// Rewrite is the drafted DSL edit an author accepts or rejects to resolve a
// Question. Currently it is always Kind == RewriteSetOnlyIf on ConstraintID:
// set OnlyIf=true on that one constraint. ApplyRewrite materialises it.
type Rewrite struct {
	Kind         string `json:"kind"`
	ConstraintID string `json:"constraint_id"`
}

// Question is one interpretation question the system asks the author. It is a
// transport-free core type (the rendered JSONQuestion in internal/report adds
// SourceSpans for the paragraph and each would-yield partner). Class is the
// question class (currently ClassOnlyIf). ParagraphHash + ConstraintID locate
// the constraint whose "if" is in question. Text is the human-readable question
// naming the would-be conflict. Rewrite is the drafted edit. WouldYieldHashes is
// the set of paragraphs the hypothetical contradiction would cite, derived
// MECHANICALLY from the new defect's own ParagraphHashes minus the flipped
// constraint's paragraph — asserted from the solver, never a guessed partner.
type Question struct {
	Class            string   `json:"class"`
	ParagraphHash    string   `json:"paragraph_hash"`
	ConstraintID     string   `json:"constraint_id"`
	Text             string   `json:"text"`
	Rewrite          Rewrite  `json:"rewrite"`
	WouldYieldHashes []string `json:"would_yield_hashes"`

	// candidates is the set of constraint IDs that flip to THIS new-defect identity.
	// It is unexported (not serialized): it backs the question
	// text's "set only_if on C1 or C2" rendering for a deduped question, while the
	// canonical primary stays on Rewrite. One entry in the common (non-deduped) case.
	candidates []string
}

// Probe returns the interpretation questions for doc, computing its own AllDecided
// baseline. It is pure and deterministic given (doc, z3). z3 is the solver binary
// path (empty = the default `z3` lookup, like solve.Options.Binary).
//
// It is READ-ONLY: it never mutates doc and never produces a defect. These
// are the load-bearing gates:
//
//   - [LOAD-BEARING] Two-sided AllDecided gate. The baseline is recomputed on
//     an AllDecided solve (NOT the production Result.Defects, which ignores
//     AllDecided), exactly as repair.Enumerate refuses on a non-decided base. Each
//     per-flip candidate is gated on its OWN AllDecided solve; a non-decided
//     post-flip solve yields no question for that constraint. z3 absent / a
//     non-decided baseline → no questions at all.
//   - [verdict-gate] Only constraints whose owning paragraph is `checked` are
//     flipped: a paragraph in the baseline defective set (asking about already-
//     contradictory prose is noise) or that lifted no constraints / is a shell
//     (unverifiable — asking whether a non-lift's "if" means "only if" is nonsense)
//     is skipped.
//   - [NEW = identity set-difference] A question fires only for a post-flip
//     defect identity ABSENT from the baseline. A conflict already provable under
//     the plain reading yields no question. Dedup is by new-defect identity: two
//     constraints flipping to the SAME identity emit ONE question listing both
//     candidate rewrites in the text.
//   - [read-only] Each flip is from the PRISTINE base doc (no accumulator);
//     only out[i].OnlyIf is written, never the shared When/Timing/Bound/Mandate/
//     Excludes sub-objects.
//   - [single-flip] Only one constraint is flipped per candidate. Paragraphs
//     contradictory ONLY under SIMULTANEOUS only-if readings are a NAMED
//     deferral, not caught here.
func Probe(ctx context.Context, doc dsl.Document, z3 string) []Question {
	// The decided baseline. Lower+solve+classify the ORIGINAL doc once on an
	// AllDecided solve. A non-decided baseline (or z3 absent) means there is no
	// decided before-state to diff a hypothetical against — refuse the whole probe,
	// exactly as repair.Enumerate refuses its menu.
	baseResult, ok := solveDecided(ctx, doc, z3)
	if !ok {
		return nil
	}
	baseScript := lower.Lower(doc.Paragraphs)
	baseDefects := defect.Classify(doc, baseResult, baseScript)

	// The identity set of the baseline. A post-flip defect already in this set is
	// not NEW — it is provable under the plain reading, so it is never a
	// question.
	baseIdentities := map[string]bool{}
	for _, d := range baseDefects {
		baseIdentities[identityOf(d)] = true
	}

	// The verdict gate. A constraint may be flipped only if its owning
	// paragraph is `checked`: NOT in the baseline defective set, and NOT an
	// unverifiable shell (no lifted constraints). defectiveHashes mirrors the
	// report layer's defective set; the shell test is len(Constraints)==0.
	defectiveHashes := map[string]bool{}
	for _, d := range baseDefects {
		for _, h := range d.ParagraphHashes {
			defectiveHashes[h] = true
		}
	}

	// Accumulate questions keyed by NEW-defect identity so two constraints that
	// flip to the SAME conflict emit ONE question (dedup). questionOrder
	// preserves first-seen order for determinism.
	byIdentity := map[string]*Question{}
	var questionOrder []string

	for _, p := range doc.Paragraphs {
		// verdict gate: skip defective paragraphs and unverifiable shells.
		if defectiveHashes[p.Hash] {
			continue
		}
		if len(p.Constraints) == 0 {
			continue
		}
		for _, c := range p.Constraints {
			if !flippable(c) {
				continue
			}

			// One flip from the PRISTINE base doc. setOnlyIf deep-copies and
			// writes ONLY out[i].OnlyIf=true on the matching constraint.
			candidate := setOnlyIf(doc, c.ID)

			// Gate the candidate on its OWN AllDecided solve. A non-decided
			// post-flip → no question for this constraint (silent, like repair drops
			// an unverifiable repair).
			candResult, ok := solveDecided(ctx, candidate, z3)
			if !ok {
				continue
			}
			candScript := lower.Lower(candidate.Paragraphs)
			candDefects := defect.Classify(candidate, candResult, candScript)

			for _, nd := range candDefects {
				// Only a CONTRADICTION the only-if reading would create is a
				// question; a flipped only-if cannot manufacture a gap, and a
				// gap is not the conflict the author is being asked about.
				if nd.Kind != defect.KindContradiction {
					continue
				}
				id := identityOf(nd)
				// NEW = not in the baseline identity set.
				if baseIdentities[id] {
					continue
				}
				// The would-yield partners come MECHANICALLY from the new
				// defect's OWN ParagraphHashes, minus the flipped constraint's
				// paragraph — asserted from the solver, never a guessed partner.
				partners := partnersOf(nd.ParagraphHashes, p.Hash)

				rewrite := Rewrite{Kind: RewriteSetOnlyIf, ConstraintID: c.ID}
				if existing, seen := byIdentity[id]; seen {
					// [dedup] A second constraint flips to the SAME conflict:
					// fold its candidate rewrite into the one question, do not emit a
					// second. The question text lists every candidate rewrite.
					existing.Rewrite = chooseCanonicalRewrite(existing.Rewrite, rewrite)
					existing.candidates = appendCandidate(existing.candidates, c.ID)
					existing.Text = renderText(existing)
					continue
				}
				q := &Question{
					Class:            ClassOnlyIf,
					ParagraphHash:    p.Hash,
					ConstraintID:     c.ID,
					Rewrite:          rewrite,
					WouldYieldHashes: partners,
					candidates:       []string{c.ID},
				}
				q.Text = renderText(q)
				byIdentity[id] = q
				questionOrder = append(questionOrder, id)
			}
		}
	}

	if len(questionOrder) == 0 {
		return nil
	}
	out := make([]Question, 0, len(questionOrder))
	for _, id := range questionOrder {
		out = append(out, *byIdentity[id])
	}
	return out
}

// ApplyRewrite materialises a Rewrite against doc and returns the rewritten
// document. Currently the only Kind is RewriteSetOnlyIf: a deep COPY of doc with
// OnlyIf=true set on the named constraint. It is pure (doc is not mutated) and
// reuses the same read-only transform discipline as the prober. The caller
// re-checks the result through the PRODUCTION pipeline (propose-then-validate):
// the accepted rewrite's contradiction is then a REAL detector finding, not a
// laundered question. An unknown Kind, or a constraint ID that does not resolve,
// returns an unchanged deep copy.
func ApplyRewrite(doc dsl.Document, r Rewrite) dsl.Document {
	if r.Kind != RewriteSetOnlyIf {
		return cloneDocument(doc)
	}
	return setOnlyIf(doc, r.ConstraintID)
}

// flippable reports whether c is a PLAIN conditional obligation/prohibition — the
// prober's selection predicate: OnlyIf==false, When!=nil, and Kind ∈
// {obligation, prohibition}. This is EXACTLY NormalizeOnlyIf's keep-condition, so a
// flip can never be silently stripped at the dsl boundary. Permissions are excluded
// by design (only_if is not valid there); timing/mutex/domain carry no When-as-
// antecedent semantics the contrapositive reads.
func flippable(c dsl.Constraint) bool {
	if c.OnlyIf || c.When == nil {
		return false
	}
	return c.Kind == dsl.KindObligation || c.Kind == dsl.KindProhibition
}

// partnersOf returns the new defect's source paragraph hashes MINUS the flipped
// constraint's own paragraph, sorted for determinism. These are the paragraphs the
// hypothetical contradiction would cite (the would-yield partners). A self-only
// defect (the flipped paragraph alone) yields an empty partner set — the question
// still fires, naming no partner, because the only-if reading is self-contradictory.
func partnersOf(hashes []string, own string) []string {
	out := make([]string, 0, len(hashes))
	for _, h := range hashes {
		if h == own {
			continue
		}
		out = append(out, h)
	}
	sort.Strings(out)
	return out
}

// setOnlyIf returns a DEEP COPY of doc with OnlyIf=true on the constraint of the
// given ID. It reuses repair's transform/cloneConstraints discipline: every
// paragraph is copied and each Constraints slice reallocated, and ONLY out[i].OnlyIf
// is written — the shared When/Timing/Bound/Mandate/Excludes sub-objects are NEVER
// mutated (the contrapositive lowering reads c.When by value). Pure: doc is not
// mutated. A constraintID that does not resolve yields an unchanged deep copy.
func setOnlyIf(doc dsl.Document, constraintID string) dsl.Document {
	return transform(doc, constraintID, func(cs []dsl.Constraint, i int) []dsl.Constraint {
		out := cloneConstraints(cs)
		out[i].OnlyIf = true
		return out
	})
}

// cloneDocument returns a deep copy of doc with every paragraph's Constraints slice
// reallocated, mutating nothing. Used by ApplyRewrite on the no-op path so the
// returned document never aliases the caller's input.
func cloneDocument(doc dsl.Document) dsl.Document {
	out := doc
	out.Paragraphs = make([]dsl.Paragraph, len(doc.Paragraphs))
	for pi, p := range doc.Paragraphs {
		np := p
		np.Constraints = cloneConstraints(p.Constraints)
		out.Paragraphs[pi] = np
	}
	return out
}

// transform deep-copies doc and rewrites the Constraints slice of the paragraph
// owning constraintID via edit(constraints, index). Every paragraph is copied
// (Constraints slices reallocated) so the original doc and its constraint slices
// are never aliased or mutated. A constraintID that does not resolve yields an
// unchanged deep copy. This mirrors repair.transform verbatim (the same read-only
// contract); it is duplicated rather than imported so interpret does not depend on
// the repair package.
func transform(doc dsl.Document, constraintID string, edit func([]dsl.Constraint, int) []dsl.Constraint) dsl.Document {
	out := doc
	out.Paragraphs = make([]dsl.Paragraph, len(doc.Paragraphs))
	for pi, p := range doc.Paragraphs {
		np := p
		idx := -1
		for ci, c := range p.Constraints {
			if c.ID == constraintID {
				idx = ci
				break
			}
		}
		if idx >= 0 {
			np.Constraints = edit(p.Constraints, idx)
		} else {
			np.Constraints = cloneConstraints(p.Constraints)
		}
		out.Paragraphs[pi] = np
	}
	return out
}

// cloneConstraints returns a fresh slice with a shallow copy of each constraint.
// The pointer fields (When, Timing, Bound, Mandate) and Excludes slice are shared:
// setOnlyIf writes only the OnlyIf bool, never those sub-objects, so sharing is safe
// and keeps the copy cheap — the same invariant repair.cloneConstraints relies on.
func cloneConstraints(cs []dsl.Constraint) []dsl.Constraint {
	out := make([]dsl.Constraint, len(cs))
	copy(out, cs)
	return out
}

// solveDecided lowers paragraphs, runs z3, and reports the result together with
// whether the solve left NOTHING undecided. ok is true ONLY when solve.Check returns
// no error AND result.AllDecided — z3 absent / crashed / under-decided all yield
// ok == false, which the prober treats as "cannot verify" (no question). This is
// repair.solveDecided's contract, threaded with the caller's context.
func solveDecided(ctx context.Context, doc dsl.Document, z3 string) (solve.Result, bool) {
	script := lower.Lower(doc.Paragraphs)
	result, err := solve.Check(ctx, script, solve.Options{Binary: z3})
	if err != nil || !result.AllDecided {
		return solve.Result{}, false
	}
	return result, true
}

// identityOf renders a defect's identity as (Kind, sorted ParagraphHash set) — the
// SAME key repair.identityOf / the scorer use to match a defect across re-solves.
// Two defects with the same kind over the same set of source paragraphs are "the
// same finding" for the prober's NEW-vs-baseline diff and its dedup.
func identityOf(d defect.Defect) string {
	hashes := append([]string(nil), d.ParagraphHashes...)
	sort.Strings(hashes)
	return string(d.Kind) + "\x00" + strings.Join(hashes, "\x00")
}

// chooseCanonicalRewrite picks a deterministic primary rewrite when two constraints
// flip to the same conflict, so the Question.Rewrite field is stable regardless of
// document-iteration nuance: the lexicographically smaller ConstraintID wins.
func chooseCanonicalRewrite(a, b Rewrite) Rewrite {
	if b.ConstraintID < a.ConstraintID {
		return b
	}
	return a
}

// appendCandidate adds id to the candidate list if absent, preserving order. The
// candidate list backs the question text's "set only_if on C1 or C2" rendering for a
// deduped question.
func appendCandidate(cands []string, id string) []string {
	for _, c := range cands {
		if c == id {
			return cands
		}
	}
	return append(cands, id)
}

// renderText composes the human-readable question. It names the constraint(s) whose
// "if" is in question, the would-yield partner paragraphs (by hash prefix, since the
// core type is transport-free and has no line spans — the rendered JSONQuestion adds
// SourceSpans), and the would-be conflict. For a deduped question it lists every
// candidate rewrite.
func renderText(q *Question) string {
	var b strings.Builder
	b.WriteString("Paragraph ")
	b.WriteString(shortHash(q.ParagraphHash))
	b.WriteString(" reads its condition as a plain \"if\". Does it mean \"only if\" ")
	b.WriteString("(the actor must NOT perform the action otherwise)? ")
	if len(q.WouldYieldHashes) > 0 {
		b.WriteString("If so, it contradicts ")
		parts := make([]string, 0, len(q.WouldYieldHashes))
		for _, h := range q.WouldYieldHashes {
			parts = append(parts, "paragraph "+shortHash(h))
		}
		b.WriteString(joinAnd(parts))
		b.WriteString(". ")
	} else {
		b.WriteString("If so, the reading is self-contradictory. ")
	}
	if len(q.candidates) > 1 {
		ids := make([]string, 0, len(q.candidates))
		for _, c := range q.candidates {
			ids = append(ids, fmt.Sprintf("%q", c))
		}
		b.WriteString("Drafted rewrite: set only_if on one of ")
		b.WriteString(joinAnd(ids))
		b.WriteString(".")
	} else {
		fmt.Fprintf(&b, "Drafted rewrite: set only_if on %q.", q.Rewrite.ConstraintID)
	}
	return b.String()
}

// shortHash renders a stable, short prefix of a content hash for human text. The
// full hash is carried on ParagraphHash/WouldYieldHashes; this is display-only.
func shortHash(h string) string {
	if len(h) > 8 {
		return h[:8]
	}
	return h
}

// joinAnd renders a list as "a", "a and b", or "a, b, and c".
func joinAnd(parts []string) string {
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	case 2:
		return parts[0] + " and " + parts[1]
	default:
		return strings.Join(parts[:len(parts)-1], ", ") + ", and " + parts[len(parts)-1]
	}
}
