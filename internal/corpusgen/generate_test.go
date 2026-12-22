package corpusgen

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// allKindsOpts forces every Kind to appear so the planted-defect tests have
// material to work with regardless of the default mix.
func allKindsOpts() Options {
	return Options{
		DefectMix: map[string]int{
			KindContradiction: 1,
			KindGap:           1,
			KindClean:         1,
		},
		MinFiller: 0,
		MaxFiller: 2,
	}
}

// TestDeterministic proves the load-bearing reproducibility guarantee: the
// same (seed, count, opts) yields deep-equal Specs.
func TestDeterministic(t *testing.T) {
	opts := allKindsOpts()
	a := Generate(42, 50, opts)
	b := Generate(42, 50, opts)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("Generate is not deterministic for seed 42")
	}
	// A different seed should (with overwhelming probability) differ.
	c := Generate(43, 50, opts)
	if reflect.DeepEqual(a, c) {
		t.Fatalf("Generate produced identical specs for different seeds 42 vs 43")
	}
}

// TestKindsAllPlanted confirms the mix actually yields each planted kind across
// a reasonable sample, so the downstream tests aren't vacuous.
func TestKindsAllPlanted(t *testing.T) {
	specs := Generate(7, 60, allKindsOpts())
	seen := map[string]int{}
	for _, s := range specs {
		seen[s.Kind]++
	}
	for _, k := range []string{KindContradiction, KindGap, KindClean} {
		if seen[k] == 0 {
			t.Errorf("no specs of kind %q in sample: %v", k, seen)
		}
	}
}

// TestEachContradictionFlavorPlanted forces each flavor and verifies the plant
// is structurally well-formed (two/three constraints across distinct
// paragraphs, gold cites those paragraphs).
func TestEachContradictionFlavorPlanted(t *testing.T) {
	for _, flavor := range allFlavors {
		opts := Options{
			DefectMix:            map[string]int{KindContradiction: 1},
			ContradictionFlavors: []string{flavor},
			MinFiller:            0,
			MaxFiller:            1,
		}
		specs := Generate(99, 10, opts)
		for _, s := range specs {
			if s.Kind != KindContradiction {
				t.Fatalf("flavor %s: expected contradiction, got %s", flavor, s.Kind)
			}
			if len(s.Expected) != 1 || s.Expected[0].Kind != KindContradiction {
				t.Fatalf("flavor %s: expected one contradiction gold defect, got %+v", flavor, s.Expected)
			}
			assertSpansMatchPlantedParagraphs(t, s)
		}
	}
}

// TestGapMatchesClassifyGaps is the no-circularity test for gaps: the gold is
// built from the plant, but the detector (defect.Classify) must INDEPENDENTLY
// flag the same paragraph. We pass a SAT solver result (no contradiction) so
// Classify's gap branch is the only thing that can fire.
func TestGapMatchesClassifyGaps(t *testing.T) {
	opts := Options{DefectMix: map[string]int{KindGap: 1}, MinFiller: 0, MaxFiller: 2}
	specs := Generate(11, 25, opts)
	checked := 0
	for _, s := range specs {
		if s.Kind != KindGap {
			continue
		}
		checked++
		script := lower.Lower(s.Doc.Paragraphs)
		// SAT result: the gap classifier is structural and does not consult the
		// solver, but Classify only emits a gap when there is no contradiction
		// shadowing it. A clean SAT result isolates the gap branch.
		detected := defect.Classify(s.Doc, solve.Result{Status: solve.StatusSat}, script)
		gaps := filterKind(detected, defect.KindGap)
		if len(gaps) != 1 {
			t.Fatalf("spec %s: expected exactly 1 detected gap, got %d (%+v)", s.Doc.SourceFile, len(gaps), detected)
		}
		// The detector's gap must cite the SAME paragraph the gold planted.
		goldHashes := s.Expected[0].planted(s)
		detHashes := append([]string(nil), gaps[0].ParagraphHashes...)
		sort.Strings(goldHashes)
		sort.Strings(detHashes)
		if !reflect.DeepEqual(goldHashes, detHashes) {
			t.Errorf("spec %s: gold gap paragraphs %v != detected %v", s.Doc.SourceFile, goldHashes, detHashes)
		}
		assertSpansMatchPlantedParagraphs(t, s)
	}
	if checked == 0 {
		t.Fatal("no gap specs generated; test vacuous")
	}
}

// TestPlantedContradictionIsGenuinelyUnsat is the no-circularity test for
// contradictions: it lowers the planted document and asks Z3 whether it is
// UNSAT. The gold was constructed from the plant; this proves the plant is a
// REAL contradiction (not merely a labelled one). Skips when z3 is absent.
func TestPlantedContradictionIsGenuinelyUnsat(t *testing.T) {
	for _, flavor := range allFlavors {
		flavor := flavor
		t.Run(flavor, func(t *testing.T) {
			opts := Options{
				DefectMix:            map[string]int{KindContradiction: 1},
				ContradictionFlavors: []string{flavor},
				MinFiller:            0,
				MaxFiller:            2,
			}
			specs := Generate(2024, 8, opts)
			for _, s := range specs {
				script := lower.Lower(s.Doc.Paragraphs)
				res, err := solve.Check(context.Background(), script, solve.Options{})
				if errors.Is(err, solve.ErrZ3NotFound) {
					t.Skip("z3 not found on PATH; skipping live-solver check")
				}
				if err != nil {
					t.Fatalf("flavor %s spec %s: solve error: %v", flavor, s.Doc.SourceFile, err)
				}
				if res.Status != solve.StatusUnsat {
					t.Fatalf("flavor %s spec %s: planted contradiction solved %s, want unsat", flavor, s.Doc.SourceFile, res.Status)
				}
				// And the detector must independently classify a contradiction
				// citing the planted paragraphs.
				detected := defect.Classify(s.Doc, res, script)
				contras := filterKind(detected, defect.KindContradiction)
				if len(contras) != 1 {
					t.Fatalf("flavor %s spec %s: expected 1 detected contradiction, got %d (%+v)", flavor, s.Doc.SourceFile, len(contras), detected)
				}
				goldHashes := s.Expected[0].planted(s)
				detHashes := append([]string(nil), contras[0].ParagraphHashes...)
				sort.Strings(goldHashes)
				sort.Strings(detHashes)
				if !reflect.DeepEqual(goldHashes, detHashes) {
					t.Errorf("flavor %s spec %s: gold paragraphs %v != detected %v", flavor, s.Doc.SourceFile, goldHashes, detHashes)
				}
			}
		})
	}
}

// TestCleanSpecsAreSatAndDefectFree is the precision control: a clean spec must
// have empty gold AND solve SAT AND draw no defect from the detector.
func TestCleanSpecsAreSatAndDefectFree(t *testing.T) {
	opts := Options{DefectMix: map[string]int{KindClean: 1}, MinFiller: 0, MaxFiller: 3}
	specs := Generate(5, 25, opts)
	checked := 0
	for _, s := range specs {
		if s.Kind != KindClean {
			continue
		}
		checked++
		if len(s.Expected) != 0 {
			t.Errorf("spec %s: clean spec must have empty gold, got %+v", s.Doc.SourceFile, s.Expected)
		}
		script := lower.Lower(s.Doc.Paragraphs)
		res, err := solve.Check(context.Background(), script, solve.Options{})
		if errors.Is(err, solve.ErrZ3NotFound) {
			// Even without z3, the structural detector (gaps) must stay silent.
			detected := defect.Classify(s.Doc, solve.Result{Status: solve.StatusSat}, script)
			if len(detected) != 0 {
				t.Errorf("spec %s: clean spec drew structural defects %+v", s.Doc.SourceFile, detected)
			}
			continue
		}
		if err != nil {
			t.Fatalf("spec %s: solve error: %v", s.Doc.SourceFile, err)
		}
		if res.Status != solve.StatusSat {
			t.Errorf("spec %s: clean spec solved %s, want sat", s.Doc.SourceFile, res.Status)
		}
		if detected := defect.Classify(s.Doc, res, script); len(detected) != 0 {
			t.Errorf("spec %s: clean spec drew defects %+v", s.Doc.SourceFile, detected)
		}
	}
	if checked == 0 {
		t.Fatal("no clean specs generated; test vacuous")
	}
}

// TestLineLayoutContract verifies the documented span math: paragraph i sits on
// line 3 + 2*i with StartLine == EndLine, and the stamped Hash equals the
// hash of the paragraph's text. This is what emit.go relies on.
func TestLineLayoutContract(t *testing.T) {
	specs := Generate(1, 20, allKindsOpts())
	for _, s := range specs {
		for i, p := range s.Doc.Paragraphs {
			wantLine := 3 + 2*i
			if p.StartLine != wantLine || p.EndLine != wantLine {
				t.Errorf("spec %s para %d: lines (%d,%d), want (%d,%d)", s.Doc.SourceFile, i, p.StartLine, p.EndLine, wantLine, wantLine)
			}
			if got := paragraphHash(p.Text); got != p.Hash {
				t.Errorf("spec %s para %d: stamped hash %s != hash(text) %s", s.Doc.SourceFile, i, p.Hash, got)
			}
		}
	}
}

// TestGoldSpansPointAtPlantedParagraphs is a cross-kind structural check that
// every gold span's line range exists in the document and corresponds to a
// real planted paragraph.
func TestGoldSpansPointAtPlantedParagraphs(t *testing.T) {
	specs := Generate(13, 60, allKindsOpts())
	for _, s := range specs {
		assertSpansMatchPlantedParagraphs(t, s)
	}
}

// obfuscatedOpts forces only the opt-in obfuscated-modal contradiction flavor.
func obfuscatedOpts() Options {
	return Options{
		DefectMix:            map[string]int{KindContradiction: 1},
		ContradictionFlavors: []string{flavorModalObfuscated},
		MinFiller:            0,
		MaxFiller:            2,
	}
}

// TestObfuscatedModalIsOptInOnly pins the design decision that the obfuscated
// flavor is NEVER in the default eligible set: it plants a currently-
// undetectable near-miss, so seeding it into the default mix would silently
// inject false negatives. It is reachable only via ContradictionFlavors.
func TestObfuscatedModalIsOptInOnly(t *testing.T) {
	for _, f := range allFlavors {
		if f == flavorModalObfuscated {
			t.Fatalf("flavorModalObfuscated must not be in allFlavors: %v", allFlavors)
		}
	}
	// Routing the flavor explicitly must yield obfuscated contradictions.
	specs := Generate(99, 10, obfuscatedOpts())
	for _, s := range specs {
		if s.Kind != KindContradiction {
			t.Fatalf("expected contradiction, got %s", s.Kind)
		}
	}
}

// TestObfuscatedModalPlantShape proves the load-bearing structure: the two
// planted halves share an IDENTICAL actor and an IDENTICAL When (antecedent) —
// which is what keeps the contradiction recoverable — while their Action
// surfaces DIFFER (the only varied axis). The gold is one contradiction citing
// BOTH paragraphs, exactly like the normal modal flavor.
func TestObfuscatedModalPlantShape(t *testing.T) {
	specs := Generate(99, 12, obfuscatedOpts())
	for _, s := range specs {
		// Exactly one contradiction gold citing two distinct paragraphs.
		if len(s.Expected) != 1 || s.Expected[0].Kind != KindContradiction {
			t.Fatalf("spec %s: want one contradiction gold, got %+v", s.Doc.SourceFile, s.Expected)
		}
		if n := len(s.Expected[0].SourceSpans); n != 2 {
			t.Fatalf("spec %s: gold must cite both paragraphs, got %d span(s)", s.Doc.SourceFile, n)
		}
		assertSpansMatchPlantedParagraphs(t, s)

		// Recover the two planted constraints by their gold spans.
		halves := plantedConstraints(t, s)
		if len(halves) != 2 {
			t.Fatalf("spec %s: expected 2 planted constraints, got %d", s.Doc.SourceFile, len(halves))
		}
		a, b := halves[0], halves[1]

		// Modalities are opposed (obligation vs prohibition) — a genuine
		// contradiction in intent.
		if !((a.Kind == dsl.KindObligation && b.Kind == dsl.KindProhibition) ||
			(a.Kind == dsl.KindProhibition && b.Kind == dsl.KindObligation)) {
			t.Errorf("spec %s: halves must be opposed modalities, got %s / %s", s.Doc.SourceFile, a.Kind, b.Kind)
		}
		// Actor IDENTICAL on both halves.
		if a.Actor != b.Actor {
			t.Errorf("spec %s: actors differ: %q vs %q", s.Doc.SourceFile, a.Actor, b.Actor)
		}
		// When IDENTICAL on both halves.
		if !reflect.DeepEqual(a.When, b.When) {
			t.Errorf("spec %s: When differs: %+v vs %+v", s.Doc.SourceFile, a.When, b.When)
		}
		if a.When == nil {
			t.Errorf("spec %s: obfuscated plant must carry a shared antecedent", s.Doc.SourceFile)
		}
		// Action surface DIFFERS — the one varied axis.
		if a.Action == b.Action {
			t.Errorf("spec %s: action surfaces must differ, both = %q", s.Doc.SourceFile, a.Action)
		}
	}
}

// TestObfuscationVariantsAreRecoverablePairs documents the exact action-canonicalisation
// contract: each variant differs ONLY in the action surface, the difference is
// recoverable (the two surfaces denote the same act), and the pairs are exactly
// the stop-word and synonym sub-variants.
func TestObfuscationVariantsAreRecoverablePairs(t *testing.T) {
	byName := map[string]obfuscationVariant{}
	for _, v := range obfuscationVariants {
		byName[v.Name] = v
	}
	stopword, ok := byName["stopword"]
	if !ok {
		t.Fatal("missing stopword variant")
	}
	if stopword.HalfAction != "deny the request" || stopword.HalfBAction != "deny request" {
		t.Errorf("stopword variant surfaces = %q / %q, want %q / %q",
			stopword.HalfAction, stopword.HalfBAction, "deny the request", "deny request")
	}
	synonym, ok := byName["synonym"]
	if !ok {
		t.Fatal("missing synonym variant")
	}
	if synonym.HalfAction != "reject the request" || synonym.HalfBAction != "deny request" {
		t.Errorf("synonym variant surfaces = %q / %q, want %q / %q",
			synonym.HalfAction, synonym.HalfBAction, "reject the request", "deny request")
	}
	for _, v := range obfuscationVariants {
		if v.HalfAction == v.HalfBAction {
			t.Errorf("variant %s: surfaces must differ", v.Name)
		}
	}
}

// TestObfuscatedModalBandFullyRecovered pins the state after the synonym fold. The
// obfuscated band mixes two recoverable sub-variants (see obfuscationVariants),
// and BOTH are now recovered:
//
//   - stopword ("deny the request" vs "deny request"): RECOVERED by the
//     stop-word/article normalization (the article is stripped, both surfaces
//     key onto "deny request").
//   - synonym ("reject the request" vs "deny request"): now ALSO RECOVERED by
//     the synonym fold. dsl.CanonicalizeAction strips the article AND
//     folds the head verb "reject" to its "deny" representative, so both
//     surfaces key onto "deny request" too. The obligation-vs-prohibition
//     contradiction goes UNSAT and the scorer records a TP.
//
// The band recall is therefore 1.000 (every plant a TP, FN=0). This test was
// formerly TestObfuscatedModalScoresAsMissOnCurrentCode, which encoded the
// per-axis split where synonym stayed a MISS; the synonym fold closes that gap. Skips
// when z3 is absent.
func TestObfuscatedModalBandFullyRecovered(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the recall measurement needs the live solver")
	}
	specs := Generate(2024, 16, obfuscatedOpts())
	rep := Score(specs, "")
	if rep.Specs == 0 || rep.Unscored != 0 {
		t.Fatalf("expected all specs scored, got %+v", rep)
	}

	// Partition the specs by recoverable axis. Half A's surface is the
	// discriminator: "deny the request" => stopword, "reject the request"
	// => synonym (see obfuscationVariants).
	var stopwordSpecs, synonymSpecs int
	for _, s := range specs {
		switch {
		case specHasAction(s, "deny the request"):
			stopwordSpecs++
		case specHasAction(s, "reject the request"):
			synonymSpecs++
		default:
			t.Fatalf("spec %s: not classifiable to a known obfuscation axis", s.Doc.SourceFile)
		}
	}
	if stopwordSpecs == 0 || synonymSpecs == 0 {
		t.Fatalf("seed draw must exercise both axes; got stopword=%d synonym=%d", stopwordSpecs, synonymSpecs)
	}

	c := rep.ByKind[KindContradiction]
	// BOTH axes now flip FN->TP: every plant is recovered.
	if c.TP != stopwordSpecs+synonymSpecs {
		t.Errorf("all plants must be RECOVERED (TP=%d), want %d (%+v)", c.TP, stopwordSpecs+synonymSpecs, c)
	}
	if c.FN != 0 {
		t.Errorf("no plant may stay a MISS after the synonym fold (FN=%d), want 0 (%+v)", c.FN, c)
	}
	if c.FP != 0 {
		t.Errorf("obfuscated band must stay 0 FP, got FP=%d (%+v)", c.FP, c)
	}
	if r := c.Recall(); r != 1.0 {
		t.Errorf("obfuscated-band recall must be 1.000 after the synonym fold, got %.3f (%+v)", r, c)
	}

	// Per-spec, the solver must confirm every plant now solves UNSAT (the
	// recovered contradiction), on BOTH axes.
	for _, s := range specs {
		script := lower.Lower(s.Doc.Paragraphs)
		res, err := solve.Check(context.Background(), script, solve.Options{})
		if err != nil {
			t.Fatalf("spec %s: solve error: %v", s.Doc.SourceFile, err)
		}
		if res.Status != solve.StatusUnsat {
			t.Fatalf("spec %s: plant solved %s, want unsat (recovered by the synonym fold)", s.Doc.SourceFile, res.Status)
		}
	}
}

// obfuscatedCleanOpts forces only CLEAN specs with the obfuscated-clean
// precision tripwires turned on.
func obfuscatedCleanOpts() Options {
	return Options{
		DefectMix:               map[string]int{KindClean: 1},
		ObfuscatedCleanControls: true,
		MinFiller:               0,
		MaxFiller:               2,
	}
}

// TestObfuscatedCleanControlsAreOptIn pins that the obfuscated-clean tripwires
// are NOT planted by default: a plain clean spec must not contain the tripwire
// surfaces, while a spec generated with ObfuscatedCleanControls must.
func TestObfuscatedCleanControlsAreOptIn(t *testing.T) {
	def := Generate(5, 12, Options{DefectMix: map[string]int{KindClean: 1}, MinFiller: 0, MaxFiller: 2})
	for _, s := range def {
		if specHasAction(s, "deny request") || specHasAction(s, "reject the request") {
			t.Fatalf("spec %s: default clean spec must not carry tripwire surfaces", s.Doc.SourceFile)
		}
	}
	on := Generate(5, 12, obfuscatedCleanOpts())
	saw := false
	for _, s := range on {
		if specHasAction(s, "deny request") && specHasAction(s, "reject the request") {
			saw = true
		}
	}
	if !saw {
		t.Fatal("ObfuscatedCleanControls produced no tripwire surfaces; test vacuous")
	}
}

// TestObfuscatedCleanControlsShape proves the tripwire structure that makes them
// false-positive controls for the canonicalisation/synonym folds:
//
//   - the stop-word pair ("deny the request" / "deny request") are BOTH
//     obligations on OPPOSED antecedents of one state variable (== v0 / != v0),
//     so even a fold that collapses the two surfaces to one act cannot make
//     them conflict (same modality AND disjoint antecedents); and
//   - the synonym pair ("reject the request" / "deny request") are BOTH
//     unconditional obligations, so a synonym-collapsing fold still sees only
//     two obligations on one act — trivially satisfiable.
//
// Crucially, no prohibition and no timing/mutex appears among the tripwires, so
// no modality opposition exists for a canonicaliser to turn into a contradiction.
func TestObfuscatedCleanControlsShape(t *testing.T) {
	specs := Generate(5, 12, obfuscatedCleanOpts())
	checked := 0
	for _, s := range specs {
		if s.Kind != KindClean {
			continue
		}
		checked++
		// Gather the tripwire constraints by their surfaces.
		var stopwordWhens []*dsl.Condition
		synonymUncond := 0
		for _, p := range s.Doc.Paragraphs {
			for _, c := range p.Constraints {
				switch c.Action {
				case "deny the request", "deny request", "reject the request":
					if c.Kind != dsl.KindObligation {
						t.Errorf("spec %s: tripwire %q must be an obligation, got %s", s.Doc.SourceFile, c.Action, c.Kind)
					}
				}
				switch c.Action {
				case "deny the request":
					stopwordWhens = append(stopwordWhens, c.When)
				case "deny request":
					if c.When == nil {
						synonymUncond++
					} else {
						stopwordWhens = append(stopwordWhens, c.When)
					}
				case "reject the request":
					if c.When != nil {
						t.Errorf("spec %s: synonym tripwire %q must be unconditional", s.Doc.SourceFile, c.Action)
					}
					synonymUncond++
				}
			}
		}
		// Stop-word pair: two obligations on OPPOSED antecedents of one variable.
		if len(stopwordWhens) != 2 {
			t.Fatalf("spec %s: expected 2 stop-word-pair antecedents, got %d", s.Doc.SourceFile, len(stopwordWhens))
		}
		w0, w1 := stopwordWhens[0], stopwordWhens[1]
		if w0 == nil || w1 == nil {
			t.Fatalf("spec %s: stop-word pair must both be conditional", s.Doc.SourceFile)
		}
		if w0.Variable != w1.Variable || w0.Value != w1.Value {
			t.Errorf("spec %s: stop-word pair must gate on the same (variable,value): %+v vs %+v", s.Doc.SourceFile, w0, w1)
		}
		if !((w0.Op == dsl.OpEq && w1.Op == dsl.OpNe) || (w0.Op == dsl.OpNe && w1.Op == dsl.OpEq)) {
			t.Errorf("spec %s: stop-word pair antecedents must be opposed (== / !=): %s vs %s", s.Doc.SourceFile, w0.Op, w1.Op)
		}
		// Synonym pair: two unconditional obligations.
		if synonymUncond != 2 {
			t.Errorf("spec %s: expected 2 unconditional synonym-pair obligations, got %d", s.Doc.SourceFile, synonymUncond)
		}
		// The control plants NO gold — it is a clean spec.
		if len(s.Expected) != 0 {
			t.Errorf("spec %s: obfuscated-clean control must carry empty gold, got %+v", s.Doc.SourceFile, s.Expected)
		}
	}
	if checked == 0 {
		t.Fatal("no clean specs generated; test vacuous")
	}
}

// TestObfuscatedCleanControlsScoreZeroFP is the precision guarantee: with the
// obfuscated-clean tripwires turned on, the detector must record ZERO false
// positives (and, being clean specs, zero TP and zero FN) on CURRENT code. This
// is the 0-FP baseline the action-canonicalisation / synonym folds must
// preserve: a fold that collapses the stop-word or synonym surfaces
// must NOT start firing contradictions here. Skips when z3 is absent.
func TestObfuscatedCleanControlsScoreZeroFP(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the precision baseline needs the live solver")
	}
	specs := Generate(2024, 24, obfuscatedCleanOpts())
	rep := Score(specs, "")
	if rep.Specs == 0 || rep.Unscored != 0 {
		t.Fatalf("expected all specs scored, got %+v", rep)
	}
	if rep.Overall.FP != 0 {
		t.Errorf("obfuscated-clean controls must score 0 FP on current code, got FP=%d (%+v)", rep.Overall.FP, rep.Overall)
	}
	if rep.Overall.TP != 0 || rep.Overall.FN != 0 {
		t.Errorf("clean controls carry no gold: want TP=0 FN=0, got TP=%d FN=%d", rep.Overall.TP, rep.Overall.FN)
	}
	// Each spec must independently solve SAT and draw no defect — the structural
	// proof that the tripwires are genuinely clean, not merely unmatched.
	for _, s := range specs {
		script := lower.Lower(s.Doc.Paragraphs)
		res, err := solve.Check(context.Background(), script, solve.Options{})
		if err != nil {
			t.Fatalf("spec %s: solve error: %v", s.Doc.SourceFile, err)
		}
		if res.Status != solve.StatusSat {
			t.Errorf("spec %s: obfuscated-clean control solved %s, want sat", s.Doc.SourceFile, res.Status)
		}
		if det := defect.Classify(s.Doc, res, script); len(det) != 0 {
			t.Errorf("spec %s: obfuscated-clean control drew defects %+v", s.Doc.SourceFile, det)
		}
	}
}

// mutexScopeOpts forces only the opt-in mutex-scope measurement flavor.
func mutexScopeOpts() Options {
	return Options{
		DefectMix:            map[string]int{KindContradiction: 1},
		ContradictionFlavors: []string{flavorMutexScope},
		MinFiller:            0,
		MaxFiller:            2,
	}
}

// TestMutexScopeIsOptInOnly pins that the mutex-scope measurement flavor is NOT
// in the default eligible set; it is reachable only via ContradictionFlavors.
func TestMutexScopeIsOptInOnly(t *testing.T) {
	for _, f := range allFlavors {
		if f == flavorMutexScope {
			t.Fatalf("flavorMutexScope must not be in allFlavors: %v", allFlavors)
		}
	}
	for _, s := range Generate(7, 8, mutexScopeOpts()) {
		if s.Kind != KindContradiction {
			t.Fatalf("expected contradiction, got %s", s.Kind)
		}
	}
}

// TestMutexScopePlantShape proves the measurement shape: an UNCONDITIONAL mutex
// (When=nil) plus two CONDITIONAL obligations under the SAME antecedent. This is
// the exact overlap the mutex-scope check asks about — an unconditional mutex shadowing
// conditional obligations.
func TestMutexScopePlantShape(t *testing.T) {
	specs := Generate(7, 12, mutexScopeOpts())
	for _, s := range specs {
		if len(s.Expected) != 1 || s.Expected[0].Kind != KindContradiction {
			t.Fatalf("spec %s: want one contradiction gold, got %+v", s.Doc.SourceFile, s.Expected)
		}
		if n := len(s.Expected[0].SourceSpans); n != 3 {
			t.Fatalf("spec %s: gold must cite all three paragraphs, got %d", s.Doc.SourceFile, n)
		}
		assertSpansMatchPlantedParagraphs(t, s)

		halves := plantedConstraints(t, s)
		if len(halves) != 3 {
			t.Fatalf("spec %s: expected 3 planted constraints, got %d", s.Doc.SourceFile, len(halves))
		}
		var mutex *dsl.Constraint
		var obligations []dsl.Constraint
		for i := range halves {
			switch halves[i].Kind {
			case dsl.KindMutualExclusion:
				mutex = &halves[i]
			case dsl.KindObligation:
				obligations = append(obligations, halves[i])
			}
		}
		if mutex == nil {
			t.Fatalf("spec %s: no mutual-exclusion constraint planted", s.Doc.SourceFile)
		}
		// The mutex MUST be unconditional — that is the scope under test.
		if mutex.When != nil {
			t.Errorf("spec %s: mutex-scope mutex must be unconditional (When=nil), got %+v", s.Doc.SourceFile, mutex.When)
		}
		if len(mutex.Excludes) != 1 {
			t.Errorf("spec %s: mutex must exclude exactly one action, got %v", s.Doc.SourceFile, mutex.Excludes)
		}
		if len(obligations) != 2 {
			t.Fatalf("spec %s: expected 2 conditional obligations, got %d", s.Doc.SourceFile, len(obligations))
		}
		// Both obligations MUST share one non-nil antecedent.
		if obligations[0].When == nil || obligations[1].When == nil {
			t.Fatalf("spec %s: both obligations must be conditional", s.Doc.SourceFile)
		}
		if !reflect.DeepEqual(obligations[0].When, obligations[1].When) {
			t.Errorf("spec %s: obligations must share one antecedent: %+v vs %+v", s.Doc.SourceFile, obligations[0].When, obligations[1].When)
		}
		// The obligations require exactly the action pair the mutex forbids.
		obActs := map[string]bool{obligations[0].Action: true, obligations[1].Action: true}
		if !obActs[mutex.Action] || !obActs[mutex.Excludes[0]] {
			t.Errorf("spec %s: obligations %v must cover mutex pair {%s,%s}", s.Doc.SourceFile, obActs, mutex.Action, mutex.Excludes[0])
		}
	}
}

// TestMutexScopeIsGenuinelyUnsat proves the plant is a REAL contradiction (the
// no-circularity check): the lowered document is UNSAT under z3. Skips when z3
// is absent.
func TestMutexScopeIsGenuinelyUnsat(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	for _, s := range Generate(2024, 12, mutexScopeOpts()) {
		script := lower.Lower(s.Doc.Paragraphs)
		res, err := solve.Check(context.Background(), script, solve.Options{})
		if err != nil {
			t.Fatalf("spec %s: solve error: %v", s.Doc.SourceFile, err)
		}
		if res.Status != solve.StatusUnsat {
			t.Fatalf("spec %s: mutex-scope plant solved %s, want unsat", s.Doc.SourceFile, res.Status)
		}
	}
}

// TestMutexScopeMeasurement is the MEASUREMENT for the mutex-scope check: it
// scores the mutex-scope band on CURRENT code and RECORDS whether an
// unconditional mutex overlapping conditional obligations is already caught
// (TP) or is a real gap (FN). The recorded outcome on current code is TP — the
// current lowering DOES catch it (the unconditional mutex assertion fires
// regardless of the obligations' antecedent, and once W is satisfiable both
// actions are forced) — so the mutex-scope check is ALREADY COVERED and needs no detection
// code. The assertions below ENCODE that finding; if a future change regresses
// it (the band starts scoring FN), this test fails loudly, surfacing a newly
// opened gap. Skips when z3 is absent.
func TestMutexScopeMeasurement(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the measurement needs the live solver")
	}
	specs := Generate(2024, 16, mutexScopeOpts())
	rep := Score(specs, "")
	if rep.Specs == 0 || rep.Unscored != 0 {
		t.Fatalf("expected all specs scored, got %+v", rep)
	}
	c := rep.ByKind[KindContradiction]

	// RECORDED RESULT on current code: TP (already covered), not FN (a gap).
	caught := c.TP == len(specs) && c.FN == 0
	missed := c.TP == 0 && c.FN == len(specs)
	switch {
	case caught:
		t.Logf("MUTEX-SCOPE MEASUREMENT: TP=%d FN=%d recall=%.3f — the mutex-scope check ALREADY COVERED (unconditional mutex over conditional obligations is caught on current code)", c.TP, c.FN, c.Recall())
	case missed:
		t.Logf("MUTEX-SCOPE MEASUREMENT: TP=%d FN=%d recall=%.3f — the mutex-scope check is a REAL GAP (unconditional mutex over conditional obligations is missed on current code)", c.TP, c.FN, c.Recall())
	default:
		t.Logf("MUTEX-SCOPE MEASUREMENT: mixed result TP=%d FP=%d FN=%d", c.TP, c.FP, c.FN)
	}

	// The recorded expectation for the consuming task: TP (already covered). A
	// regression to FN flips the measurement and must fail.
	if !caught {
		t.Fatalf("mutex-scope band expected to be fully caught (TP=%d FN=0) on current code; got %+v — the recorded measurement (the mutex-scope check already covered) no longer holds", len(specs), c)
	}
	if c.FP != 0 {
		t.Errorf("mutex-scope band must not produce false positives, got FP=%d (%+v)", c.FP, c)
	}
}

// antonymOpts forces only the opt-in antonym contradiction flavor.
func antonymOpts() Options {
	return Options{
		DefectMix:            map[string]int{KindContradiction: 1},
		ContradictionFlavors: []string{flavorAntonym},
		MinFiller:            0,
		MaxFiller:            2,
	}
}

// TestAntonymIsOptInOnly pins that the antonym flavor is NEVER in the default
// eligible set: on current code it plants a contradiction the detector MISSES,
// so seeding it into the default mix would silently inject false negatives. It
// is reachable only via ContradictionFlavors.
func TestAntonymIsOptInOnly(t *testing.T) {
	for _, f := range allFlavors {
		if f == flavorAntonym {
			t.Fatalf("flavorAntonym must not be in allFlavors: %v", allFlavors)
		}
	}
	for _, s := range Generate(99, 10, antonymOpts()) {
		if s.Kind != KindContradiction {
			t.Fatalf("expected contradiction, got %s", s.Kind)
		}
	}
}

// TestAntonymPlantShape proves the load-bearing structure: the two planted
// halves share an IDENTICAL actor, an IDENTICAL When (antecedent), and carry the
// SAME modality, while their Action surfaces are a true-binary ANTONYM pair (the
// one varied axis). The gold is one contradiction citing BOTH paragraphs.
func TestAntonymPlantShape(t *testing.T) {
	specs := Generate(99, 16, antonymOpts())
	sawOblObl, sawProPro := false, false
	for _, s := range specs {
		if len(s.Expected) != 1 || s.Expected[0].Kind != KindContradiction {
			t.Fatalf("spec %s: want one contradiction gold, got %+v", s.Doc.SourceFile, s.Expected)
		}
		if n := len(s.Expected[0].SourceSpans); n != 2 {
			t.Fatalf("spec %s: gold must cite both paragraphs, got %d span(s)", s.Doc.SourceFile, n)
		}
		assertSpansMatchPlantedParagraphs(t, s)

		halves := plantedConstraints(t, s)
		if len(halves) != 2 {
			t.Fatalf("spec %s: expected 2 planted constraints, got %d", s.Doc.SourceFile, len(halves))
		}
		a, b := halves[0], halves[1]

		// SAME modality on both halves (that is what makes antonym verbs UNSAT).
		if a.Kind != b.Kind {
			t.Errorf("spec %s: antonym halves must share a modality, got %s / %s", s.Doc.SourceFile, a.Kind, b.Kind)
		}
		// Actor IDENTICAL on both halves.
		if a.Actor != b.Actor {
			t.Errorf("spec %s: actors differ: %q vs %q", s.Doc.SourceFile, a.Actor, b.Actor)
		}
		// When IDENTICAL and non-nil on both halves.
		if !reflect.DeepEqual(a.When, b.When) {
			t.Errorf("spec %s: When differs: %+v vs %+v", s.Doc.SourceFile, a.When, b.When)
		}
		if a.When == nil {
			t.Errorf("spec %s: antonym plant must carry a shared antecedent", s.Doc.SourceFile)
		}
		// Action surfaces are the exact antonym pair for the modality.
		pair := map[string]bool{a.Action: true, b.Action: true}
		switch a.Kind {
		case dsl.KindObligation:
			if !pair[antonymAccept] || !pair[antonymDeny] {
				t.Errorf("spec %s: obl×obl antonym must be {%q,%q}, got %q/%q", s.Doc.SourceFile, antonymAccept, antonymDeny, a.Action, b.Action)
			}
			sawOblObl = true
		case dsl.KindProhibition:
			if !pair[antonymAllow] || !pair[antonymBlock] {
				t.Errorf("spec %s: pro×pro antonym must be {%q,%q}, got %q/%q", s.Doc.SourceFile, antonymAllow, antonymBlock, a.Action, b.Action)
			}
			sawProPro = true
		default:
			t.Errorf("spec %s: unexpected antonym modality %s", s.Doc.SourceFile, a.Kind)
		}
	}
	if !sawOblObl || !sawProPro {
		t.Fatalf("seed draw must exercise both antonym variants; obl_obl=%v pro_pro=%v", sawOblObl, sawProPro)
	}
}

// TestAntonymVariantsAreTrueBinaryPairs documents the exact the antonym sign-fold contract:
// the two same-modality variants carry true-binary antonym verbs on the shared
// object, and they are exactly the obl×obl (accept/deny) and pro×pro
// (allow/block) shapes the settled truth table specifies.
func TestAntonymVariantsAreTrueBinaryPairs(t *testing.T) {
	byName := map[string]antonymVariant{}
	for _, v := range antonymVariants {
		byName[v.Name] = v
	}
	obl, ok := byName["obl_obl"]
	if !ok {
		t.Fatal("missing obl_obl variant")
	}
	if obl.Kind != dsl.KindObligation || obl.HalfAction != "accept request" || obl.HalfBAction != "deny request" {
		t.Errorf("obl_obl variant = %s %q/%q, want obligation \"accept request\"/\"deny request\"", obl.Kind, obl.HalfAction, obl.HalfBAction)
	}
	pro, ok := byName["pro_pro"]
	if !ok {
		t.Fatal("missing pro_pro variant")
	}
	if pro.Kind != dsl.KindProhibition || pro.HalfAction != "allow request" || pro.HalfBAction != "block request" {
		t.Errorf("pro_pro variant = %s %q/%q, want prohibition \"allow request\"/\"block request\"", pro.Kind, pro.HalfAction, pro.HalfBAction)
	}
	for _, v := range antonymVariants {
		if v.HalfAction == v.HalfBAction {
			t.Errorf("variant %s: antonym surfaces must differ", v.Name)
		}
	}
}

// TestAntonymBandRecoveredByAntonymFold is the antonym sign-fold RECALL gate. Before the antonym sign-fold
// this band scored recall 0.000 (lower.ensureBoolAct keyed "accept request" and
// "deny request" onto DISTINCT, unrelated Bools, so the antonymy was invisible
// and every plant solved SAT / scored a MISS). the antonym sign-fold (dsl.ResolveAntonym +
// the actLiteral sign-fold in lower) folds the true-binary antonym pair onto one
// representative Bool with opposing signs, so the two same-modality halves lower
// to a proposition and its negation under the shared antecedent: the block is
// UNSAT and the model-free scorer records every plant as a TRUE POSITIVE.
//
// The flip this test pins: recall 0.000 → 1.000, FP stays 0. Skips when z3 is
// absent.
func TestAntonymBandRecoveredByAntonymFold(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the recall gate needs the live solver")
	}
	specs := Generate(2024, 16, antonymOpts())
	rep := Score(specs, "")
	if rep.Specs == 0 || rep.Unscored != 0 {
		t.Fatalf("expected all specs scored, got %+v", rep)
	}
	c := rep.ByKind[KindContradiction]
	// Every plant is now RECOVERED: the antonym sign-fold closes the gap.
	if c.TP != len(specs) {
		t.Errorf("antonym band must score TP=%d after the antonym sign-fold, got TP=%d (%+v)", len(specs), c.TP, c)
	}
	if c.FN != 0 {
		t.Errorf("no antonym plant may MISS after the antonym sign-fold (FN=%d), want 0 (%+v)", c.FN, c)
	}
	if c.FP != 0 {
		t.Errorf("antonym band must still draw 0 FP, got FP=%d (%+v)", c.FP, c)
	}
	if r := c.Recall(); r != 1.0 {
		t.Errorf("antonym-band recall must be 1.000 after the antonym sign-fold, got %.3f (%+v)", r, c)
	}
	// Per-spec, the solver must confirm every plant now solves UNSAT (the
	// contradiction is recovered, not latent).
	for _, s := range specs {
		script := lower.Lower(s.Doc.Paragraphs)
		res, err := solve.Check(context.Background(), script, solve.Options{})
		if err != nil {
			t.Fatalf("spec %s: solve error: %v", s.Doc.SourceFile, err)
		}
		if res.Status != solve.StatusUnsat {
			t.Fatalf("spec %s: antonym plant solved %s, want unsat after the antonym sign-fold", s.Doc.SourceFile, res.Status)
		}
	}
}

// antonymCleanOpts forces only CLEAN specs with the antonym-consistent precision
// tripwires turned on.
func antonymCleanOpts() Options {
	return Options{
		DefectMix:            map[string]int{KindClean: 1},
		AntonymCleanControls: true,
		MinFiller:            0,
		MaxFiller:            2,
	}
}

// TestAntonymCleanControlsAreOptIn pins that the antonym-clean tripwires are NOT
// planted by default: a plain clean spec must not carry the antonym surfaces,
// while a spec generated with AntonymCleanControls must.
func TestAntonymCleanControlsAreOptIn(t *testing.T) {
	def := Generate(5, 12, Options{DefectMix: map[string]int{KindClean: 1}, MinFiller: 0, MaxFiller: 2})
	for _, s := range def {
		if specHasAction(s, antonymAccept) || specHasAction(s, antonymDenyCross) {
			t.Fatalf("spec %s: default clean spec must not carry antonym tripwire surfaces", s.Doc.SourceFile)
		}
	}
	on := Generate(5, 12, antonymCleanOpts())
	saw := false
	for _, s := range on {
		if specHasAction(s, antonymAccept) && specHasAction(s, antonymDenyCross) {
			saw = true
		}
	}
	if !saw {
		t.Fatal("AntonymCleanControls produced no tripwire surfaces; test vacuous")
	}
}

// TestAntonymCleanControlsShape proves the antonym-CONSISTENT tripwire structure
// — each shape deliberately breaks one condition of the contradiction truth
// table so an antonym-aware fold may never fire on it.
func TestAntonymCleanControlsShape(t *testing.T) {
	specs := Generate(5, 12, antonymCleanOpts())
	checked := 0
	for _, s := range specs {
		if s.Kind != KindClean {
			continue
		}
		checked++

		// Cross-modality shapes 1 & 2: prohibition(accept)+obligation(deny) and
		// obligation(accept)+prohibition(deny). Collect the modalities seen per
		// antonym verb so we can assert both polarities appear.
		acceptKinds := map[dsl.Kind]bool{}
		denyKinds := map[dsl.Kind]bool{}
		// Cross-object: a "deny payment" surface must appear (distinct object).
		sawCrossObject := false
		// Cross-actor: a "deny request" obligation by a NON-domain actor.
		sawCrossActor := false

		for _, p := range s.Doc.Paragraphs {
			for _, c := range p.Constraints {
				switch c.Action {
				case antonymAccept:
					acceptKinds[c.Kind] = true
				case antonymDeny:
					denyKinds[c.Kind] = true
					if c.Actor == antonymCrossActor2 && c.Kind == dsl.KindObligation {
						sawCrossActor = true
					}
				case antonymDenyCross:
					sawCrossObject = true
				}
			}
		}
		// accept appears as BOTH an obligation (shapes 2,3,4) and a prohibition
		// (shape 1); deny appears as BOTH an obligation (shape 1) and a
		// prohibition (shape 2).
		if !acceptKinds[dsl.KindObligation] || !acceptKinds[dsl.KindProhibition] {
			t.Errorf("spec %s: %q must appear as both obligation and prohibition, got %v", s.Doc.SourceFile, antonymAccept, acceptKinds)
		}
		if !denyKinds[dsl.KindObligation] || !denyKinds[dsl.KindProhibition] {
			t.Errorf("spec %s: %q must appear as both obligation and prohibition, got %v", s.Doc.SourceFile, antonymDeny, denyKinds)
		}
		if !sawCrossObject {
			t.Errorf("spec %s: cross-object control %q missing", s.Doc.SourceFile, antonymDenyCross)
		}
		if !sawCrossActor {
			t.Errorf("spec %s: cross-actor control (obligation %q by %q) missing", s.Doc.SourceFile, antonymDeny, antonymCrossActor2)
		}
		// The control plants NO gold — it is a clean spec.
		if len(s.Expected) != 0 {
			t.Errorf("spec %s: antonym-clean control must carry empty gold, got %+v", s.Doc.SourceFile, s.Expected)
		}
	}
	if checked == 0 {
		t.Fatal("no clean specs generated; test vacuous")
	}
}

// TestAntonymCleanControlsScoreZeroFP is the precision guarantee: with the
// antonym-consistent tripwires turned on, the detector must record ZERO false
// positives (and, being clean specs, zero TP and zero FN) on CURRENT code. This
// is the 0-FP baseline the antonym sign-fold must preserve: an antonym-aware fold that flips
// polarity on a same-(actor,object,When) antonym pair must NOT fire on these
// CROSS-modality / cross-object / cross-actor consistent shapes. Skips when z3
// is absent.
func TestAntonymCleanControlsScoreZeroFP(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the precision baseline needs the live solver")
	}
	specs := Generate(2024, 24, antonymCleanOpts())
	rep := Score(specs, "")
	if rep.Specs == 0 || rep.Unscored != 0 {
		t.Fatalf("expected all specs scored, got %+v", rep)
	}
	if rep.Overall.FP != 0 {
		t.Errorf("antonym-clean controls must score 0 FP on current code, got FP=%d (%+v)", rep.Overall.FP, rep.Overall)
	}
	if rep.Overall.TP != 0 || rep.Overall.FN != 0 {
		t.Errorf("clean controls carry no gold: want TP=0 FN=0, got TP=%d FN=%d", rep.Overall.TP, rep.Overall.FN)
	}
	// Each spec must independently solve SAT and draw no defect.
	for _, s := range specs {
		script := lower.Lower(s.Doc.Paragraphs)
		res, err := solve.Check(context.Background(), script, solve.Options{})
		if err != nil {
			t.Fatalf("spec %s: solve error: %v", s.Doc.SourceFile, err)
		}
		if res.Status != solve.StatusSat {
			t.Errorf("spec %s: antonym-clean control solved %s, want sat", s.Doc.SourceFile, res.Status)
		}
		if det := defect.Classify(s.Doc, res, script); len(det) != 0 {
			t.Errorf("spec %s: antonym-clean control drew defects %+v", s.Doc.SourceFile, det)
		}
	}
}

// specHasAction reports whether any constraint in the spec carries the given
// action surface.
func specHasAction(s Spec, action string) bool {
	for _, p := range s.Doc.Paragraphs {
		for _, c := range p.Constraints {
			if c.Action == action {
				return true
			}
		}
	}
	return false
}

// multiAntecedentOpts forces only the opt-in multi-antecedent contradiction
// flavor.
func multiAntecedentOpts() Options {
	return Options{
		DefectMix:            map[string]int{KindContradiction: 1},
		ContradictionFlavors: []string{flavorMultiAntecedent},
		MinFiller:            0,
		MaxFiller:            2,
	}
}

// TestMultiAntecedentIsOptInOnly pins that the multi-antecedent flavor is NEVER
// in the default eligible set: on current code it plants a contradiction the
// detector MISSES (each antecedent's check-block is evaluated alone, so the
// joint A∧B world that exposes the collision is never formed), so seeding it
// into the default mix would silently inject false negatives. It is reachable
// only via ContradictionFlavors.
func TestMultiAntecedentIsOptInOnly(t *testing.T) {
	for _, f := range allFlavors {
		if f == flavorMultiAntecedent {
			t.Fatalf("flavorMultiAntecedent must not be in allFlavors: %v", allFlavors)
		}
	}
	for _, s := range Generate(99, 10, multiAntecedentOpts()) {
		if s.Kind != KindContradiction {
			t.Fatalf("expected contradiction, got %s", s.Kind)
		}
	}
}

// TestMultiAntecedentPlantShape proves the load-bearing structure: the two
// planted halves share an IDENTICAL actor and an IDENTICAL Action and carry
// OPPOSED modalities (obligation vs prohibition), while their When antecedents
// gate on TWO DIFFERENT variables (multiAntVarA vs multiAntVarB) — so A and B
// are JOINTLY SATISFIABLE (not two values of one variable). The gold is one
// contradiction citing BOTH paragraphs.
func TestMultiAntecedentPlantShape(t *testing.T) {
	specs := Generate(99, 16, multiAntecedentOpts())
	for _, s := range specs {
		if len(s.Expected) != 1 || s.Expected[0].Kind != KindContradiction {
			t.Fatalf("spec %s: want one contradiction gold, got %+v", s.Doc.SourceFile, s.Expected)
		}
		if n := len(s.Expected[0].SourceSpans); n != 2 {
			t.Fatalf("spec %s: gold must cite both paragraphs, got %d span(s)", s.Doc.SourceFile, n)
		}
		assertSpansMatchPlantedParagraphs(t, s)

		halves := plantedConstraints(t, s)
		if len(halves) != 2 {
			t.Fatalf("spec %s: expected 2 planted constraints, got %d", s.Doc.SourceFile, len(halves))
		}
		a, b := halves[0], halves[1]

		// Opposed modalities — a genuine obligation-vs-prohibition contradiction.
		if !((a.Kind == dsl.KindObligation && b.Kind == dsl.KindProhibition) ||
			(a.Kind == dsl.KindProhibition && b.Kind == dsl.KindObligation)) {
			t.Errorf("spec %s: halves must be opposed modalities, got %s / %s", s.Doc.SourceFile, a.Kind, b.Kind)
		}
		// Actor and Action IDENTICAL on both halves.
		if a.Actor != b.Actor {
			t.Errorf("spec %s: actors differ: %q vs %q", s.Doc.SourceFile, a.Actor, b.Actor)
		}
		if a.Action != b.Action {
			t.Errorf("spec %s: actions differ: %q vs %q", s.Doc.SourceFile, a.Action, b.Action)
		}
		// Both halves are conditional.
		if a.When == nil || b.When == nil {
			t.Fatalf("spec %s: multi-antecedent plant must carry an antecedent on both halves", s.Doc.SourceFile)
		}
		// The two antecedents gate on DIFFERENT variables — jointly satisfiable.
		if a.When.Variable == b.When.Variable {
			t.Errorf("spec %s: multi-antecedent halves must gate on DIFFERENT variables (jointly satisfiable), both = %q", s.Doc.SourceFile, a.When.Variable)
		}
		// The antecedents are the documented (variable, op, value) pairs.
		if !antecedentIs(a.When, multiAntVarA, dsl.OpEq, multiAntValA) && !antecedentIs(a.When, multiAntVarB, dsl.OpEq, multiAntValB) {
			t.Errorf("spec %s: half A antecedent %+v is neither of the documented pairs", s.Doc.SourceFile, a.When)
		}
		if !antecedentIs(b.When, multiAntVarA, dsl.OpEq, multiAntValA) && !antecedentIs(b.When, multiAntVarB, dsl.OpEq, multiAntValB) {
			t.Errorf("spec %s: half B antecedent %+v is neither of the documented pairs", s.Doc.SourceFile, b.When)
		}
	}
}

// TestMultiAntecedentAntecedentsAreJointlySatisfiable pins the contract: the two
// antecedents range over DIFFERENT variables, each via ==, so A∧B is satisfiable
// — there is a world where role == admin AND mode == maintenance both hold, and
// in that world the obligation and prohibition genuinely collide. This is what
// makes the plant a real (currently-missed) contradiction rather than two
// disjoint rules.
func TestMultiAntecedentAntecedentsAreJointlySatisfiable(t *testing.T) {
	if multiAntVarA == multiAntVarB {
		t.Fatalf("multi-antecedent variables must DIFFER for joint satisfiability, both = %q", multiAntVarA)
	}
}

// TestMultiAntecedentScoresAsDetectedOnCurrentCode is the RECALL GATE for the
// multi-antecedent probe. It scores the multi-antecedent band and pins that EVERY
// plant is now DETECTED (recall 1.000, FP 0). The mechanism: lower.Lower emits, per
// candidate conflicting pair (same actor + act, opposite modality, different
// antecedents), a joint-satisfiability PROBE of A∧B over fresh probe-local
// variables; solve records the probe verdict in Result.PairProbes; and
// defect.classifyPairContradictions reports a contradiction citing BOTH
// paragraphs when the probe is SAT — the world where both antecedents hold is
// reachable, so the obligation/prohibition genuinely collide. Skips when z3 is
// absent.
func TestMultiAntecedentScoresAsDetectedOnCurrentCode(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the recall gate needs the live solver")
	}
	specs := Generate(2024, 16, multiAntecedentOpts())
	rep := Score(specs, "")
	if rep.Specs == 0 || rep.Unscored != 0 {
		t.Fatalf("expected all specs scored, got %+v", rep)
	}
	c := rep.ByKind[KindContradiction]
	// Every plant is now DETECTED — the gap the probe closes.
	if c.TP != len(specs) {
		t.Errorf("every multi-antecedent plant must be detected (TP=%d), want %d (%+v)", c.TP, len(specs), c)
	}
	if c.FN != 0 {
		t.Errorf("multi-antecedent band must miss nothing (FN=0), got FN=%d (%+v)", c.FN, c)
	}
	if c.FP != 0 {
		t.Errorf("multi-antecedent band must draw 0 FP, got FP=%d (%+v)", c.FP, c)
	}
	if r := c.Recall(); r != 1.0 {
		t.Errorf("multi-antecedent-band recall must be 1.000, got %.3f (%+v)", r, c)
	}
	// Per-spec, the contradiction surfaces via the pair PROBE (overall solve
	// status stays SAT — every ordinary block is satisfiable in isolation; the
	// conflict lives in a SAT A∧B probe, not an unsat core).
	for _, s := range specs {
		doc := canon.NormalizeActors(s.Doc)
		script := lower.Lower(doc.Paragraphs)
		res, err := solve.Check(context.Background(), script, solve.Options{})
		if err != nil {
			t.Fatalf("spec %s: solve error: %v", s.Doc.SourceFile, err)
		}
		if len(res.PairProbes) == 0 {
			t.Fatalf("spec %s: multi-antecedent plant emitted no pair probe", s.Doc.SourceFile)
		}
		anySat := false
		for _, p := range res.PairProbes {
			if p.Sat {
				anySat = true
			}
		}
		if !anySat {
			t.Fatalf("spec %s: no SAT pair probe — the jointly-satisfiable contradiction was not surfaced", s.Doc.SourceFile)
		}
		if det := defect.Classify(doc, res, script); len(det) == 0 {
			t.Fatalf("spec %s: multi-antecedent plant drew no defect", s.Doc.SourceFile)
		}
	}
}

// multiExclusiveCleanOpts forces only CLEAN specs with the mutually-exclusive
// antecedent precision tripwire turned on.
func multiExclusiveCleanOpts() Options {
	return Options{
		DefectMix:                           map[string]int{KindClean: 1},
		MutuallyExclusiveAntecedentControls: true,
		MinFiller:                           0,
		MaxFiller:                           2,
	}
}

// TestMutuallyExclusiveControlsAreOptIn pins that the mutually-exclusive
// tripwire is NOT planted by default: a plain clean spec must not carry the
// control action, while a spec generated with MutuallyExclusiveAntecedentControls
// must.
func TestMutuallyExclusiveControlsAreOptIn(t *testing.T) {
	def := Generate(5, 12, Options{DefectMix: map[string]int{KindClean: 1}, MinFiller: 0, MaxFiller: 2})
	for _, s := range def {
		if specHasAction(s, multiExclAction) {
			t.Fatalf("spec %s: default clean spec must not carry the mutually-exclusive tripwire action", s.Doc.SourceFile)
		}
	}
	on := Generate(5, 12, multiExclusiveCleanOpts())
	saw := false
	for _, s := range on {
		if specHasAction(s, multiExclAction) {
			saw = true
		}
	}
	if !saw {
		t.Fatal("MutuallyExclusiveAntecedentControls produced no tripwire action; test vacuous")
	}
}

// TestMutuallyExclusiveControlsShape proves the tripwire structure: an obligation
// and a prohibition on the SAME actor + SAME action (multiExclAction) gated on
// the SAME variable (multiExclVar) at TWO DIFFERENT values (multiExclValOpen vs
// multiExclValClosed) — MUTUALLY EXCLUSIVE antecedents that can never both hold.
// The control plants NO gold.
func TestMutuallyExclusiveControlsShape(t *testing.T) {
	specs := Generate(5, 12, multiExclusiveCleanOpts())
	checked := 0
	for _, s := range specs {
		if s.Kind != KindClean {
			continue
		}
		checked++

		var oblWhen, proWhen *dsl.Condition
		var oblActor, proActor string
		for _, p := range s.Doc.Paragraphs {
			for _, c := range p.Constraints {
				if c.Action != multiExclAction {
					continue
				}
				switch c.Kind {
				case dsl.KindObligation:
					oblWhen = c.When
					oblActor = c.Actor
				case dsl.KindProhibition:
					proWhen = c.When
					proActor = c.Actor
				}
			}
		}

		if oblWhen == nil || proWhen == nil {
			t.Fatalf("spec %s: mutually-exclusive control must carry both an obligation and a prohibition on %q", s.Doc.SourceFile, multiExclAction)
		}
		// SAME actor on both halves.
		if oblActor != proActor {
			t.Errorf("spec %s: mutually-exclusive control halves must share an actor, got %q vs %q", s.Doc.SourceFile, oblActor, proActor)
		}
		// SAME variable, == on both, but DIFFERENT values — mutually exclusive.
		if oblWhen.Variable != multiExclVar || proWhen.Variable != multiExclVar {
			t.Errorf("spec %s: both antecedents must gate on %q, got %q / %q", s.Doc.SourceFile, multiExclVar, oblWhen.Variable, proWhen.Variable)
		}
		if oblWhen.Op != dsl.OpEq || proWhen.Op != dsl.OpEq {
			t.Errorf("spec %s: both antecedents must be == comparisons, got %s / %s", s.Doc.SourceFile, oblWhen.Op, proWhen.Op)
		}
		if oblWhen.Value == proWhen.Value {
			t.Errorf("spec %s: mutually-exclusive antecedents must carry DIFFERENT values, both = %q", s.Doc.SourceFile, oblWhen.Value)
		}
		if oblWhen.Value != multiExclValOpen && oblWhen.Value != multiExclValClosed {
			t.Errorf("spec %s: obligation value %q is neither documented value", s.Doc.SourceFile, oblWhen.Value)
		}
		if proWhen.Value != multiExclValOpen && proWhen.Value != multiExclValClosed {
			t.Errorf("spec %s: prohibition value %q is neither documented value", s.Doc.SourceFile, proWhen.Value)
		}

		if len(s.Expected) != 0 {
			t.Errorf("spec %s: mutually-exclusive control must carry empty gold, got %+v", s.Doc.SourceFile, s.Expected)
		}
	}
	if checked == 0 {
		t.Fatal("no clean specs generated; test vacuous")
	}
}

// TestMutuallyExclusiveControlsScoreZeroFP is the PRECISION TRIPWIRE: with the
// mutually-exclusive antecedent controls turned on, the detector must record
// ZERO false positives (and, being clean specs, zero TP and zero FN) on CURRENT
// code. The two rules never co-apply (state == open and state == closed cannot
// both hold), so the obligation and prohibition are NOT a contradiction. This is
// the 0-FP baseline the multi-antecedent probe must preserve: a detector that
// flags it has ignored antecedent satisfiability. Skips when z3 is absent.
func TestMutuallyExclusiveControlsScoreZeroFP(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the precision baseline needs the live solver")
	}
	specs := Generate(2024, 24, multiExclusiveCleanOpts())
	rep := Score(specs, "")
	if rep.Specs == 0 || rep.Unscored != 0 {
		t.Fatalf("expected all specs scored, got %+v", rep)
	}
	if rep.Overall.FP != 0 {
		t.Errorf("mutually-exclusive controls must score 0 FP on current code, got FP=%d (%+v)", rep.Overall.FP, rep.Overall)
	}
	if rep.Overall.TP != 0 || rep.Overall.FN != 0 {
		t.Errorf("clean controls carry no gold: want TP=0 FN=0, got TP=%d FN=%d", rep.Overall.TP, rep.Overall.FN)
	}
	// Each spec must independently solve SAT and draw no defect — the
	// mutually-exclusive antecedents keep the obligation/prohibition pair clean.
	for _, s := range specs {
		script := lower.Lower(s.Doc.Paragraphs)
		res, err := solve.Check(context.Background(), script, solve.Options{})
		if err != nil {
			t.Fatalf("spec %s: solve error: %v", s.Doc.SourceFile, err)
		}
		if res.Status != solve.StatusSat {
			t.Errorf("spec %s: mutually-exclusive control solved %s, want sat", s.Doc.SourceFile, res.Status)
		}
		if det := defect.Classify(s.Doc, res, script); len(det) != 0 {
			t.Errorf("spec %s: mutually-exclusive control drew defects %+v", s.Doc.SourceFile, det)
		}
	}
}

// antecedentIs reports whether a Condition matches the given (variable, op,
// value) triple.
func antecedentIs(c *dsl.Condition, variable string, op dsl.Op, value string) bool {
	return c != nil && c.Variable == variable && c.Op == op && c.Value == value
}

// --- helpers ---

// plantedConstraints returns the constraints carried by the paragraphs the
// spec's (single) gold defect cites, looked up by start line.
func plantedConstraints(t *testing.T, s Spec) []dsl.Constraint {
	t.Helper()
	lineToPara := map[int]dsl.Paragraph{}
	for _, p := range s.Doc.Paragraphs {
		lineToPara[p.StartLine] = p
	}
	var out []dsl.Constraint
	for _, sp := range s.Expected[0].SourceSpans {
		p, ok := lineToPara[sp.StartLine]
		if !ok {
			t.Fatalf("spec %s: gold span at line %d has no paragraph", s.Doc.SourceFile, sp.StartLine)
		}
		out = append(out, p.Constraints...)
	}
	return out
}

// assertSpansMatchPlantedParagraphs checks every gold span resolves to a real
// paragraph in the document at the matching line (the property emit.go honours).
func assertSpansMatchPlantedParagraphs(t *testing.T, s Spec) {
	t.Helper()
	lineToPara := map[int]dsl.Paragraph{}
	for _, p := range s.Doc.Paragraphs {
		lineToPara[p.StartLine] = p
	}
	for _, gd := range s.Expected {
		for _, sp := range gd.SourceSpans {
			if sp.File != s.Doc.SourceFile {
				t.Errorf("spec %s: gold span file %q != doc file %q", s.Doc.SourceFile, sp.File, s.Doc.SourceFile)
			}
			p, ok := lineToPara[sp.StartLine]
			if !ok {
				t.Errorf("spec %s: gold span at line %d has no paragraph", s.Doc.SourceFile, sp.StartLine)
				continue
			}
			if sp.EndLine != p.EndLine {
				t.Errorf("spec %s: gold span end %d != paragraph end %d", s.Doc.SourceFile, sp.EndLine, p.EndLine)
			}
			if len(p.Constraints) == 0 {
				t.Errorf("spec %s: gold span at line %d points at a paragraph with no constraints", s.Doc.SourceFile, sp.StartLine)
			}
		}
	}
}

// planted returns the paragraph hashes the gold defect's spans point at, looked
// up in the spec's document by start line. Used to compare gold-vs-detected
// paragraph sets.
func (g GoldDefect) planted(s Spec) []string {
	lineToHash := map[int]string{}
	for _, p := range s.Doc.Paragraphs {
		lineToHash[p.StartLine] = p.Hash
	}
	var out []string
	for _, sp := range g.SourceSpans {
		if h, ok := lineToHash[sp.StartLine]; ok {
			out = append(out, h)
		}
	}
	return out
}

func filterKind(defects []defect.Defect, kind defect.Kind) []defect.Defect {
	var out []defect.Defect
	for _, d := range defects {
		if d.Kind == kind {
			out = append(out, d)
		}
	}
	return out
}
