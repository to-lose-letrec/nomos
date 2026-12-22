package ambiguity

import (
	"reflect"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lift"
)

// ambiguity_test.go locks the read-only general-ambiguity-via-sampling prober
// with PERMANENT, DETERMINISTIC unit tests.
// It NEVER relies on a live model: every fixture constructs the retained samples
// directly as map[hash][]dsl.Paragraph, exactly the shape lift.LiftResult.Samples
// carries, so the clustering rule and the support floor K=ceil(N/3)
// are pinned independently of any LLM. The end-to-end read-only / inert / CI-gate
// behaviour is locked separately in cmd/nomos and internal/report.

// --- fixture builders: construct varied samples by structural signature ---

const probeHash = "p_ambiguous_paragraph_hash_0000000000000000000000000000000000"

// obligation builds a sample paragraph carrying a single obligation on action.
func obligationSample(action string) dsl.Paragraph {
	return dsl.Paragraph{
		Hash: probeHash, StartLine: 1, EndLine: 1, Text: "the client retries on a fatal error",
		Constraints: []dsl.Constraint{{
			ID: probeHash + ":0", Kind: dsl.KindObligation, Actor: "client", Action: action,
			When: &dsl.Condition{Variable: "error", Op: dsl.OpEq, Value: "fatal"},
		}},
	}
}

// prohibition builds a sample carrying a single prohibition on action (same
// actor/guard as obligationSample, so ONLY the kind differs).
func prohibitionSample(action string) dsl.Paragraph {
	return dsl.Paragraph{
		Hash: probeHash, StartLine: 1, EndLine: 1, Text: "the client retries on a fatal error",
		Constraints: []dsl.Constraint{{
			ID: probeHash + ":0", Kind: dsl.KindProhibition, Actor: "client", Action: action,
			When: &dsl.Condition{Variable: "error", Op: dsl.OpEq, Value: "fatal"},
		}},
	}
}

// guardedObligation builds an obligation whose guard value differs (action and
// kind held constant), so the ONLY divergent axis is the guard (When).
func guardedObligation(value string) dsl.Paragraph {
	return dsl.Paragraph{
		Hash: probeHash, StartLine: 1, EndLine: 1, Text: "the client retries when error is X",
		Constraints: []dsl.Constraint{{
			ID: probeHash + ":0", Kind: dsl.KindObligation, Actor: "client", Action: "retry",
			When: &dsl.Condition{Variable: "error", Op: dsl.OpEq, Value: value},
		}},
	}
}

// repeat returns n copies of p (one signature, n samples).
func repeat(p dsl.Paragraph, n int) []dsl.Paragraph {
	out := make([]dsl.Paragraph, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, p)
	}
	return out
}

// concat joins sample slices into one retained set for a paragraph.
func concat(groups ...[]dsl.Paragraph) []dsl.Paragraph {
	var out []dsl.Paragraph
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}

// probeOne is the single-paragraph harness: a one-paragraph doc whose hash keys
// the supplied samples, returning the probe output.
func probeOne(samples []dsl.Paragraph) []Question {
	doc := dsl.Document{
		SchemaVersion: dsl.SchemaVersion, SourceFile: "spec.md",
		Paragraphs: []dsl.Paragraph{{Hash: probeHash, StartLine: 1, EndLine: 1, Text: "x"}},
	}
	return Probe(doc, map[string][]dsl.Paragraph{probeHash: samples})
}

// ---------------------------------------------------------------------------
// 1. FIRES on >=2 stable readings.
// ---------------------------------------------------------------------------

// TestProbeFiresOnKindDispersion is the canonical ambiguity case:
// N=6, three samples lifting an obligation and three a prohibition of the SAME
// act — the same prose two developers read oppositely — fires exactly one
// question with two readings of support {3,3} and DisagreeAxis "kind".
func TestProbeFiresOnKindDispersion(t *testing.T) {
	samples := concat(
		repeat(obligationSample("retry"), 3),
		repeat(prohibitionSample("retry"), 3),
	)
	qs := probeOne(samples)

	if len(qs) != 1 {
		t.Fatalf("want exactly 1 ambiguity question, got %d: %+v", len(qs), qs)
	}
	q := qs[0]
	if q.ParagraphHash != probeHash {
		t.Errorf("ParagraphHash = %q, want %q", q.ParagraphHash, probeHash)
	}
	if q.SampleCount != 6 {
		t.Errorf("SampleCount = %d, want 6 (N)", q.SampleCount)
	}
	if len(q.Readings) != 2 {
		t.Fatalf("want 2 readings, got %d: %+v", len(q.Readings), q.Readings)
	}
	if q.Readings[0].Support != 3 || q.Readings[1].Support != 3 {
		t.Errorf("reading supports = {%d,%d}, want {3,3}", q.Readings[0].Support, q.Readings[1].Support)
	}
	if q.DisagreeAxis != "kind" {
		t.Errorf("DisagreeAxis = %q, want %q (obligation vs prohibition)", q.DisagreeAxis, "kind")
	}
}

// TestProbeFiresOnActionDispersion locks the second case: same kind, DIFFERENT
// action surface → fires with axis "action". This proves the whole-set signature
// folds in the action axis and the labeler localizes it.
func TestProbeFiresOnActionDispersion(t *testing.T) {
	samples := concat(
		repeat(obligationSample("retry"), 3),
		repeat(obligationSample("resend"), 3),
	)
	qs := probeOne(samples)

	if len(qs) != 1 {
		t.Fatalf("want exactly 1 ambiguity question, got %d: %+v", len(qs), qs)
	}
	if got := qs[0].DisagreeAxis; got != "action" {
		t.Errorf("DisagreeAxis = %q, want %q (same kind, different action surface)", got, "action")
	}
	if len(qs[0].Readings) != 2 {
		t.Errorf("want 2 readings, got %d", len(qs[0].Readings))
	}
}

// TestProbeFiresOnGuardDispersion proves a guard (When-antecedent) divergence —
// same kind, same action, different guard value — fires with axis "guard".
func TestProbeFiresOnGuardDispersion(t *testing.T) {
	samples := concat(
		repeat(guardedObligation("fatal"), 3),
		repeat(guardedObligation("transient"), 3),
	)
	qs := probeOne(samples)

	if len(qs) != 1 {
		t.Fatalf("want exactly 1 ambiguity question, got %d: %+v", len(qs), qs)
	}
	if got := qs[0].DisagreeAxis; got != "guard" {
		t.Errorf("DisagreeAxis = %q, want %q (different When antecedent)", got, "guard")
	}
}

// TestProbeFiresTwoVsOneAtN3 locks the small-sample case: at N=3, K=ceil(3/3)=1,
// a genuine 2-vs-1 split IS ambiguity at this sample size (both clusters meet the
// floor of 1) and fires. This is the boundary the canonical --lift-samples 3 sits on.
func TestProbeFiresTwoVsOneAtN3(t *testing.T) {
	samples := concat(
		repeat(obligationSample("retry"), 2),
		repeat(prohibitionSample("retry"), 1),
	)
	qs := probeOne(samples)
	if len(qs) != 1 {
		t.Fatalf("N=3 {2,1} (K=1) must fire, got %d questions: %+v", len(qs), qs)
	}
	if qs[0].Readings[0].Support != 2 || qs[0].Readings[1].Support != 1 {
		t.Errorf("supports = {%d,%d}, want {2,1}", qs[0].Readings[0].Support, qs[0].Readings[1].Support)
	}
}

// TestProbeFiresThreeWaySplit locks the three-qualifying-cluster case: N=9,
// readings {3,3,3}, K=3 — all three meet the floor, so the question carries
// three readings. (5 distinct qualifying readings are structurally impossible:
// 5*ceil(N/3) > N for all N, so MaxReadings=4 is a defensive, never-hit cap.)
func TestProbeFiresThreeWaySplit(t *testing.T) {
	samples := concat(
		repeat(obligationSample("retry"), 3),
		repeat(prohibitionSample("retry"), 3),
		repeat(obligationSample("resend"), 3),
	)
	qs := probeOne(samples)
	if len(qs) != 1 {
		t.Fatalf("N=9 {3,3,3} must fire once, got %d: %+v", len(qs), qs)
	}
	if len(qs[0].Readings) != 3 {
		t.Errorf("want 3 readings for a {3,3,3} split, got %d", len(qs[0].Readings))
	}
	for i, r := range qs[0].Readings {
		if r.Support != 3 {
			t.Errorf("reading %d support = %d, want 3", i, r.Support)
		}
	}
}

// TestProbeReadingCarriesCanonicalConstraints proves each Reading exposes the
// canonical constraint set for its cluster (so the report can render the
// structure each reading implies), matching lift.CanonicaliseConstraints of a
// member sample.
func TestProbeReadingCarriesCanonicalConstraints(t *testing.T) {
	oblig := obligationSample("retry")
	samples := concat(repeat(oblig, 3), repeat(prohibitionSample("retry"), 3))
	qs := probeOne(samples)
	if len(qs) != 1 {
		t.Fatalf("want 1 question, got %d", len(qs))
	}
	// The dominant reading (support-desc, then signature-asc) must carry a
	// canonical, non-empty constraint set.
	for _, r := range qs[0].Readings {
		if len(r.Constraints) == 0 {
			t.Errorf("reading %q carries no constraints", r.Signature)
		}
	}
	// The signature on each reading must be the EXACT whole-set signature the
	// agreement gate would compute — the shared equivalence.
	wantSig := lift.WholeSetSignature(oblig)
	var found bool
	for _, r := range qs[0].Readings {
		if r.Signature == wantSig {
			found = true
		}
	}
	if !found {
		t.Errorf("no reading carries the obligation's whole-set signature %q; got %+v", wantSig, qs[0].Readings)
	}
}

// ---------------------------------------------------------------------------
// 2. SILENT on clear.
// ---------------------------------------------------------------------------

// TestProbeSilentOnSingleSignature locks the do-no-harm case: N=5 samples
// that all canonicalize to ONE whole-set signature produce one cluster, so the
// >=2-clusters-with-support-K rule is false and NO question fires. This is the
// "with identical samples it raises 0 questions" guarantee at the unit level.
func TestProbeSilentOnSingleSignature(t *testing.T) {
	qs := probeOne(repeat(obligationSample("retry"), 5))
	if len(qs) != 0 {
		t.Errorf("a single-signature paragraph must be silent, got %d questions: %+v", len(qs), qs)
	}
}

// TestProbeSilentOnByteIdenticalSamples is the temp-0 / deterministic-model case:
// the SAME paragraph value repeated is one cluster → silent (no special-casing).
func TestProbeSilentOnByteIdenticalSamples(t *testing.T) {
	one := prohibitionSample("retry")
	qs := probeOne([]dsl.Paragraph{one, one, one, one, one, one})
	if len(qs) != 0 {
		t.Errorf("byte-identical samples must be silent, got %d: %+v", len(qs), qs)
	}
}

// ---------------------------------------------------------------------------
// 3. NOISE-SAFE (the precision crux.3 — the single most important test).
// ---------------------------------------------------------------------------

// TestProbeSilentOnOutlierN6 locks the precision floor: N=6, readings {5,1},
// K=ceil(6/3)=2. The lone outlier (support 1 < 2) is suppressed → fewer than two
// QUALIFYING clusters → NO question. A single one-off lift drift must never fire.
func TestProbeSilentOnOutlierN6(t *testing.T) {
	samples := concat(
		repeat(obligationSample("retry"), 5),
		repeat(prohibitionSample("retry"), 1),
	)
	qs := probeOne(samples)
	if len(qs) != 0 {
		t.Errorf("N=6 {5,1} (K=2) must NOT fire (outlier rejection), got %d: %+v", len(qs), qs)
	}
}

// TestProbeSilentOnTwoOutliersN9 extends the precision floor: N=9, {7,1,1},
// K=ceil(9/3)=3. Two distinct singleton outliers each have support 1 < 3, so
// only the dominant cluster qualifies → NO question.
func TestProbeSilentOnTwoOutliersN9(t *testing.T) {
	samples := concat(
		repeat(obligationSample("retry"), 7),
		repeat(prohibitionSample("retry"), 1),
		repeat(obligationSample("resend"), 1),
	)
	qs := probeOne(samples)
	if len(qs) != 0 {
		t.Errorf("N=9 {7,1,1} (K=3) must NOT fire, got %d: %+v", len(qs), qs)
	}
}

// TestProbeFiresWhenSecondClusterReachesFloor is the precision floor's other
// edge: N=6, {4,2}, K=2 — the second cluster's support (2) MEETS the floor, so
// it fires. This pins that K rejects support<K but admits support==K.
func TestProbeFiresWhenSecondClusterReachesFloor(t *testing.T) {
	samples := concat(
		repeat(obligationSample("retry"), 4),
		repeat(prohibitionSample("retry"), 2),
	)
	qs := probeOne(samples)
	if len(qs) != 1 {
		t.Fatalf("N=6 {4,2} (K=2) must fire (support==K qualifies), got %d: %+v", len(qs), qs)
	}
}

// ---------------------------------------------------------------------------
// 3b. MinSamples gate (N < MinSamples → silent).
// ---------------------------------------------------------------------------

// TestProbeSilentBelowMinSamples proves the explicit N>=MinSamples floor: at
// N=2 a {1,1} split would have K=ceil(2/3)=1 and two qualifying singletons, so
// without the separate MinSamples gate it WOULD fire — the gate is what stops it.
func TestProbeSilentBelowMinSamples(t *testing.T) {
	samples := concat(
		repeat(obligationSample("retry"), 1),
		repeat(prohibitionSample("retry"), 1),
	)
	if MinSamples != 3 {
		t.Fatalf("test assumes MinSamples==3, got %d", MinSamples)
	}
	qs := probeOne(samples)
	if len(qs) != 0 {
		t.Errorf("N=2 must be silent (below MinSamples), got %d: %+v", len(qs), qs)
	}
}

// TestProbeSilentOnSingleSample locks N=1 → silent (one sample, no dispersion).
func TestProbeSilentOnSingleSample(t *testing.T) {
	qs := probeOne(repeat(obligationSample("retry"), 1))
	if len(qs) != 0 {
		t.Errorf("N=1 must be silent, got %d: %+v", len(qs), qs)
	}
}

// ---------------------------------------------------------------------------
// 4. No-samples / empty-map degenerate cases.
// ---------------------------------------------------------------------------

// TestProbeNilOnEmptyMap proves the cache-starvation / off path: an empty
// samplesByHash (cache hit, or RetainSamples off) yields no questions — the
// design's "no retained samples → nothing to cluster".
func TestProbeNilOnEmptyMap(t *testing.T) {
	doc := dsl.Document{Paragraphs: []dsl.Paragraph{{Hash: probeHash}}}
	if qs := Probe(doc, map[string][]dsl.Paragraph{}); qs != nil {
		t.Errorf("empty samplesByHash must yield nil, got %+v", qs)
	}
	if qs := Probe(doc, nil); qs != nil {
		t.Errorf("nil samplesByHash must yield nil, got %+v", qs)
	}
}

// TestProbeSilentWhenHashAbsent proves a paragraph with no entry in
// samplesByHash contributes nothing (a different paragraph's samples must not
// leak across hashes).
func TestProbeSilentWhenHashAbsent(t *testing.T) {
	doc := dsl.Document{Paragraphs: []dsl.Paragraph{{Hash: "unrelated_hash"}}}
	samples := map[string][]dsl.Paragraph{probeHash: concat(
		repeat(obligationSample("retry"), 3), repeat(prohibitionSample("retry"), 3),
	)}
	if qs := Probe(doc, samples); len(qs) != 0 {
		t.Errorf("paragraph absent from samplesByHash must be silent, got %+v", qs)
	}
}

// ---------------------------------------------------------------------------
// 5. Determinism + ordering + document order + read-only.
// ---------------------------------------------------------------------------

// TestProbeDeterministic locks the load-bearing CI property: identical samples
// produce byte-identical questions across independent calls (cluster selection
// is sorted, so order is fixed).
func TestProbeDeterministic(t *testing.T) {
	build := func() []Question {
		return probeOne(concat(
			repeat(obligationSample("retry"), 3),
			repeat(prohibitionSample("retry"), 3),
		))
	}
	first := build()
	second := build()
	if !reflect.DeepEqual(first, second) {
		t.Errorf("Probe is non-deterministic:\nfirst  = %+v\nsecond = %+v", first, second)
	}
}

// TestProbeReadingsSortedSupportDesc proves the readings are ordered
// support-descending (then signature-ascending): the dominant reading
// comes first so the report's first side is the plurality structure.
func TestProbeReadingsSortedSupportDesc(t *testing.T) {
	samples := concat(
		repeat(obligationSample("retry"), 2),
		repeat(prohibitionSample("retry"), 4),
	)
	qs := probeOne(samples)
	if len(qs) != 1 {
		t.Fatalf("want 1 question, got %d", len(qs))
	}
	if qs[0].Readings[0].Support < qs[0].Readings[1].Support {
		t.Errorf("readings not support-descending: {%d,%d}", qs[0].Readings[0].Support, qs[0].Readings[1].Support)
	}
	if qs[0].Readings[0].Support != 4 {
		t.Errorf("dominant reading support = %d, want 4", qs[0].Readings[0].Support)
	}
}

// TestProbeWalksDocumentOrder proves Probe emits questions in document-paragraph
// order (determinism) — two dispersing paragraphs surface in the order
// they appear in doc.Paragraphs.
func TestProbeWalksDocumentOrder(t *testing.T) {
	const hashA = "aaaa_paragraph_hash_000000000000000000000000000000000000000000"
	const hashB = "bbbb_paragraph_hash_000000000000000000000000000000000000000000"
	mk := func(h string) []dsl.Paragraph {
		o := obligationSample("retry")
		p := prohibitionSample("retry")
		o.Hash, p.Hash = h, h
		return concat(repeat(o, 3), repeat(p, 3))
	}
	doc := dsl.Document{Paragraphs: []dsl.Paragraph{
		{Hash: hashA, Text: "A"}, {Hash: hashB, Text: "B"},
	}}
	qs := Probe(doc, map[string][]dsl.Paragraph{hashA: mk(hashA), hashB: mk(hashB)})
	if len(qs) != 2 {
		t.Fatalf("want 2 questions (both paragraphs disperse), got %d: %+v", len(qs), qs)
	}
	if qs[0].ParagraphHash != hashA || qs[1].ParagraphHash != hashB {
		t.Errorf("questions not in document order: got [%s, %s], want [%s, %s]",
			qs[0].ParagraphHash, qs[1].ParagraphHash, hashA, hashB)
	}
}

// TestProbeReadOnlyDoesNotMutateInputs proves the READ-ONLY invariant at the
// prober boundary: Probe never mutates doc.Paragraphs or the samples slices it
// is handed (it only reads them to cluster).
func TestProbeReadOnlyDoesNotMutateInputs(t *testing.T) {
	samples := concat(
		repeat(obligationSample("retry"), 3),
		repeat(prohibitionSample("retry"), 3),
	)
	samplesCopy := make([]dsl.Paragraph, len(samples))
	copy(samplesCopy, samples)
	doc := dsl.Document{Paragraphs: []dsl.Paragraph{{Hash: probeHash, Text: "x"}}}
	docCopy := dsl.Document{Paragraphs: []dsl.Paragraph{{Hash: probeHash, Text: "x"}}}

	_ = Probe(doc, map[string][]dsl.Paragraph{probeHash: samples})

	if !reflect.DeepEqual(samples, samplesCopy) {
		t.Errorf("Probe mutated the samples slice")
	}
	if !reflect.DeepEqual(doc, docCopy) {
		t.Errorf("Probe mutated the document")
	}
}

// TestSupportFloorMatchesCeilNover3 pins the exact K=ceil(N/3) values the
// tests above depend on, so a refactor of supportFloor cannot silently drift
// the precision threshold.
func TestSupportFloorMatchesCeilNover3(t *testing.T) {
	cases := map[int]int{1: 1, 2: 1, 3: 1, 4: 2, 5: 2, 6: 2, 7: 3, 8: 3, 9: 3, 12: 4}
	for n, want := range cases {
		if got := supportFloor(n); got != want {
			t.Errorf("supportFloor(%d) = %d, want %d (ceil(N/3))", n, got, want)
		}
	}
}
