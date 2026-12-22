package canon

// actors.go is the actor defaulting slice (1) post-lift normalization step:
// single-document actor-defaulting. The motivating failure (re-run #2)
// is a lift that drops the actor on one half of a genuine contradiction —
// oauth-deny-mutant: actor="" on one half, the real actor on the other.
// lower.ensureBoolAct keys each act on `actor|action`, so a blank-actor half
// and a named-actor half on the SAME action lower to DISTINCT Bools and the
// opposing pair never collides — the contradiction stays latent (SAT, a miss).
//
// NormalizeActors closes that gap under a strict precision gate: it defaults
// blank actors to the document's single named actor ONLY when the document
// names exactly one distinct actor. A 0-actor or multi-actor document is left
// UNCHANGED — we never guess which actor a blank half meant when more than one
// is in play (the cross-actor / multi-actor-with-blank precision controls).
//
// Deliberate divergence from the action folds. Action canonicalization
// (dsl.CanonicalizeAction) and the antonym sign-fold (dsl.ResolveAntonym) fold
// only the LOWERING COLLISION KEY and leave the stored/displayed Constraint
// verbatim, so the unsat-core explanation still cites the model's exact prose.
// NormalizeActors instead MUTATES the Actor that both lower AND the report see:
// in a single-actor document the inferred actor is strictly more correct than a
// blank, so the displayed defect should cite that coherent actor rather than an
// empty one. The choice is safe precisely because the gate guarantees there is
// exactly one actor it could have meant.
//
// This is a PURE, deterministic transform over the DSL alone (no LLM, no I/O):
// its only dependency is internal/dsl. It returns a COPY and never mutates the
// input Document. The RAW lift is therefore left intact: NormalizeActors runs
// AFTER Lift returns, so the cache entry and the lift-fidelity grade both see
// the model's verbatim output, never the normalized form.

import "github.com/to-lose-letrec/nomos/internal/dsl"

// NormalizeActors returns a copy of doc with every blank ("") constraint actor
// defaulted to the document's single distinct named actor, but ONLY when the
// document names exactly one. If the document names zero or two-or-more
// distinct non-blank actors, the document is returned unchanged (a deep copy
// either way, so the input is never mutated). A non-blank actor is NEVER
// overwritten.
//
// Precision gate: defaulting fires only on the single-actor shape. This is the
// safe slice — a multi-actor document gets no defaulting because we cannot know
// which actor a dropped half intended, and guessing would manufacture false
// positives on legitimately cross-actor specs.
func NormalizeActors(doc dsl.Document) dsl.Document {
	named := distinctNamedActors(doc)

	out := cloneDocument(doc)
	// Only the single-actor shape is eligible. Zero or multiple distinct named
	// actors: return the unchanged copy.
	if len(named) != 1 {
		return out
	}

	anchor := named[0]
	for pi := range out.Paragraphs {
		for ci := range out.Paragraphs[pi].Constraints {
			if out.Paragraphs[pi].Constraints[ci].Actor == "" {
				out.Paragraphs[pi].Constraints[ci].Actor = anchor
			}
		}
	}
	return out
}

// distinctNamedActors collects the set of distinct non-blank actor values
// across every constraint in the document, returned as a slice (order is not
// significant; callers only inspect its length and, when length == 1, its sole
// element).
func distinctNamedActors(doc dsl.Document) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range doc.Paragraphs {
		for _, c := range p.Constraints {
			if c.Actor == "" || seen[c.Actor] {
				continue
			}
			seen[c.Actor] = true
			out = append(out, c.Actor)
		}
	}
	return out
}

// cloneDocument deep-copies a Document down to the Constraint level so the
// returned document shares no Paragraph or Constraint slice with the input.
// Pointer-valued constraint fields (When, Timing) are shared: NormalizeActors
// only ever rewrites the value-typed Actor field, so aliasing those pointers
// cannot leak a mutation back to the input. The Excludes slice is copied to
// keep the clone independent for any future field rewrites.
func cloneDocument(doc dsl.Document) dsl.Document {
	out := doc
	if doc.Paragraphs == nil {
		return out
	}
	out.Paragraphs = make([]dsl.Paragraph, len(doc.Paragraphs))
	for pi, p := range doc.Paragraphs {
		cp := p
		if p.Constraints != nil {
			cp.Constraints = make([]dsl.Constraint, len(p.Constraints))
			for ci, c := range p.Constraints {
				cc := c
				if c.Excludes != nil {
					cc.Excludes = append([]string(nil), c.Excludes...)
				}
				cp.Constraints[ci] = cc
			}
		}
		out.Paragraphs[pi] = cp
	}
	return out
}
