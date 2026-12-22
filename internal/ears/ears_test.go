package ears

import "testing"

func TestUbiquitousHappyPath(t *testing.T) {
	s, ok := Classify("The system shall log every request.")
	if !ok || s.Pattern != PatternUbiquitous {
		t.Fatalf("expected ubiquitous match, got %+v ok=%v", s, ok)
	}
	if s.Subject != "system" || s.Modality != "shall" || s.Response != "log every request" {
		t.Errorf("unexpected slots: %+v", s)
	}
	if s.Antecedent != "" {
		t.Errorf("ubiquitous should have empty antecedent, got %q", s.Antecedent)
	}
}

func TestEventDrivenHappyPath(t *testing.T) {
	s, ok := Classify("When a user signs in, the system shall issue a token.")
	if !ok || s.Pattern != PatternEventDriven {
		t.Fatalf("expected event_driven match, got %+v ok=%v", s, ok)
	}
	if s.Antecedent != "a user signs in" {
		t.Errorf("antecedent = %q, want %q", s.Antecedent, "a user signs in")
	}
	if s.Response != "issue a token" {
		t.Errorf("response = %q, want %q", s.Response, "issue a token")
	}
}

func TestStateDrivenHappyPath(t *testing.T) {
	s, ok := Classify("While the session is active, the system shall refresh the token.")
	if !ok || s.Pattern != PatternStateDriven {
		t.Fatalf("expected state_driven match, got %+v ok=%v", s, ok)
	}
	if s.Antecedent != "the session is active" {
		t.Errorf("antecedent = %q", s.Antecedent)
	}
}

func TestUnwantedHappyPath(t *testing.T) {
	s, ok := Classify("If the token expires, then the system shall reject the request.")
	if !ok || s.Pattern != PatternUnwanted {
		t.Fatalf("expected unwanted match, got %+v ok=%v", s, ok)
	}
	if s.Antecedent != "the token expires" {
		t.Errorf("antecedent = %q", s.Antecedent)
	}
}

func TestUnwantedNoComma(t *testing.T) {
	// Accept the no-comma variant: "If X then the Y shall Z."
	s, ok := Classify("If the token expires then the system shall reject the request.")
	if !ok || s.Pattern != PatternUnwanted {
		t.Fatalf("expected unwanted match (no-comma variant), got %+v ok=%v", s, ok)
	}
}

func TestOptionalHappyPath(t *testing.T) {
	s, ok := Classify("Where two-factor is enabled, the system shall require a code.")
	if !ok || s.Pattern != PatternOptional {
		t.Fatalf("expected optional match, got %+v ok=%v", s, ok)
	}
	if s.Antecedent != "two-factor is enabled" {
		t.Errorf("antecedent = %q", s.Antecedent)
	}
}

func TestUnwantedBeatsAmbiguity(t *testing.T) {
	// An "If ... then ..." sentence must pick Unwanted, not anything
	// else. Locks the priority order in place.
	s, ok := Classify("If the cache is full, then the system shall evict the least-recently-used entry.")
	if !ok {
		t.Fatalf("expected a match")
	}
	if s.Pattern != PatternUnwanted {
		t.Errorf("expected unwanted, got %s; priority order is broken", s.Pattern)
	}
}

func TestNoMatch(t *testing.T) {
	cases := []string{
		"This sentence is not in any EARS form.",
		"The cache fills up over time.", // no modal verb
		"Users occasionally see a spinner.",
		"",
	}
	for _, c := range cases {
		if s, ok := Classify(c); ok {
			t.Errorf("expected no match for %q, got %+v", c, s)
		}
	}
}

func TestNegativeCaseUbiquitousDoesNotMatchEventDriven(t *testing.T) {
	s, ok := Classify("The system shall log every request.")
	if !ok || s.Pattern == PatternEventDriven {
		t.Errorf("ubiquitous-shape sentence should not match event_driven; got %+v", s)
	}
}

func TestMustModalityAccepted(t *testing.T) {
	for _, modal := range []string{"shall", "must", "will", "should", "may"} {
		text := "The system " + modal + " emit logs."
		s, ok := Classify(text)
		if !ok {
			t.Errorf("modal %q rejected on Ubiquitous: %q", modal, text)
		}
		if ok && s.Modality != modal {
			t.Errorf("modal slot = %q, want %q", s.Modality, modal)
		}
	}
}

func TestClassifyMultilineWrap(t *testing.T) {
	// Markdown specs hard-wrap paragraphs; parse.Paragraphs joins lines
	// within a paragraph with '\n'. EARS must tolerate this without the
	// regex anchors failing.
	input := "When operating in production mode, the gateway shall require TLS 1.3\nor higher for all connections."
	s, ok := Classify(input)
	if !ok || s.Pattern != PatternEventDriven {
		t.Fatalf("expected event_driven match on wrapped input, got %+v ok=%v", s, ok)
	}
	if s.Antecedent != "operating in production mode" {
		t.Errorf("antecedent = %q, want %q", s.Antecedent, "operating in production mode")
	}
	if s.Response != "require TLS 1.3 or higher for all connections" {
		t.Errorf("response = %q, want %q", s.Response, "require TLS 1.3 or higher for all connections")
	}
	if s.Subject != "gateway" {
		t.Errorf("subject = %q, want %q", s.Subject, "gateway")
	}
}

func TestClassifyLeadingAndTrailingWhitespace(t *testing.T) {
	s, ok := Classify("   The system shall log every request.   \n")
	if !ok || s.Pattern != PatternUbiquitous {
		t.Fatalf("expected ubiquitous match on padded input, got %+v ok=%v", s, ok)
	}
	if s.Subject != "system" {
		t.Errorf("subject = %q, want %q", s.Subject, "system")
	}
}

// TestPeriphrasticIsRequiredTo exercises the periphrastic deontic class:
// "is required to" expresses the same obligation modality as "shall"
// / "must", just with auxiliary-plus-infinitive grammar.
func TestPeriphrasticIsRequiredTo(t *testing.T) {
	input := "If the deployment is in production, then the gateway is required to enforce mutual TLS authentication."
	s, ok := Classify(input)
	if !ok {
		t.Fatalf("expected match, got none")
	}
	if s.Pattern != PatternUnwanted {
		t.Errorf("pattern = %s, want unwanted", s.Pattern)
	}
	if s.Modality != "is required to" {
		t.Errorf("modality = %q, want %q", s.Modality, "is required to")
	}
	if s.Antecedent != "the deployment is in production" {
		t.Errorf("antecedent = %q", s.Antecedent)
	}
	if s.Response != "enforce mutual TLS authentication" {
		t.Errorf("response = %q", s.Response)
	}
}

func TestPeriphrasticAreObligatedTo(t *testing.T) {
	input := "When a session ends, the cleanup workers are obligated to release every held lock."
	s, ok := Classify(input)
	if !ok || s.Pattern != PatternEventDriven {
		t.Fatalf("expected event_driven match, got %+v ok=%v", s, ok)
	}
	if s.Modality != "are obligated to" {
		t.Errorf("modality = %q, want %q", s.Modality, "are obligated to")
	}
}

func TestPeriphrasticIsProhibitedFrom(t *testing.T) {
	input := "The cache is prohibited from storing entries larger than 1 megabyte."
	s, ok := Classify(input)
	if !ok || s.Pattern != PatternUbiquitous {
		t.Fatalf("expected ubiquitous match, got %+v ok=%v", s, ok)
	}
	if s.Modality != "is prohibited from" {
		t.Errorf("modality = %q, want %q", s.Modality, "is prohibited from")
	}
	if s.Response != "storing entries larger than 1 megabyte" {
		t.Errorf("response = %q", s.Response)
	}
}

// TestPeriphrasticNegativePastTense is the anti-Trap-2 guard: a past-tense
// factual report using "required" must NOT trigger the deontic class.
// "has been required to" is narrative, not deontic.
func TestPeriphrasticNegativePastTense(t *testing.T) {
	inputs := []string{
		"The system has been required to log every request.",
		"The auditor's report required that the system enforce mutual TLS.",
		"In the past, the gateway was required to drop malformed packets.",
	}
	for _, input := range inputs {
		if s, ok := Classify(input); ok {
			t.Errorf("non-deontic input %q matched as %+v; should not match", input, s)
		}
	}
}

// TestPeriphrasticDoesNotShadowShall: a sentence containing both a
// short and a periphrastic modal must still parse cleanly. Specifically
// "shall" should match as modality when "is required to" doesn't appear
// in the slot position even if the response text contains a related
// phrase.
func TestPeriphrasticDoesNotShadowShall(t *testing.T) {
	s, ok := Classify("The system shall ensure that the cache is required to be flushed daily.")
	if !ok {
		t.Fatalf("expected match")
	}
	if s.Modality != "shall" {
		t.Errorf("modality = %q, want %q (periphrastic phrase inside response must not bleed into modality slot)", s.Modality, "shall")
	}
}

// TestStateInPrefixHappyPath covers the nominal state-prefix variant
// — grammatical equivalent of `While X, ...`. Both surfaces describe
// an ongoing condition; Slots.Pattern is PatternStateDriven for both.
func TestStateInPrefixHappyPath(t *testing.T) {
	s, ok := Classify("In staging environments, the system shall not enforce rate limits.")
	if !ok || s.Pattern != PatternStateDriven {
		t.Fatalf("expected state_driven match (nominal prefix), got %+v ok=%v", s, ok)
	}
	if s.Antecedent != "staging environments" {
		t.Errorf("antecedent = %q, want %q", s.Antecedent, "staging environments")
	}
	if s.Subject != "system" {
		t.Errorf("subject = %q, want %q", s.Subject, "system")
	}
	if s.Response != "not enforce rate limits" {
		t.Errorf("response = %q", s.Response)
	}
}

// TestStateInWithPeriphrasticModal asserts (X1)/(X2) interop: a nominal
// state-prefix with a periphrastic deontic modal should match cleanly.
func TestStateInWithPeriphrasticModal(t *testing.T) {
	s, ok := Classify("In production mode, the gateway is required to enforce TLS 1.3.")
	if !ok || s.Pattern != PatternStateDriven {
		t.Fatalf("expected state_driven match, got %+v ok=%v", s, ok)
	}
	if s.Antecedent != "production mode" {
		t.Errorf("antecedent = %q", s.Antecedent)
	}
	if s.Modality != "is required to" {
		t.Errorf("modality = %q", s.Modality)
	}
}

// TestStateInNegativeLocative: anti-Trap-2 guard. "In" with a locative
// (not state) meaning, or "In <X>" without a deontic modal in the
// response, must NOT match.
func TestStateInNegativeLocative(t *testing.T) {
	inputs := []string{
		"In the morning, users complain about latency.",              // no modal
		"In log output, errors appear bold.",                         // locative; no modal
		"In production mode, requests are processed by the gateway.", // "are processed" not deontic
	}
	for _, input := range inputs {
		if s, ok := Classify(input); ok {
			t.Errorf("non-state In-prefix %q matched as %+v; should not match", input, s)
		}
	}
}

// --- Class A: optional "then" connector in unwanted-pattern ---
// Mavin's canonical "If X, then Y" works (existing tests). The new
// surface "If X, Y" — comma alone, no "then" — also matches because
// the comma is sufficient to disambiguate the antecedent boundary.
// "If X Y" (neither comma nor then) MUST still reject — that's the
// overshoot guard.

func TestClassA_BareCommaUnwanted_Stress(t *testing.T) {
	s, ok := Classify("If the deployment is in production, the gateway is required to enforce mutual TLS authentication.")
	if !ok || s.Pattern != PatternUnwanted {
		t.Fatalf("expected unwanted match, got %+v ok=%v", s, ok)
	}
	if s.Antecedent != "the deployment is in production" {
		t.Errorf("antecedent = %q, want %q", s.Antecedent, "the deployment is in production")
	}
	if s.Modality != "is required to" {
		t.Errorf("modality = %q, want %q", s.Modality, "is required to")
	}
}

func TestClassA_BareCommaUnwanted_OOD(t *testing.T) {
	s, ok := Classify("If the load weight exceeds 110 percent of rated capacity, the system shall not initiate travel.")
	if !ok || s.Pattern != PatternUnwanted {
		t.Fatalf("expected unwanted, got %+v ok=%v", s, ok)
	}
	if s.Antecedent != "the load weight exceeds 110 percent of rated capacity" {
		t.Errorf("antecedent = %q", s.Antecedent)
	}
}

func TestClassA_BareCommaUnwanted_Synthetic(t *testing.T) {
	// Class A applies to fresh prose in the same class, not just the
	// stress/OOD fixtures — confirms class-justified, not phrasing-specific.
	s, ok := Classify("If the request fails, the worker shall retry once.")
	if !ok || s.Pattern != PatternUnwanted {
		t.Fatalf("expected unwanted, got %+v ok=%v", s, ok)
	}
}

func TestClassA_NegativeNoCommaNoThen(t *testing.T) {
	// Overshoot guard: with neither comma nor "then", the antecedent
	// boundary is ambiguous and the regex MUST reject.
	inputs := []string{
		"If the system is up the cache is warm.",
		"If the cache it is warm the system serves stale.",
	}
	for _, input := range inputs {
		if s, ok := Classify(input); ok {
			t.Errorf("Class A overshoot: %q matched as %+v; should reject (no comma, no then)", input, s)
		}
	}
}

// --- Class B: present-tense indicative as modal-equivalent ---
// Real spec text uses "the system rejects X" / "the gateway logs X"
// as prescriptive present-tense indicative. The permissive regex
// matches [a-z]{3,}s\b. The post-match particle guard rejects
// narrative state-change descriptions whose response starts with an
// adverbial particle ("the cache fills UP", "the car drives DOWN").

func TestClassB_IndicativeOptional_Stress(t *testing.T) {
	s, ok := Classify("Where a request body exceeds 1 MB, the system rejects it with HTTP 413.")
	if !ok || s.Pattern != PatternOptional {
		t.Fatalf("expected optional, got %+v ok=%v", s, ok)
	}
	if s.Antecedent != "a request body exceeds 1 MB" {
		t.Errorf("antecedent = %q", s.Antecedent)
	}
	if s.Modality != "rejects" {
		t.Errorf("modality = %q, want %q", s.Modality, "rejects")
	}
}

func TestClassB_IndicativeUbiquitous_Synthetic(t *testing.T) {
	s, ok := Classify("The gateway returns 401 on missing credentials.")
	if !ok || s.Pattern != PatternUbiquitous {
		t.Fatalf("expected ubiquitous, got %+v ok=%v", s, ok)
	}
	if s.Modality != "returns" {
		t.Errorf("modality = %q", s.Modality)
	}
}

func TestClassB_IndicativeEventDriven_Synthetic(t *testing.T) {
	s, ok := Classify("When a deploy starts, the orchestrator validates the manifest.")
	if !ok || s.Pattern != PatternEventDriven {
		t.Fatalf("expected event_driven, got %+v ok=%v", s, ok)
	}
	if s.Modality != "validates" {
		t.Errorf("modality = %q", s.Modality)
	}
}

func TestClassB_NegativeParticleGuard(t *testing.T) {
	// Overshoot guard: indicative verbs followed by an adverbial
	// particle ("up", "down", "over", ...) describe narrative state
	// changes, not deontic action. Must reject.
	inputs := []string{
		"The cache fills up over time.",            // existing TestNoMatch case
		"The car drives down the road.",            // "drives" + "down"
		"The system goes off when batteries fail.", // "goes" + "off"
		"The pressure rises over hours.",           // "rises" + "over"
	}
	for _, input := range inputs {
		if s, ok := Classify(input); ok {
			t.Errorf("Class B particle-overshoot: %q matched as %+v; should reject", input, s)
		}
	}
}

func TestClassB_StrictWinsOverPermissive(t *testing.T) {
	// Two-regex strategy regression: when a sentence has BOTH an
	// explicit periphrastic modal AND a plural-noun-shaped subject
	// token ("workers" — 7 chars ending in s), the strict regex must
	// win. Otherwise the permissive regex would consume "workers" as
	// modality and "are obligated to ..." as the response, which is
	// nonsense.
	s, ok := Classify("When a session ends, the cleanup workers are obligated to release every held lock.")
	if !ok || s.Pattern != PatternEventDriven {
		t.Fatalf("expected event_driven, got %+v ok=%v", s, ok)
	}
	if s.Modality != "are obligated to" {
		t.Errorf("modality = %q, want %q (strict regex must win over permissive)", s.Modality, "are obligated to")
	}
	if s.Subject != "cleanup workers" {
		t.Errorf("subject = %q, want %q", s.Subject, "cleanup workers")
	}
}

// --- Class C: indefinite / no-determiner subject ---
// Subjects with "A" / "An" / "Every" / "All" determiners, AND bare-
// plural subjects with no determiner at all ("hall buttons",
// "sessions"), now classify successfully. Overshoot guards: subjects
// with determiners NOT in our closed alternation ("Some", "Three",
// "Most") still match as bare-no-determiner, but the strict modal
// alternation gates whether the sentence overall is treated as a
// requirement.

func TestClassC_IndefiniteSubject_Stress(t *testing.T) {
	s, ok := Classify("A request that has been rejected shall not be retried by the system within 30 seconds.")
	if !ok || s.Pattern != PatternUbiquitous {
		t.Fatalf("expected ubiquitous, got %+v ok=%v", s, ok)
	}
	if s.Subject != "request that has been rejected" {
		t.Errorf("subject = %q, want %q", s.Subject, "request that has been rejected")
	}
	if s.Modality != "shall" {
		t.Errorf("modality = %q, want %q", s.Modality, "shall")
	}
}

func TestClassC_MayModalIndefiniteSubject_Stress(t *testing.T) {
	s, ok := Classify("A request that has been rejected may be retried after 10 seconds.")
	if !ok || s.Pattern != PatternUbiquitous {
		t.Fatalf("expected ubiquitous, got %+v ok=%v", s, ok)
	}
	if s.Modality != "may" {
		t.Errorf("modality = %q", s.Modality)
	}
}

func TestClassC_BarePluralSubject_OOD(t *testing.T) {
	s, ok := Classify("While the elevator is in maintenance lockout, hall buttons shall not accept calls.")
	if !ok || s.Pattern != PatternStateDriven {
		t.Fatalf("expected state_driven, got %+v ok=%v", s, ok)
	}
	if s.Subject != "hall buttons" {
		t.Errorf("subject = %q, want %q", s.Subject, "hall buttons")
	}
	if s.Antecedent != "the elevator is in maintenance lockout" {
		t.Errorf("antecedent = %q", s.Antecedent)
	}
}

func TestClassC_EveryDeterminer_Synthetic(t *testing.T) {
	s, ok := Classify("Every replica shall sync within 5 seconds.")
	if !ok || s.Pattern != PatternUbiquitous {
		t.Fatalf("expected ubiquitous, got %+v ok=%v", s, ok)
	}
	if s.Subject != "replica" {
		t.Errorf("subject = %q (Every consumed as determiner)", s.Subject)
	}
}

func TestClassC_AllDeterminer_Synthetic(t *testing.T) {
	s, ok := Classify("All audit entries are required to include the originator.")
	if !ok || s.Pattern != PatternUbiquitous {
		t.Fatalf("expected ubiquitous, got %+v ok=%v", s, ok)
	}
	if s.Modality != "are required to" {
		t.Errorf("modality = %q", s.Modality)
	}
}

func TestClassC_NegativeMissingModalRejects(t *testing.T) {
	// Overshoot guard: subjects without a determiner DO match the
	// regex prefix, but the modality alternation still gates whether
	// the sentence overall is a requirement. Without a modal (strict
	// or permissive), the sentence must reject.
	inputs := []string{
		"Three nodes failed last night.",              // failed: ed-suffix, no -s modal
		"Most users prefer dark themes.",              // prefer: no -s modal
		"Sessions occasionally drop after long idle.", // drop: no -s modal
	}
	for _, input := range inputs {
		if s, ok := Classify(input); ok {
			t.Errorf("Class C overshoot: %q matched as %+v; should reject (no modal)", input, s)
		}
	}
}

// --- Case-insensitive strict modality (RFC 2119 uppercase modals) ---
// Real specs (RFC 2119) uppercase their deontic modals: "MUST", "SHALL",
// "SHOULD", "MUST NOT". The strict modality alternation is wrapped in a
// (?i:...) group so these classify identically to their lowercase forms.
// permissiveModalityClass ([a-z]{3,}s\b) deliberately stays case-sensitive
// so uppercase plural nouns ("FRAMES") never get consumed as a modal.

func TestStrictModalUppercase_UnwantedMustDeny(t *testing.T) {
	s, ok := Classify("If an authorization code is used more than once, the authorization server MUST deny the request.")
	if !ok || s.Pattern != PatternUnwanted {
		t.Fatalf("expected unwanted, got %+v ok=%v", s, ok)
	}
	if s.Antecedent != "an authorization code is used more than once" {
		t.Errorf("antecedent = %q, want %q", s.Antecedent, "an authorization code is used more than once")
	}
	if s.Modality != "MUST" {
		t.Errorf("modality = %q, want %q", s.Modality, "MUST")
	}
}

func TestStrictModalUppercase_UbiquitousMustExpire(t *testing.T) {
	s, ok := Classify("The authorization code MUST expire shortly after it is issued.")
	if !ok || s.Pattern != PatternUbiquitous {
		t.Fatalf("expected ubiquitous, got %+v ok=%v", s, ok)
	}
	if s.Modality != "MUST" {
		t.Errorf("modality = %q, want %q", s.Modality, "MUST")
	}
}

// TestStrictModalUppercase_MustNotANoun is the precision case from the bug
// report: "frames"/"sends" are plural-noun/verb tokens the permissive class
// would grab, but with case-insensitive strict modality "MUST" wins and the
// subject stays "server" (not mis-parsed via the permissive [a-z]{3,}s\b).
func TestStrictModalUppercase_MustCloseNotANoun(t *testing.T) {
	s, ok := Classify("The server MUST close the connection upon receiving a frame that is not masked.")
	if !ok || s.Pattern != PatternUbiquitous {
		t.Fatalf("expected ubiquitous, got %+v ok=%v", s, ok)
	}
	if s.Modality != "MUST" {
		t.Errorf("modality = %q, want %q (permissive plural-noun must not win)", s.Modality, "MUST")
	}
	if s.Subject != "server" {
		t.Errorf("subject = %q, want %q", s.Subject, "server")
	}
}

func TestStrictModalUppercase_MustNotClassifies(t *testing.T) {
	// "MUST NOT" — the negated form must still classify (ubiquitous). The
	// "NOT" stays in the response slot; "MUST" alone is the modality.
	s, ok := Classify("The client MUST NOT use the authorization code more than once.")
	if !ok || s.Pattern != PatternUbiquitous {
		t.Fatalf("expected ubiquitous, got %+v ok=%v", s, ok)
	}
	if s.Modality != "MUST" {
		t.Errorf("modality = %q, want %q", s.Modality, "MUST")
	}
}

// TestStrictModalUppercase_FramesSpuriousMatchGone is the regression that
// the spurious permissive match is corrected: pre-fix, the lowercase-only
// strict regex missed "MUST" and the permissive [a-z]{3,}s\b grabbed the
// plural "frames"/"sends" as modality. With case-insensitivity, "MUST"
// wins strictly: subject="client", modality="MUST".
func TestStrictModalUppercase_FramesSpuriousMatchGone(t *testing.T) {
	s, ok := Classify("A client MUST mask all frames that it sends to the server.")
	if !ok || s.Pattern != PatternUbiquitous {
		t.Fatalf("expected ubiquitous, got %+v ok=%v", s, ok)
	}
	if s.Modality != "MUST" {
		t.Errorf("modality = %q, want %q (spurious 'frames'/'sends' match must be gone)", s.Modality, "MUST")
	}
	if s.Subject != "client" {
		t.Errorf("subject = %q, want %q", s.Subject, "client")
	}
}

// TestStrictModalLowercaseRegression confirms lowercase and mixed-case
// modals still classify after the (?i:...) wrap — no regression.
func TestStrictModalLowercaseRegression(t *testing.T) {
	cases := []struct {
		text     string
		modality string
	}{
		{"The system shall log every request.", "shall"},
		{"The system Shall log every request.", "Shall"},
		{"If the token expires, then the system shall reject the request.", "shall"},
		{"The gateway Must enforce TLS.", "Must"},
	}
	for _, c := range cases {
		s, ok := Classify(c.text)
		if !ok {
			t.Errorf("expected match for %q", c.text)
			continue
		}
		if s.Modality != c.modality {
			t.Errorf("modality = %q, want %q for %q", s.Modality, c.modality, c.text)
		}
	}
}

// --- pipe-delimited |Token| strip ---
//
// stripPipeTokens rewrites a balanced, space-free |Word| ABNF/notational
// field name to its inner text so the subject class (which rejects `|`)
// can span it. The mechanism is exercised directly here because it is
// deliberately NOT composed into the live normalize path (see the
// dormancy control below): every |Token| natural in the live corpus is
// double-gated, so wiring it would regress precision rather than lift.

// TestStripPipeTokens_BalancedTokenStripped is the positive mechanism
// case: a balanced, space-free |Token| collapses to its inner text and a
// clean subject–strict-modal sentence then classifies with correct slots.
func TestStripPipeTokens_BalancedTokenStripped(t *testing.T) {
	const in = "the |Sec-WebSocket-Extensions| header field MUST NOT appear more than once in an HTTP response."
	got := stripPipeTokens(in)
	const want = "the Sec-WebSocket-Extensions header field MUST NOT appear more than once in an HTTP response."
	if got != want {
		t.Fatalf("strip = %q, want %q", got, want)
	}
	s, ok := Classify(got)
	if !ok || s.Pattern != PatternUbiquitous {
		t.Fatalf("expected ubiquitous on stripped line, got %+v ok=%v", s, ok)
	}
	if s.Subject != "Sec-WebSocket-Extensions header field" {
		t.Errorf("subject = %q, want %q", s.Subject, "Sec-WebSocket-Extensions header field")
	}
	if s.Modality != "MUST" {
		t.Errorf("modality = %q, want %q (must classify via the strict deontic, not a permissive verb)", s.Modality, "MUST")
	}
}

// TestStripPipeTokens_AlternationStaysDropped is the must-not-misclassify
// control: a BNF alternation or shell-pipe fragment carries
// space-flanked / odd-count pipes and must be left untouched, so the line
// continues to DROP — the alternation is never welded into one subject.
func TestStripPipeTokens_AlternationStaysDropped(t *testing.T) {
	cases := []string{
		"The value | the default | the maximum are equivalent.",   // space-flanked pipes
		"Choose a | b for the mode.",                              // odd/space-flanked pipe
		"Every 2nd full-sized segment ACK'd |4.2.3.2 |x| | | | |", // tcp-delayed-ack table row (not a |Token| span)
	}
	for _, c := range cases {
		if got := stripPipeTokens(c); got != c {
			t.Errorf("alternation/table line was rewritten: %q -> %q (must be left untouched)", c, got)
		}
		if s, ok := Classify(c); ok {
			t.Errorf("alternation/table near-miss %q classified as %+v; must stay DROPPED", c, s)
		}
	}
}

// TestStripPipeTokens_WiredLiveCorpus is the load-bearing precision guard for
// the WIRED |Token| strip (stripPipeTokens is composed into
// normalize, see ears.go). It pins the two outcomes the
// wiring MUST produce on the live websocket-extensions natural.
//
//   - 5-5 (`However, the |…| MUST NOT …`) is the INTENDED LIFT: the pipe strip
//     plus clauseMap's rhetorical-`However,` strip expose a canonical
//     ubiquitous tail. It MUST now classify (ubiquitous, MUST, subject the
//     Sec-WebSocket-Extensions header field) — this is the MUST NOT the
//     downstream collide stage needs.
//   - 3-3 (bare-can) MUST STAY DROPPED. Stripping its |Token| surface exposes
//     a bare-`can` clause whose real deontic carrier is the irreducible-
//     polysemy word "can"; the permissive [a-z]{3,}s\b regex would otherwise
//     misread the downstream plural noun "instances" as a modality and
//     manufacture a false `unwanted`. The disjunctive-can routing is still
//     DEFERRED, so the bare-can
//     precision guard (subjectSwallowsBareCan, unwanted.go) must keep 3-3 out
//     of the classifier. This is the precision contract that lets the pipe strip
//     be wired without that routing.
//
// If 3-3 ever classifies here the bare-can guard has regressed (or the wiring
// order is wrong) and a false constraint reaches the pipeline — fail loudly.
func TestStripPipeTokens_WiredLiveCorpus(t *testing.T) {
	const lift = "However, the |Sec-WebSocket-Extensions| header field MUST NOT appear more than once in an HTTP response."
	s, ok := Classify(lift)
	if !ok {
		t.Fatalf("websocket-extensions 5-5 must now CLASSIFY on the wired path (the intended lift); got DROPPED")
	}
	if s.Pattern != PatternUbiquitous {
		t.Errorf("5-5 pattern = %q, want ubiquitous", s.Pattern)
	}
	if s.Subject != "Sec-WebSocket-Extensions header field" {
		t.Errorf("5-5 subject = %q, want %q", s.Subject, "Sec-WebSocket-Extensions header field")
	}
	if s.Modality != "MUST" {
		t.Errorf("5-5 modality = %q, want MUST (the MUST NOT must be carried as the deontic modal, not a permissive verb)", s.Modality)
	}

	const bareCan = "If multiple extensions are to be used, they can all be listed in a single |Sec-WebSocket-Extensions| header field or split between multiple instances of the |Sec-WebSocket-Extensions| header field."
	if s, ok := Classify(bareCan); ok {
		t.Fatalf("websocket-extensions 3-3 (bare-can) MUST stay DROPPED on the wired path; "+
			"the bare-can precision guard failed and a false classification got through: %+v", s)
	}

	// Mechanism proof: with the |Token| stripped, the bare-can subject swallows
	// "can" and the permissive regex would grab the plural noun "instances" as a
	// modality — exactly what subjectSwallowsBareCan rejects. Assert the guard is
	// what holds the line, so a future refactor that removes it fails HERE with a
	// named reason rather than only via the golden.
	stripped := stripPipeTokens(bareCan)
	m := unwantedPermissiveRe.FindStringSubmatch(normalize(stripped))
	if m == nil {
		t.Fatal("expected the stripped bare-can to still MATCH the unwanted permissive regex (the guard, not the regex, must be what drops it)")
	}
	subj := m[unwantedPermissiveRe.SubexpIndex("subject")]
	if !subjectSwallowsBareCan(subj) {
		t.Errorf("bare-can guard vacuous: subject %q does not trip subjectSwallowsBareCan — 3-3 would drop for the wrong reason", subj)
	}
}

// --- leading-subordinate-clause map ---
//
// clauseMap (composed into the live normalize path) rewrites a fronted
// `<connector> … ,` lead onto a recognised antecedent prefix so the
// otherwise-canonical EARS tail classifies WITH ITS GUARD PRESERVED. These
// controls assert the cases by SLOT CONTENTS (antecedent text,
// negation, pattern) — not classification booleans alone — because the
// precision contract is the guard polarity, not mere reachability.

// TestClauseMap_GuardPolarityPositives walks the positive cases and
// asserts each maps to the correct pattern AND carries the correct guard in
// its antecedent slot. The two natural-arm cases (imap 3-3, jwt-jose 5-5) and
// one representative of every connector in the closed table are covered, so a
// drift in any single connector mapping fails here with the offending slots.
func TestClauseMap_GuardPolarityPositives(t *testing.T) {
	cases := []struct {
		name       string
		in         string
		pattern    Pattern
		antecedent string // exact guard text the map must preserve
		modality   string
	}{
		{
			name:       "imap 3-3 Before->When (natural)",
			in:         "Before returning an OK to the client, the server MUST send the following untagged data to the client.",
			pattern:    PatternEventDriven,
			antecedent: "returning an OK to the client",
			modality:   "MUST",
		},
		{
			name:       "jwt-jose 5-5 Unless->If-not (natural, NEGATED guard)",
			in:         "Unless listed as a critical Header Parameter, per Section 4.1.11, all Header Parameters not defined by this specification MUST be ignored when not understood.",
			pattern:    PatternUnwanted,
			antecedent: "not listed as a critical Header Parameter, per Section 4.1.11",
			modality:   "MUST",
		},
		{
			name:       "https-closure 9-9 Because->When (precision)",
			in:         "Because HTTP uses connection closure to signal end of server data, client implementations MUST treat any premature closes as errors and the data received as potentially truncated.",
			pattern:    PatternEventDriven,
			antecedent: "HTTP uses connection closure to signal end of server data",
			modality:   "MUST",
		},
		{
			name:       "websocket-precision 9-9 Upon->When (precision)",
			in:         "Upon receipt of a Ping frame, an endpoint MUST send a Pong frame in response, unless it already received a Close frame.",
			pattern:    PatternEventDriven,
			antecedent: "receipt of a Ping frame",
			modality:   "MUST",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, ok := Classify(c.in)
			if !ok {
				t.Fatalf("positive case did not classify: %q", c.in)
			}
			if s.Pattern != c.pattern {
				t.Errorf("pattern = %q, want %q\n  slots: %+v", s.Pattern, c.pattern, s)
			}
			if s.Antecedent != c.antecedent {
				t.Errorf("guard not preserved: antecedent = %q, want %q", s.Antecedent, c.antecedent)
			}
			if s.Modality != c.modality {
				t.Errorf("modality = %q, want %q", s.Modality, c.modality)
			}
		})
	}
}

// TestClauseMap_UnlessPreservesGuardViaNegation pins the precision crux:
// the guarded `Unless X, Y MUST Z` and the unguarded `Y MUST Z`
// must produce DIFFERENT slots. The map preserves the guard as the NEGATED
// antecedent ("not X") on an unwanted pattern; the bare sentence is an
// ubiquitous with an empty antecedent. If the two collapsed to the same slots
// the guard would have been silently DELETED — manufacturing the stronger
// unconditional obligation, which is the hazard.
func TestClauseMap_UnlessPreservesGuardViaNegation(t *testing.T) {
	const guarded = "Unless X is set, Y MUST Z."
	const unguarded = "Y MUST Z."

	g, ok := Classify(guarded)
	if !ok {
		t.Fatalf("guarded sentence did not classify: %q", guarded)
	}
	if g.Pattern != PatternUnwanted {
		t.Errorf("guarded pattern = %q, want unwanted (Unless -> If not)", g.Pattern)
	}
	if g.Antecedent != "not X is set" {
		t.Errorf("guard polarity lost: antecedent = %q, want %q (the negation is the precision crux)", g.Antecedent, "not X is set")
	}

	u, ok := Classify(unguarded)
	if !ok {
		t.Fatalf("unguarded sentence did not classify: %q", unguarded)
	}
	if u.Pattern != PatternUbiquitous {
		t.Errorf("unguarded pattern = %q, want ubiquitous", u.Pattern)
	}
	if u.Antecedent != "" {
		t.Errorf("unguarded antecedent = %q, want empty", u.Antecedent)
	}

	// The contract: the ONLY-difference-is-the-guard pair must NOT collapse.
	if g.Pattern == u.Pattern && g.Antecedent == u.Antecedent {
		t.Fatalf("guarded and unguarded produced identical slots %+v — the Unless guard was dropped, not negated", g)
	}
}

// TestClauseMap_NearMissesStayDropped is the must-not-misclassify control: a
// leading clause without a recognised connector, a fronted clause whose tail
// has no modal, and a comma-less fronted clause must ALL stay DROPPED. None of
// these is a guarded EARS sentence, so the map must not manufacture one.
func TestClauseMap_NearMissesStayDropped(t *testing.T) {
	cases := []struct {
		name string
		in   string
	}{
		{"relative clause, not a connector", "The cache, which fills over time, returns stale data."},
		{"fronted clause but tail has no modal", "Before the timeout, users complain."},
		{"no comma -> not a clause boundary", "Before the timeout the server retries."},
		{"For-list lead but modal-less tail (dhcpv6 5-5)", "For Request, Renew, Information-request, Release, and Decline messages, it is allowed only if the Server Unicast option is configured."},
		// NOTE: the former "However-strip residual still pipe-gated (websocket-ext
		// 5-5)" near-miss is GONE — the pipe strip is wired and the
		// rhetorical-`However,` strip fires, so that line is now the intended LIFT
		// (ubiquitous, MUST NOT). It is pinned positively in
		// TestStripPipeTokens_WiredLiveCorpus, not as a near-miss here.

		// Discourse-marker collision: these share a
		// clauseMap connector surface (For/Before/Under) with a MODAL tail, so
		// the connector arm WOULD have fired — but the body is a bare adverbial
		// discourse idiom, not a condition. The guard-shaped-body gate
		// (looksLikeGuard) rejects them: a body with no clause-internal link and
		// no determiner-headed multi-token NP is not a guard, so the lead is left
		// unrewritten and the paragraph DROPS. "Under no circumstances, … MUST
		// fail" is the polarity-inverted case: the prose FORBIDS, so manufacturing
		// a guarded obligation would have been a precision defect, not just noise.
		{"discourse marker: For example (block probe)", "For example, the server MUST log the request."},
		{"discourse marker: Before long (block probe)", "Before long, the server MUST send a response."},
		{"discourse marker: Under no circumstances — polarity-inverted (block probe)", "Under no circumstances, the server MUST fail."},
		// Novel markers (not in the block) — these prove the gate GENERALISES
		// rather than memorising the three reported strings: an unseen bare
		// adverbial after a guard-bearing connector fails the same shape gate.
		{"novel discourse marker: Under normal conditions", "Under normal conditions, the system MUST stay online."},
		{"novel discourse marker: For instance", "For instance, the gateway MUST reject the packet."},

		// Det-headed multi-token ADVERBIALS. These share
		// the connector surface AND the determiner-headed-NP shape that the dropped
		// det-head arm would have admitted — but they are adverbial idioms, not
		// conditions: no clause-internal link, no clausal predicate. With the
		// det-head arm removed they fail the gate by SHAPE and DROP.
		{"det-head adverbial: For the most part", "For the most part, the server MUST log the request."},
		{"det-head adverbial: For the time being", "For the time being, the system MUST stay online."},
		{"det-head adverbial: For all practical purposes", "For all practical purposes, the gateway MUST reject the packet."},
		{"det-head adverbial: Under the same token", "Under the same token, the client MUST retry."},
		{"det-head adverbial: For the foreseeable future (novel)", "For the foreseeable future, the proxy MUST forward the frame."},
		{"det-head adverbial: Under the present circumstances (novel)", "Under the present circumstances, the daemon MUST shut down."},

		// The two link-free, verb-free det-head candidates the dropped arm was
		// added for (cbor 9-9, tls13-downgrade 7-7). Their guard NP head noun
		// ("requirements" / "ClientHello") does NOT recur in the post-comma body
		// (measured), so they are scope/preamble adverbials, not conditions — they
		// now correctly DROP rather than manufacture a false guarded antecedent.
		{"dropped det-head flip: cbor 9-9 (requirements absent from body)", "Under the core deterministic encoding requirements, indefinite-length items MUST appear."},
		{"dropped det-head flip: tls13-downgrade 7-7 (ClientHello absent from body)", "For every TLS 1.3 ClientHello, this vector MUST contain exactly one byte, set to zero, which corresponds to the \"null\" compression method in prior versions of TLS."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if s, ok := Classify(c.in); ok {
				t.Errorf("near-miss classified as %+v; must stay DROPPED\n  in: %q", s, c.in)
			}
		})
	}
}

// TestLooksLikeGuard pins the guard-shaped-body gate (remedy (b) for the
// discourse-marker collision) at the unit level: the
// gate ACCEPTS a body only when it has the shape of a genuine condition (a
// clause-internal link OR a 3+-token clausal predicate) and REJECTS bare
// adverbial discourse idioms. The reject set spans the three block markers,
// several novel bare adverbials, AND the det-headed MULTI-token adverbials that
// the dropped det-head arm would have falsely admitted
// — proving the gate generalises by SHAPE, with no token-count magic number and
// no marker allow/deny list. Every surviving live guard body accepts via the
// link or predicate arm.
func TestLooksLikeGuard(t *testing.T) {
	reject := []string{
		// block three
		"example", "long", "no circumstances",
		// novel / adversarial bare adverbials
		"addition", "course", "normal conditions", "instance",
		"anything else", "general", "particular", "summary",
		"any case", "no event", "all cases", "the meantime",
		// Det-headed MULTI-token adverbials — the gap the dropped det-head arm
		// left open. These have a determiner + 2+
		// further tokens (the shape the old guardDetHeadRe matched) but are
		// adverbial idioms, not conditions: no clause-internal link, no clausal
		// predicate. They MUST reject now that the syntactic det-head arm is gone.
		"the most part", "the time being", "all practical purposes",
		"the same token", "the foreseeable future", "the present circumstances",
		"all reasonable cases", "the broader context",
		// The two link-free, verb-free NP bodies the dropped arm was added for:
		// surface-identical to a referential guard, but their head noun does not
		// recur in the requirement body (measured), so they are NOT guards.
		"the core deterministic encoding requirements", // cbor 9-9 (dropped flip)
		"every TLS 1.3 ClientHello",                    // tls13-downgrade 7-7 (dropped flip)
	}
	for _, b := range reject {
		if looksLikeGuard(b) {
			t.Errorf("looksLikeGuard(%q) = true; non-condition body must be rejected (det-head arm is dropped)", b)
		}
	}
	accept := []string{
		"returning an OK to the client",                                 // gerund + prep
		"HTTP uses connection closure to signal end of server data",     // finite verb + prep
		"receipt of a Ping frame",                                       // prep "of"
		"not listed as a critical Header Parameter, per Section 4.1.11", // "as"/"per"
		"TLS 1.3 forbids renegotiation",                                 // clausal predicate (tls13-renegotiation 3-3)
		"X is set",                                                      // copula predicate
	}
	for _, b := range accept {
		if !looksLikeGuard(b) {
			t.Errorf("looksLikeGuard(%q) = false; a genuine condition body must be accepted (would eat a live golden guard)", b)
		}
	}
}

func TestRegistryPriorityOrder(t *testing.T) {
	// Build a Registry manually, register in *opposite* priority order,
	// and confirm Classify still picks by priority.
	r := NewRegistry()
	r.Register(&ubiquitousMatcher{}) // 10
	r.Register(&unwantedMatcher{})   // 60
	s, ok := r.Classify("If the cache is full, then the system shall evict the LRU entry.")
	if !ok || s.Pattern != PatternUnwanted {
		t.Errorf("expected unwanted via priority, got %+v ok=%v", s, ok)
	}
}

// --- periphrastic-permission modality ---
//
// The closed permissivePeriphrasticGroup (is/are not mandatory | is/are optional
// | may choose to) was added to strictModalityClass so every matcher recognises
// these permission surfaces uniformly. Unlike bare `can`, these forms carry NO
// capability/permission polysemy, so they admit no false requirement. The
// bare-`can` half is DEFERRED (proven irreducible); its standing defense is
// the subjectSwallowsBareCan guard, exercised by
// TestStripPipeTokens_WiredLiveCorpus above.

// TestPeriphrasticPermission_Positives asserts the permission surfaces
// classify with the permission phrase captured in the modality slot. "is
// optional" / "are optional" are sentence-FINAL forms with no response slot, so
// — measured against the live `<modal>\s+<response>.` matcher shape — they only
// classify when the optionality has a following clause to fill the response
// (e.g. "... is optional for clients."); a bare "The field is optional." carries
// no response and does NOT classify.
func TestPeriphrasticPermission_Positives(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		pattern  Pattern
		modality string
		subject  string
	}{
		{
			name:     "is not mandatory (ntp 5-5 surface)",
			in:       "A MAC is not mandatory after an extension field.",
			pattern:  PatternUbiquitous,
			modality: "is not mandatory",
			subject:  "MAC",
		},
		{
			name:     "may choose to",
			in:       "The client may choose to omit the field.",
			pattern:  PatternUbiquitous,
			modality: "may choose to",
			subject:  "client",
		},
		{
			name:     "is optional (with response clause)",
			in:       "The signature field is optional for unauthenticated requests.",
			pattern:  PatternUbiquitous,
			modality: "is optional",
			subject:  "signature field",
		},
		{
			name:     "are not mandatory",
			in:       "All extension fields are not mandatory in a minimal packet.",
			pattern:  PatternUbiquitous,
			modality: "are not mandatory",
			subject:  "extension fields",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, ok := Classify(c.in)
			if !ok {
				t.Fatalf("permission positive did not classify: %q", c.in)
			}
			if s.Pattern != c.pattern {
				t.Errorf("pattern = %q, want %q\n  slots: %+v", s.Pattern, c.pattern, s)
			}
			if s.Modality != c.modality {
				t.Errorf("modality = %q, want %q (permission phrase must fill the modality slot)", s.Modality, c.modality)
			}
			if s.Subject != c.subject {
				t.Errorf("subject = %q, want %q", s.Subject, c.subject)
			}
		})
	}
}

// TestPeriphrasticPermission_CapabilityNearMissDrops is the precision control:
// bare-`can` capability statements must STAY DROPPED. They share no surface
// feature with permission (proven irreducible), and the periphrastic group
// is lexically closed so it does not reach them. If any of these classified, the
// periphrastic group would have admitted the deferred bare-can hazard.
func TestPeriphrasticPermission_CapabilityNearMissDrops(t *testing.T) {
	drops := []string{
		"The server can fail.",
		"The cache can store entries.",
		"Things can break.",
	}
	for _, in := range drops {
		if s, ok := Classify(in); ok {
			t.Errorf("capability near-miss MUST stay DROPPED (bare-can deferred); %q classified as %+v", in, s)
		}
	}
}

// TestPeriphrasticPermission_NtpLiveFlip pins the single measured golden flip of
// the periphrastic-permission modality on the live corpus: ntp 5-5's `However, a MAC is not mandatory …;
// …` paragraph now classifies (ubiquitous, "is not mandatory"). This row
// looked gated on the However-strip AND the semicolon
// split landing together; on the live matcher the strip is ALREADY wired
// and the split proves UNNECESSARY — the ubiquitous response slot
// `.+?` absorbs the trailing `; an NTPv4 packet can include …` clause. Golden
// truth wins: the periphrastic group alone flips ntp 5-5 DROPPED→ubiquitous,
// and that is the EXACT row the regenerated reachability golden moves.
func TestPeriphrasticPermission_NtpLiveFlip(t *testing.T) {
	const ntp55 = "However, a MAC is not mandatory after an extension field; an NTPv4 packet can include one or more extension fields without including a MAC."
	s, ok := Classify(ntp55)
	if !ok {
		t.Fatalf("ntp 5-5 must now classify on the live path (the measured periphrastic-permission flip); got DROPPED")
	}
	if s.Pattern != PatternUbiquitous {
		t.Errorf("ntp 5-5 pattern = %q, want ubiquitous", s.Pattern)
	}
	if s.Modality != "is not mandatory" {
		t.Errorf("ntp 5-5 modality = %q, want %q", s.Modality, "is not mandatory")
	}
	if s.Subject != "MAC" {
		t.Errorf("ntp 5-5 subject = %q, want %q", s.Subject, "MAC")
	}
}

// --- definition pattern KIND ---

// TestDefinition_Positives is the positive proof: each named
// `label:` definitional stub classifies as the new PatternDefinition with the
// identifier in the Subject slot, the body in the Response slot, and an EMPTY
// Antecedent (a definition states no guarded condition). Each row is admitted
// by a DIFFERENT body-gate signal, exercising all three:
//
//   - tls13-extension-alert 5-5 — definitional passive opener ("Sent by ...").
//   - tls13-downgrade 11-11      — deontic modal ("... MUST have the value 0").
//   - ndp 5-5                    — value assignment ("0.33 * ... >= 9 ...").
func TestDefinition_Positives(t *testing.T) {
	cases := []struct {
		id, text, wantSubject string
	}{
		{
			"tls13-extension-alert 5-5 (passive opener)",
			"unsupported_extension:  Sent by endpoints receiving any handshake message containing an extension known to be prohibited for inclusion in the given handshake message, or including any extensions in a ServerHello or Certificate not first offered in the corresponding ClientHello or CertificateRequest.",
			"unsupported_extension",
		},
		{
			"tls13-downgrade 11-11 (deontic modal)",
			"legacy_compression_method:  A single byte which MUST have the value 0.",
			"legacy_compression_method",
		},
		{
			"ndp 5-5 (value assignment)",
			"Default: 0.33 * MaxRtrAdvInterval If MaxRtrAdvInterval >= 9 seconds; otherwise, the Default is MaxRtrAdvInterval.",
			"Default",
		},
	}
	for _, c := range cases {
		c := c
		t.Run(truncate(c.id), func(t *testing.T) {
			s, ok := Classify(c.text)
			if !ok {
				t.Fatalf("%s must classify as definition; got DROPPED", c.id)
			}
			if s.Pattern != PatternDefinition {
				t.Errorf("pattern = %q, want %q", s.Pattern, PatternDefinition)
			}
			if s.Subject != c.wantSubject {
				t.Errorf("subject = %q, want %q", s.Subject, c.wantSubject)
			}
			if s.Antecedent != "" {
				t.Errorf("antecedent = %q, want empty (a definition carries no guard; the empty slot is what keeps canon's antecedent collection neutral)", s.Antecedent)
			}
			if s.Response == "" {
				t.Errorf("response is empty; the definition body must be carried in the Response slot")
			}
		})
	}
}

// TestDefinition_FloodControlStaysDropped is the must-not-misclassify control
// for the definition pattern. A
// `label:`-shaped line whose body carries NO normative force (no deontic modal,
// no value assignment, no definitional passive opener) must FAIL the body gate
// CLOSED and stay DROPPED — otherwise the pervasive non-normative annotations of
// spec prose would flood the model with false definitions. `Figure 3:` is a
// second layer: its multi-word `word number:` label fails the single-identifier
// head outright.
func TestDefinition_FloodControlStaysDropped(t *testing.T) {
	cases := []string{
		"Note: this is informational.",
		"Figure 3: the message format.",
		"Example: see Section 4.",
		"Section 4.1: the parameter is described elsewhere.",
		"Table 2: a summary of the fields.",
	}
	for _, c := range cases {
		if s, ok := Classify(c); ok {
			t.Errorf("flood-control near-miss %q classified as %+v; must stay DROPPED", c, s)
		}
	}
}

// TestDefinition_PriorityPinnedBelowUbiquitous pins the definition priority
// invariant: definition is the LOWEST-priority matcher (5, below ubiquitous's
// 10), so every requirement pattern wins first. A sentence that is BOTH
// label-shaped AND a canonical requirement must classify as the requirement,
// never as a definition. Here "field: the value MUST be present." is both a
// `label:` stub (its body even carries a deontic modal, so the definition body
// gate WOULD admit it) and — once read past the label — would never out-rank a
// genuine requirement. The dispatch order guarantees the requirement wins.
func TestDefinition_PriorityPinnedBelowUbiquitous(t *testing.T) {
	// A clean ubiquitous sentence that is ALSO label-shaped with a normative
	// body. Ubiquitous (priority 10) must win over definition (priority 5).
	const both = "The field MUST be present."
	s, ok := Classify(both)
	if !ok {
		t.Fatalf("sentence must classify; got DROPPED")
	}
	if s.Pattern != PatternUbiquitous {
		t.Errorf("pattern = %q, want ubiquitous (priority pin: a requirement out-ranks a definition)", s.Pattern)
	}

	// Direct priority assertion: the definition matcher must rank strictly
	// below ubiquitous so the registry's descending-priority dispatch always
	// reaches ubiquitous first.
	if got := (definitionMatcher{}).Priority(); got >= (ubiquitousMatcher{}).Priority() {
		t.Errorf("definition priority %d must be strictly below ubiquitous priority %d", got, (ubiquitousMatcher{}).Priority())
	}
}

// TestDefinition_DnsTtlStaysDropped pins the boundary: the
// arithmetic/type-domain half stays DSL-gated, NOT front-end-gated. dns-ttl 5-5
// (`TTL  a 32 bit unsigned integer ...`) is NOT a `label:` stub — `TTL` is
// followed by spaces, not a colon — so the definition matcher never fires and
// the row stays DROPPED, exactly as the regenerated golden records. The
// value-domain DSL capability is the gate for this row, not EARS.
func TestDefinition_DnsTtlStaysDropped(t *testing.T) {
	const dnsTtl55 = "TTL             a 32 bit unsigned integer that specifies the time interval (in seconds) that the resource record may be cached before it should be discarded."
	if s, ok := Classify(dnsTtl55); ok {
		t.Errorf("dns-ttl 5-5 classified as %+v; it must stay DROPPED (value-domain DSL-gated, not a label: definition)", s)
	}
}

// TestDefinition_BodyGateSignals isolates the three normative-force signals of
// definitionBodyIsNormative so a regression in any one is caught directly: a
// label body lacking ALL three drops; a body carrying ANY one classifies.
func TestDefinition_BodyGateSignals(t *testing.T) {
	pass := []string{
		"alert_code:  Sent by the receiver on a malformed frame.", // passive opener
		"max_age:  The value MUST be a positive integer.",         // deontic modal
		"window:  initial size = 0.75 * MaxWindow.",               // value assignment
	}
	for _, c := range pass {
		if s, ok := Classify(c); !ok || s.Pattern != PatternDefinition {
			t.Errorf("normative-body label %q must classify as definition; got %+v ok=%v", c, s, ok)
		}
	}
	const drop = "annotation:  this paragraph is purely descriptive prose."
	if s, ok := Classify(drop); ok {
		t.Errorf("non-normative label %q classified as %+v; must stay DROPPED", drop, s)
	}
}

// --- narrow comma-list subject ---

// TestCommaListSubject_Positives is the positive proof: a coordinated
// comma-list noun phrase ("Any A, B, and C") immediately followed by a strict
// modal classifies as ubiquitous with the WHOLE list as the subject (the
// internal commas folded out). It exercises both the "and" and "or" list
// closers and a bare-no-determiner plural list — proving the fold generalises
// past the single live flip rather than memorising one sentence.
func TestCommaListSubject_Positives(t *testing.T) {
	cases := []struct {
		id, text, wantSubject, wantModality string
	}{
		{"any-list (design control)", "Any A, B, and C MUST be cleared.", "Any A B and C", "MUST"},
		{"or-list closer", "The header, the trailer, or the checksum MUST be present.", "header the trailer or the checksum", "MUST"},
		{"bare-plural list, may modal", "Sensors, actuators, and relays may report status.", "Sensors actuators and relays", "may"},
	}
	for _, c := range cases {
		t.Run(c.id, func(t *testing.T) {
			s, ok := Classify(c.text)
			if !ok || s.Pattern != PatternUbiquitous {
				t.Fatalf("comma-list subject must classify ubiquitous; got %+v ok=%v", s, ok)
			}
			if s.Subject != c.wantSubject {
				t.Errorf("subject = %q, want %q (the comma list folded into one subject)", s.Subject, c.wantSubject)
			}
			if s.Modality != c.wantModality {
				t.Errorf("modality = %q, want %q", s.Modality, c.wantModality)
			}
		})
	}
}

// TestCommaListSubject_SmtpLiveFlip pins the SINGLE measured golden flip of the
// comma-list fold on the live corpus: smtp-rset-close-mutant 3-3's `Any stored sender,
// recipients, and mail data MUST be discarded, …` paragraph now classifies
// (ubiquitous, MUST) with the full coordinated list as the subject. This is the
// exact (and only) row the regenerated reachability golden moves — the other candidate
// rows do NOT flip under the measured-correct mechanism (see
// TestCommaListSubject_NearMissesStayDropped).
func TestCommaListSubject_SmtpLiveFlip(t *testing.T) {
	const smtp33 = "Any stored sender, recipients, and mail data MUST be discarded, and all buffers and state tables cleared."
	s, ok := Classify(smtp33)
	if !ok {
		t.Fatalf("smtp 3-3 must now classify on the live path (the measured comma-list flip); got DROPPED")
	}
	if s.Pattern != PatternUbiquitous {
		t.Errorf("smtp 3-3 pattern = %q, want ubiquitous", s.Pattern)
	}
	if s.Modality != "MUST" {
		t.Errorf("smtp 3-3 modality = %q, want %q", s.Modality, "MUST")
	}
	if s.Subject != "Any stored sender recipients and mail data" {
		t.Errorf("smtp 3-3 subject = %q, want the folded list %q", s.Subject, "Any stored sender recipients and mail data")
	}
}

// TestCommaListSubject_NearMissesStayDropped is the must-not-misclassify control.
// Two independent precision signals each keep a non-list comma span DROPPED:
//
//   - the LIST SIGNATURE requirement: a single-item comma parenthetical carries
//     no ", and"/", or" coordination, so it is the WRONG shape and is not folded.
//     "The Hop-by-Hop Options header, when present, must ..." (ipv6-extension-
//     headers 3-3) is this case — it looks like a
//     flip candidate, but measured it is a `, when present,` parenthetical, not a list;
//     folding it would manufacture the bad subject "Hop-by-Hop Options header
//     when present". It stays DROPPED.
//   - the SUBORDINATOR reject: a relativizer/subordinator in the span marks an
//     embedded clause. "The cache, which fills over time, returns stale data."
//     is rejected (an embedded clause is not a requirement subject)
//     and additionally carries no strict modal — it stays DROPPED.
//
// The non-list / single-subject rows must also be UNMOVED: a comma-free subject
// is never touched, and an apposition with a strict modal but no list
// coordination ("The server, a stateless proxy, MUST forward the frame.") is not
// a list and stays as the matchers already handle it (DROPPED — the apposition
// comma is not a list).
func TestCommaListSubject_NearMissesStayDropped(t *testing.T) {
	cases := []struct {
		name string
		in   string
	}{
		{"parenthetical, no list signature (ipv6-ext 3-3)", "The Hop-by-Hop Options header, when present, must immediately follow the IPv6 header."},
		{"relative clause subordinator + no strict modal", "The cache, which fills over time, returns stale data."},
		{"that-subordinator inside an otherwise list-shaped span", "The fields, that are set, and the flags MUST be cleared."},
		{"apposition, not a coordinated list", "The server, a stateless proxy, MUST forward the frame."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if s, ok := Classify(c.in); ok {
				t.Errorf("near-miss classified as %+v; must stay DROPPED\n  in: %q", s, c.in)
			}
		})
	}
}

// TestCommaListSubject_SingleSubjectUnmoved guards that the fold is inert on the
// canonical single-subject shapes the matchers already classify: a comma-free
// ubiquitous and a comma-free unwanted must keep their exact prior slots. The
// pre-pass only fires on a leading comma-LIST span, so these are untouched.
func TestCommaListSubject_SingleSubjectUnmoved(t *testing.T) {
	if s, ok := Classify("The server MUST send a response."); !ok ||
		s.Pattern != PatternUbiquitous || s.Subject != "server" || s.Modality != "MUST" {
		t.Errorf("single-subject ubiquitous moved: %+v ok=%v", s, ok)
	}
	if s, ok := Classify("If the link drops, the client MUST retry."); !ok ||
		s.Pattern != PatternUnwanted || s.Subject != "client" || s.Modality != "MUST" {
		t.Errorf("single-subject unwanted moved: %+v ok=%v", s, ok)
	}
}

// TestDottedVersionSubject_Positives pins the dotted-version fold:
// a subject leading with a dotted version
// token classifies, with the inter-digit dot folded out of the SUBJECT slot
// ("TLS 1.3" -> "TLS 13", the accepted form). The dot in
// the subject character class was the sole blocker; the modal and tail are
// already canonical.
func TestDottedVersionSubject_Positives(t *testing.T) {
	cases := []struct {
		id, text, wantSubject, wantModality string
	}{
		{"design control (dot removed)", "TLS 1.3 servers MUST check the downgrade sentinel.", "TLS 13 servers", "MUST"},
		{"http/1.1-style inter-digit dot", "HTTP 1.1 proxies MUST forward the header.", "HTTP 11 proxies", "MUST"},
		{"multi-dot version folds fully", "Version 2.0.1 clients MUST upgrade.", "Version 201 clients", "MUST"},
	}
	for _, c := range cases {
		t.Run(c.id, func(t *testing.T) {
			s, ok := Classify(c.text)
			if !ok || s.Pattern != PatternUbiquitous {
				t.Fatalf("dotted-version subject must classify ubiquitous; got %+v ok=%v", s, ok)
			}
			if s.Subject != c.wantSubject {
				t.Errorf("subject = %q, want %q (inter-digit dot folded)", s.Subject, c.wantSubject)
			}
			if s.Modality != c.wantModality {
				t.Errorf("modality = %q, want %q", s.Modality, c.wantModality)
			}
		})
	}
}

// TestDottedVersionSubject_LiveFlip pins the SINGLE measured golden delta of
// the dotted-version fold on the live corpus: tls13-downgrade-compression-precision 3-3
// ("TLS 1.3 servers which negotiate TLS 1.2 or below ... MUST set ...") and 5-5
// ("TLS 1.3 clients receiving a ServerHello indicating TLS 1.2 or below MUST
// check ...") both flip DROPPED->ubiquitous. These are the exact (and only) two
// rows the regenerated reachability golden moves; both are mutant-arm, so the
// natural-arm headline is unchanged.
func TestDottedVersionSubject_LiveFlip(t *testing.T) {
	cases := []struct{ id, in string }{
		{"tls13-downgrade 3-3", "TLS 1.3 servers which negotiate TLS 1.2 or below in response to a ClientHello MUST set the last 8 bytes of their Random value specially in their ServerHello."},
		{"tls13-downgrade 5-5", "TLS 1.3 clients receiving a ServerHello indicating TLS 1.2 or below MUST check that the last 8 bytes are not equal to either of these values."},
	}
	for _, c := range cases {
		t.Run(c.id, func(t *testing.T) {
			s, ok := Classify(c.in)
			if !ok {
				t.Fatalf("%s must now classify (the measured dotted-version flip); got DROPPED", c.id)
			}
			if s.Pattern != PatternUbiquitous {
				t.Errorf("%s pattern = %q, want ubiquitous", c.id, s.Pattern)
			}
			if s.Modality != "MUST" {
				t.Errorf("%s modality = %q, want MUST", c.id, s.Modality)
			}
		})
	}
}

// TestDottedVersionSubject_AbbreviationStaysDropped is the must-not-
// misclassify control: a bare mid-subject dot is folded ONLY when flanked by
// two digits, so an abbreviation dot and a sentence-final period are never
// inter-digit and the paragraph stays DROPPED exactly as before. The sentence
// splitting the regression bed relies on must hold — none of these gains a
// dotted subject.
func TestDottedVersionSubject_AbbreviationStaysDropped(t *testing.T) {
	cases := []struct{ name, in string }{
		{"abbreviation Fig.", "Fig. 3 shows the message format."},
		{"abbreviation Sec.", "Sec. 4 applies here."},
		{"abbreviation No. before a modal", "No. 5 servers MUST retry."},
		{"single-letter dotted near-miss", "A.B servers MUST retry."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if s, ok := Classify(c.in); ok {
				t.Errorf("abbreviation near-miss classified as %+v; must stay DROPPED\n  in: %q", s, c.in)
			}
		})
	}
}

// TestDottedVersionSubject_NonSubjectDotsPreserved guards the fold's scoping:
// it folds the SUBJECT run only, so an inter-digit dot in the RESPONSE
// (a value-domain numeric "less than 0.5 seconds") and in the ANTECEDENT of a
// conditional (a "per Section 4.1.11," section reference) keep their dots and
// their fidelity. The conditional case is the jwt-jose 5-5 post-clauseMap form;
// corrupting its section number would silently break the guard-polarity
// contract TestClauseMap_GuardPolarityPositives pins.
func TestDottedVersionSubject_NonSubjectDotsPreserved(t *testing.T) {
	// Response-side numeric retained.
	if s, ok := Classify("The delay MUST be less than 0.5 seconds."); !ok ||
		s.Response != "be less than 0.5 seconds" {
		t.Errorf("response numeric corrupted: response = %q ok=%v (want the dot preserved)", s.Response, ok)
	}
	// Antecedent-side section reference retained (jwt-jose 5-5 surface, mapped).
	s, ok := Classify("Unless listed as a critical Header Parameter, per Section 4.1.11, all Header Parameters not defined by this specification MUST be ignored when not understood.")
	if !ok || s.Pattern != PatternUnwanted {
		t.Fatalf("jwt-jose 5-5 must classify unwanted; got %+v ok=%v", s, ok)
	}
	if s.Antecedent != "not listed as a critical Header Parameter, per Section 4.1.11" {
		t.Errorf("antecedent section ref corrupted: %q (the dotted Section number must be preserved)", s.Antecedent)
	}
}
