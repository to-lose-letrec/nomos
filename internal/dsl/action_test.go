package dsl

import "testing"

func TestCanonicalizeAction(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		// The contract pair: the stop-word axis must collapse.
		{"leading_article_dropped", "deny the request", "deny request"},
		{"already_canonical", "deny request", "deny request"},

		// The synonym axis now FOLDS under the synonym fold: the head verb "reject" is a
		// spec-synonym of "deny", so after the article is stripped the surviving
		// verb is rewritten to the "deny" representative.
		{"synonym_reject_folds_to_deny", "reject the request", "deny request"},
		{"synonym_refuse_folds_to_deny", "refuse the request", "deny request"},
		{"synonym_bare_reject_folds", "reject request", "deny request"},
		{"synonym_bare_refuse_folds", "refuse request", "deny request"},

		// The representative itself is stable under the fold (deny -> deny).
		{"representative_unchanged", "deny request", "deny request"},

		// The fold is per-token and position-independent: a synonym verb folds
		// wherever it appears, and surrounding content words are untouched.
		{"synonym_token_in_place", "reject token now", "deny token now"},

		// ANTONYMS must NOT fold. "accept" is the opposite decision from "deny"
		// and is deliberately absent from the synonym map.
		{"antonym_accept_not_folded", "accept the request", "accept request"},

		// Lowercasing. Each word is title/upper-cased but has no INTERIOR
		// lowercase->uppercase hump, so the camelCase split (fold A) leaves the
		// word intact and only the lowercasing applies.
		{"uppercase", "Deny The Request", "deny request"},
		{"title_case", "Deny The Request", "deny request"},
		// Interior lowercase->uppercase humps ARE camelCase boundaries under
		// fold A: "DenyThe" is read as the two-word identifier "deny the", which
		// then drops the article. This documents that the separator/case split
		// treats a hump as a word boundary (the same rule that splits
		// "serialNumber").
		{"camel_hump_is_boundary", "DenyThe Request", "deny request"},

		// Whitespace normalization.
		{"internal_multi_space", "deny    the     request", "deny request"},
		{"leading_trailing_space", "   deny the request   ", "deny request"},
		{"tabs_and_newlines", "deny\tthe\nrequest", "deny request"},

		// Boundary / degenerate inputs.
		{"empty", "", ""},
		{"only_whitespace", "    ", ""},
		{"only_article", "the", ""},
		{"only_stopwords", "the a an", ""},

		// Each stop word in the fixed set is stripped.
		{"determiner_any", "evict any entry", "evict entry"},
		{"determiner_this", "log this token", "log token"},
		{"determiner_those", "purge those records", "purge records"},

		// Content words that merely resemble nothing in the set are preserved;
		// "request" is not a stop word.
		{"content_word_preserved", "the request", "request"},

		// A non-stop article-like word in the MIDDLE is stripped too (the set
		// match is per-token, position-independent).
		{"interior_article", "issue the token now", "issue token now"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := CanonicalizeAction(tc.in)
			if got != tc.want {
				t.Fatalf("CanonicalizeAction(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestCanonicalizeActionStopwordCollision is the direct keying contract:
// the two stop-word-axis surfaces must canonicalize to the SAME
// string (so lower.ensureBoolAct keys them onto one Bool).
func TestCanonicalizeActionStopwordCollision(t *testing.T) {
	if CanonicalizeAction("deny the request") != CanonicalizeAction("deny request") {
		t.Fatal("stop-word axis must collapse: \"deny the request\" and \"deny request\" must canonicalize equal")
	}
}

// TestCanonicalizeActionSynonymCollision is the direct keying contract for
// the synonym fold: each spec-synonym verb must canonicalize to the SAME string as its
// representative (so lower.ensureBoolAct keys the two surfaces onto one Bool and
// a genuine obligation-vs-prohibition across them goes UNSAT). One assertion per
// synonym-map entry.
func TestCanonicalizeActionSynonymCollision(t *testing.T) {
	// reject -> deny: the synonym corpus plant's pair must now collapse.
	if CanonicalizeAction("reject the request") != CanonicalizeAction("deny request") {
		t.Fatal("synonym axis must collapse: \"reject the request\" must canonicalize equal to \"deny request\"")
	}
	// refuse -> deny.
	if CanonicalizeAction("refuse the request") != CanonicalizeAction("deny request") {
		t.Fatal("synonym axis must collapse: \"refuse the request\" must canonicalize equal to \"deny request\"")
	}
}

// TestCanonicalizeActionAntonymNonFold is the load-bearing PRECISION guard for
// the synonym fold: ANTONYMS must NEVER fold together. "accept" and "deny" are opposite
// decisions; if the synonym map ever collapsed them, prohibition(accept) and
// obligation(deny) would manufacture a false contradiction (and the OAuth
// boundary fixture would flip from MISS to a spurious hit). They must stay
// distinct collision keys.
func TestCanonicalizeActionAntonymNonFold(t *testing.T) {
	if CanonicalizeAction("accept request") == CanonicalizeAction("deny request") {
		t.Fatal("antonym non-fold violated: \"accept request\" must NOT canonicalize equal to \"deny request\"")
	}
	if CanonicalizeAction("accept the request") == CanonicalizeAction("deny the request") {
		t.Fatal("antonym non-fold violated: \"accept the request\" must NOT canonicalize equal to \"deny the request\"")
	}
}

// TestCanonicalizeActionPure asserts the function is deterministic and has no
// observable side effects across repeated calls (it is used as a collision key
// and must be referentially transparent).
func TestCanonicalizeActionPure(t *testing.T) {
	const in = "deny    the request"
	first := CanonicalizeAction(in)
	for i := 0; i < 3; i++ {
		if got := CanonicalizeAction(in); got != first {
			t.Fatalf("non-deterministic: call %d returned %q, first returned %q", i, got, first)
		}
	}
}

// TestCanonicalizeActionIdentifierSurfaceFold pins the synonym fold (fold A): an
// identifier written in snake_case, camelCase, or space-separated form must
// canonicalize to the SAME key, because the separator/case split runs BEFORE
// tokenization. "serial_number", "serialNumber", and "serial number" all fold
// to "serial" ("number" is NOT an action stop word, so this exercises the split
// + rejoin; the three surfaces collapse to the same token sequence).
func TestCanonicalizeActionIdentifierSurfaceFold(t *testing.T) {
	snake := CanonicalizeAction("serial_number")
	camel := CanonicalizeAction("serialNumber")
	spaced := CanonicalizeAction("serial number")
	if snake != camel || camel != spaced {
		t.Fatalf("separator/case fold violated: serial_number=%q serialNumber=%q \"serial number\"=%q must be equal", snake, camel, spaced)
	}

	// A multi-word camelCase identifier splits into its constituent words.
	if got, want := CanonicalizeAction("rotateSigningKey"), "rotate signing key"; got != want {
		t.Fatalf("camelCase split violated: CanonicalizeAction(%q) = %q, want %q", "rotateSigningKey", got, want)
	}
	// snake_case of the same identifier folds to the SAME key.
	if CanonicalizeAction("rotate_signing_key") != CanonicalizeAction("rotateSigningKey") {
		t.Fatalf("snake/camel fold violated: \"rotate_signing_key\" must canonicalize equal to \"rotateSigningKey\"")
	}
}

// TestResolveAntonym is the antonym sign-fold leaf contract: fold a TRUE-BINARY antonym
// head verb onto its representative surface and report the sign, preserving the
// remainder. It operates on the ALREADY-canonicalized action.
func TestResolveAntonym(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		wantRep string
		wantPos bool
	}{
		// accept/deny: accept is the negative pole, deny the positive.
		{"accept_request_to_deny_negative", "accept request", "deny request", false},
		{"deny_request_identity_positive", "deny request", "deny request", true},
		// allow/block.
		{"allow_request_to_block_negative", "allow request", "block request", false},
		{"block_request_identity_positive", "block request", "block request", true},
		// grant/revoke.
		{"grant_access_to_revoke_negative", "grant access", "revoke access", false},
		{"revoke_access_identity_positive", "revoke access", "revoke access", true},

		// discard folds onto the accept/deny axis: discard ≡ ¬accept ≡ deny
		// DIRECTION, so it maps to the "deny" representative with positive=true
		// (same pole as deny, opposite pole from accept).
		{"discard_packet_to_deny_positive", "discard packet", "deny packet", true},

		// REMAINDER PRESERVATION — the cross-object FP guard. "accept request" and
		// "deny payment" must NOT collide: the object is part of the
		// representative, so they resolve to DIFFERENT surfaces.
		{"accept_request_keeps_object", "accept request", "deny request", false},
		{"deny_payment_keeps_object", "deny payment", "deny payment", true},

		// Head verb NOT in the lexicon → identity, positive.
		{"unknown_verb_identity", "issue token", "issue token", true},
		{"unknown_single_verb_identity", "notify", "notify", true},

		// Only the HEAD verb is keyed; an antonym word in the remainder is inert.
		{"antonym_only_in_remainder", "log accept event", "log accept event", true},

		// Degenerate inputs are identity.
		{"empty_identity", "", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotRep, gotPos := ResolveAntonym(tc.in)
			if gotRep != tc.wantRep || gotPos != tc.wantPos {
				t.Fatalf("ResolveAntonym(%q) = (%q, %v), want (%q, %v)", tc.in, gotRep, gotPos, tc.wantRep, tc.wantPos)
			}
		})
	}
}

// TestResolveAntonymCrossObjectDistinct is the load-bearing FP guard pinned on
// its own: two opposite decisions over DIFFERENT objects must resolve to
// DIFFERENT representatives, so they never key the same Bool and never
// manufacture a false contradiction.
func TestResolveAntonymCrossObjectDistinct(t *testing.T) {
	acceptReq, _ := ResolveAntonym("accept request")
	denyPay, _ := ResolveAntonym("deny payment")
	if acceptReq == denyPay {
		t.Fatalf("cross-object guard violated: %q and %q must resolve to DIFFERENT representatives", "accept request", "deny payment")
	}
}

// TestResolveAntonymDiscardAcceptOppositeSigns pins that "discard X" and
// "accept X" over the SAME object fold to ONE representative with OPPOSITE signs
// — the binary accept/discard decision on one message. This is what lets them
// collide on a single act Bool (e.g. obligation(discard) + obligation(accept) →
// ¬D ∧ D → UNSAT).
func TestResolveAntonymDiscardAcceptOppositeSigns(t *testing.T) {
	discardRep, discardPos := ResolveAntonym("discard the packet")
	acceptRep, acceptPos := ResolveAntonym("accept the packet")
	if discardRep != acceptRep {
		t.Fatalf("discard/accept over the same object must fold to one representative, got %q vs %q", discardRep, acceptRep)
	}
	if discardPos == acceptPos {
		t.Fatalf("discard and accept must carry OPPOSITE signs (binary decision), both %v", discardPos)
	}
	// discard sits on the deny pole (positive), accept on the negative pole.
	if !discardPos || acceptPos {
		t.Fatalf("expected discard positive (deny pole) and accept negative, got discard=%v accept=%v", discardPos, acceptPos)
	}
}

// TestResolveAntonymDiscardCrossObjectDistinct is the precision control for the
// discard entry: "discard the packet" and "accept the request" are GENUINELY
// DIFFERENT acts (different objects) and must NOT fold to one representative, so
// they never key the same Bool and never manufacture a false contradiction.
func TestResolveAntonymDiscardCrossObjectDistinct(t *testing.T) {
	discardPacket, _ := ResolveAntonym("discard the packet")
	acceptRequest, _ := ResolveAntonym("accept the request")
	if discardPacket == acceptRequest {
		t.Fatalf("cross-object guard violated: %q and %q must resolve to DIFFERENT representatives", "discard the packet", "accept the request")
	}
}

// TestResolveAntonymPure asserts the transform is deterministic and free of
// observable side effects (it is a collision-key+sign transform and must be
// referentially transparent).
func TestResolveAntonymPure(t *testing.T) {
	const in = "accept request"
	firstRep, firstPos := ResolveAntonym(in)
	for i := 0; i < 3; i++ {
		rep, pos := ResolveAntonym(in)
		if rep != firstRep || pos != firstPos {
			t.Fatalf("non-deterministic: call %d returned (%q,%v), first returned (%q,%v)", i, rep, pos, firstRep, firstPos)
		}
	}
}

// TestCanonicalizeActor covers the FOLD B actor surface normalization: it folds
// ONLY separator/case (underscore->space, camelCase split, lowercase, whitespace
// collapse) and deliberately does NOT apply the verb-specific stop-word/synonym
// fold — so an article that is load-bearing in an actor name ("the server") is
// preserved.
func TestCanonicalizeActor(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"snake_to_space", "the_server", "the server"},
		{"already_canonical", "the server", "the server"},
		{"camel_split", "theServer", "the server"},
		{"symbol_suffix_snake", "the_symbol_::", "the symbol ::"},
		{"symbol_suffix_space", "the symbol ::", "the symbol ::"},
		{"uppercase_lowered", "The Server", "the server"},
		{"internal_multi_space", "the    server", "the server"},
		{"leading_trailing_space", "  the server  ", "the server"},
		// The article is NOT a stop word for an actor: "the" is preserved, unlike
		// CanonicalizeAction which would strip it.
		{"article_preserved", "the gateway", "the gateway"},
		{"empty", "", ""},
		{"only_whitespace", "   ", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CanonicalizeActor(tc.in); got != tc.want {
				t.Fatalf("CanonicalizeActor(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestCanonicalizeActorSeparatorCollision is the direct keying contract for FOLD
// B: the underscore-vs-space and camelCase-vs-space actor surfaces must
// canonicalize to the SAME string (so lower.ensureBoolAct keys them onto one act
// Bool), while a genuinely-different actor name stays distinct.
func TestCanonicalizeActorSeparatorCollision(t *testing.T) {
	if CanonicalizeActor("the_server") != CanonicalizeActor("the server") {
		t.Fatal("separator axis must collapse: \"the_server\" and \"the server\" must canonicalize equal")
	}
	if CanonicalizeActor("the_symbol_::") != CanonicalizeActor("the symbol ::") {
		t.Fatal("separator axis must collapse: \"the_symbol_::\" and \"the symbol ::\" must canonicalize equal")
	}
	// Precision: a different CONTENT token must NOT collide.
	if CanonicalizeActor("the server") == CanonicalizeActor("the client") {
		t.Fatal("distinct actors must stay distinct: \"the server\" and \"the client\" must NOT canonicalize equal")
	}
}
