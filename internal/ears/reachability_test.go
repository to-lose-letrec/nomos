package ears_test

// The EARS reachability ledger is a model-free, golden-pinned audit of the
// production classification front-end. It walks EVERY real-spec fixture
// (testdata/real/*.md — naturals AND mutants) through the exact path
// `nomos check` uses to decide whether a paragraph reaches the deterministic
// backbone or falls through to needs_classification:
//
//	parse.Paragraphs(path, src)          // production chunking
//	ears.Default.Classify(chunk.Text)    // production classification
//
// This is the same composition canon.collectAntecedentsAndDiagnostics runs in
// production (internal/canon/canon.go): a chunk whose Classify returns ok=false
// is exactly the paragraph that emits the
// "needs_classification — paragraph did not match any EARS pattern" diagnostic
// on the stderr of `nomos check`. Here that outcome is recorded as DROPPED.
//
// Why this test exists: corpusgen proofs start from gold DSL and bypass
// parse/EARS entirely, so the front-end's reachability was never measured.
// An earlier audit found (via stderr scraping) that 12 of 17 natural fixtures lose at
// least one paragraph at this layer and only 5 fully classify. This test pins
// that ledger as a golden file so the number can never silently regress (a
// pattern that stops matching) OR silently improve (a pattern that starts
// matching) without a visible, reviewed golden diff.
//
// No LLM, no z3 — pure deterministic regex classification.
//
// To regenerate the golden after an intended change to parsing or EARS:
//
//	UPDATE_GOLDEN=1 go test ./internal/ears/ -run TestReachabilityLedgerMatchesGolden
//
// and review the diff before committing.

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/ears"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// goldenPath is the pinned reachability ledger, relative to this package.
const goldenPath = "testdata/reachability-golden.txt"

// realGlob locates the full real-spec fixture set (naturals + mutants) from
// the ears package directory.
const realGlob = "../../testdata/real/*.md"

// ledgerEntry is one paragraph's reachability outcome.
type ledgerEntry struct {
	fixture string // fixture basename, e.g. "dns-ttl-signed-unsigned-natural.md"
	span    string // paragraph line span "start-end"
	outcome string // matched EARS pattern name, or "DROPPED"
}

// dropped is the sentinel outcome for a paragraph that failed to match any
// EARS pattern — the production needs_classification case.
const dropped = "DROPPED"

// isFixture reports whether path is a spec fixture rather than incidental
// documentation: a fixture is a *.md paired with a *.expected.json golden.
func isFixture(mdPath string) bool {
	expected := strings.TrimSuffix(mdPath, ".md") + ".expected.json"
	_, err := os.Stat(expected)
	return err == nil
}

// buildLedger walks every real-spec fixture through the production
// parse+classify path and returns the per-paragraph reachability entries in a
// stable order (fixture basename, then source line span).
func buildLedger(t *testing.T) []ledgerEntry {
	t.Helper()
	files, err := filepath.Glob(realGlob)
	if err != nil {
		t.Fatalf("glob %s: %v", realGlob, err)
	}
	if len(files) == 0 {
		t.Fatalf("no fixtures matched %s — the reachability audit has nothing to walk", realGlob)
	}
	sort.Strings(files)

	var entries []ledgerEntry
	for _, f := range files {
		// A fixture is a spec paired with a golden expectation
		// (<name>.expected.json). testdata/real also holds a README.md
		// describing the set; it has no .expected.json and is not a spec
		// nomos check would ever run, so it is excluded from the audit.
		if !isFixture(f) {
			continue
		}
		base := filepath.Base(f)
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		// Production chunking. Pass the basename as the path so the ledger
		// (and any provenance derived from it) is independent of the absolute
		// checkout location.
		chunks, err := parse.Paragraphs(base, src)
		if err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}
		for _, c := range chunks {
			// Production classification: ears.Default is the same registry
			// canon.BuildCached hands collectAntecedentsAndDiagnostics. A
			// false ok is exactly the needs_classification drop.
			slots, ok := ears.Default.Classify(c.Text)
			outcome := dropped
			if ok {
				outcome = string(slots.Pattern)
			}
			entries = append(entries, ledgerEntry{
				fixture: base,
				span:    fmt.Sprintf("%d-%d", c.StartLine, c.EndLine),
				outcome: outcome,
			})
		}
	}
	return entries
}

// renderLedger serialises the ledger to the golden file's line format:
//
//	<fixture>\t<span>\t<outcome>
//
// one paragraph per line, trailing newline. Entries arrive already ordered by
// buildLedger.
func renderLedger(entries []ledgerEntry) string {
	var b strings.Builder
	for _, e := range entries {
		fmt.Fprintf(&b, "%s\t%s\t%s\n", e.fixture, e.span, e.outcome)
	}
	return b.String()
}

// TestReachabilityLedgerMatchesGolden regenerates the reachability ledger from
// the live production path and fails on any byte-level divergence from the
// pinned golden. Set UPDATE_GOLDEN=1 to rewrite the golden after an intended
// change.
func TestReachabilityLedgerMatchesGolden(t *testing.T) {
	entries := buildLedger(t)
	got := renderLedger(entries)

	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.MkdirAll(filepath.Dir(goldenPath), 0o755); err != nil {
			t.Fatalf("mkdir golden dir: %v", err)
		}
		if err := os.WriteFile(goldenPath, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
		t.Logf("UPDATE_GOLDEN set: wrote %d ledger entries to %s", len(entries), goldenPath)
		return
	}

	want, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden %s: %v (run with UPDATE_GOLDEN=1 to create it)", goldenPath, err)
	}
	if got != string(want) {
		t.Errorf("reachability ledger diverged from golden %s.\n"+
			"This is an EARS front-end reachability change: a paragraph that used to\n"+
			"classify now DROPs, or vice versa. If the change is intended, regenerate\n"+
			"the golden and review the diff:\n"+
			"    UPDATE_GOLDEN=1 go test ./internal/ears/ -run TestReachabilityLedgerMatchesGolden\n%s",
			goldenPath, firstDiff(string(want), got))
	}
}

// firstDiff returns a compact line-oriented description of the first differing
// line between want and got, so a failure names the offending paragraph rather
// than dumping the whole ledger.
func firstDiff(want, got string) string {
	wl := strings.Split(want, "\n")
	gl := strings.Split(got, "\n")
	n := len(wl)
	if len(gl) < n {
		n = len(gl)
	}
	for i := 0; i < n; i++ {
		if wl[i] != gl[i] {
			return fmt.Sprintf("first diff at line %d:\n  golden: %q\n  actual: %q", i+1, wl[i], gl[i])
		}
	}
	if len(wl) != len(gl) {
		return fmt.Sprintf("ledger length changed: golden has %d lines, actual has %d", len(wl), len(gl))
	}
	return "(no line-level diff found; whitespace-only difference)"
}

// TestReachabilityLedgerNonVacuity guards the ledger against trivial-pass
// degradation: it must walk fixtures, and it must contain BOTH classified and
// DROPPED outcomes. A ledger that is all-classified or all-dropped (or empty)
// would still match a stale golden but would no longer be measuring the
// front-end.
func TestReachabilityLedgerNonVacuity(t *testing.T) {
	entries := buildLedger(t)
	if len(entries) == 0 {
		t.Fatal("ledger is empty — no paragraphs walked")
	}
	fixtures := map[string]bool{}
	var classified, drops int
	for _, e := range entries {
		fixtures[e.fixture] = true
		if e.outcome == dropped {
			drops++
		} else {
			classified++
		}
	}
	if len(fixtures) == 0 {
		t.Fatal("ledger covers zero fixtures")
	}
	if classified == 0 {
		t.Error("ledger has no classified paragraphs — the EARS front-end matched nothing")
	}
	if drops == 0 {
		t.Error("ledger has no DROPPED paragraphs — the audit would be blind to reachability loss")
	}
	t.Logf("ledger: %d fixtures, %d paragraphs (%d classified, %d DROPPED)",
		len(fixtures), len(entries), classified, drops)
}

// TestReachabilityNaturalArmHeadline pins the headline derived FROM the
// ledger itself (not from scraped stderr): of the 17 natural fixtures, exactly
// 10 lose at least one paragraph to DROPPED and exactly 7 fully classify.
// Pinning the numbers means a future EARS
// change that shifts a natural fixture across the classified/dropped boundary
// fails here with a named count even if someone regenerates the golden without
// thinking.
//
// The headline started at 11 withDropped / 6 fullyClassifying. Each EARS
// pre-pass moved it (or deliberately did not) as follows.
//
// Wiring the pipe strip with the bare-can guard moved it 11→12 withDropped /
// 6→5 fullyClassifying. The causal story is NOT the one a naive read of the
// websocket flip suggests:
//
//   - websocket-extensions 5-5 flipped DROPPED→ubiquitous (the wired pipe strip
//     plus the However-strip), but its 3-3 stays DROPPED (bare-can guard), so
//     websocket-extensions REMAINS a withDropped fixture — it does NOT move the
//     headline on its own.
//   - imap-select-...-natural 5-5 flipped unwanted→DROPPED: the same bare-can
//     precision guard that protects websocket 3-3 also drops imap 5-5, whose
//     prior `unwanted` was the IDENTICAL bare-can false positive ("the client
//     can not make any assumptions … and needs …" → permissive modality
//     "assumptions", a plural noun). That moved imap from fullyClassifying into
//     withDropped — a precision GAIN (a false `unwanted` removed), accounting
//     for the whole 11→12 / 6→5 shift.
//
// The periphrastic-permission modality moves it
// BACK 12→11 withDropped / 5→6 fullyClassifying, via a single MEASURED golden
// flip: ntp-extfield-...-natural 5-5 flips DROPPED→ubiquitous. Its `However, a
// MAC is not mandatory after an extension field; …` paragraph now classifies —
// the However-strip exposes a tail whose `is not
// mandatory` is now in the modality class. ntp 3-3 already classified, so this
// was ntp's only dropped paragraph; clearing it moves ntp from withDropped to
// fullyClassifying. This row looked gated on the However-strip and a semicolon
// split together, but the split proves UNNECESSARY: the ubiquitous response slot
// `.+?` absorbs the trailing `; …` clause. Golden truth wins — the single
// ntp 5-5 row is the entire reachability delta; dhcpv6 5-5 (modal-less
// `it is allowed`) and every bare-can row stay put.
//
// The definition pattern KIND moves it
// 11→10 withDropped / 6→7 fullyClassifying, via the definitional-`label:`
// flip on the natural arm: tls13-extension-alert-...-natural 5-5 flips
// DROPPED→definition (its `unsupported_extension: Sent by ...` alert-code
// definition now classifies under the sixth pattern KIND). 5-5 was that
// fixture's only dropped paragraph (3-3 already classified `unwanted`), so
// clearing it moves tls13-extension-alert from withDropped to fullyClassifying
// — the entire natural-arm headline delta. The other two golden flips of that
// pattern (ndp 5-5 and the mutant tls13-downgrade-compression 11-11) do NOT move the
// natural headline: ndp's 3-3 stays DROPPED so ndp REMAINS withDropped, and
// tls13-downgrade is a mutant, not a natural. dns-ttl 5-5 stays DROPPED
// (value-domain DSL-gated, not front-end-gated) and is unchanged here.
//
// The narrow comma-list subject fold does NOT
// move this natural-arm headline at all: its single measured golden flip is
// smtp-rset-close-mutant 3-3 (DROPPED→ubiquitous), a MUTANT, not a natural.
// ipv6-extension-headers 3-3 looks like a candidate, but measured it is
// a `, when present,` parenthetical (no ", and"/", or" list signature; a
// subordinator in the span), not a coordinated comma-list subject — folding it
// would manufacture a bad subject, so it stays DROPPED. So the natural headline
// holds at 10 withDropped / 7 fullyClassifying.
//
// The dotted-version subject fold also does
// NOT move this natural-arm headline: its measured golden delta is the two
// tls13-downgrade-compression-precision rows 3-3 and 5-5 (DROPPED→ubiquitous),
// both MUTANT-arm — no natural fixture leads with a dotted-version subject
// (the family is mutant-arm-only). So the natural
// headline holds at 10 withDropped / 7 fullyClassifying.
func TestReachabilityNaturalArmHeadline(t *testing.T) {
	const (
		wantNaturals         = 17
		wantWithDroppedPara  = 10
		wantFullyClassifying = 7
	)

	entries := buildLedger(t)

	type counts struct{ classified, dropped int }
	perFixture := map[string]*counts{}
	for _, e := range entries {
		if !strings.HasSuffix(e.fixture, "-natural.md") {
			continue
		}
		c := perFixture[e.fixture]
		if c == nil {
			c = &counts{}
			perFixture[e.fixture] = c
		}
		if e.outcome == dropped {
			c.dropped++
		} else {
			c.classified++
		}
	}

	if len(perFixture) != wantNaturals {
		t.Fatalf("natural-arm fixture count = %d, want %d", len(perFixture), wantNaturals)
	}

	var withDropped, fullyClassifying int
	for _, c := range perFixture {
		if c.dropped >= 1 {
			withDropped++
		} else {
			fullyClassifying++
		}
	}

	if withDropped != wantWithDroppedPara {
		t.Errorf("naturals with >=1 DROPPED paragraph = %d, want %d", withDropped, wantWithDroppedPara)
	}
	if fullyClassifying != wantFullyClassifying {
		t.Errorf("naturals that fully classify = %d, want %d", fullyClassifying, wantFullyClassifying)
	}
}
