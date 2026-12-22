package stability

import (
	"reflect"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// para is a tiny helper building a paragraph with a hash and a marker stored in
// Text, so fake detectors can branch on which sample was chosen.
func para(hash, marker string) dsl.Paragraph {
	return dsl.Paragraph{Hash: hash, Text: marker}
}

// TestResample_Determinism asserts that two calls with identical inputs and the
// same seed produce identical output (deep-equal). The detector here returns a
// defect whose hash set echoes the chosen samples' markers, so any drift in the
// sampling sequence would change the output.
func TestResample_Determinism(t *testing.T) {
	samples := map[string][]dsl.Paragraph{
		"a": {para("a", "a1"), para("a", "a2"), para("a", "a3")},
		"b": {para("b", "b1"), para("b", "b2")},
	}
	order := []string{"a", "b"}
	detect := func(ps []dsl.Paragraph) []defect.Defect {
		hashes := make([]string, 0, len(ps))
		for _, p := range ps {
			hashes = append(hashes, p.Text) // echo the chosen marker
		}
		return []defect.Defect{{Kind: defect.KindGap, ParagraphHashes: hashes}}
	}

	first := Resample(samples, order, 20, 42, detect)
	second := Resample(samples, order, 20, 42, detect)

	if !reflect.DeepEqual(first, second) {
		t.Fatalf("same seed+inputs produced different output:\n first:  %+v\n second: %+v", first, second)
	}
	if len(first) == 0 {
		t.Fatal("expected at least one defect from the determinism run")
	}
}

// TestResample_FragileDefect: a detector emits a contradiction only when a
// specific sample ("a2") is chosen for paragraph "a". Across many rounds the
// defect appears in some but not all, so survival is strictly between 0 and 1,
// and the stamped tier matches TierForStability for that survival.
func TestResample_FragileDefect(t *testing.T) {
	samples := map[string][]dsl.Paragraph{
		"a": {para("a", "a1"), para("a", "a2")},
	}
	order := []string{"a"}
	detect := func(ps []dsl.Paragraph) []defect.Defect {
		for _, p := range ps {
			if p.Hash == "a" && p.Text == "a2" {
				return []defect.Defect{{Kind: defect.KindContradiction, ParagraphHashes: []string{"a"}}}
			}
		}
		return nil
	}

	rounds := 200
	got := Resample(samples, order, rounds, 7, detect)
	if len(got) != 1 {
		t.Fatalf("expected exactly one fragile defect, got %d: %+v", len(got), got)
	}
	d := got[0]
	if d.AgreementRatio <= 0.0 || d.AgreementRatio >= 1.0 {
		t.Fatalf("expected survival strictly in (0,1), got %v", d.AgreementRatio)
	}
	wantTier := defect.TierForStability(defect.KindContradiction, d.AgreementRatio)
	if d.Confidence != wantTier {
		t.Fatalf("tier mismatch: survival=%v Confidence=%q want=%q", d.AgreementRatio, d.Confidence, wantTier)
	}
}

// TestResample_AlwaysPresent: a defect the detector returns every round has
// survival 1.0 and the full-survival tier. With a single-sample hash the pick
// is forced, so the contradiction fires on every round.
func TestResample_AlwaysPresent(t *testing.T) {
	samples := map[string][]dsl.Paragraph{
		"x": {para("x", "only")},
	}
	order := []string{"x"}
	detect := func(ps []dsl.Paragraph) []defect.Defect {
		return []defect.Defect{{Kind: defect.KindContradiction, ParagraphHashes: []string{"x"}}}
	}

	got := Resample(samples, order, 50, 1, detect)
	if len(got) != 1 {
		t.Fatalf("expected one always-present defect, got %d: %+v", len(got), got)
	}
	d := got[0]
	if d.AgreementRatio != 1.0 {
		t.Fatalf("expected survival 1.0, got %v", d.AgreementRatio)
	}
	if d.Confidence != defect.TierForStability(defect.KindContradiction, 1.0) {
		t.Fatalf("expected tier %q, got %q", defect.TierForStability(defect.KindContradiction, 1.0), d.Confidence)
	}
	if d.Confidence != defect.TierHigh {
		t.Fatalf("contradiction at survival 1.0 should be high tier, got %q", d.Confidence)
	}
}

// TestResample_NonPositiveRounds: rounds <= 0 returns nil regardless of inputs.
func TestResample_NonPositiveRounds(t *testing.T) {
	samples := map[string][]dsl.Paragraph{"a": {para("a", "a1")}}
	order := []string{"a"}
	detect := func(ps []dsl.Paragraph) []defect.Defect {
		return []defect.Defect{{Kind: defect.KindGap, ParagraphHashes: []string{"a"}}}
	}
	for _, rounds := range []int{0, -1, -100} {
		if got := Resample(samples, order, rounds, 0, detect); got != nil {
			t.Fatalf("rounds=%d: expected nil, got %+v", rounds, got)
		}
	}
}

// TestResample_AbsentHashSkipped: a hash listed in order but missing/empty in
// samplesByHash contributes no paragraph. The detector records how many
// paragraphs it saw; it must never see the absent hashes.
func TestResample_AbsentHashSkipped(t *testing.T) {
	samples := map[string][]dsl.Paragraph{
		"present": {para("present", "p1")},
		"empty":   {}, // present key, empty slice
	}
	order := []string{"missing", "present", "empty"}
	var sawCount int
	var sawMissing, sawEmpty bool
	detect := func(ps []dsl.Paragraph) []defect.Defect {
		sawCount = len(ps)
		for _, p := range ps {
			if p.Hash == "missing" {
				sawMissing = true
			}
			if p.Hash == "empty" {
				sawEmpty = true
			}
		}
		return nil
	}
	Resample(samples, order, 1, 0, detect)
	if sawCount != 1 {
		t.Fatalf("expected detector to see 1 paragraph, saw %d", sawCount)
	}
	if sawMissing || sawEmpty {
		t.Fatalf("absent/empty hashes leaked into paragraphs (missing=%v empty=%v)", sawMissing, sawEmpty)
	}
}
