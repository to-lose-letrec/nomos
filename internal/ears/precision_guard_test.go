package ears_test

// precision_guard_test.go is the STANDING-CONTRACT guard for the EARS
// reachability program — the analog of internal/corpusgen/precision_guard_test.go
// for the FRONT-END (parse + ears) layer. The individual pre-pass behaviours are
// exercised in detail elsewhere (ears_test.go for the per-pre-pass positives and
// near-misses, reachability_test.go for the golden ledger and the natural-arm
// headline, realprose_test.go for the live-corpus classification). This file
// pins the invariants that, together, define "the EARS-reachability pre-pass chain
// landed correctly and must not silently regress".
//
// It adds THREE standing contracts on top of the existing tests; it does NOT
// weaken or replace any of them. The pre-pass controls stay where they are — this
// file additionally enumerates them as a single, countable PRECISION contract so
// that a CI failure here names the precision floor of the WHOLE chain, not only
// the one pre-pass whose detailed sibling broke.
//
//  1. PRECISION SUITE (TestPrecisionGuard_SliceControls): one table-driven test
//     collecting EVERY pre-pass's must-not-misclassify control sentence (and the
//     must-classify-correctly Unless guard-polarity row), each tagged with the
//     family it guards. A non-vacuity check asserts the table covers all named
//     families by count, so a future deletion of a whole family's controls trips
//     CI here rather than passing silently.
//
//  2. HEADLINE breakdown (TestPrecisionGuard_NaturalArmHeadlineBreakdown): the
//     17 / 10 / 7 natural-arm headline is already pinned as a derived contract in
//     reachability_test.go:TestReachabilityNaturalArmHeadline. This guard ADDS
//     the per-family breakdown the sibling lacks — the two naturals the chain
//     RECOVERED to fully-classifying (ntp via the periphrastic-permission modality, tls13-extension-alert via the definition pattern)
//     are pinned as a named set derived from buildLedger, so any EARS change that
//     moved one of them back across the classified/dropped boundary names ITSELF.
//
//  3. CROSS-LAYER E2E (TestPrecisionGuard_RecoveredReachabilityReachesGate): one
//     z3-gated proof that a SYNTHETIC paragraph in a RECOVERED shape (a fronted
//     "Unless X," guarded pair in the clauseMap shape) flows the whole way:
//     parse -> ears (classifies, with the guard preserved as a negated
//     antecedent) -> stub-lift gold-DSL construction -> lower -> solve -> defect.
//     The paragraph is HAND-AUTHORED in the recovered shape, NOT lifted from a
//     natural fixture (naturals stay eval-only). It skips (not fails) when z3 is
//     unavailable, mirroring the corpusgen convention
//     (boundary_test.go:countContradictions / solve.ErrZ3NotFound).
//
// No LLM, no paid lift. Item 1 is pure deterministic regex classification; item 2
// is the model-free golden ledger; item 3 hand-pins the gold DSL and runs it
// through the identical lower -> solve -> classify chain score.go drives.

import (
	"context"
	"errors"
	"sort"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/ears"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/parse"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// ============================================================================
// (1) PRECISION SUITE — the consolidated must-not-misclassify contract.
// ============================================================================

// sliceControl is one enumerated control sentence pulled from the per-pre-pass
// tests. The contract is expressed by wantClassifies:
//
//   - wantClassifies == false: the canonical must-not-misclassify control. The
//     sentence is a near-miss the pre-pass's mechanism must NOT manufacture into a
//     constraint; it MUST stay DROPPED (Classify returns ok=false).
//   - wantClassifies == true: a must-classify-CORRECTLY row (the Unless
//     guard-polarity case). It must classify AND carry the exact pattern,
//     modality, and — load-bearingly — the NEGATED antecedent that proves the
//     guard was preserved rather than deleted.
//
// family is the pre-pass/mechanism the row guards; the non-vacuity check asserts
// every named family is represented.
type sliceControl struct {
	name           string
	family         string
	in             string
	wantClassifies bool
	// The four fields below are asserted ONLY when wantClassifies is true.
	wantPattern    ears.Pattern
	wantModality   string
	wantAntecedent string
}

// The closed set of families the EARS-reachability chain guards. The
// non-vacuity check pins the table against this list by count, so dropping a
// whole family's controls fails CI rather than passing silently.
var sliceControlFamilies = []string{
	"discourse-marker",
	"det-head",
	"guard-polarity",
	"pipe-alternation",
	"bare-can",
	"capability-can",
	"flood-control",
	"priority",
	"parenthetical-relative",
	"abbreviation-dots",
	"numeric-preservation",
}

// sliceControls is the consolidated table. Every must-not-misclassify sentence
// is pulled VERBATIM from the per-pre-pass test it guards (cited inline). The
// originals stay where they are; this enumeration ADDS a single countable
// contract over the whole chain.
var sliceControls = []sliceControl{
	// --- discourse-marker collision (ears_test.go:TestClauseMap_NearMissesStayDropped).
	// A bare adverbial idiom after a guard-bearing connector is NOT a condition;
	// the looksLikeGuard shape gate must leave the lead unrewritten => DROP.
	{name: "for_example_block", family: "discourse-marker", in: "For example, the server MUST log the request."},
	{name: "before_long_block", family: "discourse-marker", in: "Before long, the server MUST send a response."},
	{name: "under_no_circumstances_polarity_inverted", family: "discourse-marker", in: "Under no circumstances, the server MUST fail."},
	{name: "under_normal_conditions_novel", family: "discourse-marker", in: "Under normal conditions, the system MUST stay online."},
	{name: "for_instance_novel", family: "discourse-marker", in: "For instance, the gateway MUST reject the packet."},

	// --- det-headed multi-token adverbials (ears_test.go:TestClauseMap_NearMissesStayDropped).
	// Determiner-headed NP idioms whose head noun does NOT recur in the body —
	// scope/preamble adverbials, not conditions. The dropped det-head arm means
	// they fail the gate by shape and DROP.
	{name: "for_the_most_part", family: "det-head", in: "For the most part, the server MUST log the request."},
	{name: "for_the_time_being", family: "det-head", in: "For the time being, the system MUST stay online."},
	{name: "under_the_same_token", family: "det-head", in: "Under the same token, the client MUST retry."},
	{name: "cbor_9_9_requirements_absent", family: "det-head", in: "Under the core deterministic encoding requirements, indefinite-length items MUST appear."},
	{name: "tls13_downgrade_7_7_clienthello_absent", family: "det-head", in: "For every TLS 1.3 ClientHello, this vector MUST contain exactly one byte, set to zero, which corresponds to the \"null\" compression method in prior versions of TLS."},

	// --- guard-polarity (ears_test.go:TestClauseMap_NearMissesStayDropped + TestClauseMap_UnlessPreservesGuardViaNegation).
	// Two MUST-stay-DROPPED non-guards...
	{name: "relative_clause_not_connector", family: "guard-polarity", in: "The cache, which fills over time, returns stale data."},
	{name: "for_list_modal_less_tail_dhcpv6_5_5", family: "guard-polarity", in: "For Request, Renew, Information-request, Release, and Decline messages, it is allowed only if the Server Unicast option is configured."},
	// ...and the load-bearing MUST-CLASSIFY-CORRECTLY guard-polarity case: the
	// Unless guard MUST survive as a NEGATED antecedent (the precision crux).
	{
		name: "unless_preserves_guard_via_negation", family: "guard-polarity",
		in:             "Unless X is set, Y MUST Z.",
		wantClassifies: true,
		wantPattern:    ears.PatternUnwanted,
		wantModality:   "MUST",
		wantAntecedent: "not X is set",
	},

	// --- pipe alternation (ears_test.go:TestStripPipeTokens_AlternationStaysDropped).
	// Space-flanked / odd-count pipes are BNF alternations or table rows; the
	// strip must leave them untouched => DROP (never welded into one subject).
	{name: "space_flanked_pipes", family: "pipe-alternation", in: "The value | the default | the maximum are equivalent."},
	{name: "odd_space_flanked_pipe", family: "pipe-alternation", in: "Choose a | b for the mode."},
	{name: "tcp_delayed_ack_table_row", family: "pipe-alternation", in: "Every 2nd full-sized segment ACK'd |4.2.3.2 |x| | | | |"},

	// --- bare-can (ears_test.go:TestStripPipeTokens_WiredLiveCorpus, both live fixtures).
	// websocket-extensions 3-3: stripping the |Token| exposes a bare-`can`
	// clause; the subjectSwallowsBareCan guard must keep it DROPPED so the
	// permissive regex does not misread the plural noun "instances" as a modality.
	{name: "websocket_3_3_bare_can_stays_dropped", family: "bare-can", in: "If multiple extensions are to be used, they can all be listed in a single |Sec-WebSocket-Extensions| header field or split between multiple instances of the |Sec-WebSocket-Extensions| header field."},
	// websocket-extensions 5-5 IS the intended lift (the precision PAIR to 3-3):
	// the pipe strip + However-strip expose a canonical ubiquitous MUST NOT tail.
	{
		name: "websocket_5_5_intended_lift_classifies", family: "bare-can",
		in:             "However, the |Sec-WebSocket-Extensions| header field MUST NOT appear more than once in an HTTP response.",
		wantClassifies: true,
		wantPattern:    ears.PatternUbiquitous,
		wantModality:   "MUST",
		wantAntecedent: "",
	},

	// --- capability-can (ears_test.go:TestPeriphrasticPermission_CapabilityNearMissDrops).
	// Bare-`can` capability statements carry irreducible polysemy and are
	// DEFERRED; they must STAY DROPPED so the pre-pass admits no false requirement.
	{name: "server_can_fail", family: "capability-can", in: "The server can fail."},
	{name: "cache_can_store_entries", family: "capability-can", in: "The cache can store entries."},
	{name: "things_can_break", family: "capability-can", in: "Things can break."},

	// --- flood-control (ears_test.go:TestDefinition_FloodControlStaysDropped + TestDefinition_DnsTtlStaysDropped).
	// A `label:`-shaped line whose body carries NO normative force must fail the
	// definition body gate CLOSED and DROP, so non-normative spec annotations do
	// not flood the model with false definitions.
	{name: "note_informational", family: "flood-control", in: "Note: this is informational."},
	{name: "figure_3_multiword_label", family: "flood-control", in: "Figure 3: the message format."},
	{name: "example_see_section", family: "flood-control", in: "Example: see Section 4."},
	{name: "table_2_summary", family: "flood-control", in: "Table 2: a summary of the fields."},
	{name: "dns_ttl_5_5_not_a_label", family: "flood-control", in: "TTL             a 32 bit unsigned integer that specifies the time interval (in seconds) that the resource record may be cached before it should be discarded."},

	// --- priority (ears_test.go:TestDefinition_PriorityPinnedBelowUbiquitous).
	// A sentence that is BOTH label-shaped (normative body) AND a canonical
	// requirement MUST classify as the requirement — definition (priority 5) must
	// never out-rank ubiquitous (priority 10).
	{
		name: "label_shaped_requirement_wins_ubiquitous", family: "priority",
		in:             "The field MUST be present.",
		wantClassifies: true,
		wantPattern:    ears.PatternUbiquitous,
		wantModality:   "MUST",
		wantAntecedent: "",
	},

	// --- parenthetical / relative (ears_test.go:TestCommaListSubject_NearMissesStayDropped).
	// A single-item comma parenthetical carries no list signature; a
	// relativizer/subordinator marks an embedded clause; an apposition is not a
	// coordinated list. None is a comma-list subject => none is folded => DROP.
	{name: "ipv6_ext_3_3_parenthetical_no_list", family: "parenthetical-relative", in: "The Hop-by-Hop Options header, when present, must immediately follow the IPv6 header."},
	{name: "relative_clause_subordinator_no_modal", family: "parenthetical-relative", in: "The cache, which fills over time, returns stale data."},
	{name: "that_subordinator_inside_listshaped_span", family: "parenthetical-relative", in: "The fields, that are set, and the flags MUST be cleared."},
	{name: "apposition_not_coordinated_list", family: "parenthetical-relative", in: "The server, a stateless proxy, MUST forward the frame."},

	// --- abbreviation dots (ears_test.go:TestDottedVersionSubject_AbbreviationStaysDropped).
	// A mid-subject dot is folded ONLY when flanked by two digits, so an
	// abbreviation dot / sentence-final period is never inter-digit and the
	// paragraph stays DROPPED.
	{name: "abbreviation_fig", family: "abbreviation-dots", in: "Fig. 3 shows the message format."},
	{name: "abbreviation_sec", family: "abbreviation-dots", in: "Sec. 4 applies here."},
	{name: "abbreviation_no_before_modal", family: "abbreviation-dots", in: "No. 5 servers MUST retry."},
	{name: "single_letter_dotted_near_miss", family: "abbreviation-dots", in: "A.B servers MUST retry."},

	// --- numeric preservation (ears_test.go:TestDottedVersionSubject_NonSubjectDotsPreserved).
	// The fold scopes the SUBJECT run only. The antecedent-side section reference
	// (jwt-jose 5-5 mapped form) must keep its dotted Section number — corrupting
	// it would silently break the guard-polarity contract. This is a
	// must-classify-correctly row pinned on the preserved (dotted) antecedent.
	{
		name: "antecedent_section_ref_preserved", family: "numeric-preservation",
		in:             "Unless listed as a critical Header Parameter, per Section 4.1.11, all Header Parameters not defined by this specification MUST be ignored when not understood.",
		wantClassifies: true,
		wantPattern:    ears.PatternUnwanted,
		wantModality:   "MUST",
		wantAntecedent: "not listed as a critical Header Parameter, per Section 4.1.11",
	},
}

// TestPrecisionGuard_SliceControls is the consolidated PRECISION SUITE: it walks
// every enumerated control through the live production classifier
// (ears.Classify) and asserts the must-not-misclassify rows stay DROPPED while
// the must-classify-correctly rows carry their exact recovered slots. A failure
// here names the pre-pass family whose precision floor moved — even if its detailed
// per-pre-pass sibling was edited away. This ADDS a single enumerable contract; it
// does not replace the per-pre-pass tests (each control is cited to its origin).
func TestPrecisionGuard_SliceControls(t *testing.T) {
	for _, c := range sliceControls {
		c := c
		t.Run(c.family+"/"+c.name, func(t *testing.T) {
			s, ok := ears.Classify(c.in)
			if !c.wantClassifies {
				if ok {
					t.Errorf("must-not-misclassify control [%s] classified as %+v; it MUST stay DROPPED.\n"+
						"The %s pre-pass mechanism has begun manufacturing a constraint from a near-miss; a false\n"+
						"requirement now reaches the pipeline. See the cited per-pre-pass test in ears_test.go.\n  in: %q",
						c.family, s, c.family, c.in)
				}
				return
			}
			// must-classify-correctly row: pattern, modality, and the load-bearing
			// antecedent (guard polarity) must all hold.
			if !ok {
				t.Fatalf("must-classify-correctly control [%s] DROPPED; it MUST classify (the recovered shape).\n  in: %q", c.family, c.in)
			}
			if s.Pattern != c.wantPattern {
				t.Errorf("[%s] pattern = %q, want %q\n  slots: %+v", c.family, s.Pattern, c.wantPattern, s)
			}
			if s.Modality != c.wantModality {
				t.Errorf("[%s] modality = %q, want %q\n  slots: %+v", c.family, s.Modality, c.wantModality, s)
			}
			if s.Antecedent != c.wantAntecedent {
				t.Errorf("[%s] antecedent = %q, want %q (the guard polarity is the precision crux)\n  slots: %+v",
					c.family, s.Antecedent, c.wantAntecedent, s)
			}
		})
	}
}

// TestPrecisionGuard_SliceControlsNonVacuity guards the consolidated table
// against trivial-pass degradation: it must contain BOTH must-stay-DROPPED and
// must-classify-correctly rows, and — the load-bearing check — it must cover
// EVERY named family in sliceControlFamilies. A future edit that deleted a whole
// family's controls (so the suite silently stopped guarding that pre-pass) fails
// here with the missing family named, rather than passing on a shrunken table.
func TestPrecisionGuard_SliceControlsNonVacuity(t *testing.T) {
	if len(sliceControls) == 0 {
		t.Fatal("control table is empty — the precision suite guards nothing")
	}

	byFamily := map[string]int{}
	var dropRows, classifyRows int
	for _, c := range sliceControls {
		byFamily[c.family]++
		if c.wantClassifies {
			classifyRows++
		} else {
			dropRows++
		}
	}

	if dropRows == 0 {
		t.Error("table has no must-stay-DROPPED rows — the precision floor is unguarded")
	}
	if classifyRows == 0 {
		t.Error("table has no must-classify-correctly rows — the recovered-shape contract is unguarded")
	}

	// Every named family must be represented; conversely, no row may carry a
	// family outside the closed set (a typo'd family would otherwise silently
	// escape the count).
	want := map[string]bool{}
	for _, f := range sliceControlFamilies {
		want[f] = true
		if byFamily[f] == 0 {
			t.Errorf("family %q has no controls in the table — its pre-pass precision floor is unguarded", f)
		}
	}
	for f := range byFamily {
		if !want[f] {
			t.Errorf("table carries control(s) for unknown family %q — add it to sliceControlFamilies or fix the typo", f)
		}
	}

	if len(byFamily) != len(sliceControlFamilies) {
		t.Errorf("family coverage = %d distinct families, want %d (the full chain)", len(byFamily), len(sliceControlFamilies))
	}

	t.Logf("precision suite: %d controls across %d families (%d must-DROP, %d must-classify)",
		len(sliceControls), len(byFamily), dropRows, classifyRows)
}

// ============================================================================
// (2) HEADLINE breakdown — the recovered naturals as a named, derived set.
// ============================================================================

// recoveredNaturals are the two natural fixtures the pre-pass chain moved from
// withDropped into FULLY-CLASSIFYING, pinned as a named set so any EARS change
// that pushes one back across the boundary names ITSELF rather than only shifting
// an opaque count. The causal story is recorded in
// reachability_test.go:TestReachabilityNaturalArmHeadline:
//
//   - ntp-extfield-mac-optional-natural: the periphrastic-permission modality flipped its 5-5 DROPPED->ubiquitous
//     (the periphrastic `is not mandatory`). 5-5 was its only dropped paragraph,
//     so the fixture became fully-classifying.
//   - tls13-extension-alert-...-natural: the definition pattern flipped its 5-5 DROPPED->definition
//     (the `unsupported_extension:` alert-code definition). 5-5 was its only
//     dropped paragraph, so the fixture became fully-classifying.
//
// The set is matched by basename PREFIX so a checksum/version suffix in the
// fixture name does not break the pin.
var recoveredNaturals = []struct{ name, prefix, via string }{
	{name: "ntp (periphrastic-permission)", prefix: "ntp-", via: "periphrastic-permission"},
	{name: "tls13-extension-alert (definition KIND)", prefix: "tls13-extension-alert", via: "definition-pattern"},
}

// TestPrecisionGuard_NaturalArmHeadlineBreakdown is the per-family complement to
// reachability_test.go:TestReachabilityNaturalArmHeadline. That sibling pins the
// 17 / 10 / 7 headline as a count derived from buildLedger; this guard pins WHICH
// naturals make up the 7 fully-classifying — specifically that the two the chain
// RECOVERED (ntp via the periphrastic-permission modality, tls13-extension-alert via the definition pattern) are still fully
// classifying, and conversely are present in the natural arm at all. A future
// EARS regression that re-dropped a paragraph in either fixture would fail the
// sibling's count AND name the offending fixture HERE. Derived, not hardcoded:
// the classified/dropped tallies come straight from buildLedger (defined in
// reachability_test.go, same package).
func TestPrecisionGuard_NaturalArmHeadlineBreakdown(t *testing.T) {
	entries := buildLedger(t)

	type counts struct{ classified, dropped int }
	perFixture := map[string]*counts{}
	for _, e := range entries {
		if !isNaturalFixture(e.fixture) {
			continue
		}
		c := perFixture[e.fixture]
		if c == nil {
			c = &counts{}
			perFixture[e.fixture] = c
		}
		if e.outcome == "DROPPED" {
			c.dropped++
		} else {
			c.classified++
		}
	}

	if len(perFixture) == 0 {
		t.Fatal("no natural fixtures walked — the headline breakdown has nothing to assert")
	}

	for _, rn := range recoveredNaturals {
		rn := rn
		t.Run(rn.name, func(t *testing.T) {
			fixture, c := lookupByPrefix(perFixture, rn.prefix)
			if c == nil {
				t.Fatalf("recovered natural %q (prefix %q) is absent from the natural arm — "+
					"the fixture was renamed or removed; update recoveredNaturals", rn.name, rn.prefix)
			}
			if c.classified == 0 {
				t.Fatalf("%s (%s): classified=0 — the fixture classifies NOTHING, the %s recovery is gone",
					fixture, rn.name, rn.via)
			}
			if c.dropped != 0 {
				t.Errorf("%s (%s): dropped=%d, want 0 — the %s recovery REGRESSED, a paragraph that the "+
					"pre-pass chain recovered to classifying now DROPs again. This fixture has left the "+
					"fully-classifying set; the 17/10/7 headline moved. See "+
					"reachability_test.go:TestReachabilityNaturalArmHeadline.",
					fixture, rn.name, c.dropped, rn.via)
			}
		})
	}
}

// isNaturalFixture reports whether a ledger fixture basename is a natural-arm
// fixture (the `-natural.md` suffix the headline test keys on).
func isNaturalFixture(fixture string) bool {
	const suffix = "-natural.md"
	return len(fixture) >= len(suffix) && fixture[len(fixture)-len(suffix):] == suffix
}

// lookupByPrefix returns the single natural fixture whose basename begins with
// prefix, or ("", nil) if none. It asserts uniqueness implicitly: the recovered
// naturals are named by a prefix specific enough to identify exactly one fixture.
func lookupByPrefix[T any](m map[string]*T, prefix string) (string, *T) {
	var names []string
	for k := range m {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		if len(k) >= len(prefix) && k[:len(prefix)] == prefix {
			return k, m[k]
		}
	}
	return "", nil
}

// ============================================================================
// (3) CROSS-LAYER E2E — recovered prose reaches the gate.
// ============================================================================

// TestPrecisionGuard_RecoveredReachabilityReachesGate is the single cross-layer
// proof that prose recovered by the EARS-reachability chain actually reaches the
// detection gate. It uses a SYNTHETIC paragraph pair in the clauseMap
// "Unless X," shape — HAND-AUTHORED in the recovered shape, NOT a natural fixture
// (naturals stay eval-only). The chain it exercises end to end:
//
//	parse.Paragraphs        -> production chunking
//	ears.Classify           -> the recovered classification (front-end gate)
//	dsl.Constraint (stub)   -> the gold-DSL the lift would produce for these slots
//	lower.Lower             -> SMT script
//	solve.Check             -> z3 verdict
//	defect.Classify         -> the contradiction
//
// The "Unless X," recovery is load-bearing precisely because of guard polarity:
// ears maps `Unless X, Y MUST Z` to an UNWANTED with the NEGATED antecedent
// "not X" (TestClauseMap_UnlessPreservesGuardViaNegation pins this). Here both
// halves recover that same negated guard, so the stub-lift pairs an obligation
// and a prohibition on ONE actor + act under the IDENTICAL antecedent — which
// lowers to a genuine contradiction. If the front-end recovery regressed, the
// ears.Classify step below fails BEFORE the solver; if the detection chain
// regressed, the contradiction count fails. Either way the proof names the layer
// that broke.
//
// It skips (not fails) when z3 is unavailable, mirroring
// boundary_test.go:countContradictions / solve.ErrZ3NotFound.
func TestPrecisionGuard_RecoveredReachabilityReachesGate(t *testing.T) {
	// Two synthetic paragraphs in the recovered "Unless X," shape. Both
	// recover to UNWANTED with the negated guard "not gateway is in maintenance",
	// asserting opposite modalities on the SAME actor + act under that guard.
	const oblProse = "Unless the gateway is in maintenance, the gateway MUST forward the frame."
	const proProse = "Unless the gateway is in maintenance, the gateway MUST NOT forward the frame."

	// --- Front-end gate: BOTH paragraphs must reach the backbone (classify), and
	// each must preserve the guard as the SAME negated antecedent. This is the
	// "recovered reachability" half of the proof.
	src := []byte("# synthetic recovered-shape spec\n\n" + oblProse + "\n\n" + proProse + "\n")
	chunks, err := parse.Paragraphs("precision-guard-recovered-e2e.md", src)
	if err != nil {
		t.Fatalf("parse.Paragraphs: %v", err)
	}

	classified := map[string]ears.Slots{}
	for _, c := range chunks {
		s, ok := ears.Classify(c.Text)
		if !ok {
			continue
		}
		classified[c.Text] = s
	}

	oblSlots, ok := classified[oblProse]
	if !ok {
		t.Fatalf("recovered-shape obligation prose DROPPED at the front end; the Unless recovery "+
			"regressed and the prose never reaches the gate.\n  in: %q", oblProse)
	}
	proSlots, ok := classified[proProse]
	if !ok {
		t.Fatalf("recovered-shape prohibition prose DROPPED at the front end; the Unless recovery "+
			"regressed and the prose never reaches the gate.\n  in: %q", proProse)
	}
	const wantGuard = "not the gateway is in maintenance"
	if oblSlots.Pattern != ears.PatternUnwanted || oblSlots.Antecedent != wantGuard {
		t.Fatalf("obligation half recovered the wrong slots: pattern=%q antecedent=%q, want unwanted / %q.\n"+
			"The Unless guard-polarity recovery moved; the e2e below would prove the wrong thing.",
			oblSlots.Pattern, oblSlots.Antecedent, wantGuard)
	}
	if proSlots.Pattern != ears.PatternUnwanted || proSlots.Antecedent != wantGuard {
		t.Fatalf("prohibition half recovered the wrong slots: pattern=%q antecedent=%q, want unwanted / %q.",
			proSlots.Pattern, proSlots.Antecedent, wantGuard)
	}

	// --- Stub-lift: the gold DSL the lift would produce for these two recovered
	// paragraphs. Same actor, same act, OPPOSED modality, IDENTICAL antecedent —
	// the negated guard the front end preserved, lowered as a symbolic condition
	// (in_maintenance == false). This is the hand-pinned, no-LLM construction the
	// corpusgen boundary tests use.
	guard := func() *dsl.Condition {
		return &dsl.Condition{Variable: "in_maintenance", Op: dsl.OpEq, Value: "false"}
	}
	const actor = "the gateway"
	const act = "forward the frame"
	doc := dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		SourceFile:    "precision-guard-recovered-e2e.md",
		Paragraphs: []dsl.Paragraph{
			{
				Hash:      "p0",
				StartLine: 1, EndLine: 1, Text: oblProse,
				Constraints: []dsl.Constraint{{
					ID: "precision-guard-recovered-e2e.md#p0#0", Kind: dsl.KindObligation,
					Actor: actor, Action: act, When: guard(),
				}},
			},
			{
				Hash:      "p1",
				StartLine: 3, EndLine: 3, Text: proProse,
				Constraints: []dsl.Constraint{{
					ID: "precision-guard-recovered-e2e.md#p1#0", Kind: dsl.KindProhibition,
					Actor: actor, Action: act, When: guard(),
				}},
			},
		},
	}

	// --- Detection gate: lower -> solve -> defect, the exact chain score.go runs.
	// obligation(act when G) ∧ prohibition(act when G) under the SHARED guard is
	// UNSAT — exactly one contradiction.
	script := lower.Lower(doc.Paragraphs)
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if errors.Is(err, solve.ErrZ3NotFound) {
		t.Skip("z3 not on PATH; the cross-layer e2e needs the live solver")
	}
	if err != nil {
		t.Fatalf("solve.Check: %v", err)
	}

	contradictions := 0
	for _, d := range defect.Classify(doc, res, script) {
		if d.Kind == defect.KindContradiction {
			contradictions++
		}
	}
	if contradictions != 1 {
		t.Fatalf("recovered-reachability e2e found %d contradiction(s), MUST be 1.\n"+
			"A synthetic paragraph pair in the Unless recovered shape classified at the front end, "+
			"lifted to obligation+prohibition on the SAME actor+act under the SHARED guard, and MUST "+
			"surface as exactly one contradiction through lower -> solve -> defect. A miss means the "+
			"detection chain regressed; the recovered prose no longer reaches the gate.", contradictions)
	}
}
