package main

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interpret"
	"github.com/to-lose-letrec/nomos/internal/repair"
	"github.com/to-lose-letrec/nomos/internal/report"
)

// emitTriage renders the triage report: it first computes the
// verified repair menu per defect (repair.Enumerate, z3 path "" = the default
// PATH lookup, exactly as the detector and /repairs use), then dispatches to the
// text or JSON renderer. Menu computation is the ONLY work here — the verdicts,
// defect shapes, and questions are already in hand; triage is pure aggregation.
//
// A non-contradiction defect carries an empty menu; a contradiction the solver
// could not decide (z3 absent / under-decided) also carries an empty menu —
// repair.Enumerate returns nil there. z3Present gates the soundness wording and
// the z3-absent banner; allDecided (runCheck's merged check.Result.AllDecided)
// gates them the same way for an under-decided solve, so the rendered triage can
// never say "consistent" while the process exits 3 on the undecided guard.
func emitTriage(w io.Writer, format string, defects []defect.Defect, doc dsl.Document, diagnostics []report.JSONDiagnostic, questions []interpret.Question, z3Present bool, allDecided bool) error {
	menus := make([][]repair.Repair, len(defects))
	for i, d := range defects {
		// Enumerate returns nil for non-contradictions and for an
		// absent/under-decided solver; the empty menu renders as "no verified
		// repairs", the honest signal.
		menus[i] = repair.Enumerate(doc, d, "")
	}

	switch format {
	case "text":
		return report.TriageText(w, defects, doc, diagnostics, triageMenusForText(menus), questions, z3Present, allDecided)
	case "json":
		tr := buildTriageJSON(defects, doc, diagnostics, menus, questions, z3Present, allDecided)
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(tr)
	default:
		return fmt.Errorf("unknown format %q", format)
	}
}

// triageDefect pairs a defect (rendered EXACTLY as the schema-v1 envelope and
// /repairs render it, via report.RenderJSONDefect) with its verified repair
// menu (rendered via the SAME repairEntry shape /repairs emits). No third wire
// shape: the triage JSON REUSES the existing repairEntry +
// RenderJSONDefect rather than defining new per-defect/per-repair shapes.
type triageDefect struct {
	Defect  report.JSONDefect `json:"defect"`
	Repairs []repairEntry     `json:"repairs"`
}

// triageUnverifiable is one DISTINCT unverifiable paragraph with its taxonomy
// reason — the honest "here's what I could not see and why". It is
// the wire form of an unverifiable roster entry, deduped by hash (the headline
// K counts UNITS, so this lists units).
type triageUnverifiable struct {
	ParagraphHash string `json:"paragraph_hash"`
	SourceFile    string `json:"source_file,omitempty"`
	StartLine     int    `json:"start_line"`
	EndLine       int    `json:"end_line"`
	Reason        string `json:"reason"`
	Detail        string `json:"detail,omitempty"`
}

// JSONTriage is the machine surface of the triage report — the
// RENDERING of paragraph verdicts + repair menus + interpret questions, NO new analysis. It is
// DELIBERATELY a separate format from the schema-v1 /check envelope (triage is
// its own shape; envelope parity is untouched).
//
// CheckablePct is a *float64 so an EMPTY doc (TotalParagraphs == 0) marshals it
// as null — never NaN, never a false 100%. It is the DISTINCT-HASH
// ratio: distinct_checkable / total_distinct, NOT an
// occurrence ratio.
//
// Sound is true ONLY on a clean, fully-seen, z3-present, FULLY-DECIDED run:
// distinct_unverifiable == 0 && defect_count == 0 && total_distinct > 0 &&
// z3 present && all solver checks decided. Z3Available carries the no-z3 caveat
// to the machine consumer (the JSON analogue of the text banner): when false,
// contradiction checking was SKIPPED and CheckablePct does not include
// contradiction soundness. An under-decided solve (z3 present but a check timed
// out / truncated) carries its own Banner and forces Sound=false the same way.
//
// HONESTY WARNING (certified-unification): `sound: true` means CONSISTENT AS LIFTED —
// z3 found no contradiction in the constraints AS LIFTED — NOT a soundness guarantee.
// `nomos check --triage` does NOT adversarially probe (the gauntlet), so a
// FALSE-GREEN (a relational contradiction the one-shot lift missed) sets sound=true.
// A machine consumer must NOT treat `sound: true` as proven-sound; the strong claim
// (adversarially probed, none surviving) is only available from `converge --gauntlet`.
//
// The four headline counts do NOT partition the document: the Note
// states checkable + unverifiable + questions ≠ total so a consumer (an agent)
// does not sum them.
type JSONTriage struct {
	// TotalParagraphs is the count of DISTINCT paragraph hashes — the checkable%
	// denominator (NOT the occurrence count).
	TotalParagraphs   int      `json:"total_paragraphs"`
	CheckableCount    int      `json:"checkable_count"`
	CheckablePct      *float64 `json:"checkable_pct"`
	DefectCount       int      `json:"defect_count"`
	UnverifiableCount int      `json:"unverifiable_count"`
	QuestionCount     int      `json:"question_count"`
	// Sound is the gated CONSISTENT-AS-LIFTED flag (see the HONESTY WARNING above —
	// NOT a soundness guarantee; a false-green sets it true); Z3Available is the
	// LOAD-BEARING z3-absent banner in machine form.
	Sound       bool   `json:"sound"`
	Z3Available bool   `json:"z3_available"`
	Banner      string `json:"banner,omitempty"`
	Note        string `json:"note"`

	Defects      []triageDefect        `json:"defects"`
	Unverifiable []triageUnverifiable  `json:"unverifiable"`
	Questions    []report.JSONQuestion `json:"questions"`
}

// triageNote is the non-additivity caveat carried on every triage JSON response:
// the four headline numbers are not a partition.
const triageNote = "these numbers do not partition the document: questions overlap checked, and checkable excludes only unverifiable (checkable_count + unverifiable_count + question_count != total_paragraphs)"

// z3AbsentBanner is the structured z3-absent caveat,
// carried in the JSON Banner field and printed prominently by TriageText.
const z3AbsentBanner = "z3 unavailable: contradiction checking SKIPPED; checkable% does NOT include contradiction soundness"

// undecidedBanner is the z3-present twin of z3AbsentBanner: z3 ran but not every
// solver check decided (timeout / truncation mid-stream), so the result is
// UNDER-DECIDED — never a verified clean. Carried in the JSON Banner field and
// printed prominently by TriageText.
const undecidedBanner = "solver checks undecided: contradiction checking INCOMPLETE; checkable% does NOT include contradiction soundness"

// buildTriageJSON assembles the JSONTriage from data ALREADY IN HAND — the
// already-detected defects, the lifted document, the drop diagnostics, the
// computed repair menus, and the prober's questions. It is PURE AGGREGATION (no
// analysis): the verdict counts come from report.CountVerdicts (the SAME
// buildJSONParagraphs the envelope uses), the defects/repairs from the existing
// RenderJSONDefect + repairEntry shapes, and the questions from
// report.RenderJSONQuestions — so the triage surface can never disagree with
// /check or /repairs.
//
// menus is parallel to defects (menus[i] is defects[i]'s verified menu), already
// computed by the caller via repair.Enumerate. z3Present is the CLI's z3
// availability (the soundness gate / banner trigger); allDecided is the merged
// check.Result.AllDecided (the under-decided gate / banner trigger).
func buildTriageJSON(defects []defect.Defect, doc dsl.Document, diagnostics []report.JSONDiagnostic, menus [][]repair.Repair, questions []interpret.Question, z3Present bool, allDecided bool) JSONTriage {
	counts := report.CountVerdicts(doc, defects, diagnostics)
	checkableCount := counts.DistinctChecked + counts.DistinctDefective

	out := JSONTriage{
		TotalParagraphs:   counts.TotalDistinct,
		CheckableCount:    checkableCount,
		DefectCount:       len(defects),
		UnverifiableCount: counts.DistinctUnverifiable,
		QuestionCount:     len(questions),
		Z3Available:       z3Present,
		Note:              triageNote,
		// Non-nil empty slices so a clean doc marshals []s, not nulls.
		Defects:      []triageDefect{},
		Unverifiable: []triageUnverifiable{},
		Questions:    report.RenderJSONQuestions(questions, doc),
	}

	// checkable% is the DISTINCT-HASH ratio. On an EMPTY doc it
	// stays nil → null in JSON: no NaN, no false 100%.
	if counts.TotalDistinct > 0 {
		pct := 100.0 * float64(checkableCount) / float64(counts.TotalDistinct)
		out.CheckablePct = &pct
	}

	// "sound" is gated on a clean, fully-seen, z3-present, fully-DECIDED run
	// — identical predicate to TriageText's headline switch. An
	// under-decided solve must never set sound=true while the process exits 3.
	out.Sound = counts.DistinctUnverifiable == 0 && len(defects) == 0 &&
		counts.TotalDistinct > 0 && z3Present && allDecided

	// z3-absent banner: the machine consumer learns the soundness
	// was SKIPPED, never a false green. The undecided banner is its z3-present
	// twin (checking ran but was INCOMPLETE); exactly one is carried.
	if !z3Present {
		out.Banner = z3AbsentBanner
	} else if !allDecided {
		out.Banner = undecidedBanner
	}

	// Defects + verified menus. Each defect renders via RenderJSONDefect (shape
	// byte-identical to /check and /repairs); each repair via repairEntry (the
	// SAME shape /repairs emits) — NO third wire shape. Triage shows
	// EVERY detected defect with its menu; the caller has already
	// chosen NOT to confidence-filter, so DefectCount == len(Defects).
	for i, d := range defects {
		entry := triageDefect{
			Defect:  report.RenderJSONDefect(d, doc),
			Repairs: []repairEntry{},
		}
		if i < len(menus) {
			for _, r := range menus[i] {
				entry.Repairs = append(entry.Repairs, newRepairEntry(r, doc))
			}
		}
		out.Defects = append(out.Defects, entry)
	}

	// Unverifiable paragraphs, DISTINCT by hash (the K counts units). Derived
	// from the SAME roster the counts use, so the list length equals
	// UnverifiableCount by construction.
	out.Unverifiable = collectTriageUnverifiable(doc, defects, diagnostics)

	return out
}

// collectTriageUnverifiable returns the DISTINCT unverifiable paragraphs (one
// per hash) with their taxonomy reason, derived from the verdict roster the
// headline counts. report.RenderUnverifiable would be the report-layer twin, but
// the roster builder is unexported there; cmd recomputes the distinct set from
// the exported verdict primitive's inputs so the count matches without coupling.
func collectTriageUnverifiable(doc dsl.Document, defects []defect.Defect, diagnostics []report.JSONDiagnostic) []triageUnverifiable {
	rows := report.RenderUnverifiable(doc, defects, diagnostics)
	out := make([]triageUnverifiable, 0, len(rows))
	for _, r := range rows {
		out = append(out, triageUnverifiable{
			ParagraphHash: r.ParagraphHash,
			SourceFile:    r.SourceFile,
			StartLine:     r.StartLine,
			EndLine:       r.EndLine,
			Reason:        r.Reason,
			Detail:        r.Detail,
		})
	}
	return out
}

// triageMenusForText maps the parallel repair menus down to the report-local
// TriageMenu display shape so report.TriageText need not import repair.
// The mapping is order-preserving and parallel to defects.
func triageMenusForText(menus [][]repair.Repair) []report.TriageMenu {
	out := make([]report.TriageMenu, len(menus))
	for i, m := range menus {
		items := make(report.TriageMenu, 0, len(m))
		for _, r := range m {
			items = append(items, report.TriageMenuItem{
				Kind:        string(r.Kind),
				Description: r.Description,
			})
		}
		out[i] = items
	}
	return out
}
