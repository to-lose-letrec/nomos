// Package ears implements the five EARS (Easy Approach to Requirements
// Syntax) patterns from Mavin et al. as regex matchers. Each matcher
// recognises one canonical sentence shape and extracts the slots — the
// optional antecedent, the subject, the modal verb, and the response
// clause — that the rest of the Nomos pipeline uses as guide-rails.
//
// The package is deterministic and dependency-free: no LLM, no external
// libraries. It is the deterministic backbone of the pipeline. Sentences that match an EARS pattern get a structured shape
// passed downstream; sentences that don't fall through to the LLM
// freelancing.
//
// Five patterns are recognised, in descending priority order:
//
//   - Unwanted (60):    "If <condition>, [then] <subject> <modal> <response>."
//   - Event-driven (50): "When <trigger>, <subject> <modal> <response>."
//   - State-driven (50): "While <state>, <subject> <modal> <response>."
//     (or nominal variant "In <state>, ...")
//   - Optional (50):    "Where <feature>, <subject> <modal> <response>."
//   - Ubiquitous (10):  "<subject> <modal> <response>."
//
// Priority order matters when an input technically matches more than
// one pattern: Unwanted's "If" prefix is more specific than the
// otherwise-Ubiquitous tail, so it wins. Ubiquitous is the lowest
// priority because every other pattern's tail looks like a Ubiquitous.
//
// # Grammatical classes covered (v2 SOW)
//
// The matchers accept prose along three grammatical-class extensions
// beyond Mavin's canonical template. Each is implemented as a shared
// constant in this file so the same coverage applies uniformly across
// all five patterns. Class A is unwanted-specific because only that
// pattern has the optional "then" connector.
//
//   - Class A — optional "then" connector in unwanted: "If X, Y" works
//     alongside "If X, then Y" and "If X then Y". A comma OR "then"
//     (or both) is required to disambiguate the antecedent boundary.
//     "If X Y" with neither still rejects.
//
//   - Class B — present-tense indicative as modal-equivalent: "the
//     system rejects X" is treated as semantically equivalent to "the
//     system shall reject X". Any lowercase verb of 4+ characters
//     ending in `s` at a word boundary (3rd-person singular present
//     indicative) matches. Two guards prevent overshoot:
//
//   - Particle guard: rejects when the response starts with an
//     adverbial particle (up, down, over, off, in, on, out, away,
//     around, through, back, apart). These mark narrative state
//     changes, not deontic actions.
//
//   - Strict-first-then-permissive: when an explicit modal is
//     present anywhere in the sentence, the strict regex wins so
//     a plural-noun-shaped subject token ("workers") doesn't get
//     consumed as modality by the permissive [a-z]{3,}s\b before
//     the regex backtracks to find "are obligated to".
//
//   - Class C — indefinite / no-determiner subject: "A request",
//     "An object", "Every node", "All clients", AND bare plurals
//     ("hall buttons", "sessions") classify. Closed alternation
//     ({The, A, An, Every, All}) plus an optional-prefix shape that
//     allows bare-no-determiner. Ubiquitous adds one extra guard:
//     when permissive (Class B) modality is in play AND no
//     recognized determiner gates the subject, ubiquitous rejects.
//     Conditional matchers don't need this guard because their
//     antecedent prefix (When/While/If/Where + clause) already
//     frames the sentence as a requirement.
//
// Two-regex strategy per matcher: each pattern compiles BOTH a strict
// regex (with strictModalityClass) AND a permissive regex (with
// permissiveModalityClass). Match() tries strict first, then
// permissive only if strict misses. This is load-bearing — the
// regression test TestClassB_StrictWinsOverPermissive guards it.
//
// See testdata/ears-regression.md for the canonical 8-paragraph
// regression bed that exercises each class.
package ears

import (
	"regexp"
	"sort"
	"strings"
)

// Pattern names the EARS variant a Slots was produced by.
type Pattern string

const (
	PatternUbiquitous  Pattern = "ubiquitous"
	PatternEventDriven Pattern = "event_driven"
	PatternStateDriven Pattern = "state_driven"
	PatternUnwanted    Pattern = "unwanted"
	PatternOptional    Pattern = "optional"

	// PatternDefinition is the sixth pattern KIND: a `label:`-shaped definitional stub
	// ("unsupported_extension: Sent by ...", "legacy_compression_method: A
	// single byte which MUST have value 0"). It is NOT one of the five Mavin
	// requirement patterns — it carries definitional, not deontic, force, and
	// downstream must route it as such. Definition slots carry an empty
	// Antecedent (a definition states no guarded condition), so the existing
	// canon antecedent-collection path skips them without special-casing, and
	// no downstream consumer switches on the EARS pattern name exhaustively
	// (verified: canon.collectAntecedentsAndDiagnostics reads only
	// ok+Antecedent; the lift Kind enumeration is
	// DSL-level, not EARS-level).
	PatternDefinition Pattern = "definition"
)

// Slots is the structured output of a successful Match. The Antecedent
// field is empty for Ubiquitous (no condition); for the other four
// patterns it holds the raw text of the trigger / state / condition /
// feature slot.
type Slots struct {
	Pattern    Pattern
	Subject    string
	Modality   string
	Antecedent string
	Response   string
}

// Matcher is the contract every EARS pattern implements.
type Matcher interface {
	Name() string
	Priority() int
	Match(text string) (Slots, bool)
}

// Registry holds a set of Matchers and dispatches Classify calls to them
// in descending Priority order.
type Registry struct {
	matchers []Matcher
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry { return &Registry{} }

// Register installs m. Matchers can be registered in any order; Classify
// will sort by priority at call time.
func (r *Registry) Register(m Matcher) {
	r.matchers = append(r.matchers, m)
}

// Classify tries the registered matchers in descending priority order
// and returns the first match. The bool return is false when no
// pattern recognises the text.
//
// Input is whitespace-normalised before matching: runs of whitespace
// (incl. embedded newlines from hard-wrapped Markdown paragraphs)
// collapse to single spaces. Without this, the matchers' `^...$`
// anchors silently reject wrapped paragraphs, which is the dominant
// shape in real specs.
func (r *Registry) Classify(text string) (Slots, bool) {
	text = normalize(text)
	sorted := append([]Matcher(nil), r.matchers...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Priority() > sorted[j].Priority()
	})
	for _, m := range sorted {
		if s, ok := m.Match(text); ok {
			return s, true
		}
	}
	return Slots{}, false
}

// normalize collapses any run of whitespace (spaces, tabs, newlines)
// to a single space and trims outer whitespace, then runs the
// canonicalising pre-passes — stripPipeTokens, clauseMap,
// foldCommaListSubject, and foldDottedVersionSubject
// — in that order. Used by Classify so each matcher sees the same
// one-line, pipe-canonicalised, leading-clause-canonicalised, comma-list-folded,
// dotted-version-canonicalised view of the paragraph regardless of how it was
// wrapped in source.
//
// Five composed stages, and the order is load-bearing:
//
//  1. whitespace collapse FIRST so a hard-wrapped leading clause presents
//     on one line for clauseMap's `^<connector> … ,` anchor to see.
//  2. stripPipeTokens BEFORE clauseMap so a |Token| field name inside a
//     fronted-clause body is canonicalised to its inner text before
//     clauseMap's guard-shape gate (looksLikeGuard) inspects that body. A
//     guard body carrying a pipe-delimited field name must be judged on its
//     canonical surface, not on the un-stripped `|…|` form the subject
//     class would otherwise reject — so the strip has to run first.
//  3. clauseMap NEXT, mapping the (now pipe-free) leading clause.
//  4. foldCommaListSubject NEXT, on the now leading-clause-canonicalised
//     line. Running it here is precision-safe: any antecedent prefix
//     clauseMap introduces ("When X,", "If not X,") begins with a
//     subordinator (When/If), which foldCommaListSubject's subordinator
//     gate rejects — so a mapped fronted clause can never be mis-folded as
//     a comma-list subject.
//  5. foldDottedVersionSubject LAST, on the most-canonical subject form. It
//     folds an inter-digit dot ("TLS 1.3" -> "TLS 13") out of the SUBJECT
//     SPAN ONLY (the span before the first strict modal), so a dotted numeric
//     in the response slot keeps its value fidelity and an abbreviation /
//     sentence-final dot is never inter-digit and so never folded.
//
// stripPipeTokens is composed here. Wiring it is
// only precision-safe because the bare-can precision guard
// (subjectSwallowsBareCan, see unwanted.go) keeps websocket-extensions 3-3
// DROPPED on the wired path: stripping its |Token| surface alone would let
// the permissive present-indicative regex misread a downstream plural noun
// ("instances") as a modality and manufacture a false `unwanted` — the
// bare-can hazard, which the guard rejects. websocket-extensions 5-5
// (`However, the |…| MUST NOT …`) now classifies: the pipe strip plus the
// rhetorical-`However,` strip in clauseMap expose a canonical ubiquitous tail.
func normalize(s string) string {
	return foldDottedVersionSubject(foldCommaListSubject(clauseMap(stripPipeTokens(strings.Join(strings.Fields(s), " ")))))
}

// leadingConnectorRe matches a fronted subordinate/rhetorical clause at the
// start of the one-line view: a connector from the closed clauseMap table,
// an OPTIONAL clause body up to the FIRST comma (the clause boundary), and the
// trailing comma+space. The body is non-greedy and comma-free so the first
// comma terminates the clause.
// Case-insensitive so RFC-style capitalised leads (the dominant surface) and
// sentence-initial lowercase both match.
//
// The body (and its preceding whitespace) is OPTIONAL because the purely
// rhetorical leads `However,` / `Otherwise,` carry no clause body — they front
// the sentence directly ("However, X MUST Y"). The guard-bearing connectors
// (Before/Unless/Because/Under/Upon/For) still require a body to map: their
// switch arms gate on looksLikeGuard(body), which fails closed on an empty
// body, so a bare `Before,` can never manufacture a guarded antecedent.
var leadingConnectorRe = regexp.MustCompile(`^(?i:(Before|Unless|Because|Under|Upon|For|However|Otherwise))(?:\s+([^,]*?))?,\s+`)

// guardLinkRe matches a clause-internal structural link inside a fronted-clause
// body — a preposition, relativizer, infinitival "to", or subordinator. A
// genuine condition references an event or relation and so contains one of
// these ("receipt OF a Ping frame", "... TO signal ...", "..., PER Section
// 4.1.11", "returning an OK TO the client"). Case-insensitive; word-bounded so
// it never fires on a substring.
var guardLinkRe = regexp.MustCompile(`(?i)\b(of|to|in|on|at|for|per|by|with|from|into|over|under|that|which|whose|when|while|where|because|after|before|once|as)\b`)

// guardPredicateRe matches a clausal predicate: an auxiliary/copula or a
// non-initial, complemented lexical verb ("X is set", "TLS 1.3 forbids
// renegotiation", "HTTP uses connection closure ..."). The non-initial
// requirement stops a leading plural noun ("circumstances") posing as a verb,
// and the trailing-complement requirement stops a clause-final plural noun. It
// is applied only to 3+-token bodies (see looksLikeGuard) so a 1-2-token
// adverbial can never qualify via a coincidental plural-`s`.
//
// Two deliberate restrictions on the lexical-verb arm,
// both narrowing the noun-as-verb leak the gate's own doc disclaims:
//
//   - Case-sensitive lexical morphology. Only the auxiliary/copula closed list
//     is matched case-insensitively; the lexical `[a-z]{3,}(?:s|ed)` arm is
//     lowercase-only, mirroring permissiveModalityClass. This stops an uppercase
//     acronym token from posing as a third-person-singular verb — "every TLS 1.3
//     ClientHello" was admitted ONLY because the case-insensitive `[a-z]+s` read
//     the acronym "TLS" as a verb.
//   - No `-ing` admission. The lexical arm matches `-s`/`-ed` only, not `-ing`.
//     A fronted-clause `-ing` token is overwhelmingly a gerund noun inside a
//     noun-pile ("the core deterministic ENCODING requirements"), not a finite
//     verb, so admitting it leaked the cbor-9-9 det-head body. Genuine `-ing`
//     verb conditions in the live corpus carry a clause-internal link and are
//     admitted by guardLinkRe instead ("returning an OK TO the client").
var guardPredicateRe = regexp.MustCompile(`^\S+.*\b((?i:is|are|was|were|has|have|had|be|been|do|does|did)|[a-z]{3,}(?:s|ed))\s+\S`)

// looksLikeGuard is the GUARD-SHAPED-BODY gate (the remedy for the
// discourse-marker collision). It
// reports whether a fronted-clause body has the shape of a genuine CONDITION
// (an event/state reference) rather than a bare adverbial discourse idiom
// ("For example,", "Before long,", "Under no circumstances,", "In addition,",
// "Under normal conditions,", "For the most part,").
//
// A body qualifies on EITHER of two STRUCTURALLY-GROUNDED signals:
//
//   - a clause-internal link (guardLinkRe): a preposition / relativizer /
//     infinitival "to" / subordinator — present in every condition that
//     references an event or relation.
//   - a clausal predicate in a 3+-token body (guardPredicateRe) — an
//     auxiliary/copula or non-initial complemented lexical verb. The 3-token
//     floor is the precision crux of this signal: it is what stops a 1-2-token
//     plural-noun adverbial ("no circumstances", "normal conditions", "all
//     cases") from masquerading as a verb-bearing clause.
//
// It deliberately uses NEITHER a raw token-count admission (which leaks via
// short noun-phrase idioms like "the most part") NOR a bare -s/-ing
// morphological test (which leaks via plural nouns "circumstances"/"conditions"
// and the coincidental "anything"→-ing). This is why it GENERALISES: an unseen
// discourse marker is a bare adverbial with no link and no clausal predicate,
// so it fails CLOSED and the paragraph stays DROPPED — the gate does not
// memorise a marker list, it recognises condition shape. Measured against the
// block three and several novel markers ("Of course,", "Under normal
// conditions,", "For instance,", "Before anything else,", "For the most part,")
// plus the adversarial "all cases"/"any case": all reject; all surviving live
// guard bodies (imap/jwt-jose naturals + the https / tls13-renegotiation /
// websocket / uri-percent mutants, including the verb-bearing "TLS 1.3 forbids
// renegotiation") accept on link-or-predicate.
//
// # Why there is no determiner-headed-NP arm
//
// An earlier revision admitted a third signal — a referential determiner-headed
// NP of 3+ tokens (the/a/an/every/all + two further tokens) — to catch the two
// link-free, verb-free golden bodies "the core deterministic encoding
// requirements" (cbor 9-9) and "every TLS 1.3 ClientHello" (tls13-downgrade
// 7-7). That arm was the WRONG SHAPE: it tried to settle a SEMANTIC distinction
// (is this NP a genuine guard?) with a SYNTACTIC test (does it look like a
// det-headed NP?), and it is surface-identical to a det-headed multi-noun
// ADVERBIAL ("in all reasonable cases", "For the most part"). The principled
// test is REFERENCE RESOLUTION: a genuine guard NP is a term the requirement
// BODY actually talks about — its head noun (or full NP string) recurs in the
// post-comma body. Measured on the two flips it was added for, BOTH FAIL that
// check: "requirements" does not recur in "indefinite-length items MUST
// appear", and "ClientHello" does not recur in "this vector MUST contain
// exactly one byte ...". They are scope/preamble adverbials the body never
// refers back to — not conditions. So the det-head arm admitted exactly the
// shape it could not justify; it is dropped. The recall cost is those two
// mutant/precision flips (neither is a natural — the natural arm, imap 3-3 and
// jwt-jose 5-5, classifies via guardLinkRe and is unaffected). Precision-first:
// a syntactic over-admission that cannot be reference-grounded fails closed.
func looksLikeGuard(body string) bool {
	body = strings.TrimSpace(body)
	if guardLinkRe.MatchString(body) {
		return true
	}
	return len(strings.Fields(body)) >= 3 && guardPredicateRe.MatchString(body)
}

// clauseMap is the leading-subordinate-clause pre-pass.
// A leading `<connector> … ,` precedes an
// otherwise-canonical EARS sentence the matchers already accept; clauseMap
// rewrites the connector onto a recognised antecedent prefix so the tail
// classifies WITH ITS GUARD PRESERVED — it does NOT delete the clause.
//
// The connector→prefix table is closed:
//
//   - Guard-bearing temporal/causal-conditional connectors map to an
//     antecedent prefix that preserves the guard:
//     Before/Because/Under/Upon/For X, → When X,
//     Unless X, → If not X,  — note the NEGATION. This is the precision
//     crux: `Unless X, Y MUST Z` is guarded; naive deletion of `Unless X,`
//     yields the STRONGER unconditional `Y MUST Z` and manufactures a false
//     contradiction. Mapping to `If not X` keeps the guard as the negated
//     antecedent (measured: Antecedent="not X"), so the unwanted matcher
//     carries the polarity downstream.
//
//   - GUARD-SHAPED-BODY gate (looksLikeGuard): the guard-bearing arms fire
//     ONLY when the body has the shape of a genuine condition. This closes the
//     discourse-marker collision: `For example,` / `Before long,` / `Under no
//     circumstances,` share the connector surface but their bodies are bare
//     adverbial idioms, not conditions. Without the gate they manufactured a
//     guarded antecedent (Antecedent="example"/"long"/"no circumstances") —
//     and `Under no circumstances, … MUST fail` is POLARITY-INVERTED (the
//     prose forbids; the manufactured map asserted a guarded obligation). When
//     the body fails the gate the input is returned unchanged so the paragraph
//     falls through to the matchers and DROPS, exactly as a guardless lead
//     should.
//
//   - Purely rhetorical leads carry no guard and are stripped from a tiny
//     closed allow-list (However, / Otherwise, only). The residual must then
//     classify on its own; if it cannot (e.g. a parenthetical subject the
//     subject class still rejects) the paragraph correctly stays DROPPED —
//     stripping a guardless lead never invents a requirement.
//
// Only the leading clause is rewritten; if the connector does not match at
// the start of the line the input is returned unchanged, so relative clauses
// (`The cache, which …,`), comma-less fronted clauses (`Before X the …`),
// and modal-less tails (`Before X, users complain.`) all fall through to the
// matchers and DROP exactly as before.
func clauseMap(s string) string {
	m := leadingConnectorRe.FindStringSubmatch(s)
	if m == nil {
		return s
	}
	body := m[2]
	rest := s[len(m[0]):]
	switch strings.ToLower(m[1]) {
	case "before", "because", "under", "upon", "for":
		if !looksLikeGuard(body) {
			return s
		}
		return "When " + body + ", " + rest
	case "unless":
		if !looksLikeGuard(body) {
			return s
		}
		return "If not " + body + ", " + rest
	case "however", "otherwise":
		return rest
	}
	return s
}

// pipeTokenPair matches a balanced, space-free pipe-delimited token —
// an RFC-style |Field-Name| notation — capturing the inner text.
var pipeTokenPair = regexp.MustCompile(`\|([A-Za-z0-9-]+)\|`)

// stripPipeTokens rewrites balanced, space-free |Token| notation to its
// inner text so a subject/response carrying an ABNF field name (e.g.
// "the |Sec-WebSocket-Extensions| header field MUST NOT ...") presents a
// canonical subject the matchers accept. It is a pure-lexical extension
// of the one-line view normalize already produces — no new pipeline
// stage and no semantics.
//
// The precision hazard is welding a BNF alternation ("a | b | c") or a
// shell-pipe fragment into one subject token. The control is line-level
// and conservative: only rewrite when EVERY pipe on the line is part of
// a balanced, space-free |Word| pair — i.e. the pipe count is even and
// no pipe is space-flanked. A line with an odd pipe count, a
// space-flanked pipe, or a non-word pipe span (an alternation list, a
// table row) is left untouched and continues to drop. The clause itself
// stays in the matchers' hands; this only canonicalises the surface.
//
// NOTE: this helper is composed into the live normalize
// path (see normalize). On the live corpus the only
// |Token| naturals were double-gated: stripping the notation on
// websocket-extensions 5-5 exposes a `However,` rhetorical lead that
// clauseMap now strips, so 5-5 classifies (ubiquitous, MUST NOT — the
// intended lift); and on 3-3 it exposes a bare-can clause that the permissive
// present-indicative regex would otherwise misread as a false `unwanted` —
// the bare-can precision hazard. The disjunctive-can routing remains DEFERRED,
// so 3-3 must NOT classify; the bare-can precision guard in unwanted.go
// (subjectSwallowsBareCan) keeps it DROPPED on the wired path. The strip is
// therefore precision-safe to wire without that routing, because the hazard is contained
// by a reject-guard rather than resolved by a route.
func stripPipeTokens(s string) string {
	if !strings.Contains(s, "|") {
		return s
	}
	// Reject the whole line unless every pipe belongs to a balanced,
	// space-free |Word| pair. Removing the matched pairs must leave no
	// residual pipe behind; if any remains, the line mixes |Token|
	// notation with alternation/table pipes and must not be rewritten.
	residual := pipeTokenPair.ReplaceAllString(s, "$1")
	if strings.Contains(residual, "|") {
		return s
	}
	return residual
}

// commaListSubjectRe matches a LEADING comma-bearing noun-phrase span that runs
// from the start of the line up to (but not including) the first strictModalityClass
// modal, followed by that modal and the response. The subject capture admits an
// internal comma ([A-Za-z0-9_ ,\-]) and is required to contain at least one comma,
// so a comma-free subject never enters this path (the matchers handle it unchanged).
// Non-greedy so the FIRST strict modal terminates the subject — the same boundary
// the per-matcher subject regexes use. Pinned to a strict modal only: the modal-less
// permission surfaces in this family (it is allowed / not ... be shown) overlap
// the bare-can hazard and the permission-Kind DSL gate and are deliberately NOT folded here.
var commaListSubjectRe = regexp.MustCompile(`^(?P<subject>[A-Za-z][A-Za-z0-9_ ,\-]*?,[A-Za-z0-9_ ,\-]*?)\s+(?P<rest>` + strictModalityClass + `\s+.+)$`)

// listConjunctionRe is the LIST SIGNATURE: a coordinated series closed by a
// comma+conjunction ("..., and X" / "..., or X"). It is what distinguishes a
// genuine multi-noun list subject ("Any A, B, and C") — the fold's target — from a
// single-item comma parenthetical ("the header, when present,"). Without this
// signal the span carries an inserted clause, not a coordinated noun list, and the
// fold does not fire. Case-insensitive.
var listConjunctionRe = regexp.MustCompile(`(?i),\s+(?:and|or)\s+\S`)

// commaSpanSubordinatorRe is the precision REJECT: a relativizer or subordinator
// anywhere in the comma span marks a finite/embedded CLAUSE, not a noun list. It
// fails the fold closed on exactly the hazard rows — the relative clause
// ("The cache, which fills over time, ...") and the mid-sentence parenthetical
// ("The Hop-by-Hop Options header, when present, ..."), neither of
// which is a requirement subject. It deliberately does NOT
// use a bare -s/-ed morphological verb test, which leaks on the plural nouns
// ("recipients") and -ed participial adjectives ("stored") that legitimately
// appear inside a genuine list — the same leak looksLikeGuard documents. The
// structural relativizer/subordinator is the principled, leak-free signal of a
// clause.
var commaSpanSubordinatorRe = regexp.MustCompile(`(?i)\b(which|who|whom|whose|that|when|while|where|if|because|unless|since|after|before|although|though|as)\b`)

// foldCommaListSubject is the NARROW comma-list subject pre-pass.
// A coordinated comma-list noun phrase
// ("Any stored sender, recipients, and mail data MUST be discarded.") drops
// because the per-matcher subject class [A-Za-z0-9_ \-] rejects the internal
// comma. This pre-pass folds the list commas out of the subject span so the
// existing subject class accepts the noun list as one subject — but ONLY when
// the span is a genuine coordinated list (listConjunctionRe) immediately
// followed by a strict modal (commaListSubjectRe), and ONLY when no relativizer
// or subordinator appears inside the span (commaSpanSubordinatorRe).
//
// The two gates are independent and BOTH must pass:
//
//   - list signature REQUIRED: a span with a comma but no ", and"/", or"
//     coordination is a parenthetical or apposition, not a list — it is left
//     untouched and continues to DROP. This is why "the header, when present,
//     must ..." (ipv6-extension-headers 3-3) does NOT flip: it carries no list
//     conjunction, so it is the WRONG shape for this fold. Measured, it is a single-item
//     `, when present,` parenthetical (a mid-sentence
//     comma clause), not a passive/plural comma list; folding it would
//     manufacture the bad subject "Hop-by-Hop Options header when present", the
//     precise hazard this gate exists to prevent.
//   - subordinator REJECT: a relativizer/subordinator in the span (which/when/
//     that/...) marks an embedded clause. "The cache, which fills over time,
//     returns stale data." is rejected here (and additionally carries no strict
//     modal at all), so it stays DROPPED as required.
//
// Only the leading list span is folded; a comma-free subject or a span without
// the list signature is returned unchanged, so every existing single-subject
// row is unmoved and the matchers see their canonical input.
func foldCommaListSubject(s string) string {
	m := commaListSubjectRe.FindStringSubmatch(s)
	if m == nil {
		return s
	}
	subject := m[commaListSubjectRe.SubexpIndex("subject")]
	rest := m[commaListSubjectRe.SubexpIndex("rest")]
	if !listConjunctionRe.MatchString(subject) {
		return s
	}
	if commaSpanSubordinatorRe.MatchString(subject) {
		return s
	}
	folded := strings.Join(strings.Fields(strings.ReplaceAll(subject, ",", "")), " ")
	return folded + " " + rest
}

// dottedVersionSubjectRe splits a line into the PRE-MODAL span (up to the
// first strict modal) and the modal-and-response tail. Only the pre-modal span
// is offered to the inter-digit dot fold, so a dotted numeric in the RESPONSE
// ("the delay MUST be less than 0.5 seconds") is never touched — its value
// fidelity is preserved. The capture is greedy-minimal so the FIRST strict
// modal terminates it, the same boundary commaListSubjectRe uses.
var dottedVersionSubjectRe = regexp.MustCompile(`^(?P<pre>.*?)\s(?P<rest>` + strictModalityClass + `\s.+)$`)

// interDigitDotRe matches a dot flanked by two digits — and only that. A
// sentence-final period, an abbreviation dot ("Fig. 3", "Sec. 4", "No. 5"),
// and a decimal opening a sentence are all NOT inter-digit, so none match. The
// two digit captures are re-emitted without the dot.
var interDigitDotRe = regexp.MustCompile(`([0-9])\.([0-9])`)

// foldDottedVersionSubject is the dotted-version subject pre-pass.
// A subject leading with a dotted version
// token ("TLS 1.3 servers MUST ...") drops because the per-matcher subject
// class [A-Za-z0-9_ \-] rejects the inter-digit dot. This pre-pass removes the
// inter-digit dot from the SUBJECT SPAN ONLY ("TLS 1.3" -> "TLS 13", the
// design's measured-and-accepted form), so the existing subject class accepts
// the now-canonical token without a per-matcher character-class widening — the
// fix rides the same composed-normalize abstraction as the other folds rather
// than duplicating a `.`-admitting class across all six matcher files.
//
// Two precision properties make this safe:
//
//   - INTER-DIGIT ONLY (interDigitDotRe): a bare mid-subject `.` is folded ONLY
//     when flanked by two digits, so sentence-final periods, abbreviation dots
//     ("Fig. 3 shows ...", "Sec. 4 ...", "No. 5 servers ..."), and the `^...$`
//     terminating period are all left intact — they are not inter-digit and so
//     stay DROPPED exactly as before.
//   - SUBJECT-SCOPED (dottedVersionSubjectRe + last-comma split): only the true
//     subject — the run AFTER the last comma in the pre-modal span — is folded.
//     A dotted numeric in the RESPONSE ("less than 0.5 seconds") sits after the
//     modal and is never seen; a dotted numeric in the ANTECEDENT of a
//     conditional ("If not ... per Section 4.1.11, all Header Parameters MUST..
//     .") sits before the last comma and so is left intact — the comma marks
//     the antecedent/clause boundary, and after foldCommaListSubject has run any
//     surviving comma in the pre-modal span is exactly such a boundary, never a
//     subject-internal list comma. If the line carries no strict modal, or its
//     subject run carries no inter-digit dot, the input is returned unchanged.
//
// Composed LAST in normalize: it operates on the most-canonical subject form, after clauseMap and
// foldCommaListSubject have run.
func foldDottedVersionSubject(s string) string {
	m := dottedVersionSubjectRe.FindStringSubmatch(s)
	if m == nil {
		return s
	}
	pre := m[dottedVersionSubjectRe.SubexpIndex("pre")]
	rest := m[dottedVersionSubjectRe.SubexpIndex("rest")]
	// The true subject is the run after the LAST comma in the pre-modal span;
	// any earlier comma marks an antecedent/clause boundary whose dotted
	// numerics (e.g. a "per Section 4.1.11," section reference) must be left
	// intact. A comma-free pre-modal span is wholly the subject.
	head, subject := "", pre
	if i := strings.LastIndex(pre, ","); i >= 0 {
		head, subject = pre[:i+1], pre[i+1:]
	}
	if !interDigitDotRe.MatchString(subject) {
		return s
	}
	for interDigitDotRe.MatchString(subject) {
		subject = interDigitDotRe.ReplaceAllString(subject, "$1$2")
	}
	return head + subject + " " + rest
}

// Shared regex sub-patterns used by every matcher. Defined here so
// extensions to the modal class or the subject-determiner class apply
// uniformly across all five EARS patterns; per-matcher copies would
// drift over time.
//
// The matchers run TWO regexes per pattern: a strict regex with only
// explicit deontic modals (classes 1 and 2 below), and a permissive
// regex with the present-tense-indicative fallback (class 3). Strict
// is tried first so the alternation in class 2 ("are obligated to",
// etc.) wins over class 3's [a-z]{3,}s\b consuming a plural-noun
// subject token like "workers" as the modality. Class 3 only fires
// when no explicit modal is present.
const (
	// strictModalityClass enumerates the explicit deontic modals:
	//   1. One-word deontic modals: shall|must|will|should|may.
	//   2. Periphrastic deontic forms: is/are required/obligated to,
	//      is/are prohibited from. Same deontic class as #1, different
	//      grammar (auxiliary + infinitive). Listed FIRST so regex
	//      backtracking prefers them over one-word forms.
	//   3. Periphrastic-PERMISSION forms: is/are not mandatory,
	//      is/are optional, may choose to. A closed, lexically-grounded
	//      set of permission surfaces that — unlike bare `can` — carry NO
	//      capability/permission polysemy ("is not mandatory" / "is
	//      optional" cannot be read as a capability description), so they
	//      admit no false requirement. They ride the strict modal slot so
	//      every matcher recognises them uniformly; downstream lowers them
	//      to a permission Kind. The bare-`can` half of this family is
	//      DEFERRED — proven irreducible polysemy, no regex control
	//      suffices (the subjectSwallowsBareCan guard in unwanted.go is the
	//      standing defense) — and is deliberately NOT in this alternation.
	//      Listed before the one-word forms so backtracking prefers the
	//      multi-word permission phrase over a one-word modal substring.
	//
	// Wrapped in a case-insensitive group (?i:...) so RFC 2119-style
	// uppercase modals — "MUST", "SHALL", "SHOULD", "MUST NOT" — that
	// dominate real specs classify identically to their lowercase forms.
	// The group is scoped to the strict alternation only; the named
	// capture (?P<modality>...) wrapping it still works because the
	// inline flag applies to the inner alternation, not the capture.
	// permissiveModalityClass deliberately stays case-sensitive (see
	// below) — broadening it would let uppercase plural nouns match.
	strictModalityClass = `(?i:is required to|are required to|is obligated to|are obligated to|is prohibited from|are prohibited from|is not mandatory|are not mandatory|is optional|are optional|may choose to|shall|must|will|should|may)`

	// permissiveModalityClass matches third-person-singular present-
	// indicative verbs (Class B). In spec-prose convention, "the system
	// rejects X" is semantically equivalent to "the system shall reject
	// X". Matches any lowercase word of 4+ characters ending in `s` at
	// a word boundary — captures verbs like "rejects", "logs",
	// "returns", "yields", "denies".
	//
	// Does NOT match:
	//   - shall/must/will/should/may (none end in s).
	//   - "has" (only 3 chars total; {3,} requires 3 letters BEFORE s).
	//
	// CAN false-match agentive-looking narrative verbs ("the cache
	// fills") — see the post-match particle guard in each matcher's
	// Match() function for the bounded overshoot defense.
	permissiveModalityClass = `[a-z]{3,}s\b`

	// subjectDeterminerPrefix accepts an optional English determiner
	// before the subject noun phrase. Drops the previously-hardcoded
	// `the\s+` requirement so subjects like "A request", "An object",
	// "Every node", "All clients", AND bare plurals ("hall buttons",
	// "sessions") classify successfully. Closed alternation, NOT a
	// universal `[A-Za-z]+\s+` wildcard — "Some", "Three", "Most"
	// (which would license different inference rules) still reject
	// and must be added explicitly with their own class-justification
	// if needed.
	subjectDeterminerPrefix = `(?:[Tt]he\s+|[Aa]n?\s+|[Ee]very\s+|[Aa]ll\s+)?`
)

// hasRecognizedDeterminer reports whether the input text starts (after
// optional whitespace) with one of the determiners enumerated in
// subjectDeterminerPrefix. Used by the bare-no-determiner guard in
// each matcher's permissive path: when Class B's [a-z]{3,}s\b
// modality is matched AND no recognized determiner gates the subject,
// the signal that the sentence is a requirement is too weak. (Bare-
// plural subjects in CONDITIONAL contexts are still permitted —
// the antecedent itself provides the requirement frame; this guard
// applies to the no-antecedent ubiquitous case.)
//
// Determiner alternation kept here in sync with subjectDeterminerPrefix.
func hasRecognizedDeterminer(text string) bool {
	t := strings.TrimLeft(text, " \t\n\r")
	for _, d := range []string{"The ", "the ", "A ", "a ", "An ", "an ", "Every ", "every ", "All ", "all "} {
		if strings.HasPrefix(t, d) {
			return true
		}
	}
	return false
}

// adverbialParticles is the closed list of English adverbial particles
// that signal a narrative state-change description ("the cache fills
// UP over time") rather than an agentive deontic action ("the system
// rejects packets"). The permissive (Class B) modality regex matches
// verbs like "fills" that can take a particle; the post-match guard
// in each matcher rejects the match when the response starts with one
// of these particles. List is grammatical (English particle inventory),
// not phrasing-specific.
var adverbialParticles = map[string]bool{
	"up": true, "down": true, "over": true, "off": true,
	"in": true, "on": true, "out": true, "away": true,
	"around": true, "through": true, "back": true, "apart": true,
}

// subjectSwallowsBareCan is the bare-can precision guard. It reports whether a permissively-matched
// subject span has swallowed a bare "can" modal — the signal that the clause's
// real deontic carrier is the irreducible-polysemy word "can" (capability vs.
// permission, indistinguishable on the surface) and the permissive
// present-indicative regex has stepped OVER it to misread a downstream plural
// noun ("multiple instances") as the modality.
//
// "The server can fail." is a capability statement (a FALSE requirement);
// "the client can omit the field." is a permission (a true requirement).
// No surface feature separates them, so bare can must
// DROP until the deferred disjunctive-can routing lands. When the permissive
// arm matches but its subject contains a bare "can", the match is exactly this
// hazard: the guard rejects it so the paragraph stays DROPPED rather than
// manufacturing a false `unwanted`. A genuine requirement carries its deontic
// modal in the modality slot, not a "can" buried inside the subject — measured
// against the corpus, only websocket-extensions 3-3 trips this guard.
func subjectSwallowsBareCan(subject string) bool {
	return strings.Contains(" "+strings.ToLower(subject)+" ", " can ")
}

// responseStartsWithParticle is true when the response's first word is
// in adverbialParticles. Used by each matcher's Match() function as the
// Class B overshoot guard.
func responseStartsWithParticle(response string) bool {
	response = strings.TrimSpace(response)
	for p := range adverbialParticles {
		if response == p ||
			strings.HasPrefix(response, p+" ") ||
			strings.HasPrefix(response, p+",") ||
			strings.HasPrefix(response, p+".") {
			return true
		}
	}
	return false
}

// Default is the package-level Registry pre-populated with the five
// EARS patterns via init().
var Default *Registry

func init() {
	Default = NewRegistry()
	Default.Register(&unwantedMatcher{})
	Default.Register(&eventDrivenMatcher{})
	Default.Register(&stateDrivenMatcher{})
	Default.Register(&stateInMatcher{})
	Default.Register(&optionalMatcher{})
	Default.Register(&ubiquitousMatcher{})
	// definitionMatcher is registered LAST and carries the lowest priority (5,
	// below ubiquitous's 10) so every one of the five requirement patterns wins
	// first: a sentence that is BOTH a canonical requirement and label-shaped
	// classifies as the requirement, never as a definition (the priority
	// pin).
	Default.Register(&definitionMatcher{})
}

// Classify is a convenience wrapper around Default.Classify.
func Classify(text string) (Slots, bool) {
	return Default.Classify(text)
}
