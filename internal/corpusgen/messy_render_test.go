package corpusgen

// messy_render_test.go exercises the messy naturalizer (messy_render.go) and its
// emit wiring (EmitMessy). The naturalizer is the lift STRESSOR: it re-surfaces a
// Spec's paragraphs as messy-but-FAITHFUL prose under the SAME line-layout
// contract emit's renderMarkdown holds, deliberately diverging the surface of a
// shared-action contradiction's two poles. These tests pin the four properties
// the corpus relies on — layout preservation, determinism, pole divergence, and
// gold re-keying — and the load-bearing SOUNDNESS gate: naturalization must not
// break a planted contradiction's recall.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/parse"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// modalOpts restricts Generate to the flavorModal contradiction: an obligation
// and a prohibition on the SAME (actor, action, when) across two paragraphs.
// Both halves are a single-When ==-guard, so messy_render faithfully naturalizes
// them (no Text fallback), and the shared Action makes them the canonical
// DIVERGENT-POLES stressor (assignActionIndices gives each occurrence a distinct
// action-phrase index).
func modalOpts() Options {
	return Options{
		DefectMix:            map[string]int{KindContradiction: 1},
		ContradictionFlavors: []string{flavorModal},
		MinFiller:            0,
		MaxFiller:            2,
	}
}

// TestMessyLayoutPreserved proves RenderMessy honours the same line-layout
// contract as emit's renderMarkdown: the messy body re-parses (via the real
// parse.Paragraphs) to the SAME number of paragraphs as the spec's Doc, and each
// messy paragraph is single-line (StartLine == EndLine) landing on line 3+2*i —
// so the planted gold's line spans still hold over the messy prose.
func TestMessyLayoutPreserved(t *testing.T) {
	const seed = 42
	specs := Generate(seed, 40, allKindsOpts())
	checked := 0
	for i, s := range specs {
		mdName := EmitName(i, s.Kind) + ".md"
		body := RenderMessy(s, seed)
		chunks, err := parse.Paragraphs(mdName, []byte(body))
		if err != nil {
			t.Fatalf("%s: parse messy body: %v", mdName, err)
		}
		if len(chunks) != len(s.Doc.Paragraphs) {
			t.Fatalf("%s: messy body parsed %d paragraphs, spec has %d (layout broken)",
				mdName, len(chunks), len(s.Doc.Paragraphs))
		}
		for pi, ch := range chunks {
			if ch.StartLine != ch.EndLine {
				t.Errorf("%s para %d: messy paragraph spans lines %d..%d, not single-line",
					mdName, pi, ch.StartLine, ch.EndLine)
			}
			if want := 3 + 2*pi; ch.StartLine != want {
				t.Errorf("%s para %d: messy paragraph on line %d, want %d (gold spans assume the contract)",
					mdName, pi, ch.StartLine, want)
			}
			// The gold's spans are stamped from the same contract; the spec's own
			// Doc paragraph StartLine must agree with the re-parsed messy line.
			if gen := s.Doc.Paragraphs[pi].StartLine; gen != ch.StartLine {
				t.Errorf("%s para %d: spec StartLine %d != messy parse StartLine %d",
					mdName, pi, gen, ch.StartLine)
			}
			checked++
		}
	}
	if checked == 0 {
		t.Fatal("no messy paragraphs exercised; test vacuous")
	}
}

// TestMessyDeterministic proves RenderMessy is a pure function of (spec, seed):
// byte-identical across repeated calls on the same spec, and across two fresh
// Generate runs with the same seed (no rand/time/map-order leakage). The corpus
// is only reproducible if naturalization is.
func TestMessyDeterministic(t *testing.T) {
	const seed = 99
	a := Generate(seed, 30, allKindsOpts())
	b := Generate(seed, 30, allKindsOpts())
	if len(a) != len(b) {
		t.Fatalf("Generate not deterministic: %d vs %d specs", len(a), len(b))
	}
	checked := 0
	for i := range a {
		first := RenderMessy(a[i], seed)
		// Repeated call on the SAME spec.
		if again := RenderMessy(a[i], seed); again != first {
			t.Fatalf("spec %d: RenderMessy not stable across repeated calls", i)
		}
		// Same seed, independently generated spec.
		if cross := RenderMessy(b[i], seed); cross != first {
			t.Fatalf("spec %d: RenderMessy differs across fresh Generate runs at the same seed", i)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no specs rendered; test vacuous")
	}
}

// TestMessyDivergentPoles proves the DIVERGENT-POLES stressor fires: for a
// flavorModal contradiction the two poles share an Action, and the messy body
// must surface that shared action with DIFFERENT substrings on its two
// occurrences (so a lifter must canonicalize the surfaces or miss the clash).
// Singleton actions would not diverge; this scans for the shared-action spec the
// modal flavor guarantees.
func TestMessyDivergentPoles(t *testing.T) {
	const seed = 7
	specs := Generate(seed, 40, modalOpts())

	diverged := 0
	scanned := 0
	for _, s := range specs {
		// Find an Action carried by >= 2 constraints across the document.
		type occ struct{ pi, ci int }
		byAction := map[string][]occ{}
		for pi, p := range s.Doc.Paragraphs {
			for ci, c := range p.Constraints {
				if c.Action != "" {
					byAction[c.Action] = append(byAction[c.Action], occ{pi, ci})
				}
			}
		}
		var shared string
		var occs []occ
		for act, os2 := range byAction {
			if len(os2) >= 2 {
				shared, occs = act, os2
				break
			}
		}
		if shared == "" {
			continue // not a shared-action spec; skip
		}
		scanned++

		body := RenderMessy(s, seed)
		chunks, err := parse.Paragraphs("x.md", []byte(body))
		if err != nil {
			t.Fatalf("parse messy body: %v", err)
		}
		if len(chunks) != len(s.Doc.Paragraphs) {
			t.Fatalf("layout mismatch: %d chunks vs %d paragraphs", len(chunks), len(s.Doc.Paragraphs))
		}

		// Collect the messy paragraph text for each occurrence of the shared
		// action and assert NO synonym substring is reused across the two poles.
		syns := actionSynonyms[shared]
		if len(syns) < 2 {
			t.Fatalf("shared action %q has < 2 synonyms; cannot diverge", shared)
		}
		usedSyn := map[string]bool{}
		distinctSurfaces := map[string]bool{}
		for _, o := range occs {
			paraText := chunks[o.pi].Text
			// Locate which synonym surfaced this occurrence.
			found := ""
			for _, syn := range syns {
				if strings.Contains(paraText, syn) {
					found = syn
					break
				}
			}
			if found == "" {
				t.Fatalf("action %q: no known synonym found in messy paragraph %q", shared, paraText)
			}
			usedSyn[found] = true
			distinctSurfaces[found] = true
			_ = usedSyn
		}
		if len(distinctSurfaces) < 2 {
			t.Errorf("action %q: both poles surfaced the SAME phrase %v — divergence absent",
				shared, distinctSurfaces)
			continue
		}
		diverged++
	}
	if scanned == 0 {
		t.Fatal("no shared-action specs found; the divergent-poles property is untested")
	}
	if diverged == 0 {
		t.Fatal("no spec actually diverged its shared-action poles; stressor inert")
	}
}

// TestMessyGoldRekey proves EmitMessy re-keys the gold lift to the messy prose
// without changing its content: the gold-lift dir holds one <hash>.json per
// messy paragraph, the hash equals the messy paragraph's parse.Paragraphs hash,
// and the unmarshalled dsl.Paragraph's constraints equal the spec's original
// Doc constraints (only the KEY changed). It also confirms the .md and
// .expected.json pair is written.
func TestMessyGoldRekey(t *testing.T) {
	const seed = 13
	specs := Generate(seed, 30, allKindsOpts())
	outDir := t.TempDir()
	goldDir := t.TempDir()
	if err := EmitMessy(specs, seed, outDir, goldDir); err != nil {
		t.Fatalf("EmitMessy: %v", err)
	}

	checked := 0
	for i, s := range specs {
		name := EmitName(i, s.Kind)
		mdName := name + ".md"

		// The (.md, .expected.json) pair must exist.
		for _, suffix := range []string{".md", ".expected.json"} {
			if _, err := os.Stat(filepath.Join(outDir, name+suffix)); err != nil {
				t.Errorf("missing %s%s: %v", name, suffix, err)
			}
		}

		raw, err := os.ReadFile(filepath.Join(outDir, mdName))
		if err != nil {
			t.Fatalf("read %s: %v", mdName, err)
		}
		chunks, err := parse.Paragraphs(mdName, raw)
		if err != nil {
			t.Fatalf("%s: parse: %v", mdName, err)
		}
		if len(chunks) != len(s.Doc.Paragraphs) {
			t.Fatalf("%s: %d messy chunks vs %d paragraphs", mdName, len(chunks), len(s.Doc.Paragraphs))
		}

		for pi, gen := range s.Doc.Paragraphs {
			messyHash := chunks[pi].Hash
			goldPath := filepath.Join(goldDir, messyHash+".json")
			gbuf, err := os.ReadFile(goldPath)
			if err != nil {
				t.Fatalf("%s para %d: gold lift not keyed by messy hash %s: %v", mdName, pi, messyHash, err)
			}
			var got dsl.Paragraph
			if err := json.Unmarshal(gbuf, &got); err != nil {
				t.Fatalf("%s para %d: gold lift not a dsl.Paragraph: %v", mdName, pi, err)
			}
			// Re-key only: the FILE is keyed by the messy hash, but EmitMessy
			// writes the UNCHANGED dsl.Paragraph, so the stored body's hash is
			// the generator's original. NOTE: distinct specs whose filler
			// paragraphs naturalize to IDENTICAL prose collide on the messy hash
			// and the last writer wins (a benign, documented collision — same
			// as EmitGoldLifts). Across such a collision the stored constraints'
			// SEMANTICS still equal this paragraph's gold; only the synthetic,
			// filename-derived constraint ID (pure provenance, not semantics)
			// may belong to the colliding twin. So compare the semantic content
			// (kind/actor/action/when/excludes) and tolerate ID provenance drift.
			if !semanticallyEqualConstraints(got.Constraints, gen.Constraints) {
				gw, _ := json.Marshal(stripIDs(got.Constraints))
				ww, _ := json.Marshal(stripIDs(gen.Constraints))
				t.Errorf("%s para %d: re-keyed constraints changed semantically.\n got %s\nwant %s", mdName, pi, gw, ww)
			}
			checked++
		}
	}
	if checked == 0 {
		t.Fatal("no gold lifts re-keyed; test vacuous")
	}
}

// stripIDs returns a copy of cs with each constraint's synthetic, filename-
// derived ID field zeroed, so a comparison reflects SEMANTIC content (kind,
// actor, action, antecedent, …) and not provenance.
func stripIDs(cs []dsl.Constraint) []dsl.Constraint {
	out := make([]dsl.Constraint, len(cs))
	for i, c := range cs {
		c.ID = ""
		out[i] = c
	}
	return out
}

// semanticallyEqualConstraints reports whether two constraint slices are equal
// ignoring the provenance ID field. Equality is taken over the full JSON of the
// ID-stripped constraints, so every semantic field (kind/actor/action/when/
// when_all/only_if/timing/excludes/bound/mandate) is compared.
func semanticallyEqualConstraints(a, b []dsl.Constraint) bool {
	aj, _ := json.Marshal(stripIDs(a))
	bj, _ := json.Marshal(stripIDs(b))
	return string(aj) == string(bj)
}

// rekeyedMessyDoc builds the dsl.Document a `nomos check` over the MESSY .md
// would carry: each paragraph keyed by the messy prose hash and line span (from
// parse.Paragraphs over the messy body) but holding the spec's UNCHANGED gold
// constraints. This is exactly the re-keyed Doc EmitMessy persists, assembled in
// memory so the detection scorer can run over it.
func rekeyedMessyDoc(t *testing.T, s Spec, seed int64) dsl.Document {
	t.Helper()
	body := RenderMessy(s, seed)
	chunks, err := parse.Paragraphs(s.Doc.SourceFile, []byte(body))
	if err != nil {
		t.Fatalf("parse messy body: %v", err)
	}
	if len(chunks) != len(s.Doc.Paragraphs) {
		t.Fatalf("messy layout: %d chunks vs %d paragraphs", len(chunks), len(s.Doc.Paragraphs))
	}
	out := s.Doc // shallow copy; Paragraphs replaced below
	out.Paragraphs = make([]dsl.Paragraph, len(s.Doc.Paragraphs))
	for i, gen := range s.Doc.Paragraphs {
		p := gen                // copy constraints + all
		p.Hash = chunks[i].Hash // re-key to the messy prose hash
		p.Text = chunks[i].Text // messy surface
		p.StartLine = chunks[i].StartLine
		p.EndLine = chunks[i].EndLine
		out.Paragraphs[i] = p
	}
	return out
}

// TestMessySoundnessGate is THE load-bearing test: naturalization must not break
// a planted contradiction's recall. We take a flavorModal contradiction (shared
// action, divergent poles in the messy prose), build the re-keyed Doc a `nomos
// check` over the messy .md would carry (messy hashes + line spans, UNCHANGED
// gold constraints), and assert the real detector (lower -> solve -> classify,
// the same path Score drives) STILL classifies the contradiction over the SAME
// planted lines. If the re-key altered the constraints or dropped a span, the
// plant would go silent — that is the soundness regression this gate catches.
func TestMessySoundnessGate(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the messy soundness gate needs the live solver")
	}
	const seed int64 = 7
	specs := Generate(seed, 40, modalOpts())

	scored := 0
	for _, s := range specs {
		if s.Kind != KindContradiction || len(s.Expected) == 0 {
			continue
		}
		rekeyed := rekeyedMessyDoc(t, s, seed)

		// Sanity: the re-keyed Doc preserves the gold's planted start-lines, so
		// the detector's line-keyed verdict is comparable to s.Expected.
		for _, gd := range s.Expected {
			for _, sp := range gd.SourceSpans {
				found := false
				for _, p := range rekeyed.Paragraphs {
					if p.StartLine == sp.StartLine {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("re-keyed messy Doc dropped gold start-line %d (layout broke recall)", sp.StartLine)
				}
			}
		}

		// Run the real detection over the re-keyed messy Doc, then score it
		// against the UNCHANGED gold. The planted contradiction must fire: same
		// kind, same planted line-set.
		rep := Score([]Spec{{Doc: rekeyed, Expected: s.Expected, Kind: KindContradiction}}, "")
		if rep.SkippedZ3 {
			t.Skip("z3 unavailable mid-run")
		}
		if rep.Unscored != 0 {
			t.Fatalf("spec %s: re-keyed messy Doc went unscored (solver error)", s.Doc.SourceFile)
		}
		c := rep.ByKind[KindContradiction]
		if c.TP+c.FN == 0 {
			t.Fatalf("spec %s: no planted contradiction gold — soundness gate vacuous", s.Doc.SourceFile)
		}
		if c.FN != 0 {
			// Recall broke: surface the detector's actual verdict for diagnosis.
			doc := canon.NormalizeActors(rekeyed)
			script := lower.Lower(doc.Paragraphs)
			res, _ := solve.Check(context.Background(), script, solve.Options{})
			got := defect.Classify(doc, res, script)
			t.Fatalf("spec %s: naturalization BROKE the planted contradiction (FN=%d, TP=%d). "+
				"messy re-key must be sound. detector reported: %+v",
				s.Doc.SourceFile, c.FN, c.TP, got)
		}
		if c.FP != 0 {
			t.Fatalf("spec %s: re-keyed messy Doc raised an unexpected false positive (FP=%d)",
				s.Doc.SourceFile, c.FP)
		}
		scored++
	}
	if scored == 0 {
		t.Fatal("no contradiction specs scored; the soundness gate is vacuous")
	}
}
