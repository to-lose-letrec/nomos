package report

import (
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// Text writes a human-readable defect report to w. Each defect is rendered
// as a labelled block: a kind header with the confidence annotations, a lead
// sentence naming the conflict shape, then one letter-labelled entry per
// participating constraint pairing its lifted interpretation (dsl.Pretty)
// with its source file:line and quoted paragraph — so a contradiction reads
// pairwise at a glance. Full 64-char constraint ids never appear in this
// surface; a trailing "constraint ids:" line carries git-style 8-char
// prefixes so a reader can correlate with the JSON envelope (which keeps the
// full ids — the machine surface is unchanged by this renderer). The block
// format is stable for diffing across runs.
//
// Empty defect list: Text writes nothing (zero bytes), so a consumer using
// exit status to gate "ship it" sees a clean stream.
func Text(w io.Writer, defects []defect.Defect, doc dsl.Document) error {
	if len(defects) == 0 {
		return nil
	}
	paraByHash := make(map[string]dsl.Paragraph, len(doc.Paragraphs))
	for _, p := range doc.Paragraphs {
		paraByHash[p.Hash] = p
	}
	constraintByID := make(map[string]dsl.Constraint)
	paraByConstraintID := make(map[string]dsl.Paragraph)
	for _, p := range doc.Paragraphs {
		for _, c := range p.Constraints {
			constraintByID[c.ID] = c
			paraByConstraintID[c.ID] = p
		}
	}

	for i, d := range defects {
		if i > 0 {
			if _, err := io.WriteString(w, "\n"); err != nil {
				return err
			}
		}
		if err := writeDefect(w, d, doc, paraByHash, constraintByID, paraByConstraintID); err != nil {
			return err
		}
	}
	return nil
}

// TextSummary writes a single human-readable summary line reflecting the
// three-verdict roster (the honesty contract). It is TEXT-PRESENTATION ONLY: it never influences exit-code selection
// (the cmd layer keeps coverageLoss.High as the sole coverage gate). It is
// emitted AFTER the per-defect blocks so a human reads the detail then the
// roll-up.
//
// The defining rule (certified-unification): the tool never says a bare "sound"
// about prose it could not see OR could not verify. A clean result is "consistent as
// lifted" — z3 found no contradiction IN THE CONSTRAINTS AS LIFTED — never "sound"
// (the lift may have missed a relational contradiction; only the gauntlet probes
// for that). z3Present additionally gates the claim: a z3-absent run skipped
// contradiction checking and may not say "consistent" at all. allDecided gates it
// the same way: a z3-present run whose solver checks did not ALL decide (timeout /
// truncation mid-stream) is an UNDER-DECIDED result and may not say "consistent"
// either — the exit-3 undecided guard's text twin.
//   - any defects                       → "K defective" is named (the blocks above carry detail).
//   - z3 absent                          → "checked where seen (contradiction checking NOT run)".
//   - z3 present, not all decided        → "cannot verify: solver checks undecided; N paragraph(s) lifted but not certified".
//   - no defects, ≥1 distinct unverifiable hash → "consistent as lifted where checked; K unverifiable".
//   - no defects, no unverifiable        → "consistent as lifted: N paragraph(s) checked".
//
// It builds the roster via the SAME buildJSONParagraphs the JSON envelope uses,
// so the text and JSON surfaces can never disagree on the verdicts.
func TextSummary(w io.Writer, defects []defect.Defect, doc dsl.Document, diagnostics []JSONDiagnostic, z3Present bool, allDecided bool) error {
	paras := buildJSONParagraphs(doc, defects, diagnostics)
	c := countParagraphVerdicts(paras)

	var line string
	switch {
	case c.Defective > 0:
		// Defects dominate: name every verdict bucket so a human sees the
		// full picture (defective blocks are printed above this line).
		line = fmt.Sprintf("summary: %d checked, %d defective, %d unverifiable (%d distinct) across %d paragraph(s)\n",
			c.Checked, c.Defective, c.Unverifiable, c.DistinctUnverifiable, len(paras))
	case !z3Present:
		// Contradiction checking did NOT run: never a consistency claim (the
		// z3-absent honesty rule, matching triage).
		line = fmt.Sprintf("checked where seen (contradiction checking NOT run); %d paragraph(s) checked, %d unverifiable\n",
			c.Checked, c.DistinctUnverifiable)
	case !allDecided:
		// z3 ran but not every solver check DECIDED (timeout / truncation
		// mid-stream): an under-decided result, never a consistency claim (the
		// undecided honesty rule, matching the exit-3 guard and triage).
		line = fmt.Sprintf("cannot verify: solver checks undecided; %d paragraph(s) lifted but not certified, %d unverifiable\n",
			c.Checked, c.DistinctUnverifiable)
	case c.DistinctChecked+c.DistinctDefective == 0:
		// NOTHING was checkable — every paragraph is unverifiable; nomos lifted no
		// requirement. NEVER "consistent as lifted where checked" (there is no "where
		// checked"). The cardinal-sin guard at the text surface (the coverage-loss exit
		// already gates the exit code).
		line = fmt.Sprintf("nothing checkable: %d paragraph(s) unverifiable, 0 checked — nomos lifted no requirement\n",
			c.DistinctUnverifiable)
	case c.DistinctUnverifiable > 0:
		// Clean of defects, but blind to some prose AND not adversarially probed:
		// "consistent as lifted" qualified by the coverage gap. NEVER a bare "sound".
		line = fmt.Sprintf("consistent as lifted where checked; %d paragraph(s) unverifiable (%d checked)\n",
			c.DistinctUnverifiable, c.Checked)
	default:
		line = fmt.Sprintf("consistent as lifted: %d paragraph(s) checked\n", c.Checked)
	}
	_, err := io.WriteString(w, line)
	return err
}

// participant is one constraint's seat in a defect block: its letter label,
// the resolved constraint (when the id resolves against the document), and
// the paragraph that owns it (for the file:line and quote).
type participant struct {
	id       string
	label    string
	c        dsl.Constraint
	resolved bool
	para     dsl.Paragraph
	hasPara  bool
}

func writeDefect(w io.Writer, d defect.Defect, doc dsl.Document, paraByHash map[string]dsl.Paragraph, constraintByID map[string]dsl.Constraint, paraByConstraintID map[string]dsl.Paragraph) error {
	// Header: kind plus the confidence tier (and the agreement ratio that
	// produced it) so a human triaging the block knows whether the finding is
	// proven-high or a heuristic worth a second look, plus a conflation flag
	// when the conflation pass suspects the finding mixes two distinct
	// issues. Each annotation is only rendered when set; a defect with
	// neither falls back to the bare header so this stays additive, and
	// conflation can appear with or without confidence. The explanation
	// sentence no longer rides the header — the letter-labelled body below
	// carries the finding, id-free.
	var annotations []string
	if d.Confidence != "" {
		annotations = append(annotations,
			fmt.Sprintf("confidence: %s", d.Confidence),
			fmt.Sprintf("agreement: %.2f", d.AgreementRatio))
	}
	if d.Conflation != "" {
		annotations = append(annotations, fmt.Sprintf("conflation: %s", d.Conflation))
	}
	header := fmt.Sprintf("[%s]", strings.ToUpper(string(d.Kind)))
	if len(annotations) > 0 {
		header += " " + strings.Join(annotations, " · ")
	}
	if _, err := io.WriteString(w, header+"\n"); err != nil {
		return err
	}

	// Seat every cited constraint, resolved or not, so the letter labels stay
	// aligned with the trailing "constraint ids:" correlation line.
	parts := make([]participant, 0, len(d.ConstraintIDs))
	resolved := 0
	for i, id := range d.ConstraintIDs {
		p := participant{id: id, label: letterLabel(i)}
		if c, ok := constraintByID[id]; ok {
			p.c, p.resolved = c, true
			resolved++
			if para, ok := paraByConstraintID[id]; ok {
				p.para, p.hasPara = para, true
			}
		}
		parts = append(parts, p)
	}

	// No constraint resolves against the document (the unattributed-UNSAT
	// fallback, or ids that only exist in a session overlay): there is
	// nothing to letter-label, so the classifier's explanation sentence IS
	// the finding — render it as-is (long hex ids, if any leaked into it,
	// are elided to their 8-char prefixes), then any cited paragraphs, then
	// the correlation line.
	if resolved == 0 {
		if d.Explanation != "" {
			fmt.Fprintf(w, "  %s\n", elideHexIDs(d.Explanation))
		}
		if err := writeCitations(w, d.ParagraphHashes, nil, doc, paraByHash); err != nil {
			return err
		}
		return writeConstraintIDsLine(w, parts)
	}

	// Lead sentence. A fully-attributed contradiction gets the plain-language
	// shape line — every fact the old headline carried (kind, actor, action,
	// antecedent scope) is in the per-side dsl.Pretty rendering below, so the
	// sentence adds shape, not repetition. Every other case (gaps, whose
	// explanation is genuinely informative and id-free; a partially-resolved
	// contradiction) keeps the classifier's explanation as the lead.
	lead := elideHexIDs(d.Explanation)
	if d.Kind == defect.KindContradiction && resolved >= 2 {
		if resolved == 2 {
			lead = "These requirements cannot both hold:"
		} else {
			lead = "These requirements cannot all hold:"
		}
	}
	if lead != "" {
		fmt.Fprintf(w, "  %s\n", lead)
	}

	// One letter-labelled entry per constraint: file:line, the lifted
	// interpretation (dsl.Pretty — what the LLM thought the paragraph meant;
	// the author audits interpretation correctness from this line), then the
	// quoted source paragraph. When two constraints share a paragraph the
	// quote is printed once and later seats point back at the first, so a
	// same-paragraph collision doesn't double its prose.
	quotedBy := map[string]string{} // paragraph hash → label that quoted it
	for _, p := range parts {
		if !p.resolved {
			fmt.Fprintf(w, "    (%s) <not found in document>\n", p.label)
			continue
		}
		loc := "(no source paragraph)"
		if p.hasPara {
			loc = spanLoc(p.para, doc)
		}
		fmt.Fprintf(w, "    (%s) %s — %s\n", p.label, loc, dsl.Pretty(p.c))
		if !p.hasPara {
			continue
		}
		if prev, ok := quotedBy[p.para.Hash]; ok {
			fmt.Fprintf(w, "        (same paragraph as (%s))\n", prev)
			continue
		}
		quotedBy[p.para.Hash] = p.label
		for _, line := range strings.Split(p.para.Text, "\n") {
			fmt.Fprintf(w, "        | %s\n", line)
		}
	}

	// Cited paragraphs not owned by any lettered constraint (defensive: the
	// classifier derives ParagraphHashes from the constraints, but nothing
	// cited may go unrendered).
	if err := writeCitations(w, d.ParagraphHashes, quotedBy, doc, paraByHash); err != nil {
		return err
	}

	return writeConstraintIDsLine(w, parts)
}

// writeCitations renders the source spans for the given paragraph hashes,
// skipping any already quoted under a letter label, sorted by file then start
// line. This is the citation form for paragraphs that have no lettered seat.
func writeCitations(w io.Writer, hashes []string, quotedBy map[string]string, doc dsl.Document, paraByHash map[string]dsl.Paragraph) error {
	type span struct {
		File      string
		StartLine int
		EndLine   int
		Text      string
	}
	var spans []span
	seen := map[string]bool{}
	for _, h := range hashes {
		if seen[h] {
			continue
		}
		seen[h] = true
		if _, ok := quotedBy[h]; ok {
			continue
		}
		p, ok := paraByHash[h]
		if !ok {
			continue
		}
		file := p.SourceFile
		if file == "" {
			file = doc.SourceFile
		}
		spans = append(spans, span{File: file, StartLine: p.StartLine, EndLine: p.EndLine, Text: p.Text})
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].File != spans[j].File {
			return spans[i].File < spans[j].File
		}
		return spans[i].StartLine < spans[j].StartLine
	})
	for _, s := range spans {
		if s.StartLine == s.EndLine {
			fmt.Fprintf(w, "  %s:%d\n", s.File, s.StartLine)
		} else {
			fmt.Fprintf(w, "  %s:%d-%d\n", s.File, s.StartLine, s.EndLine)
		}
		for _, line := range strings.Split(s.Text, "\n") {
			fmt.Fprintf(w, "    | %s\n", line)
		}
	}
	return nil
}

// writeConstraintIDsLine renders the trailing correlation line: each letter
// label paired with its constraint id, hash prefixes truncated git-style to 8
// chars. This is the ONLY place a constraint id appears in text output; the
// JSON envelope keeps the full ids for machine consumers.
func writeConstraintIDsLine(w io.Writer, parts []participant) error {
	if len(parts) == 0 {
		return nil
	}
	items := make([]string, len(parts))
	for i, p := range parts {
		items[i] = fmt.Sprintf("(%s) %s", p.label, shortConstraintID(p.id))
	}
	_, err := fmt.Fprintf(w, "  constraint ids: %s\n", strings.Join(items, " · "))
	return err
}

// spanLoc renders a paragraph's file:line location, collapsing a single-line
// span to one line number.
func spanLoc(p dsl.Paragraph, doc dsl.Document) string {
	file := p.SourceFile
	if file == "" {
		file = doc.SourceFile
	}
	if p.StartLine == p.EndLine {
		return fmt.Sprintf("%s:%d", file, p.StartLine)
	}
	return fmt.Sprintf("%s:%d-%d", file, p.StartLine, p.EndLine)
}

// letterLabel maps a participant index to its letter label: A..Z, then AA,
// AB, ... (a defect citing more than 26 constraints stays renderable).
func letterLabel(i int) string {
	s := ""
	for {
		s = string(rune('A'+i%26)) + s
		i = i/26 - 1
		if i < 0 {
			break
		}
	}
	return s
}

// shortConstraintID truncates a "<64-hex-hash>:<index>" constraint id to its
// git-style 8-char prefix plus index. Ids whose head is not a full hash
// (test fixtures, session-overlay ids like "affirmed:…") pass through
// unchanged — never mangle an id we cannot re-derive.
func shortConstraintID(id string) string {
	head, idx, ok := strings.Cut(id, ":")
	if ok && isHexHash(head) {
		return head[:8] + ":" + idx
	}
	if !ok && isHexHash(id) {
		return id[:8]
	}
	return id
}

// isHexHash reports whether s is a full 64-char lowercase hex digest.
func isHexHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// hexIDRe matches a full 64-char hex digest inside prose. Explanation
// sentences rendered verbatim (the unattributed fallback, gap leads) may
// carry raw ids; elideHexIDs keeps the sentence intact while shortening each
// digest to its 8-char prefix so full hashes never reach the text surface.
var hexIDRe = regexp.MustCompile(`[0-9a-f]{64}`)

func elideHexIDs(s string) string {
	return hexIDRe.ReplaceAllStringFunc(s, func(h string) string { return h[:8] + "…" })
}
