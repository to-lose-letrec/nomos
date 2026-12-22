package dsl

import "strings"

// CanonicalizeAction normalizes an action surface string to a stable form used
// ONLY as a collision key when deciding whether two constraints refer to the
// same act. It is a PURE, model-free string operation: same input always yields
// the same output, with no external state.
//
// This is the v2 (the synonym fold) scope: STOP-WORD / ARTICLE NORMALIZATION followed by
// a SMALL, HAND-AUDITED SYNONYM FOLD. It collapses surface differences that a
// human reads as the same act but that the rigid `actor|action` collision key in
// lower.ensureBoolAct otherwise treats as distinct:
//
//   - stop-word axis: "deny the request" vs "deny request" (dropped article);
//   - synonym axis:   "reject the request" vs "deny request" (the head verb is a
//     spec-synonym of "deny" — same decision, same direction).
//
// It deliberately does NOT fold ANTONYMS ("accept" vs "deny", "allow" vs
// "block", "grant" vs "revoke"). Folding two words that could denote opposite
// decisions would manufacture false contradictions; that boundary is the antonym sign-fold's
// job (the antonym sign-fold; see ResolveAntonym below), never the synonym fold's.
//
// The transform, in order:
//
//  1. lowercase,
//  2. split on whitespace (collapsing any run of internal whitespace and
//     trimming leading/trailing whitespace as a side effect),
//  3. drop every token that is a stop word (articles + a small fixed
//     determiner/filler set; see actionStopWords),
//  4. fold every surviving token that is a known spec-synonym to its
//     representative verb (see actionSynonyms) — applied per-token, AFTER
//     stop-word removal, so "rejected"/"reject the"/"reject" all canonicalize
//     consistently to the "deny" representative,
//  5. rejoin the surviving tokens with single spaces.
//
// IMPORTANT: this is used for the COLLISION KEY only. The original action
// string is never replaced — the stored dsl.Constraint and all human-facing
// output (pretty-printer, contradiction unsat-core explanations) continue to
// cite the verbatim prose. Canonicalization is invisible outside the keying.
//
// An action that is empty, all-whitespace, or composed entirely of stop words
// canonicalizes to the empty string; callers key on it verbatim like any other
// result.
func CanonicalizeAction(action string) string {
	// Normalize the SEPARATOR CONVENTION (snake_case '_' and camelCase
	// boundaries -> spaces) BEFORE tokenizing, so that "deny_request",
	// "denyRequest", and "deny request" tokenize identically. This MUST run
	// before the stop-word/synonym maps below — see splitIdentifierSurface's
	// load-bearing ordering guardrail: the maps are audited against the
	// post-split token stream, and a future entry could be newly exposed by
	// mid-identifier splitting.
	fields := strings.Fields(strings.ToLower(splitIdentifierSurface(action)))
	kept := fields[:0]
	for _, tok := range fields {
		if actionStopWords[tok] {
			continue
		}
		if rep, ok := actionSynonyms[tok]; ok {
			tok = rep
		}
		kept = append(kept, tok)
	}
	return strings.Join(kept, " ")
}

// CanonicalizeActor normalizes an ACTOR surface string to a stable form used
// ONLY as the actor component of lower.ensureBoolAct's `actor|action` collision
// key. It is a PURE, model-free string operation: same input always yields the
// same output, with no external state.
//
// It applies the SAME SEPARATOR/CASE NORMALIZATION that CanonicalizeAction
// applies to its input — snake_case '_' and camelCase boundaries become spaces
// (via splitIdentifierSurface), the surface is lowercased, and internal
// whitespace runs collapse to single spaces — so two constraints that differ
// ONLY by actor SURFACE STYLE collide on one act Bool:
//
//	"the_server"   -> "the server"
//	"theServer"    -> "the server"
//	"the server"   -> "the server"   (unchanged)
//	"the_symbol_::" -> "the symbol ::"
//
// It DELIBERATELY does NOT apply the stop-word/article strip, the synonym fold,
// or the antonym sign-fold that CanonicalizeAction / ResolveAntonym apply to the
// VERB. Those transforms encode VERB-specific identity ("the" is a droppable
// article before a verb phrase; "reject"≡"deny" is a spec-synonym). For an ACTOR
// they would be unsound: "the" can be a load-bearing part of an actor's name
// ("the server" as a named subject), and there is no actor synonym/antonym
// lexicon. Separator/case is the ONLY axis on which two actor surfaces denote the
// SAME actor with certainty (the separator-not-semantic invariant), so it is the
// only axis folded here.
//
// IMPORTANT: this feeds the COLLISION KEY only. The stored dsl.Constraint.Actor
// and all human-facing output (pretty-printer, unsat-core explanations) continue
// to cite the verbatim actor prose — the action-fold contract. Canonicalization is
// invisible outside the keying.
//
// An actor that is empty or all-whitespace canonicalizes to the empty string.
func CanonicalizeActor(actor string) string {
	fields := strings.Fields(strings.ToLower(splitIdentifierSurface(actor)))
	return strings.Join(fields, " ")
}

// actionStopWords is the conservative, fixed set of tokens stripped by
// CanonicalizeAction. It is intentionally SMALL and limited to grammatical
// function words that never carry the identity of an act:
//
//   - articles: a, an, the
//   - filler determiners/quantifiers a lift may insert or drop without changing
//     which act is meant: any, some, this, that, these, those.
//
// It deliberately excludes content words and anything that could distinguish two
// genuinely different acts. Synonyms and antonyms of the head verb are NOT here
// (antonyms are the antonym sign-fold's job; see ResolveAntonym). Grow this set only with the
// same care: every
// addition must be a word whose presence or absence cannot change which act a
// constraint refers to.
var actionStopWords = map[string]bool{
	"a":     true,
	"an":    true,
	"the":   true,
	"any":   true,
	"some":  true,
	"this":  true,
	"that":  true,
	"these": true,
	"those": true,
}

// actionSynonyms maps spec-equivalent action verbs to ONE representative form,
// applied per-token AFTER stop-word removal. It is intentionally TINY and
// HAND-AUDITED: every entry must be a TRUE spec-synonym of its representative —
// the SAME decision in the SAME direction, so collapsing the two surfaces onto
// one collision key can only ever recover a genuine contradiction, never invent
// one.
//
// HARD PRECISION RULES (this map is where false positives would come from):
//
//   - ANTONYM-FREE. Never add a pair that could denote opposite or different
//     decisions. deny/accept, allow/block, grant/revoke are ANTONYMS and MUST
//     NOT appear together here. (the antonym sign-fold handles antonym opposition via an
//     explicit Kind-flip; this fold must stay decision-preserving.)
//   - Same direction. "reject" and "refuse" both mean to DENY — they fold to
//     "deny". A word that merely shares a topic but flips the outcome is not a
//     synonym and must be excluded.
//   - 0-FP validated. Each entry is checked against the obfuscated-clean
//     controls (two same-modality obligations on the folded surfaces stay SAT)
//     and the OOD suite. If an entry turns any clean control or OOD-clean spec
//     into a contradiction, it is removed.
//
// Current entries (all fold to the "deny" representative, the surface the
// synonym corpus plant and clean controls pivot on):
//
//	reject -> deny   (reject a request == deny a request)
//	refuse -> deny   (refuse a request == deny a request)
var actionSynonyms = map[string]string{
	"reject": "deny",
	"refuse": "deny",
}

// FOLD C — REJECTED CANDIDATES (negative result, recorded so they are not
// re-proposed). generate->send and emit->send were evaluated against the clean
// controls + OOD suite and FAILED the 0-FP bar:
//
//   - They are NOT true-binary same-direction synonyms. "emit X" (produce /
//     record) and "send X" (transmit) are distinct acts; "generate X" (create)
//     and "send X" (transmit) likewise. The synonym fold requires the SAME act
//     in the SAME direction — these merely share a topic.
//   - Measured FALSE POSITIVE: with emit->send added, a CLEAN spec —
//     obligation("emit a ledger entry") + prohibition("send a ledger entry") —
//     collapses onto one act Bool and lowers to obligation ∧ prohibition =
//     UNSAT, a contradiction that does not exist. Verified end-to-end through
//     Z3. generate->send collapses "generate token"/"send token" the same way.
//
// Honest negative result: NOTHING was added. Context-dependent verbs that
// manufacture FPs are exactly what the antonym-free / same-direction / 0-FP
// rules above exist to keep out.

// ── The antonym sign-fold contract ──────────────────────────────────
//
// the antonym sign-fold recovers a contradiction whose two halves are SAME-MODALITY but use
// antonym action verbs over the SAME (actor, object) and the SAME When — e.g.
// obligation("accept request") + obligation("deny request"). ResolveAntonym
// maps the antonym pair onto ONE decision Bool D with OPPOSITE sign
// (accept ≡ ¬deny), so such a pair lowers to ¬D ∧ D = UNSAT and is caught.
//
// The recovered SURFACE IS NARROW BY DESIGN: it is exactly the SAME-modality
// opposite-verb cells. The (Kind, verb) truth table the lowering realizes (per
// pair; "D" = the positive-pole decision Bool, e.g. deny):
//
//	half A                  half B                  lowers to   result
//	──────────────────────  ──────────────────────  ──────────  ───────────────
//	obligation(accept)      obligation(deny)        ¬D  ∧  D    UNSAT  (caught)
//	prohibition(accept)     prohibition(deny)        D  ∧ ¬D    UNSAT  (caught)
//	obligation(deny)        obligation(accept)        D  ∧ ¬D    UNSAT  (caught)
//	prohibition(deny)       prohibition(accept)      ¬D  ∧  D    UNSAT  (caught)
//	────── same-modality antonym pairs: 4 of the 16 (Kind,verb) cells ───────────
//	prohibition(accept)     obligation(deny)          D  ∧  D    SAT    (CONSISTENT)
//	obligation(accept)      prohibition(deny)        ¬D  ∧ ¬D    SAT    (CONSISTENT)
//
// CROSS-KIND antonym pairs are CONSISTENT and MUST NEVER FIRE: prohibition(accept)
// ≡ obligation(deny) — both demand the deny decision (D ∧ D), so a contradiction
// there would be a FALSE POSITIVE. The sign rule enforces this: obligation emits
// signed(D, positive), prohibition emits signed(D, !positive) (see
// lower.actLiteral / lower.addConstraint). The cross-Kind cells are pinned SAT by
// internal/corpusgen/antonym_truthtable_test.go and the
// oauth-antonym-consistent 0-FP guard in internal/corpusgen/boundary_test.go.
//
// SCOPE LIMITS, stated plainly:
//
//   - LEXICON IS TRUE-BINARY ONLY. antonymPairs holds only verb pairs that are
//     the two mutually-exclusive outcomes of ONE binary decision (accept/deny,
//     allow/block, grant/revoke). Fuzzy or multi-valued "opposites"
//     (increase/decrease, open/close) are excluded — asserting one is NOT exactly
//     the negation of the other, so folding them would manufacture a false
//     contradiction.
//   - HEAD-VERB KEYED, REMAINDER PRESERVED. ResolveAntonym folds on the HEAD VERB
//     TOKEN ONLY and preserves the remainder verbatim. This is the CROSS-OBJECT
//     guard: "accept request" and "deny payment" resolve to DIFFERENT
//     representatives ("deny request" vs "deny payment") and stay on distinct
//     Bools, so opposite decisions over DIFFERENT objects never collide.
//   - DOES NOT RECOVER THE REAL OAUTH MUTANT. The captured model lift expressed ONE decision
//     (a single conditional prohibition that dropped its antecedent on the second
//     half), not two opposing same-modality ones; there is no antonym pair to fold
//     and the miss is permanent LIFT-fidelity loss, not a detection gap. Pinned by
//     oauth-mutant-as-lifted in internal/corpusgen/boundary_test.go.
//
// ─────────────────────────────────────────────────────────────────────────────

// antonymPole describes one entry in the antonym lexicon: the REPRESENTATIVE
// head verb both poles fold onto, and whether the keyed verb is the POSITIVE
// pole of the pair. By convention the representative IS the positive pole's
// surface for each pair (deny/block/revoke), so the representative verb maps to
// positive=true and its opposite maps to positive=false.
type antonymPole struct {
	// representative is the head verb both poles collapse onto (the positive
	// pole's surface). The remainder of the action is preserved by the caller.
	representative string
	// positive reports whether THIS keyed verb is the positive pole. The
	// representative verb is positive; its opposite is negative.
	positive bool
}

// antonymPairs is a TINY, HAND-AUDITED lexicon of TRUE-BINARY antonyms — verbs
// that denote the two mutually-exclusive outcomes of one binary decision, so
// that asserting one is exactly asserting the NEGATION of the other. It keys on
// the HEAD VERB TOKEN ONLY; ResolveAntonym preserves the remainder of the
// action, which is the cross-object false-positive guard ("accept request" and
// "deny payment" resolve to DIFFERENT representatives because the objects
// differ).
//
// HARD PRECISION RULES (this map is where antonym-driven false positives would
// come from):
//
//   - TRUE BINARY ONLY. Both verbs must denote the SAME decision's two opposite
//     outcomes — accept/deny a request, allow/block a request, grant/revoke a
//     grant. A verb whose "opposite" is fuzzy, multi-valued, or merely
//     topically related (e.g. "increase"/"decrease" of a continuous quantity,
//     "open"/"close" which need not be exhaustive) does NOT belong here.
//   - The negative pole (accept/allow/grant) folds to the positive pole's
//     surface (deny/block/revoke) as the shared representative, so two
//     antonym surfaces over the same actor+object collide onto one Bool. The
//     SIGN (positive) is what lets the lowering emit them as a proposition and
//     its negation, manufacturing the contradiction the antonymy implies.
//   - SYNONYM-FOLD RUNS FIRST. ResolveAntonym operates on the ALREADY
//     CANONICALIZED action (CanonicalizeAction has run), so synonyms of a pole
//     (reject→deny) have already collapsed and need no entry here.
//
// Current pairs (positive pole listed first; the negative pole folds to it):
//
//	deny   ↔ accept   (accept ≡ ¬deny;   representative "deny")
//	block  ↔ allow    (allow  ≡ ¬block;  representative "block")
//	revoke ↔ grant    (grant  ≡ ¬revoke; representative "revoke")
//
// "discard" folds onto the SAME accept/deny axis: a received message is, for that
// one message, either ACCEPTED (processed) or DISCARDED (dropped) — a genuine
// binary XOR in spec/RFC handling language ("the packet MUST be accepted or
// discarded"). discard ≡ ¬accept ≡ the deny DIRECTION, so it maps to the "deny"
// representative with positive=true (same pole as deny). This is what lets
// "discard the packet" collide with "accept the packet" on one act Bool with
// opposite signs. It does NOT collide with a DIFFERENT object ("discard the
// packet" vs "accept the request" → different representatives, distinct Bools).
var antonymPairs = map[string]antonymPole{
	"deny":    {representative: "deny", positive: true},
	"accept":  {representative: "deny", positive: false},
	"discard": {representative: "deny", positive: true},
	"block":   {representative: "block", positive: true},
	"allow":   {representative: "block", positive: false},
	"revoke":  {representative: "revoke", positive: true},
	"grant":   {representative: "revoke", positive: false},
}

// ResolveAntonym folds a TRUE-BINARY antonym verb onto a single representative
// surface and reports the sign of the original. It is the antonym sign-fold leaf
// transform: PURE and MODEL-FREE, operating on an ALREADY-CANONICALIZED action
// (so CanonicalizeAction's stop-word/synonym fold has already run). It keys on
// the HEAD VERB TOKEN ONLY and PRESERVES the remainder verbatim:
//
//	"accept request" -> ("deny request",  false)   // negative pole
//	"deny request"   -> ("deny request",  true)    // positive pole (identity surface)
//	"allow request"  -> ("block request", false)
//	"grant access"   -> ("revoke access", false)
//
// A head verb that is NOT in the antonym lexicon yields identity: the input is
// returned unchanged with positive == true. The empty / verbless action (no
// tokens) is likewise identity.
//
// REMAINDER PRESERVATION IS LOAD-BEARING. "accept request" and "deny payment"
// resolve to DIFFERENT representatives ("deny request" vs "deny payment")
// precisely because the object differs — this is the cross-object guard that
// keeps two opposite decisions over DIFFERENT objects on distinct Bools, so
// they never manufacture a false contradiction.
//
// This is a COLLISION-KEY + SIGN transform only. The original action string is
// never replaced on the stored dsl.Constraint; the representative and sign live
// only in SMT emission (see lower.actLiteral). All human-facing output
// continues to cite the verbatim action prose and the original Kind.
func ResolveAntonym(canonicalAction string) (representative string, positive bool) {
	fields := strings.Fields(canonicalAction)
	if len(fields) == 0 {
		return canonicalAction, true
	}
	pole, ok := antonymPairs[fields[0]]
	if !ok {
		return canonicalAction, true
	}
	fields[0] = pole.representative
	return strings.Join(fields, " "), pole.positive
}
