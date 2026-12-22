package report

import (
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// Verdict values for a JSONParagraph. They are the tool's per-paragraph
// honesty contract: the tool proves what it CHECKED, names what is DEFECTIVE,
// and admits what it could not verify. Precedence on collision is
// defective > unverifiable > checked (pinned in buildJSONParagraphs).
const (
	VerdictChecked      = "checked"
	VerdictDefective    = "defective"
	VerdictUnverifiable = "unverifiable"
)

// JSONParagraph is the per-paragraph verdict entry in the schema-v1 envelope:
// one entry per paragraph OCCURRENCE (NOT deduped — unlike a defect's
// source_spans, which RenderJSONDefect dedups by hash). Two identical
// paragraphs (same content hash) yield two entries with their own line
// numbers and a shared verdict, because they ARE the same lifted unit.
//
// A consumer computing "% checkable" (a distinct-unit metric) must dedup by
// ParagraphHash itself; the roster lists occurrences, the verdict is per hash.
//
// Reason/Detail are populated only on unverifiable (the drop's taxonomy value
// and human detail). Advisory carries a note (e.g. "lift_incomplete", or a
// needs_classification that landed on a lifted paragraph) WITHOUT changing the
// verdict.
type JSONParagraph struct {
	ParagraphHash string `json:"paragraph_hash"`
	SourceFile    string `json:"source_file,omitempty"`
	StartLine     int    `json:"start_line"`
	EndLine       int    `json:"end_line"`
	Verdict       string `json:"verdict"`
	Reason        string `json:"reason,omitempty"`
	Detail        string `json:"detail,omitempty"`
	Advisory      string `json:"advisory,omitempty"`
}

// buildJSONParagraphs assembles the three-verdict roster from data already in
// hand at envelope time — the SINGLE assembly path, shared by every transport
// because they all call report.JSON. It is pure: the same (doc, defects, diagnostics) always yields the
// same slice, so CLI == HTTP == MCP by construction.
//
// Inputs:
//   - doc.Paragraphs is the roster (one entry per occurrence, in document
//     order — we range it directly, NEVER a map, so output order is the doc's
//     stable order). A dropped paragraph survives here as a provenance-only
//     shell with len(Constraints)==0 (lift.paragraphShellFor).
//   - defects supplies the defective set: the union of every defect's
//     ParagraphHashes. The !anyResolved synthetic-fallback defect has an empty
//     ParagraphHashes slice → it contributes nothing (harmless).
//   - diagnostics is the per-paragraph drop family (the SAME slice report.JSON
//     emits as diagnostics[]): non-advisory entries are genuine drops, advisory
//     entries (lift_incomplete) are notes.
//
// Verdict per roster paragraph (precedence defective > unverifiable > checked):
//   - defective  if its hash is in the defective set.
//   - else unverifiable if its hash has a NON-ADVISORY diagnostic AND the
//     paragraph lifted NO constraints (len(Constraints)==0). This is the
//     LOAD-BEARING constraint-count gate: needs_classification is a
//     non-advisory canon diagnostic that can sit on a FULLY lifted paragraph;
//     gating on the empty-constraint shell keeps such a paragraph checked (or
//     defective) instead of mislabelling it unverifiable. The genuine drops
//     (confidence_gate_*, llm_error, llm_response_unparseable) always reduce to
//     a constraint-free shell, so they pass the gate correctly.
//   - else checked.
//
// Advisory note (does NOT change the verdict): the paragraph's hash carries an
// ADVISORY diagnostic (lift_incomplete), OR a NON-advisory diagnostic that did
// not make it unverifiable (e.g. needs_classification on a lifted paragraph).
func buildJSONParagraphs(doc dsl.Document, defects []defect.Defect, diagnostics []JSONDiagnostic) []JSONParagraph {
	// Nil-guard: an empty doc must marshal `paragraphs: []`, not null,
	// mirroring report.JSON's diagnostics nil→[] coercion.
	out := make([]JSONParagraph, 0, len(doc.Paragraphs))

	// Defective set: union of every defect's participating paragraph hashes.
	defectiveHashes := make(map[string]bool)
	for _, d := range defects {
		for _, h := range d.ParagraphHashes {
			defectiveHashes[h] = true
		}
	}

	// Drop indices, keyed by hash. nonAdvisory holds the FIRST non-advisory
	// diagnostic per hash (its reason/detail become the unverifiable cause).
	// advisoryReason holds a note from an advisory diagnostic (lift_incomplete).
	nonAdvisory := make(map[string]JSONDiagnostic)
	advisoryReason := make(map[string]string)
	for _, dg := range diagnostics {
		if dg.ParagraphHash == "" {
			continue
		}
		if dg.Advisory {
			if _, ok := advisoryReason[dg.ParagraphHash]; !ok {
				advisoryReason[dg.ParagraphHash] = dg.Reason
			}
			continue
		}
		if _, ok := nonAdvisory[dg.ParagraphHash]; !ok {
			nonAdvisory[dg.ParagraphHash] = dg
		}
	}

	for _, p := range doc.Paragraphs {
		file := p.SourceFile
		if file == "" {
			file = doc.SourceFile
		}
		entry := JSONParagraph{
			ParagraphHash: p.Hash,
			SourceFile:    file,
			StartLine:     p.StartLine,
			EndLine:       p.EndLine,
		}

		drop, hasNonAdvisory := nonAdvisory[p.Hash]

		switch {
		case defectiveHashes[p.Hash]:
			entry.Verdict = VerdictDefective
		case hasNonAdvisory && len(p.Constraints) == 0:
			// The LOAD-BEARING gate: a genuine drop AND no surviving
			// constraints. needs_classification on a lifted paragraph has
			// constraints, so it falls through to checked/defective with an
			// advisory note below.
			entry.Verdict = VerdictUnverifiable
			entry.Reason = drop.Reason
			entry.Detail = drop.Detail
		default:
			entry.Verdict = VerdictChecked
		}

		// Advisory note — attach regardless of verdict EXCEPT when the verdict
		// IS unverifiable (the reason already carries that cause; an advisory
		// note there would be redundant). Prefer the explicit advisory
		// (lift_incomplete) note; otherwise surface a non-advisory diagnostic
		// that did not drive the verdict (e.g. needs_classification on a
		// checked/defective paragraph) so the consumer still learns the lift
		// was imperfect.
		if entry.Verdict != VerdictUnverifiable {
			if note, ok := advisoryReason[p.Hash]; ok {
				entry.Advisory = note
			} else if hasNonAdvisory {
				entry.Advisory = drop.Reason
			}
		}

		out = append(out, entry)
	}
	return out
}

// paragraphVerdictCounts tallies the roster by verdict, in BOTH occurrence and
// distinct-hash space. The occurrence tallies (Checked/Defective/Unverifiable)
// back the text report's summary line; the distinct-hash tallies back the
// triage report's checkable% headline (the LOAD-BEARING distinct-hash metric).
//
// A paragraph's verdict is a pure function of its content hash (every
// occurrence of the same hash shares one verdict, pinned in
// buildJSONParagraphs), so each DISTINCT hash sits in EXACTLY ONE distinct
// bucket. The partition invariant therefore holds:
//
//	DistinctChecked + DistinctDefective + DistinctUnverifiable == total distinct hashes
//
// The triage checkable% is (DistinctChecked + DistinctDefective) / total
// distinct = 1 − DistinctUnverifiable/total distinct: a defective paragraph WAS
// analyzed (it counts as checkable); only unverifiable is unseen.
type paragraphVerdictCounts struct {
	Checked              int
	Defective            int
	Unverifiable         int // occurrences
	DistinctChecked      int // distinct checked hashes
	DistinctDefective    int // distinct defective hashes
	DistinctUnverifiable int // distinct unverifiable hashes (the honesty K)
}

// TotalDistinct is the count of DISTINCT paragraph hashes across the roster —
// the denominator of the triage checkable% metric. Because each hash sits in
// exactly one distinct bucket, it equals the sum of the three distinct tallies.
func (c paragraphVerdictCounts) TotalDistinct() int {
	return c.DistinctChecked + c.DistinctDefective + c.DistinctUnverifiable
}

func countParagraphVerdicts(paras []JSONParagraph) paragraphVerdictCounts {
	var c paragraphVerdictCounts
	// One set PER verdict bucket. A hash's verdict is constant across its
	// occurrences (a pure function of the hash), so a hash can only ever be
	// added to one of the three sets — keeping the buckets a true partition of
	// the distinct hashes.
	checkedHashes := make(map[string]bool)
	defectiveHashes := make(map[string]bool)
	unverifiableHashes := make(map[string]bool)
	for _, p := range paras {
		switch p.Verdict {
		case VerdictDefective:
			c.Defective++
			defectiveHashes[p.ParagraphHash] = true
		case VerdictUnverifiable:
			c.Unverifiable++
			unverifiableHashes[p.ParagraphHash] = true
		default:
			c.Checked++
			checkedHashes[p.ParagraphHash] = true
		}
	}
	c.DistinctChecked = len(checkedHashes)
	c.DistinctDefective = len(defectiveHashes)
	c.DistinctUnverifiable = len(unverifiableHashes)
	return c
}

// VerdictCounts is the exported verdict-count primitive: the
// distinct-hash buckets the triage report's checkable% headline is built from.
// It is the ONE place the verdict tallies are derived, shared by the text
// summary, the triage text renderer, and the cmd-layer triage JSON assembly —
// so no surface re-derives the partition. The buildJSONParagraphs roster passed
// in MUST be the same one the envelope carries (built from the same doc,
// defects, diagnostics), so every surface agrees on the verdicts by
// construction.
type VerdictCounts struct {
	// Occurrence tallies (one per paragraph occurrence in the roster).
	Checked      int
	Defective    int
	Unverifiable int
	// Distinct-hash tallies (the partition; each hash in exactly one bucket).
	DistinctChecked      int
	DistinctDefective    int
	DistinctUnverifiable int
	// TotalDistinct == DistinctChecked + DistinctDefective + DistinctUnverifiable,
	// the denominator of checkable%.
	TotalDistinct int
}

// CountVerdicts assembles the three-verdict roster from (doc, defects,
// diagnostics) via the SAME buildJSONParagraphs the JSON envelope uses, tallies
// it, and returns the exported VerdictCounts. It is the exported entry point a
// caller (the CLI's triage JSON assembly) uses to compute the checkable%
// denominator/numerator WITHOUT re-deriving the verdict logic — keeping the
// text and JSON triage surfaces in lockstep with the envelope's paragraphs[].
func CountVerdicts(doc dsl.Document, defects []defect.Defect, diagnostics []JSONDiagnostic) VerdictCounts {
	c := countParagraphVerdicts(buildJSONParagraphs(doc, defects, diagnostics))
	return VerdictCounts{
		Checked:              c.Checked,
		Defective:            c.Defective,
		Unverifiable:         c.Unverifiable,
		DistinctChecked:      c.DistinctChecked,
		DistinctDefective:    c.DistinctDefective,
		DistinctUnverifiable: c.DistinctUnverifiable,
		TotalDistinct:        c.TotalDistinct(),
	}
}
