package corpusgen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// readLines reads a written .md and returns its physical lines (1-based via the
// returned slice's index+1), so a test can ask "what is on line N".
func readLines(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	// Trailing newline yields a final empty element; that is fine — we only
	// index by line number and never assert on the very last blank.
	return strings.Split(string(raw), "\n")
}

// TestParagraphTextHasActorAndAction proves the generator-authored prose
// (Paragraph.Text, the single source of truth that emit writes verbatim) is
// non-empty, single-line, and surfaces each constraint's actor and action, so
// the corpus reads as real spec prose rather than opaque IDs.
func TestParagraphTextHasActorAndAction(t *testing.T) {
	specs := Generate(42, 40, allKindsOpts())
	checked := 0
	for _, s := range specs {
		for _, p := range s.Doc.Paragraphs {
			body := p.Text
			if strings.TrimSpace(body) == "" {
				t.Fatalf("spec %s: empty paragraph Text for %+v", s.Doc.SourceFile, p.Constraints)
			}
			if strings.ContainsAny(body, "\n\r") {
				t.Fatalf("spec %s: paragraph Text is multi-line: %q", s.Doc.SourceFile, body)
			}
			for _, c := range p.Constraints {
				if c.Actor != "" && !strings.Contains(body, c.Actor) {
					t.Errorf("spec %s: body %q missing actor %q", s.Doc.SourceFile, body, c.Actor)
				}
				if c.Action != "" && !strings.Contains(body, c.Action) {
					t.Errorf("spec %s: body %q missing action %q", s.Doc.SourceFile, body, c.Action)
				}
				checked++
			}
		}
	}
	if checked == 0 {
		t.Fatal("no constraints rendered; test vacuous")
	}
}

// TestEmitLineContractRoundTrip is the load-bearing test: after Emit, the
// ACTUAL physical lines of each written .md must match every GoldDefect span's
// start/end. We re-parse the file (never trusting the in-memory line math) and
// assert the span points at a real, non-blank paragraph line equal to
// 3 + 2*paragraphIndex.
func TestEmitLineContractRoundTrip(t *testing.T) {
	dir := t.TempDir()
	specs := Generate(13, 60, allKindsOpts())
	if err := Emit(specs, dir); err != nil {
		t.Fatalf("Emit: %v", err)
	}

	defectsSeen := 0
	for i, s := range specs {
		name := EmitName(i, s.Kind)
		mdPath := filepath.Join(dir, name+".md")
		lines := readLines(t, mdPath)

		// Heading on line 1, blank on line 2 (contract preamble).
		if !strings.HasPrefix(lines[0], "# ") {
			t.Errorf("%s: line 1 %q is not an ATX heading", name, lines[0])
		}
		if lines[1] != "" {
			t.Errorf("%s: line 2 %q is not blank", name, lines[1])
		}

		// Every paragraph i must occupy exactly line 3+2*i and be non-blank,
		// with a blank separator on the line before it.
		for pi := range s.Doc.Paragraphs {
			wantLine := 3 + 2*pi // 1-based
			body := lines[wantLine-1]
			if strings.TrimSpace(body) == "" {
				t.Errorf("%s: expected paragraph %d on line %d, got blank", name, pi, wantLine)
			}
			if sep := lines[wantLine-2]; sep != "" {
				t.Errorf("%s: line %d before paragraph %d not blank: %q", name, wantLine-1, pi, sep)
			}
		}

		// Now the actual round-trip: each gold span must land on a real
		// paragraph line in the FILE.
		paraLineSet := map[int]bool{}
		for pi := range s.Doc.Paragraphs {
			paraLineSet[3+2*pi] = true
		}
		for _, gd := range s.Expected {
			for _, sp := range gd.SourceSpans {
				defectsSeen++
				if sp.StartLine != sp.EndLine {
					t.Errorf("%s: span start %d != end %d (paragraphs are single lines)", name, sp.StartLine, sp.EndLine)
				}
				if !paraLineSet[sp.StartLine] {
					t.Errorf("%s: gold span line %d is not a paragraph line", name, sp.StartLine)
					continue
				}
				if body := lines[sp.StartLine-1]; strings.TrimSpace(body) == "" {
					t.Errorf("%s: gold span at line %d points at a blank file line", name, sp.StartLine)
				}
			}
		}
	}
	if defectsSeen == 0 {
		t.Fatal("no gold spans exercised; test vacuous")
	}
}

// TestEmitExpectedJSONRoundTrips proves the written expected.json round-trips to
// the constructed gold: same kinds, same spans (with file == .md basename), and
// a clean spec serialises to {"defects":[]}.
func TestEmitExpectedJSONRoundTrips(t *testing.T) {
	dir := t.TempDir()
	specs := Generate(7, 60, allKindsOpts())
	if err := Emit(specs, dir); err != nil {
		t.Fatalf("Emit: %v", err)
	}

	sawClean := false
	sawDefect := false
	for i, s := range specs {
		name := EmitName(i, s.Kind)
		mdName := name + ".md"
		raw, err := os.ReadFile(filepath.Join(dir, name+".expected.json"))
		if err != nil {
			t.Fatalf("read gold %s: %v", name, err)
		}
		var got goldFileJSON
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("%s: gold is not valid JSON: %v", name, err)
		}

		if len(s.Expected) == 0 {
			sawClean = true
			if len(got.Defects) != 0 {
				t.Errorf("%s: clean spec gold has %d defects, want 0", name, len(got.Defects))
			}
			// Must serialise as [] not null.
			if !strings.Contains(string(raw), `"defects": []`) {
				t.Errorf("%s: clean gold not {\"defects\": []}: %s", name, raw)
			}
			continue
		}

		sawDefect = true
		if len(got.Defects) != len(s.Expected) {
			t.Fatalf("%s: gold has %d defects, want %d", name, len(got.Defects), len(s.Expected))
		}
		for di, gd := range s.Expected {
			gj := got.Defects[di]
			if gj.Kind != gd.Kind {
				t.Errorf("%s defect %d: kind %q, want %q", name, di, gj.Kind, gd.Kind)
			}
			if len(gj.SourceSpans) != len(gd.SourceSpans) {
				t.Fatalf("%s defect %d: %d spans, want %d", name, di, len(gj.SourceSpans), len(gd.SourceSpans))
			}
			for si, sp := range gd.SourceSpans {
				gs := gj.SourceSpans[si]
				if gs.File != mdName {
					t.Errorf("%s defect %d span %d: file %q, want %q", name, di, si, gs.File, mdName)
				}
				if gs.StartLine != sp.StartLine || gs.EndLine != sp.EndLine {
					t.Errorf("%s defect %d span %d: lines (%d,%d), want (%d,%d)",
						name, di, si, gs.StartLine, gs.EndLine, sp.StartLine, sp.EndLine)
				}
			}
		}
	}
	if !sawClean {
		t.Error("no clean specs in sample; clean-gold path untested")
	}
	if !sawDefect {
		t.Error("no defect specs in sample; defect-gold path untested")
	}
}

// TestEmitWritesPairs confirms Emit creates outDir and writes exactly the
// (.md, .expected.json) pair per spec with deterministic names.
func TestEmitWritesPairs(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "corpus") // not yet created
	specs := Generate(1, 6, allKindsOpts())
	if err := Emit(specs, dir); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	for i, s := range specs {
		name := EmitName(i, s.Kind)
		for _, suffix := range []string{".md", ".expected.json"} {
			if _, err := os.Stat(filepath.Join(dir, name+suffix)); err != nil {
				t.Errorf("missing %s%s: %v", name, suffix, err)
			}
		}
	}
}

// TestEmitGoldLiftsLoadableAsParagraphs proves the gold-lift dir is exactly what
// `nomos lift-fidelity --gold-dir` (fidelity.LoadDir) consumes: one <hash>.json
// per distinct paragraph, each a bare dsl.Paragraph carrying the generator's gold
// constraints. This is the reference a model's predicted lift is scored against.
func TestEmitGoldLiftsLoadableAsParagraphs(t *testing.T) {
	dir := t.TempDir()
	specs := Generate(7, 30, allKindsOpts())
	if err := EmitGoldLifts(specs, dir); err != nil {
		t.Fatalf("EmitGoldLifts: %v", err)
	}
	for _, s := range specs {
		for _, p := range s.Doc.Paragraphs {
			raw, err := os.ReadFile(filepath.Join(dir, p.Hash+".json"))
			if err != nil {
				t.Fatalf("missing gold lift for hash %s: %v", p.Hash, err)
			}
			var got dsl.Paragraph
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("gold lift %s does not parse as dsl.Paragraph: %v", p.Hash, err)
			}
			if got.Hash != p.Hash {
				t.Errorf("gold lift hash = %q, want %q", got.Hash, p.Hash)
			}
			if len(got.Constraints) != len(p.Constraints) {
				t.Errorf("hash %s: gold lift has %d constraints, spec has %d", p.Hash, len(got.Constraints), len(p.Constraints))
			}
		}
	}
}

// TestEmitDeterministic proves Emit produces byte-identical output for the same
// specs across runs (two temp dirs), since the corpus must be reproducible.
func TestEmitDeterministic(t *testing.T) {
	specs := Generate(99, 20, allKindsOpts())
	d1, d2 := t.TempDir(), t.TempDir()
	if err := Emit(specs, d1); err != nil {
		t.Fatalf("Emit d1: %v", err)
	}
	if err := Emit(specs, d2); err != nil {
		t.Fatalf("Emit d2: %v", err)
	}
	for i, s := range specs {
		name := EmitName(i, s.Kind)
		for _, suffix := range []string{".md", ".expected.json"} {
			b1, err := os.ReadFile(filepath.Join(d1, name+suffix))
			if err != nil {
				t.Fatalf("read %s%s: %v", name, suffix, err)
			}
			b2, err := os.ReadFile(filepath.Join(d2, name+suffix))
			if err != nil {
				t.Fatalf("read %s%s: %v", name, suffix, err)
			}
			if string(b1) != string(b2) {
				t.Errorf("%s%s differs across runs", name, suffix)
			}
		}
	}
}

// TestGeneratorTextHashesConsistently checks the package-doc hash invariant is
// established at GENERATION (the single source of truth): each paragraph's
// stamped Hash equals paragraphHash(Text), and Text is single-line. emit writes
// Text verbatim, so a downstream parse of the .md reproduces the same content
// hash without any restamp.
func TestGeneratorTextHashesConsistently(t *testing.T) {
	specs := Generate(5, 30, allKindsOpts())
	for _, s := range specs {
		for i, p := range s.Doc.Paragraphs {
			if got := paragraphHash(p.Text); got != p.Hash {
				t.Errorf("spec %s para %d: hash(text)=%s != stamped %s", s.Doc.SourceFile, i, got, p.Hash)
			}
			if strings.ContainsAny(p.Text, "\n\r") {
				t.Errorf("spec %s para %d: Text is multi-line: %q", s.Doc.SourceFile, i, p.Text)
			}
		}
	}
}

// TestEmitBodyIsGeneratorTextVerbatim proves emit performs NO re-rendering: the
// .md body is exactly heading + blank + one paragraph Text per line (3+2*i),
// blank-separated, and each paragraph line equals the generator's Text byte for
// byte.
func TestEmitBodyIsGeneratorTextVerbatim(t *testing.T) {
	dir := t.TempDir()
	specs := Generate(17, 40, allKindsOpts())
	if err := Emit(specs, dir); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	checked := 0
	for i, s := range specs {
		name := EmitName(i, s.Kind)
		lines := readLines(t, filepath.Join(dir, name+".md"))
		for pi, p := range s.Doc.Paragraphs {
			got := lines[(3+2*pi)-1]
			if got != p.Text {
				t.Errorf("%s para %d: file line %q != generator Text %q", name, pi, got, p.Text)
			}
			checked++
		}
	}
	if checked == 0 {
		t.Fatal("no paragraphs emitted; test vacuous")
	}
}

// TestEmitParseBackHashRoundTrip is the round-trip check: after
// Emit, re-PARSE the .md with internal/parse and assert each parsed paragraph's
// content hash EQUALS the generator's Doc paragraph Hash. This proves the
// emitted prose is hash-consistent with the gold Doc — the corpus is
// constraint-consistent at the prose level, not merely line-consistent. (A full
// re-lift back to constraints needs an LLM and is out of scope; this proves the
// .md is the canonical prose.)
func TestEmitParseBackHashRoundTrip(t *testing.T) {
	dir := t.TempDir()
	specs := Generate(23, 40, allKindsOpts())
	if err := Emit(specs, dir); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	checked := 0
	for i, s := range specs {
		name := EmitName(i, s.Kind)
		mdName := name + ".md"
		raw, err := os.ReadFile(filepath.Join(dir, mdName))
		if err != nil {
			t.Fatalf("read %s: %v", mdName, err)
		}
		chunks, err := parse.Paragraphs(mdName, raw)
		if err != nil {
			t.Fatalf("%s: parse: %v", mdName, err)
		}
		if len(chunks) != len(s.Doc.Paragraphs) {
			t.Fatalf("%s: parsed %d paragraphs, generator has %d", name, len(chunks), len(s.Doc.Paragraphs))
		}
		for pi, ch := range chunks {
			gen := s.Doc.Paragraphs[pi]
			if ch.Hash != gen.Hash {
				t.Errorf("%s para %d: parsed hash %s != generator Hash %s (parsed text %q vs %q)",
					name, pi, ch.Hash, gen.Hash, ch.Text, gen.Text)
			}
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no specs emitted; test vacuous")
	}
}
