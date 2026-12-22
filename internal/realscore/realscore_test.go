package realscore

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// writeFile is a tiny helper: it writes content to dir/name, failing the test
// on any I/O error.
func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// goldPrecision is a precision-arm gold: empty defects, so any predicted defect
// is a false positive.
const goldPrecision = `{
  "source": "RFC test (verbatim) — http://example/spec",
  "provenance": "precision",
  "dsl_expressible": "n/a (precision check)",
  "verification": "AI-PROPOSED, PENDING human sign-off. Clean prose; any defect is a candidate FP.",
  "defects": []
}`

// goldMutantTP is a recall-arm gold (dsl_expressible true) carrying one
// contradiction over lines 3 and 5 — the same shape as oauth-deny-mutant.
const goldMutantTP = `{
  "source": "RFC test (real base line 3) + injected line 5",
  "provenance": "mutant",
  "dsl_expressible": true,
  "verification": "AI-PROPOSED, PENDING human sign-off. obligation vs prohibition on the same action+condition; nomos SHOULD detect a contradiction citing lines 3 and 5.",
  "defects": [
    {"kind": "contradiction", "source_spans": [{"file": "mutant-tp.md", "start_line": 3, "end_line": 3}, {"file": "mutant-tp.md", "start_line": 5, "end_line": 5}], "note": "MUST vs MUST NOT."}
  ]
}`

// goldMutantFN is another recall-arm gold; the synthetic output for it will be
// empty, so its gold contradiction is a false negative.
const goldMutantFN = `{
  "source": "RFC test (real base line 3) + injected line 5",
  "provenance": "mutant",
  "dsl_expressible": true,
  "verification": "AI-PROPOSED, PENDING human sign-off. A planted contradiction nomos should catch but (in this fixture) misses.",
  "defects": [
    {"kind": "contradiction", "source_spans": [{"file": "mutant-fn.md", "start_line": 3, "end_line": 3}, {"file": "mutant-fn.md", "start_line": 5, "end_line": 5}], "note": "MUST vs MUST NOT."}
  ]
}`

// predEnvelopeJSON renders a synthetic `nomos check --format=json` envelope
// (report.JSONEnvelope's snake_case shape) carrying the given (kind, start-line)
// defects. Each defect's source_spans are single-line (start==end) spans, which
// is enough for the (kind, start-line set) match key.
func predEnvelopeJSON(file string, defects []struct {
	kind  string
	lines []int
}) string {
	var ds []string
	for _, d := range defects {
		var spans []string
		for _, l := range d.lines {
			spans = append(spans, `{"file": "`+file+`", "start_line": `+strconv.Itoa(l)+`, "end_line": `+strconv.Itoa(l)+`}`)
		}
		ds = append(ds, `{"kind": "`+d.kind+`", "source_spans": [`+strings.Join(spans, ", ")+`]}`)
	}
	return `{"schema_version": "v0", "generated_at": "2026-05-31T00:00:00Z", "defects": [` + strings.Join(ds, ", ") + `]}`
}

// oodDefectKey is a verbatim re-implementation of cmd/nomos/ood_test.go's
// defectKey (kind + sorted set of source start-lines). The scorer mirrors that
// key; this test asserts the two agree so the scorer and the OOD harness never
// drift apart on what "the same defect" means.
func oodDefectKey(kind string, startLines []int) string {
	lines := append([]int(nil), startLines...)
	sort.Ints(lines)
	parts := make([]string, len(lines))
	for i, l := range lines {
		parts[i] = strconv.Itoa(l)
	}
	return kind + "@" + strings.Join(parts, ",")
}

// TestMatchKeyMirrorsOOD locks the scorer's match key to ood_test.go's. If
// either side's keying changes, this fails — the scorer and the OOD harness must
// agree on (kind, start-line set), which is the whole point of mirroring.
func TestMatchKeyMirrorsOOD(t *testing.T) {
	cases := []struct {
		kind  string
		lines []int
	}{
		{"contradiction", []int{3, 5}},
		{"contradiction", []int{5, 3}}, // unsorted input ⇒ same key
		{"gap", []int{9}},
		{"contradiction", []int{13, 15, 17}},
	}
	for _, c := range cases {
		want := oodDefectKey(c.kind, c.lines)
		got := defectKey(c.kind, c.lines)
		if got != want {
			t.Errorf("defectKey(%q,%v) = %q, want (ood key) %q", c.kind, c.lines, got, want)
		}
	}
}

// TestScoreAllArms exercises all four cases through Score with synthetic nomos
// outputs against synthetic gold: a precision-arm false positive, a mutant-arm
// TP matched by (kind, line-set), a mutant-arm FN (gold present, no matching
// prediction), and a coverage-loss detection via a synthetic .err marker.
func TestScoreAllArms(t *testing.T) {
	goldDir := t.TempDir()
	outDir := t.TempDir()

	// --- precision arm: gold empty, output carries a spurious defect ⇒ FP.
	writeFile(t, goldDir, "precision-a.expected.json", goldPrecision)
	writeFile(t, outDir, "precision-a.json", predEnvelopeJSON("precision-a.md", []struct {
		kind  string
		lines []int
	}{
		{"contradiction", []int{7, 9}}, // websocket-precision-style FP trap
	}))

	// --- mutant TP: gold contradiction@3,5, output matches it exactly.
	writeFile(t, goldDir, "mutant-tp.expected.json", goldMutantTP)
	writeFile(t, outDir, "mutant-tp.json", predEnvelopeJSON("mutant-tp.md", []struct {
		kind  string
		lines []int
	}{
		{"contradiction", []int{3, 5}},
	}))

	// --- mutant FN: gold contradiction@3,5, output empty ⇒ FN.
	writeFile(t, goldDir, "mutant-fn.expected.json", goldMutantFN)
	writeFile(t, outDir, "mutant-fn.json", predEnvelopeJSON("mutant-fn.md", nil))
	// A synthetic stderr carrying the coverage-loss marker for THIS fixture.
	writeFile(t, outDir, "mutant-fn.err",
		"nomos check: mutant-fn.md: high coverage loss: 3 of 4 paragraphs contributed a drop diagnostic\n")

	rep, err := Score(outDir, goldDir)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}

	// Precision arm: exactly one false positive, named on the precision fixture.
	if rep.PrecisionFixtures != 1 {
		t.Errorf("PrecisionFixtures = %d, want 1", rep.PrecisionFixtures)
	}
	if rep.FalsePositives != 1 {
		t.Errorf("FalsePositives = %d, want 1", rep.FalsePositives)
	}
	if len(rep.FPByFixture) != 1 || rep.FPByFixture[0].Fixture != "precision-a" {
		t.Errorf("FPByFixture = %+v, want one entry on precision-a", rep.FPByFixture)
	} else if want := oodDefectKey("contradiction", []int{7, 9}); rep.FPByFixture[0].Keys[0] != want {
		t.Errorf("FP key = %q, want %q", rep.FPByFixture[0].Keys[0], want)
	}

	// Mutant recall arm: one TP, one FN over two fixtures, recall = 1/2.
	if rep.MutantFixtures != 2 {
		t.Errorf("MutantFixtures = %d, want 2", rep.MutantFixtures)
	}
	if rep.TP != 1 {
		t.Errorf("TP = %d, want 1", rep.TP)
	}
	if rep.FN != 1 {
		t.Errorf("FN = %d, want 1", rep.FN)
	}
	if want := oodDefectKey("contradiction", []int{3, 5}); len(rep.FNKeys) != 1 || rep.FNKeys[0] != want {
		t.Errorf("FNKeys = %v, want [%q]", rep.FNKeys, want)
	}
	if got := rep.Recall(); got != 0.5 {
		t.Errorf("Recall = %v, want 0.5", got)
	}

	// Coverage-loss arm: 3 fixtures scored, 1 tripped the marker.
	if rep.CoverageFixtures != 3 {
		t.Errorf("CoverageFixtures = %d, want 3", rep.CoverageFixtures)
	}
	if rep.CoverageLossHits != 1 {
		t.Errorf("CoverageLossHits = %d, want 1", rep.CoverageLossHits)
	}
	if len(rep.CoverageLossList) != 1 || rep.CoverageLossList[0] != "mutant-fn" {
		t.Errorf("CoverageLossList = %v, want [mutant-fn]", rep.CoverageLossList)
	}

	// String() must render without panicking and mention each arm.
	s := rep.String()
	for _, want := range []string{"precision arm", "mutant recall", "expressiveness", "reachability", "coverage loss"} {
		if !strings.Contains(s, want) {
			t.Errorf("String() missing %q section:\n%s", want, s)
		}
	}
}

// TestScoreExpressivenessLedger covers the dsl_expressible==false arm: a miss is
// the expected ceiling (LedgerMissed), not an FN, and a catch is surprising
// (LedgerCaught). Neither touches the TP/FN tallies.
func TestScoreExpressivenessLedger(t *testing.T) {
	const goldLedger = `{
  "source": "RFC test cardinality mutant",
  "provenance": "mutant",
  "dsl_expressible": false,
  "verification": "AI-PROPOSED, PENDING human sign-off. A cardinality conflict the DSL cannot express; a miss is the expected ceiling, not a detection bug.",
  "defects": [
    {"kind": "contradiction", "source_spans": [{"file": "ledger.md", "start_line": 3, "end_line": 3}, {"file": "ledger.md", "start_line": 5, "end_line": 5}], "note": "cardinality."}
  ]
}`

	goldDir := t.TempDir()
	outDir := t.TempDir()
	writeFile(t, goldDir, "ledger.expected.json", goldLedger)
	// Empty output: the DSL cannot express this, so the expected miss.
	writeFile(t, outDir, "ledger.json", predEnvelopeJSON("ledger.md", nil))

	rep, err := Score(outDir, goldDir)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	if rep.LedgerMissed != 1 || rep.LedgerCaught != 0 {
		t.Errorf("ledger missed=%d caught=%d, want missed=1 caught=0", rep.LedgerMissed, rep.LedgerCaught)
	}
	// A ledger miss is NOT penalized as an FN.
	if rep.FN != 0 {
		t.Errorf("FN = %d, want 0 (a ledger miss is the expressiveness ceiling, not an FN)", rep.FN)
	}
	if rep.MutantFixtures != 0 {
		t.Errorf("MutantFixtures = %d, want 0 (ledger fixture is not a recall fixture)", rep.MutantFixtures)
	}
}

// goldUnreachable is a frontend_reachable==false gold (dsl_expressible true, as
// the two real naturals are): the gold conflict is real and DSL-expressible, but
// its surface is unreachable-by-frontend-by-design (formal DDL / a table row), so
// it is excluded from the recall denominator. Shaped like
// ldap-residentialperson-l-must-may-natural.expected.json.
const goldUnreachable = `{
  "source": "RFC test (formal DDL surface) — http://example/spec",
  "provenance": "natural",
  "dsl_expressible": true,
  "frontend_reachable": false,
  "verification": "HUMAN-VERIFIED. Real conflict, DSL-expressible, but the EARS front-end can never reach this surface.",
  "defects": [
    {"kind": "contradiction", "source_spans": [{"file": "unreachable.md", "start_line": 1, "end_line": 1}, {"file": "unreachable.md", "start_line": 3, "end_line": 3}], "note": "MUST vs MAY on attribute 'l'."}
  ]
}`

// goldSynthetic is a provenance=="synthetic" gold (dsl_expressible true, no
// frontend_reachable flag — exactly like probe-objdrift-synthetic): a real,
// DSL-expressible drift case, but hand-authored for a probe, NOT real
// prose. It must be excluded from the recall numerator AND denominator. Shaped
// like testdata/real/probe-objdrift-synthetic.expected.json.
const goldSynthetic = `{
  "source": "SYNTHETIC (hand-authored for a probe; NOT a published spec).",
  "provenance": "synthetic",
  "dsl_expressible": true,
  "verification": "AUTHOR-CONSTRUCTED; gold derived from the plant. Held-out probe fixture, scored by its own harness, not the real-spec recall arm.",
  "defects": [
    {"kind": "contradiction", "source_spans": [{"file": "synthetic.md", "start_line": 3, "end_line": 3}, {"file": "synthetic.md", "start_line": 5, "end_line": 5}], "note": "MUST vs MUST NOT once canonicalized."}
  ]
}`

// TestScoreSyntheticExcludesFromDenominator covers the provenance=="synthetic"
// arm: the probe fixture leaves the recall arm entirely (numerator AND
// denominator) and is reported VISIBLY on its own synthetic-ledger line. Its
// missed gold is NOT an FN; its (hypothetical) catch is NOT a TP — its detection
// outcome is measured by a separate probe harness, not this scorer.
func TestScoreSyntheticExcludesFromDenominator(t *testing.T) {
	goldDir := t.TempDir()
	outDir := t.TempDir()

	// One ordinary recall fixture that IS caught (TP) — the denominator anchor.
	writeFile(t, goldDir, "mutant-tp.expected.json", goldMutantTP)
	writeFile(t, outDir, "mutant-tp.json", predEnvelopeJSON("mutant-tp.md", []struct {
		kind  string
		lines []int
	}{
		{"contradiction", []int{3, 5}},
	}))

	// One synthetic probe fixture, MISSED (empty output). It must NOT become an
	// FN and must NOT enter the recall denominator.
	writeFile(t, goldDir, "probe-synthetic.expected.json", goldSynthetic)
	writeFile(t, outDir, "probe-synthetic.json", predEnvelopeJSON("synthetic.md", nil))

	rep, err := Score(outDir, goldDir)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}

	// The synthetic fixture contributes to neither the recall numerator nor the
	// denominator: only the mutant-tp fixture is a recall fixture.
	if rep.MutantFixtures != 1 {
		t.Errorf("MutantFixtures = %d, want 1 (synthetic fixture excluded)", rep.MutantFixtures)
	}
	if rep.MutantGold != 1 {
		t.Errorf("MutantGold = %d, want 1 (synthetic gold excluded)", rep.MutantGold)
	}
	if rep.TP != 1 {
		t.Errorf("TP = %d, want 1", rep.TP)
	}
	if rep.FN != 0 {
		t.Errorf("FN = %d, want 0 (a synthetic miss is not an FN)", rep.FN)
	}
	if got := rep.Recall(); got != 1.0 {
		t.Errorf("Recall = %v, want 1.0 (denominator excludes the synthetic fixture)", got)
	}

	// The exclusion is recorded VISIBLY on its own synthetic-ledger line.
	if rep.SynthExcluded != 1 {
		t.Errorf("SynthExcluded = %d, want 1", rep.SynthExcluded)
	}
	if len(rep.SynthEntries) != 1 || rep.SynthEntries[0].Fixture != "probe-synthetic" {
		t.Errorf("SynthEntries = %+v, want one entry on 'probe-synthetic'", rep.SynthEntries)
	}
}

// TestScoreSyntheticDenominatorUnchanged is the regression test for the block:
// the natural/recall denominator with a synthetic fixture present MUST equal the
// denominator without it. A synthetic fixture that would otherwise be a catch
// (its gold IS in the output) must not add a TP either — it leaves the recall
// arm entirely, in both numerator and denominator.
func TestScoreSyntheticDenominatorUnchanged(t *testing.T) {
	// WITHOUT the synthetic fixture: one recall fixture, caught ⇒ recall 1/1.
	without := func(t *testing.T) Report {
		goldDir := t.TempDir()
		outDir := t.TempDir()
		writeFile(t, goldDir, "mutant-tp.expected.json", goldMutantTP)
		writeFile(t, outDir, "mutant-tp.json", predEnvelopeJSON("mutant-tp.md", []struct {
			kind  string
			lines []int
		}{{"contradiction", []int{3, 5}}}))
		rep, err := Score(outDir, goldDir)
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		return rep
	}(t)

	// WITH a synthetic fixture present AND caught (its gold IS in the output):
	// even so, it must not move the recall numerator or denominator.
	with := func(t *testing.T) Report {
		goldDir := t.TempDir()
		outDir := t.TempDir()
		writeFile(t, goldDir, "mutant-tp.expected.json", goldMutantTP)
		writeFile(t, outDir, "mutant-tp.json", predEnvelopeJSON("mutant-tp.md", []struct {
			kind  string
			lines []int
		}{{"contradiction", []int{3, 5}}}))
		writeFile(t, goldDir, "probe-synthetic.expected.json", goldSynthetic)
		// Output DOES carry the synthetic gold contradiction@3,5 — would be a TP
		// if it leaked into the recall arm. It must not.
		writeFile(t, outDir, "probe-synthetic.json", predEnvelopeJSON("synthetic.md", []struct {
			kind  string
			lines []int
		}{{"contradiction", []int{3, 5}}}))
		rep, err := Score(outDir, goldDir)
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		return rep
	}(t)

	// The recall arm is identical with and without the synthetic fixture.
	if with.TP != without.TP || with.FN != without.FN ||
		with.MutantFixtures != without.MutantFixtures || with.MutantGold != without.MutantGold {
		t.Errorf("recall arm perturbed by synthetic fixture:\n  with    TP=%d FN=%d fixtures=%d gold=%d\n  without TP=%d FN=%d fixtures=%d gold=%d",
			with.TP, with.FN, with.MutantFixtures, with.MutantGold,
			without.TP, without.FN, without.MutantFixtures, without.MutantGold)
	}
	if with.Recall() != without.Recall() {
		t.Errorf("Recall perturbed: with=%v without=%v (want equal)", with.Recall(), without.Recall())
	}
	// And the synthetic fixture is still accounted for, on its own ledger.
	if with.SynthExcluded != 1 {
		t.Errorf("with synthetic: SynthExcluded=%d, want 1", with.SynthExcluded)
	}
}

// TestScoreSyntheticReportLine pins the synthetic section's report-line format:
// the header count and the per-fixture exclusion line.
func TestScoreSyntheticReportLine(t *testing.T) {
	goldDir := t.TempDir()
	outDir := t.TempDir()
	writeFile(t, goldDir, "probe-objdrift.expected.json", goldSynthetic)
	writeFile(t, outDir, "probe-objdrift.json", predEnvelopeJSON("synthetic.md", nil))

	rep, err := Score(outDir, goldDir)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	s := rep.String()
	for _, want := range []string{
		"synthetic        : 1 excluded (probe fixtures)",
		"  synthetic probe-objdrift: excluded (not real prose)",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("String() missing %q:\n%s", want, s)
		}
	}
}

// TestScoreReachabilityLedgerExcludesFromDenominator covers the
// frontend_reachable==false arm: the fixture leaves the recall denominator
// VISIBLY (its own ledger line, ReachLedgerMissed), and its missed gold is NOT
// an FN. It also pins the denominator math: with a TP-only recall fixture
// present, recall stays 1/1 because the unreachable fixture never enters the
// TP+FN denominator.
func TestScoreReachabilityLedgerExcludesFromDenominator(t *testing.T) {
	goldDir := t.TempDir()
	outDir := t.TempDir()

	// One ordinary recall fixture that IS caught (TP) — the denominator anchor.
	writeFile(t, goldDir, "mutant-tp.expected.json", goldMutantTP)
	writeFile(t, outDir, "mutant-tp.json", predEnvelopeJSON("mutant-tp.md", []struct {
		kind  string
		lines []int
	}{
		{"contradiction", []int{3, 5}},
	}))

	// One unreachable-by-frontend fixture, MISSED (empty output) — the expected
	// reachability ceiling, excluded from the denominator.
	writeFile(t, goldDir, "unreachable.expected.json", goldUnreachable)
	writeFile(t, outDir, "unreachable.json", predEnvelopeJSON("unreachable.md", nil))

	rep, err := Score(outDir, goldDir)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}

	// Denominator math: only the mutant-tp fixture is a recall fixture. The
	// unreachable fixture contributes neither to MutantFixtures, MutantGold, TP,
	// nor FN.
	if rep.MutantFixtures != 1 {
		t.Errorf("MutantFixtures = %d, want 1 (unreachable fixture excluded)", rep.MutantFixtures)
	}
	if rep.TP != 1 {
		t.Errorf("TP = %d, want 1", rep.TP)
	}
	if rep.FN != 0 {
		t.Errorf("FN = %d, want 0 (a reachability miss is the ceiling, not an FN)", rep.FN)
	}
	if got := rep.Recall(); got != 1.0 {
		t.Errorf("Recall = %v, want 1.0 (denominator excludes the unreachable fixture)", got)
	}

	// The miss is recorded VISIBLY on its own reachability-ledger line.
	if rep.ReachLedgerMissed != 1 || rep.ReachLedgerCaught != 0 {
		t.Errorf("reach missed=%d caught=%d, want missed=1 caught=0",
			rep.ReachLedgerMissed, rep.ReachLedgerCaught)
	}
	if len(rep.ReachLedgerEntries) != 1 ||
		rep.ReachLedgerEntries[0].Fixture != "unreachable" ||
		rep.ReachLedgerEntries[0].Caught {
		t.Errorf("ReachLedgerEntries = %+v, want one missed entry on 'unreachable'",
			rep.ReachLedgerEntries)
	}
}

// TestScoreReachabilityDenominatorWithVsWithout pins the denominator delta the
// G1 axis exists to make visible: the SAME caught-and-missed gold pair scores
// recall 1/2 when both fixtures are reachable, but 1/1 (the missed one excluded)
// once the missed fixture is marked frontend_reachable==false.
func TestScoreReachabilityDenominatorWithVsWithout(t *testing.T) {
	// WITHOUT the flag: both are recall fixtures; the missed one is an FN.
	without := func(t *testing.T) Report {
		goldDir := t.TempDir()
		outDir := t.TempDir()
		writeFile(t, goldDir, "mutant-tp.expected.json", goldMutantTP)
		writeFile(t, outDir, "mutant-tp.json", predEnvelopeJSON("mutant-tp.md", []struct {
			kind  string
			lines []int
		}{{"contradiction", []int{3, 5}}}))
		writeFile(t, goldDir, "mutant-fn.expected.json", goldMutantFN)
		writeFile(t, outDir, "mutant-fn.json", predEnvelopeJSON("mutant-fn.md", nil))
		rep, err := Score(outDir, goldDir)
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		return rep
	}(t)
	if without.TP != 1 || without.FN != 1 || without.Recall() != 0.5 {
		t.Errorf("without flag: TP=%d FN=%d recall=%v, want 1/1/0.5",
			without.TP, without.FN, without.Recall())
	}

	// WITH the flag on the missed fixture: it leaves the denominator, so the FN
	// becomes a reachability-ceiling miss and recall climbs to 1/1.
	with := func(t *testing.T) Report {
		goldDir := t.TempDir()
		outDir := t.TempDir()
		writeFile(t, goldDir, "mutant-tp.expected.json", goldMutantTP)
		writeFile(t, outDir, "mutant-tp.json", predEnvelopeJSON("mutant-tp.md", []struct {
			kind  string
			lines []int
		}{{"contradiction", []int{3, 5}}}))
		writeFile(t, goldDir, "unreachable.expected.json", goldUnreachable)
		writeFile(t, outDir, "unreachable.json", predEnvelopeJSON("unreachable.md", nil))
		rep, err := Score(outDir, goldDir)
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		return rep
	}(t)
	if with.TP != 1 || with.FN != 0 || with.Recall() != 1.0 {
		t.Errorf("with flag: TP=%d FN=%d recall=%v, want 1/0/1.0",
			with.TP, with.FN, with.Recall())
	}
	if with.ReachLedgerMissed != 1 {
		t.Errorf("with flag: ReachLedgerMissed=%d, want 1", with.ReachLedgerMissed)
	}
}

// TestScoreReachabilitySurprisingCatch covers the caught path: if an
// unreachable-by-frontend fixture IS caught anyway, it is reported as surprising
// (ReachLedgerCaught) and still stays out of the recall denominator.
func TestScoreReachabilitySurprisingCatch(t *testing.T) {
	goldDir := t.TempDir()
	outDir := t.TempDir()
	writeFile(t, goldDir, "unreachable.expected.json", goldUnreachable)
	// Output DOES carry the gold contradiction@1,3 — a surprising catch.
	writeFile(t, outDir, "unreachable.json", predEnvelopeJSON("unreachable.md", []struct {
		kind  string
		lines []int
	}{{"contradiction", []int{1, 3}}}))

	rep, err := Score(outDir, goldDir)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	if rep.ReachLedgerCaught != 1 || rep.ReachLedgerMissed != 0 {
		t.Errorf("reach caught=%d missed=%d, want caught=1 missed=0",
			rep.ReachLedgerCaught, rep.ReachLedgerMissed)
	}
	if len(rep.ReachLedgerEntries) != 1 || !rep.ReachLedgerEntries[0].Caught {
		t.Errorf("ReachLedgerEntries = %+v, want one caught entry", rep.ReachLedgerEntries)
	}
	// A surprising catch is NOT a TP — it never enters the recall denominator.
	if rep.MutantFixtures != 0 || rep.TP != 0 || rep.FN != 0 {
		t.Errorf("recall arm = {fixtures:%d TP:%d FN:%d}, want all 0 (excluded)",
			rep.MutantFixtures, rep.TP, rep.FN)
	}
}

// TestScoreReachabilityReportLine pins the report-line format: the section
// header and the two per-fixture line shapes (excluded vs surprising-catch).
func TestScoreReachabilityReportLine(t *testing.T) {
	goldDir := t.TempDir()
	outDir := t.TempDir()

	// A missed (excluded) unreachable fixture.
	writeFile(t, goldDir, "ldap-ddl.expected.json", goldUnreachable)
	writeFile(t, outDir, "ldap-ddl.json", predEnvelopeJSON("unreachable.md", nil))
	// A caught (surprising) unreachable fixture.
	writeFile(t, goldDir, "tcp-row.expected.json", goldUnreachable)
	writeFile(t, outDir, "tcp-row.json", predEnvelopeJSON("unreachable.md", []struct {
		kind  string
		lines []int
	}{{"contradiction", []int{1, 3}}}))

	rep, err := Score(outDir, goldDir)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	s := rep.String()
	for _, want := range []string{
		"reachability     : 1 caught (surprising) / 1 unreachable-by-frontend (excluded)",
		"  ledger ldap-ddl: unreachable-by-frontend (excluded)",
		"  ledger tcp-row: caught (surprising)",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("String() missing %q:\n%s", want, s)
		}
	}
}

// TestScoreMissingOutputIsError confirms a gold without a matching output is a
// hard error: the operator was expected to run nomos for every gold.
func TestScoreMissingOutputIsError(t *testing.T) {
	goldDir := t.TempDir()
	outDir := t.TempDir()
	writeFile(t, goldDir, "precision-a.expected.json", goldPrecision)
	// No precision-a.json in outDir.
	if _, err := Score(outDir, goldDir); err == nil {
		t.Fatal("Score with a missing nomos output should error, got nil")
	}
}
