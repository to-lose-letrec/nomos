package normative

import (
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// TestActorGroundedUnderscoreSpace is the load-bearing normalization check:
// the lifted actor "the_server" (underscore) must match
// prose that says "the server" (space).
func TestActorGroundedUnderscoreSpace(t *testing.T) {
	if !actorGrounded("the_server", "Before returning an OK to the client, the server MUST send data.") {
		t.Fatal(`actorGrounded("the_server", "...the server MUST...") = false, want true`)
	}
}

func TestActorGroundedNormalization(t *testing.T) {
	cases := []struct {
		name  string
		actor string
		prose string
		want  bool
	}{
		{"plain", "server", "the server MUST send", true},
		{"article-stripped", "the server", "a server responds", true},
		{"plural-prose", "server", "the servers MUST respond", true},
		{"plural-actor", "servers", "the server MUST respond", true},
		{"case-fold", "Server", "the SERVER must act", true},
		{"absent", "server", "the client can not make assumptions", false},
		{"word-boundary", "serv", "the server responds", false},
		{"empty-actor-grounded", "", "anything", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := actorGrounded(tc.actor, tc.prose); got != tc.want {
				t.Fatalf("actorGrounded(%q, %q) = %v, want %v", tc.actor, tc.prose, got, tc.want)
			}
		})
	}
}

func TestIsNormative(t *testing.T) {
	cases := []struct {
		prose string
		want  bool
	}{
		{"the server MUST send data", true},
		{"the client SHALL refresh", true},
		{"this is REQUIRED", true},
		{"the server MUST NOT send", true},
		{"the client is required to refresh", true},
		{"the client needs to issue a SEARCH command", true},
		{"the client can not make any assumptions", false},
		{"this is a descriptive sentence", false},
	}
	for _, tc := range cases {
		if got := isNormative(tc.prose); got != tc.want {
			t.Errorf("isNormative(%q) = %v, want %v", tc.prose, got, tc.want)
		}
	}
}

// TestGateSuppressesActorHallucination models the imap FP: L3 obligation
// (actor "server" grounded + MUST) collides with L5 hallucinated prohibition
// (actor "server" ABSENT from L5's client prose). The contradiction is dropped
// and recorded.
func TestGateSuppressesActorHallucination(t *testing.T) {
	doc := dsl.Document{Paragraphs: []dsl.Paragraph{
		{
			Hash: "h3", Text: "Before returning an OK to the client, the server MUST send the following untagged data to the client.",
			Constraints: []dsl.Constraint{{ID: "c3", Kind: dsl.Kind("obligation"), Actor: "the_server", Action: "send untagged data"}},
		},
		{
			Hash: "h5", Text: "If this is missing, the client can not make any assumptions, and needs to issue a SEARCH command.",
			Constraints: []dsl.Constraint{{ID: "c5", Kind: dsl.Kind("prohibition"), Actor: "the_server", Action: "send untagged data"}},
		},
	}}
	defects := []defect.Defect{{
		Kind:          defect.KindContradiction,
		ConstraintIDs: []string{"c3", "c5"},
	}}

	out, audit := GateWithAudit(doc, defects)
	if len(out) != 0 {
		t.Fatalf("expected the actor-hallucination contradiction suppressed, got %d defects", len(out))
	}
	if len(audit) != 1 {
		t.Fatalf("expected 1 audit record, got %d", len(audit))
	}
	if audit[0].UngroundedActor != "the_server" || audit[0].GroundedTwinActor != "the_server" {
		t.Fatalf("audit record mis-populated: %+v", audit[0])
	}
}

// TestGateKeepsBothGrounded is the invariant: a genuine contradiction with both
// actors grounded is NEVER suppressed. Models the gold (L1, L3).
func TestGateKeepsBothGrounded(t *testing.T) {
	doc := dsl.Document{Paragraphs: []dsl.Paragraph{
		{
			Hash: "h1", Text: "UNSEEN is a REQUIRED untagged response the server MUST send, yet may be missing.",
			Constraints: []dsl.Constraint{{ID: "c1", Kind: dsl.Kind("prohibition"), Actor: "the_server", Action: "send untagged response"}},
		},
		{
			Hash: "h3", Text: "Before returning an OK, the server MUST send the following untagged data.",
			Constraints: []dsl.Constraint{{ID: "c3", Kind: dsl.Kind("obligation"), Actor: "the_server", Action: "send untagged response"}},
		},
	}}
	defects := []defect.Defect{{
		Kind:          defect.KindContradiction,
		ConstraintIDs: []string{"c1", "c3"},
	}}

	out, audit := GateWithAudit(doc, defects)
	if len(out) != 1 {
		t.Fatalf("both-grounded contradiction must be KEPT, got %d defects", len(out))
	}
	if len(audit) != 0 {
		t.Fatalf("both-grounded contradiction must not be audited as suppressed, got %d", len(audit))
	}
}

// TestGateNonContradictionPassthrough confirms non-contradiction defects are
// untouched.
func TestGateNonContradictionPassthrough(t *testing.T) {
	defects := []defect.Defect{{Kind: defect.KindGap, ConstraintIDs: []string{"g1"}}}
	out := Gate(dsl.Document{}, defects)
	if len(out) != 1 || out[0].Kind != defect.KindGap {
		t.Fatalf("gap defect must pass through untouched, got %+v", out)
	}
}

// --- deterministic validation battery ---
//
// All fixtures are constructed in-code: no model, no I/O, post-classify. Each
// test names the requirement it discharges.

// mkDoc is a fixture helper: one paragraph per (text, constraint) pair. The
// constraint id is positional ("c0", "c1", ...) matching the slice order, so a
// contradiction over those ids resolves to these paragraphs.
func mkDoc(rows ...struct {
	text  string
	kind  string
	actor string
}) (dsl.Document, []string) {
	doc := dsl.Document{}
	ids := make([]string, len(rows))
	for i, r := range rows {
		id := "c" + string(rune('0'+i))
		ids[i] = id
		doc.Paragraphs = append(doc.Paragraphs, dsl.Paragraph{
			Hash: "h" + string(rune('0'+i)),
			Text: r.text,
			Constraints: []dsl.Constraint{
				{ID: id, Kind: dsl.Kind(r.kind), Actor: r.actor, Action: "send X"},
			},
		})
	}
	return doc, ids
}

func contradiction(ids ...string) []defect.Defect {
	return []defect.Defect{{Kind: defect.KindContradiction, ConstraintIDs: ids}}
}

// PERIPHRASTIC KEPT — an earlier blind spot, now mandatory. A genuine
// requirement phrased with EARS-periphrastic deontic force ("is required to",
// "cannot reuse") where BOTH sides' actor "client" is grounded in its own prose
// MUST be kept. The "required to"/"cannot" prose must not, on its own, drive
// suppression: only an UNGROUNDED actor can. This is the case a modal-force
// design would have wrongly dropped.
func TestGatePeriphrasticBothGroundedKept(t *testing.T) {
	doc, ids := mkDoc(
		struct{ text, kind, actor string }{
			text: "On expiry, the client is required to refresh the token, since it cannot reuse an expired one.",
			kind: "obligation", actor: "the_client",
		},
		struct{ text, kind, actor string }{
			text: "While offline, the client MUST NOT refresh the token.",
			kind: "prohibition", actor: "the_client",
		},
	)
	out, audit := GateWithAudit(doc, contradiction(ids...))
	if len(out) != 1 {
		t.Fatalf("periphrastic contradiction with both actors grounded must be KEPT, got %d kept; audit=%+v", len(out), audit)
	}
	if len(audit) != 0 {
		t.Fatalf("periphrastic both-grounded must not be suppressed, got audit=%+v", audit)
	}
}

// GROUNDED-CANNOT KEPT — a genuine colloquial prohibition "the server
// cannot send X" contradicting "the server MUST send X", both actors "server"
// grounded, MUST be kept. We suppress ungrounded hallucinations, never a genuine
// grounded "cannot".
func TestGateGroundedCannotKept(t *testing.T) {
	doc, ids := mkDoc(
		struct{ text, kind, actor string }{
			text: "Before the handshake completes, the server cannot send X.",
			kind: "prohibition", actor: "the_server",
		},
		struct{ text, kind, actor string }{
			text: "After authentication, the server MUST send X to the client.",
			kind: "obligation", actor: "the_server",
		},
	)
	out, audit := GateWithAudit(doc, contradiction(ids...))
	if len(out) != 1 {
		t.Fatalf("grounded-cannot contradiction must be KEPT, got %d kept; audit=%+v", len(out), audit)
	}
	if len(audit) != 0 {
		t.Fatalf("grounded-cannot must not be suppressed, got audit=%+v", audit)
	}
}

// GROUNDING-PREDICATE MORPHOLOGY. The
// recall-critical direction is the FALSE column: a grounded actor must NEVER be
// judged ungrounded (that would suppress the gold). This battery exercises
// underscore<->space, leading-article strip, case-fold, plural (both
// directions), possessive (both directions), and compound/underscore tokens,
// plus a genuinely-ungrounded actor (the one true `false`).
func TestActorGroundedMorphologyBattery(t *testing.T) {
	cases := []struct {
		name  string
		actor string
		prose string
		want  bool
	}{
		// underscore <-> space
		{"underscore-actor-space-prose", "the_server", "the server MUST send data", true},
		// leading article strip (article on actor)
		{"article-on-actor", "the server", "a server responds promptly", true},
		// case-fold (both surfaces differ in case)
		{"case-fold", "Server", "the SERVER must act", true},
		// plural morphology, both directions
		{"plural-prose", "server", "the servers MUST respond", true},
		{"plural-actor", "servers", "the server MUST respond", true},
		// possessive, both directions (the fixed residual)
		{"possessive-prose", "server", "the server's response MUST arrive", true},
		{"possessive-actor", "server's", "the server MUST respond", true},
		{"plural-possessive-prose", "server", "the servers' responses MUST arrive", true},
		// compound / underscore tokens
		{"compound-underscore-actor", "imap_server", "the imap server MUST respond", true},
		{"compound-space-actor", "imap server", "the imap_server MUST respond", true},
		// genuinely ungrounded -> the only false
		{"genuinely-ungrounded", "server", "the client needs to issue a SEARCH command", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := actorGrounded(tc.actor, tc.prose)
			if got != tc.want {
				if tc.want {
					t.Fatalf("RECALL-CRITICAL: grounded actor judged ungrounded: actorGrounded(%q, %q) = false, want true (could suppress the gold)", tc.actor, tc.prose)
				}
				t.Fatalf("actorGrounded(%q, %q) = %v, want %v", tc.actor, tc.prose, got, tc.want)
			}
		})
	}
}

// TestGateGoldPossessiveProseKept is the end-to-end regression for the morphology
// residual: a both-actors-grounded contradiction where side B's source prose names
// the actor POSSESSIVELY ("the server's outbound channel MUST NOT...") must be
// KEPT. Before the possessive-strip fix this gold was wrongly suppressed (the
// possessive token "server's" failed to match the lifted actor "server"). This
// guards the never-suppress-grounded invariant against possessive prose.
func TestGateGoldPossessiveProseKept(t *testing.T) {
	doc, ids := mkDoc(
		struct{ text, kind, actor string }{
			text: "Before returning OK, the server MUST send the untagged data.",
			kind: "obligation", actor: "the_server",
		},
		struct{ text, kind, actor string }{
			text: "After teardown, the server's outbound channel MUST NOT send the untagged data.",
			kind: "prohibition", actor: "the_server",
		},
	)
	out, audit := GateWithAudit(doc, contradiction(ids...))
	if len(out) != 1 || len(audit) != 0 {
		t.Fatalf("gold with possessive prose must be KEPT, got %d kept; audit=%+v", len(out), audit)
	}
}
