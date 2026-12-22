package report

import (
	"fmt"
	"io"
	"sort"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interpret"
)

// TriageMenuItem is ONE rendered repair line in the triage TEXT report. It is a
// report-LOCAL shape: the text renderer must not import the
// repair package, so the CLI maps each repair.Repair down to these display
// fields before handing the menu in. The JSON triage surface is assembled in
// cmd/nomos from repairEntry directly (no third wire shape in report).
type TriageMenuItem struct {
	Kind        string
	Description string
}

// TriageMenu is the verified repair menu for ONE defect, parallel to the defect
// list TriageText receives. An empty menu (nil/len 0) renders "no verified
// repairs" — the honest z3-absent / under-decided signal, mirroring
// repair.Enumerate returning nil.
type TriageMenu []TriageMenuItem

// TriageText writes the human-readable triage report:
// the document-level rollup of paragraph verdicts + repair menus + interpret questions. It
// is PURE RENDERING — it asserts nothing new; every number is derived from the
// already-verified inputs via the SAME CountVerdicts/buildJSONParagraphs the
// envelope uses, so the triage headline can never disagree with paragraphs[].
//
// menus is parallel to defects (menus[i] is defects[i]'s verified repair menu);
// the CLI computes them via repair.Enumerate and maps them to the report-local
// TriageMenu so this package need not import repair.
//
// z3Present is the LOAD-BEARING soundness gate: when false,
// contradiction checking was SKIPPED (z3 absent / the solve returned Unknown),
// so the report carries a PROMINENT banner and the "sound/certified" wording is
// SUPPRESSED — a z3-absent run must never read as a false green. allDecided is
// the same gate for an UNDER-DECIDED solve (z3 present but a check timed out /
// the stream truncated): the certified wording is suppressed the same way, with
// its own leading banner — the exit-3 undecided guard's triage twin.
//
// The headline is NOT a partition: questions OVERLAP checked, and
// checkable excludes only unverifiable. The non-additivity is stated in the
// output so a downstream consumer does not sum the four numbers.
func TriageText(w io.Writer, defects []defect.Defect, doc dsl.Document, diagnostics []JSONDiagnostic, menus []TriageMenu, questions []interpret.Question, z3Present bool, allDecided bool) error {
	counts := CountVerdicts(doc, defects, diagnostics)

	// The z3-absent banner LEADS the report: the reader sees the
	// soundness caveat before any number, so "0 defects" is never mistaken for
	// "verified clean".
	if !z3Present {
		if _, err := io.WriteString(w,
			"BANNER: z3 unavailable: contradiction checking SKIPPED; checkable% does NOT include contradiction soundness\n\n"); err != nil {
			return err
		}
	}

	// The undecided banner is the z3-present twin: z3 ran but not every solver
	// check decided, so "0 defects" is an under-decided result, never a
	// verified clean. Gated on z3Present so exactly one banner leads.
	if z3Present && !allDecided {
		if _, err := io.WriteString(w,
			"BANNER: solver checks undecided: contradiction checking INCOMPLETE; checkable% does NOT include contradiction soundness\n\n"); err != nil {
			return err
		}
	}

	if err := writeTriageHeadline(w, counts, len(defects), len(questions), z3Present, allDecided); err != nil {
		return err
	}

	// Non-additivity note: the four headline numbers do not
	// partition the document — questions attach to CHECKED paragraphs and are
	// NOT subtracted from checkable.
	if _, err := io.WriteString(w,
		"note: these numbers do not partition the document — questions overlap checked, and checkable excludes only unverifiable (checkable + unverifiable + questions ≠ total).\n"); err != nil {
		return err
	}

	if err := writeTriageDefects(w, defects, doc, menus); err != nil {
		return err
	}
	if err := writeTriageUnverifiable(w, doc, defects, diagnostics); err != nil {
		return err
	}
	// Questions reuse the existing question text section verbatim (report already owns
	// the question renderer); a separate category from unverifiable — these are
	// CHECKED paragraphs the system asks the author to adjudicate.
	return TextQuestions(w, questions, doc)
}

// writeTriageHeadline renders the single summary line. The defining honesty rule:
// the tool LEADS with what it could
// not see, and never says "sound/certified" about prose it could not verify.
//
//   - total distinct == 0          → "no paragraphs parsed — nothing to check" (no %, no NaN).
//   - distinct_unverifiable == 0 && defect_count == 0 && z3 present && all decided →
//     "consistent as lifted … · NOT adversarially probed" (never a bare "sound/certified" —
//     triage does not run the gauntlet).
//   - otherwise                    → "K% checkable · M proven defects · K unverifiable · Q open questions",
//     with "consistent as lifted where checked" when defect-free, "checked where seen
//     (contradiction checking NOT run)" when z3 is absent, or "cannot verify: solver
//     checks undecided" when z3 ran but a check did not decide.
func writeTriageHeadline(w io.Writer, c VerdictCounts, defectCount, questionCount int, z3Present bool, allDecided bool) error {
	// Empty doc: no %, no NaN, never "sound".
	if c.TotalDistinct == 0 {
		_, err := io.WriteString(w, "triage: no paragraphs parsed — nothing to check\n")
		return err
	}

	distinctCheckable := c.DistinctChecked + c.DistinctDefective
	pct := 100.0 * float64(distinctCheckable) / float64(c.TotalDistinct)

	// The clean, fully-seen, z3-present case (certified-unification): this is
	// "consistent as lifted", NOT "certified sound" — `nomos check --triage` does
	// NOT adversarially probe (the gauntlet), so it cannot rule out a relational
	// contradiction the one-shot lift missed (the false-green). The bare fact "NOT
	// adversarially probed" is honest for every backend (the gauntlet is
	// anthropic-only); it is stated, not phrased as an imperative.
	if c.DistinctUnverifiable == 0 && defectCount == 0 && z3Present && allDecided {
		_, err := fmt.Fprintf(w,
			"triage: consistent as lifted — %.0f%% checkable · 0 proven defects · 0 unverifiable · %d open question(s) · NOT adversarially probed\n",
			pct, questionCount)
		return err
	}

	// The general headline lead. A doc with defects names them. Otherwise the
	// consistency wording is used ONLY when z3 is PRESENT and every check DECIDED
	// (the "consistent" wording is SUPPRESSED on a z3-absent or under-decided run —
	// including "where checked" — so neither is ever a false green); when z3 is
	// absent we lead with a neutral, consistency-free "checked where seen", and
	// when a check did not decide we lead with "cannot verify".
	var lead string
	switch {
	case defectCount > 0:
		lead = "defects found"
	case c.DistinctChecked+c.DistinctDefective == 0:
		// NOTHING checkable — every paragraph is unverifiable; nomos lifted no
		// requirement. NEVER "consistent as lifted where checked" (there is no "where
		// checked"); z3 presence is moot when there was nothing to check.
		lead = "nothing checkable (nomos lifted no requirement)"
	case !z3Present:
		lead = "checked where seen (contradiction checking NOT run)"
	case !allDecided:
		lead = "cannot verify: solver checks undecided"
	default:
		lead = "consistent as lifted where checked"
	}
	_, err := fmt.Fprintf(w,
		"triage: %s — %.0f%% checkable · %d proven defect(s) (with verified menus) · %d unverifiable (distinct) · %d open question(s)\n",
		lead, pct, defectCount, c.DistinctUnverifiable, questionCount)
	return err
}

// writeTriageDefects renders each proven defect with its verified repair menu.
// It reuses report.Text (the SAME per-defect block the plain report renders) so
// the defect detail matches /check verbatim, then appends the menu lines. Every
// detected defect is shown: triage does not confidence-filter —
// the CLI hands in the full defect set, so the count in the headline equals the
// blocks rendered here.
func writeTriageDefects(w io.Writer, defects []defect.Defect, doc dsl.Document, menus []TriageMenu) error {
	if len(defects) == 0 {
		return nil
	}
	if _, err := io.WriteString(w, "\ndefects:\n"); err != nil {
		return err
	}
	for i, d := range defects {
		if err := Text(w, []defect.Defect{d}, doc); err != nil {
			return err
		}
		var menu TriageMenu
		if i < len(menus) {
			menu = menus[i]
		}
		if len(menu) == 0 {
			if _, err := io.WriteString(w, "  Repair menu: no verified repairs available (solver absent or could not decide the baseline)\n"); err != nil {
				return err
			}
			continue
		}
		if _, err := io.WriteString(w, "  Repair menu:\n"); err != nil {
			return err
		}
		for _, item := range menu {
			if _, err := fmt.Fprintf(w, "    - [%s] %s\n", item.Kind, item.Description); err != nil {
				return err
			}
		}
	}
	return nil
}

// UnverifiableEntry is one DISTINCT unverifiable paragraph with its taxonomy
// reason — the honest "here's what I could not see and why". It is
// the report-layer primitive both the triage TEXT section and the cmd-layer
// triage JSON derive their unverifiable list from, so the two surfaces (and the
// headline K) can never disagree. Distinct by hash: the roster lists
// occurrences; this lists UNITS, matching the K count.
type UnverifiableEntry struct {
	ParagraphHash string
	SourceFile    string
	StartLine     int
	EndLine       int
	Reason        string
	Detail        string
}

// RenderUnverifiable returns the DISTINCT unverifiable paragraphs (one per hash,
// in source-span order) derived from the SAME buildJSONParagraphs roster the
// headline counts. Exported so the cmd-layer triage JSON assembles its
// unverifiable[] from the identical derivation report's text renderer uses,
// keeping the count and the list in lockstep with the envelope's paragraphs[].
func RenderUnverifiable(doc dsl.Document, defects []defect.Defect, diagnostics []JSONDiagnostic) []UnverifiableEntry {
	paras := buildJSONParagraphs(doc, defects, diagnostics)
	seen := make(map[string]bool)
	var out []UnverifiableEntry
	for _, p := range paras {
		if p.Verdict != VerdictUnverifiable || seen[p.ParagraphHash] {
			continue
		}
		seen[p.ParagraphHash] = true
		file := p.SourceFile
		if file == "" {
			file = doc.SourceFile
		}
		out = append(out, UnverifiableEntry{
			ParagraphHash: p.ParagraphHash,
			SourceFile:    file,
			StartLine:     p.StartLine,
			EndLine:       p.EndLine,
			Reason:        p.Reason,
			Detail:        p.Detail,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SourceFile != out[j].SourceFile {
			return out[i].SourceFile < out[j].SourceFile
		}
		return out[i].StartLine < out[j].StartLine
	})
	return out
}

// writeTriageUnverifiable lists each DISTINCT unverifiable paragraph with its
// taxonomy reason, reusing RenderUnverifiable so the text section and the JSON
// unverifiable[] are one derivation.
func writeTriageUnverifiable(w io.Writer, doc dsl.Document, defects []defect.Defect, diagnostics []JSONDiagnostic) error {
	entries := RenderUnverifiable(doc, defects, diagnostics)
	if len(entries) == 0 {
		return nil
	}
	if _, err := io.WriteString(w, "\nunverifiable:\n"); err != nil {
		return err
	}
	for _, e := range entries {
		line := fmt.Sprintf("  - %s:%d-%d: %s", e.SourceFile, e.StartLine, e.EndLine, e.Reason)
		if e.Detail != "" {
			line += " (" + e.Detail + ")"
		}
		if _, err := io.WriteString(w, line+"\n"); err != nil {
			return err
		}
	}
	return nil
}
