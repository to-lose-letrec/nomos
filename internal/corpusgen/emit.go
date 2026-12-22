package corpusgen

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/to-lose-letrec/nomos/internal/parse"
)

// emit.go renders Specs to disk as the (.md, .expected.json) PAIRS the corpus
// runner consumes, under the LINE-LAYOUT CONTRACT documented in corpusgen.go:
// heading on line 1, blank on line 2, then one blank-separated one-sentence
// paragraph per dsl.Paragraph, so paragraph i lands on line 3 + 2*i with
// StartLine == EndLine. Honouring that layout is what makes each GoldDefect's
// line span point at the right physical line in the written file.
//
// Source of truth for a paragraph's BODY: the GENERATOR. emit writes
// Paragraph.Text VERBATIM — it does NOT re-render from constraints via
// dsl.Pretty, does NOT restamp the Hash, and does NOT re-normalise whitespace.
// generate.go already set Text to the single-line dsl.Pretty rendering and
// stamped Hash from it (matching internal/parse's content hash), so the .md
// body IS the generator's canonical prose and a re-parse of that body
// reproduces the generator's paragraph Hash.

// goldSpanJSON is one span in the on-disk expected.json gold. Field names match
// the EXISTING testdata gold format (file / start_line / end_line) and
// report.SourceSpan, so the corpus gold and a detector's report are directly
// comparable.
type goldSpanJSON struct {
	File      string `json:"file"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

// goldDefectJSON is one defect in the on-disk gold. Note is a short
// human-readable rationale for the plant, mirroring the hand-written testdata
// fixtures; it is informational and not compared by the scorer.
type goldDefectJSON struct {
	Kind        string         `json:"kind"`
	SourceSpans []goldSpanJSON `json:"source_spans"`
	Note        string         `json:"note"`
}

// goldFileJSON is the top-level expected.json envelope: {"defects":[...]}. A
// clean spec serialises to {"defects":[]} (a non-nil empty slice), never null.
type goldFileJSON struct {
	Defects []goldDefectJSON `json:"defects"`
}

// renderMarkdown assembles a Spec's Markdown body under the line-layout
// contract by laying out each paragraph's generator-authored Text VERBATIM. It
// performs no re-rendering, no hash restamping, and no whitespace normalisation:
// generate.go is the single source of truth for the prose, having already set
// Text to a single-line dsl.Pretty rendering and hashed it. The body emitted
// here therefore IS the generator's canonical prose.
//
// Layout (1-based):
//
//	line 1:        "# <title>"
//	line 2:        ""
//	line 3+2*i:    <paragraph i Text>   (single line)
//	line 4+2*i:    ""                    (blank separator, except after last)
func renderMarkdown(s Spec, title string) (body string) {
	var b strings.Builder
	b.WriteString("# ")
	b.WriteString(title)
	b.WriteString("\n")

	for _, p := range s.Doc.Paragraphs {
		b.WriteString("\n") // blank separator before every paragraph
		b.WriteString(p.Text)
		b.WriteString("\n")
	}
	return b.String()
}

// title derives the document heading from a Spec. The basename (sans .md) gives
// a stable, content-free heading; the contract only needs a single ATX line on
// line 1, not a meaningful title.
func title(file string) string {
	base := strings.TrimSuffix(filepath.Base(file), ".md")
	return base
}

// noteFor returns the human-readable rationale stamped into a gold defect,
// keyed by kind. Informational only — the scorer compares kind + spans.
func noteFor(kind string) string {
	switch kind {
	case KindContradiction:
		return "Planted cross-paragraph contradiction: the cited paragraphs lower to a jointly unsatisfiable constraint set."
	case KindGap:
		return "Planted gap: a conditional obligation gated on a defined state leaves the complementary branch unspecified."
	default:
		return ""
	}
}

// goldFor builds the on-disk gold for a Spec from its CONSTRUCTED Expected
// defects. file is the .md basename, written into every span so the gold is
// self-consistent with the rendered file. A clean spec yields a non-nil empty
// slice so the JSON is {"defects":[]}, never {"defects":null}.
func goldFor(s Spec, file string) goldFileJSON {
	defects := make([]goldDefectJSON, 0, len(s.Expected))
	for _, gd := range s.Expected {
		spans := make([]goldSpanJSON, 0, len(gd.SourceSpans))
		for _, sp := range gd.SourceSpans {
			spans = append(spans, goldSpanJSON{
				File:      file,
				StartLine: sp.StartLine,
				EndLine:   sp.EndLine,
			})
		}
		defects = append(defects, goldDefectJSON{
			Kind:        gd.Kind,
			SourceSpans: spans,
			Note:        noteFor(gd.Kind),
		})
	}
	return goldFileJSON{Defects: defects}
}

// EmitName returns the deterministic, collision-free basename (no extension)
// for the spec at the given index: "<index>-<kind>". The index keeps names
// unique and stable across a run; the kind makes the corpus browsable.
func EmitName(index int, kind string) string {
	return fmt.Sprintf("%04d-%s", index, kind)
}

// EmitGoldLifts writes each Spec's GOLD LIFT — the generator's own dsl.Paragraph
// per paragraph, constraints and all — to goldDir as <paragraph-hash>.json, the
// bare dsl.Paragraph shape `nomos lift-fidelity --gold-dir` (fidelity.LoadDir)
// reads. It is the reference a model's PREDICTED lift is scored against: keyed by
// the same content hash a predicted run's .nomos/lifts cache uses, so the two
// align paragraph-for-paragraph with no restamping. Deterministic; outDir is
// created if absent. Paragraphs that share a hash (identical prose) write
// identical bytes, so a collision is benign and idempotent.
func EmitGoldLifts(specs []Spec, goldDir string) error {
	if err := os.MkdirAll(goldDir, 0o755); err != nil {
		return fmt.Errorf("corpusgen: mkdir %s: %w", goldDir, err)
	}
	for _, s := range specs {
		for _, p := range s.Doc.Paragraphs {
			buf, err := json.MarshalIndent(p, "", "  ")
			if err != nil {
				return fmt.Errorf("corpusgen: marshal gold lift %s: %w", p.Hash, err)
			}
			buf = append(buf, '\n')
			path := filepath.Join(goldDir, p.Hash+".json")
			if err := os.WriteFile(path, buf, 0o644); err != nil {
				return fmt.Errorf("corpusgen: write %s: %w", path, err)
			}
		}
	}
	return nil
}

// EmitMessy mirrors Emit + EmitGoldLifts but with MESSY prose from RenderMessy.
// For each spec it writes <name>.md (the naturalized body) and
// <name>.expected.json (goldFor UNCHANGED — RenderMessy preserves the line
// layout, so the planted gold's line spans still hold). When goldLiftDir != "",
// it RE-KEYS each gold lift to the messy-prose hash: it re-parses the written
// body with parse.Paragraphs (the SAME hasher the real pipeline uses, so a
// `nomos check` over this .md aligns), asserts the chunks correspond 1:1 in
// order to s.Doc.Paragraphs, and writes each UNCHANGED dsl.Paragraph under its
// messy chunk hash. The constraints are sound by construction; only the key
// changes. Deterministic for the same (specs, seed). outDir and goldLiftDir are
// created if absent.
func EmitMessy(specs []Spec, seed int64, outDir, goldLiftDir string) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return fmt.Errorf("corpusgen: mkdir %s: %w", outDir, err)
	}
	if goldLiftDir != "" {
		if err := os.MkdirAll(goldLiftDir, 0o755); err != nil {
			return fmt.Errorf("corpusgen: mkdir %s: %w", goldLiftDir, err)
		}
	}
	for i, s := range specs {
		name := EmitName(i, s.Kind)
		mdName := name + ".md"
		mdPath := filepath.Join(outDir, mdName)
		jsonPath := filepath.Join(outDir, name+".expected.json")

		body := RenderMessy(s, seed)
		if err := os.WriteFile(mdPath, []byte(body), 0o644); err != nil {
			return fmt.Errorf("corpusgen: write %s: %w", mdPath, err)
		}

		gold := goldFor(s, mdName)
		buf, err := json.MarshalIndent(gold, "", "  ")
		if err != nil {
			return fmt.Errorf("corpusgen: marshal gold for %s: %w", name, err)
		}
		buf = append(buf, '\n')
		if err := os.WriteFile(jsonPath, buf, 0o644); err != nil {
			return fmt.Errorf("corpusgen: write %s: %w", jsonPath, err)
		}

		if goldLiftDir == "" {
			continue
		}
		chunks, err := parse.Paragraphs(mdName, []byte(body))
		if err != nil {
			return fmt.Errorf("corpusgen: parse messy %s: %w", mdName, err)
		}
		if len(chunks) != len(s.Doc.Paragraphs) {
			return fmt.Errorf("corpusgen: messy layout for %s: parsed %d chunks but spec has %d paragraphs",
				mdName, len(chunks), len(s.Doc.Paragraphs))
		}
		for j, p := range s.Doc.Paragraphs {
			lbuf, err := json.MarshalIndent(p, "", "  ")
			if err != nil {
				return fmt.Errorf("corpusgen: marshal gold lift %s: %w", chunks[j].Hash, err)
			}
			lbuf = append(lbuf, '\n')
			path := filepath.Join(goldLiftDir, chunks[j].Hash+".json")
			if err := os.WriteFile(path, lbuf, 0o644); err != nil {
				return fmt.Errorf("corpusgen: write %s: %w", path, err)
			}
		}
	}
	return nil
}

// Emit writes each Spec as a PAIR under outDir: <name>.md (the prose) and
// <name>.expected.json (the gold), where <name> is EmitName(index, Kind). The
// gold's span "file" fields are the .md basename so the spans are
// self-consistent. outDir is created if absent. Emit is deterministic: the same
// specs always produce the same files and bytes.
func Emit(specs []Spec, outDir string) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return fmt.Errorf("corpusgen: mkdir %s: %w", outDir, err)
	}
	for i, s := range specs {
		name := EmitName(i, s.Kind)
		mdName := name + ".md"
		mdPath := filepath.Join(outDir, mdName)
		jsonPath := filepath.Join(outDir, name+".expected.json")

		body := renderMarkdown(s, title(mdName))
		if err := os.WriteFile(mdPath, []byte(body), 0o644); err != nil {
			return fmt.Errorf("corpusgen: write %s: %w", mdPath, err)
		}

		gold := goldFor(s, mdName)
		buf, err := json.MarshalIndent(gold, "", "  ")
		if err != nil {
			return fmt.Errorf("corpusgen: marshal gold for %s: %w", name, err)
		}
		buf = append(buf, '\n')
		if err := os.WriteFile(jsonPath, buf, 0o644); err != nil {
			return fmt.Errorf("corpusgen: write %s: %w", jsonPath, err)
		}
	}
	return nil
}
