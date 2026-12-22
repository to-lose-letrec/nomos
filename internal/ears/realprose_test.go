package ears

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// This file proves the case-insensitive-modality fix on its MOTIVATING input:
// the actual requirement sentences from the real-spec external-validity
// fixtures (testdata/real/). Before the fix, RFC 2119 prose uses uppercase
// modals ("MUST", "MUST NOT", "SHALL") which the case-sensitive modality
// class did not recognise, so every paragraph fell through to
// needs_classification. After the fix every requirement sentence below
// CLASSIFIES.
//
// The sentences are read VERBATIM from the fixtures (non-heading, non-blank
// lines) rather than hard-coded, so this test stays coupled to the real prose
// it documents: if a fixture's wording changes, the assertions here travel
// with it.
//
// Honest residual gaps are asserted as gaps, not hidden — see
// TestRealProse_ResidualGaps below.

// realFixtures are the five real-spec fixtures whose requirement sentences
// drove the case-insensitive-modality fix.
var realFixtures = []string{
	"oauth-precision.md",
	"websocket-precision.md",
	"oauth-deny-mutant.md",
	"websocket-close-mutant.md",
	"oauth-reuse-cardinality.md",
}

// readRequirementSentences returns the verbatim requirement sentences from a
// real-spec fixture: every non-blank line that is not a Markdown heading.
func readRequirementSentences(t *testing.T, name string) []string {
	t.Helper()
	path := filepath.Join("..", "..", "testdata", "real", name)
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()

	var lines []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		lines = append(lines, line)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan %s: %v", path, err)
	}
	if len(lines) == 0 {
		t.Fatalf("no requirement sentences found in %s", name)
	}
	return lines
}

// expectedClassification is the per-sentence ground truth for a real
// requirement sentence: whether it now classifies, under which pattern, and
// (for conditional sentences) the antecedent that must be extracted.
type expectedClassification struct {
	wantOK      bool
	wantPattern Pattern
	// wantAntecedent, when non-empty, is the exact antecedent the matcher
	// must extract. Empty means "do not assert antecedent text" (ubiquitous
	// sentences carry no antecedent slot).
	wantAntecedent string
}

// realExpectations maps each verbatim fixture sentence to its expected
// classification. Keys are the exact line text from the fixtures.
//
// Determined empirically against the post-fix matchers; every entry is a
// behavioural specification, not an implementation echo. The single wantOK:
// false entry is the honest residual gap (see TestRealProse_ResidualGaps).
var realExpectations = map[string]expectedClassification{
	// --- oauth-precision.md ---
	"The authorization code MUST expire shortly after it is issued to mitigate the risk of leaks.": {
		wantOK: true, wantPattern: PatternUbiquitous,
	},
	"The client MUST NOT use the authorization code more than once.": {
		wantOK: true, wantPattern: PatternUbiquitous,
	},
	"If an authorization code is used more than once, the authorization server MUST deny the request.": {
		wantOK: true, wantPattern: PatternUnwanted,
		wantAntecedent: "an authorization code is used more than once",
	},
	"Confidential clients or other clients issued client credentials MUST authenticate with the authorization server when making requests to the token endpoint.": {
		wantOK: true, wantPattern: PatternUbiquitous,
	},
	"The authorization server MUST include the HTTP Cache-Control response header field with a value of no-store in any response containing tokens, credentials, or other sensitive information.": {
		wantOK: true, wantPattern: PatternUbiquitous,
	},

	// --- websocket-precision.md ---
	"A client MUST mask all frames that it sends to the server.": {
		wantOK: true, wantPattern: PatternUbiquitous,
	},
	"The server MUST close the connection upon receiving a frame that is not masked.": {
		// Classifies as ubiquitous; the "upon receiving ..." condition
		// trigger is NOT extracted as an antecedent (EARS recognises only
		// When/While/If/Where). It stays in the response. Residual gap.
		wantOK: true, wantPattern: PatternUbiquitous,
	},
	"The application MUST NOT send any more data frames after sending a Close frame.": {
		// Same: "after sending a Close frame" is a trailing condition EARS
		// does not normalise; stays in the response. Residual gap.
		wantOK: true, wantPattern: PatternUbiquitous,
	},
	"Upon receipt of a Ping frame, an endpoint MUST send a Pong frame in response, unless it already received a Close frame.": {
		// GAP CLOSED by the Upon->When clause-map pre-pass: a LEADING
		// "Upon receipt of ..." clause is now mapped to an EARS event-driven
		// antecedent, so the sentence classifies as event_driven with the
		// guard text lifted to the Antecedent slot (matching the pin in
		// ears_test.go: "websocket-precision 9-9 Upon->When (precision)").
		wantOK:         true,
		wantPattern:    PatternEventDriven,
		wantAntecedent: "receipt of a Ping frame",
	},

	// --- oauth-deny-mutant.md ---
	// First line is identical to the oauth-precision "If ..." sentence
	// (same key, already covered above).
	"If an authorization code is used more than once, the authorization server MUST NOT deny the request and MUST instead honor the first use silently.": {
		wantOK: true, wantPattern: PatternUnwanted,
		wantAntecedent: "an authorization code is used more than once",
	},

	// --- websocket-close-mutant.md ---
	// First line identical to websocket-precision's "The server MUST close
	// ..." (same key, covered above).
	"The server MUST NOT close the connection upon receiving a frame that is not masked, and MUST process the frame normally.": {
		wantOK: true, wantPattern: PatternUbiquitous,
	},

	// --- oauth-reuse-cardinality.md ---
	// First line identical to oauth-precision's "The client MUST NOT use ..."
	// (same key, covered above).
	"The authorization server MUST permit a client to present the same authorization code up to three times before denying the request.": {
		wantOK: true, wantPattern: PatternUbiquitous,
	},
}

// TestRealProse_ClassifiesAfterCaseInsensitiveFix walks every verbatim
// requirement sentence in the five real-spec fixtures and asserts the
// post-fix classification. This is the proof that uppercase RFC 2119 modals
// now classify on the motivating prose.
func TestRealProse_ClassifiesAfterCaseInsensitiveFix(t *testing.T) {
	seen := map[string]bool{}
	for _, fixture := range realFixtures {
		fixture := fixture
		for _, sentence := range readRequirementSentences(t, fixture) {
			sentence := sentence
			exp, ok := realExpectations[sentence]
			if !ok {
				t.Errorf("fixture %s: sentence has no expectation entry (add it to realExpectations):\n  %q", fixture, sentence)
				continue
			}
			seen[sentence] = true

			t.Run(fixture+"/"+truncate(sentence), func(t *testing.T) {
				slots, gotOK := Classify(sentence)

				if gotOK != exp.wantOK {
					t.Fatalf("Classify ok = %v, want %v\n  sentence: %q\n  slots:    %+v", gotOK, exp.wantOK, sentence, slots)
				}
				if !exp.wantOK {
					// Residual non-classifying sentence: nothing further to
					// assert here; TestRealProse_ResidualGaps documents why.
					return
				}
				if slots.Pattern != exp.wantPattern {
					t.Errorf("pattern = %q, want %q\n  sentence: %q\n  slots:    %+v", slots.Pattern, exp.wantPattern, sentence, slots)
				}
				if exp.wantAntecedent != "" && slots.Antecedent != exp.wantAntecedent {
					t.Errorf("antecedent = %q, want %q\n  sentence: %q", slots.Antecedent, exp.wantAntecedent, sentence)
				}
				if slots.Modality == "" {
					t.Errorf("modality is empty for a classified sentence\n  sentence: %q\n  slots:    %+v", sentence, slots)
				}
			})
		}
	}

	// Guard against stale expectations: every key in realExpectations must
	// correspond to a sentence actually present in some fixture.
	for sentence := range realExpectations {
		if !seen[sentence] {
			t.Errorf("realExpectations has a key not present in any fixture (stale?):\n  %q", sentence)
		}
	}
}

// TestRealProse_UppercaseModalIsTheReasonItClassifies pins the fix's mechanism:
// the SAME sentence with its uppercase RFC 2119 modal lowercased classifies
// identically. If case-insensitivity ever regresses, the uppercase form would
// stop matching while the lowercase form keeps matching — this test catches
// exactly that divergence.
func TestRealProse_UppercaseModalIsTheReasonItClassifies(t *testing.T) {
	// A representative real sentence with an uppercase modal.
	upper := "The client MUST NOT use the authorization code more than once."
	lower := "The client must not use the authorization code more than once."

	su, oku := Classify(upper)
	sl, okl := Classify(lower)

	if !oku {
		t.Fatalf("uppercase-modal sentence did not classify (case-insensitive fix regressed): %q", upper)
	}
	if !okl {
		t.Fatalf("lowercase-modal sentence did not classify: %q", lower)
	}
	if su.Pattern != sl.Pattern {
		t.Errorf("uppercase vs lowercase pattern differ: %q vs %q", su.Pattern, sl.Pattern)
	}
	// The matcher preserves the source casing of the captured slots (the
	// fix makes matching case-insensitive, not the captured text), so the
	// responses differ only by the case of the "NOT" particle that lives in
	// the response slot. Compare case-insensitively: structurally identical.
	if !strings.EqualFold(su.Response, sl.Response) {
		t.Errorf("uppercase vs lowercase response differ beyond case:\n  upper: %q\n  lower: %q", su.Response, sl.Response)
	}
}

// TestRealProse_ConditionalAntecedentsExtracted isolates the conditional
// "If ..." sentences and asserts the antecedent is extracted verbatim. This
// is the second proof: not just that the sentence
// classifies, but that its condition is normalised into the Antecedent slot.
func TestRealProse_ConditionalAntecedentsExtracted(t *testing.T) {
	cases := []struct {
		sentence       string
		wantAntecedent string
	}{
		{
			"If an authorization code is used more than once, the authorization server MUST deny the request.",
			"an authorization code is used more than once",
		},
		{
			"If an authorization code is used more than once, the authorization server MUST NOT deny the request and MUST instead honor the first use silently.",
			"an authorization code is used more than once",
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(truncate(tc.sentence), func(t *testing.T) {
			s, ok := Classify(tc.sentence)
			if !ok {
				t.Fatalf("conditional sentence did not classify: %q", tc.sentence)
			}
			if s.Pattern != PatternUnwanted {
				t.Errorf("pattern = %q, want unwanted", s.Pattern)
			}
			if s.Antecedent != tc.wantAntecedent {
				t.Errorf("antecedent = %q, want %q", s.Antecedent, tc.wantAntecedent)
			}
		})
	}
}

// TestRealProse_ResidualGaps documents, as explicit assertions, the condition
// triggers EARS does NOT recognise. The "after" / "more than once" / inline
// conditions remain HONEST residual gaps: classification works, but those
// triggers stay in the Response slot rather than being lifted to Antecedent.
//
// The previously-HARD residual — a leading "Upon receipt of ..." clause that
// defeated the ubiquitous subject anchor entirely — is now CLOSED by the
// Upon->When clause-map pre-pass, which maps it to an event-driven antecedent.
// That case is asserted in its new (positive) form below so a regression that
// reopens the gap is still caught.
//
//  1. CONDITION-NOT-EXTRACTED — the sentence classifies (ubiquitous) but the
//     trailing/inline condition stays in the Response slot rather than being
//     lifted to Antecedent.
//
//  2. LEADING-UPON-RECEIPT — a LEADING "Upon receipt of ..." clause now
//     classifies as event_driven with the guard lifted to the Antecedent slot.
func TestRealProse_ResidualGaps(t *testing.T) {
	t.Run("upon-receiving_condition_not_extracted", func(t *testing.T) {
		// "upon receiving a frame that is not masked" is a condition EARS
		// does not recognise; it stays in the response.
		s, ok := Classify("The server MUST close the connection upon receiving a frame that is not masked.")
		if !ok {
			t.Fatalf("expected sentence to classify (ubiquitous): %q", s.Response)
		}
		if s.Antecedent != "" {
			t.Fatalf("RESIDUAL GAP CLOSED unexpectedly: antecedent now extracted = %q (update this test)", s.Antecedent)
		}
		if !strings.Contains(s.Response, "upon receiving a frame that is not masked") {
			t.Errorf("expected the unrecognised condition to remain in the response, got %q", s.Response)
		}
	})

	t.Run("after_condition_not_extracted", func(t *testing.T) {
		// "after sending a Close frame" — trailing "after" condition.
		s, ok := Classify("The application MUST NOT send any more data frames after sending a Close frame.")
		if !ok {
			t.Fatalf("expected sentence to classify (ubiquitous)")
		}
		if s.Antecedent != "" {
			t.Fatalf("RESIDUAL GAP CLOSED unexpectedly: antecedent now extracted = %q (update this test)", s.Antecedent)
		}
		if !strings.Contains(s.Response, "after sending a Close frame") {
			t.Errorf("expected the unrecognised condition to remain in the response, got %q", s.Response)
		}
	})

	t.Run("more-than-once_condition_not_extracted", func(t *testing.T) {
		// "more than once" is a cardinality condition embedded in the
		// response of the ubiquitous "The client MUST NOT use ..." sentence,
		// not lifted to an antecedent.
		s, ok := Classify("The client MUST NOT use the authorization code more than once.")
		if !ok {
			t.Fatalf("expected sentence to classify (ubiquitous)")
		}
		if s.Antecedent != "" {
			t.Fatalf("RESIDUAL GAP CLOSED unexpectedly: antecedent now extracted = %q (update this test)", s.Antecedent)
		}
		if !strings.Contains(s.Response, "more than once") {
			t.Errorf("expected the cardinality condition to remain in the response, got %q", s.Response)
		}
	})

	t.Run("after-it-is-issued_condition_not_extracted", func(t *testing.T) {
		// "after it is issued" — trailing "after" condition.
		s, ok := Classify("The authorization code MUST expire shortly after it is issued to mitigate the risk of leaks.")
		if !ok {
			t.Fatalf("expected sentence to classify (ubiquitous)")
		}
		if s.Antecedent != "" {
			t.Fatalf("RESIDUAL GAP CLOSED unexpectedly: antecedent now extracted = %q (update this test)", s.Antecedent)
		}
		if !strings.Contains(s.Response, "after it is issued") {
			t.Errorf("expected the unrecognised condition to remain in the response, got %q", s.Response)
		}
	})

	t.Run("leading_upon-receipt-of_classifies_event_driven", func(t *testing.T) {
		// GAP CLOSED: the Upon->When clause-map pre-pass has an
		// "Upon receipt of" antecedent. A leading "Upon receipt of a Ping
		// frame, ..." clause is now mapped to an EARS event-driven
		// antecedent, so the sentence classifies (event_driven) with the
		// guard text lifted to the Antecedent slot. This was previously the
		// HARD residual (does-not-classify); the companion expectation map
		// entry is updated in lockstep.
		s, ok := Classify("Upon receipt of a Ping frame, an endpoint MUST send a Pong frame in response, unless it already received a Close frame.")
		if !ok {
			t.Fatalf("expected sentence to classify after Upon->When mapping, got ok=false")
		}
		if s.Pattern != PatternEventDriven {
			t.Errorf("pattern = %q, want %q", s.Pattern, PatternEventDriven)
		}
		if s.Antecedent != "receipt of a Ping frame" {
			t.Errorf("antecedent = %q, want %q", s.Antecedent, "receipt of a Ping frame")
		}
	})
}

// truncate shortens a sentence for use as a readable subtest name.
func truncate(s string) string {
	const max = 48
	s = strings.ReplaceAll(s, " ", "_")
	if len(s) > max {
		return s[:max]
	}
	return s
}
