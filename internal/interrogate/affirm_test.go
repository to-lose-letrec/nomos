package interrogate

import (
	"context"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/loop"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/repair"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

func obligation(id, action string, when *dsl.Condition) dsl.Constraint {
	return dsl.Constraint{ID: id, Kind: dsl.KindObligation, Actor: "server", Action: action, When: when}
}
func permission(id, action string, when *dsl.Condition) dsl.Constraint {
	return dsl.Constraint{ID: id, Kind: dsl.KindPermission, Actor: "server", Action: action, When: when}
}

func detectDoc(t *testing.T, doc dsl.Document) []defect.Defect {
	t.Helper()
	script := lower.Lower(doc.Paragraphs)
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if err != nil {
		t.Fatalf("solve: %v", err)
	}
	return defect.Classify(doc, res, script)
}

// TestAffirmBridge exercises the full author-confirm → repair bridge on a dhcpv6-shaped
// FALSE-GREEN: as lifted the two requirements don't collide (the under-lift dropped "via
// unicast" from the discard side), so detection is clean (0 defects) — a false green.
// Affirming the gauntlet's question writes the corrected grounded constraint, the
// production gate then fires the contradiction as a REAL defect, and the repair loop
// drives it to certified. Every step through the production pipeline; nothing trusted.
func TestAffirmBridge(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available; the bridge needs a live solver")
	}

	// The false-green: p0 obliges discard of Information-request under unicast, but the
	// action lost the "via unicast" qualifier; p1 permits accept-via-unicast when
	// configured. Acts don't canonicalize together → no collision → 0 defects.
	falseGreen := dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		SourceFile:    "dhcpv6.md",
		Paragraphs: []dsl.Paragraph{
			{Hash: "p0", Constraints: []dsl.Constraint{
				obligation("p0:0", "discard Information-request", cond("destination_address_type", "unicast"))}},
			{Hash: "p1", Constraints: []dsl.Constraint{
				permission("p1:0", "accept Information-request via unicast", cond("server_unicast_configured", "true"))}},
		},
	}
	if got := detectDoc(t, falseGreen); len(got) != 0 {
		t.Fatalf("the fixture must be a FALSE GREEN (0 defects as lifted), got %d: %+v", len(got), got)
	}

	// The gauntlet's z3-proven, author-confirmed question: the corrected reading where the
	// discard side carries "via unicast" so the two acts collide. Post the
	// permission-collision REVERSAL the confirmed conflicting reading must be a
	// MANDATORY collision — a permission(accept) is never *violated* by the discard
	// mandate (the holder declines to accept). The author affirms that, in the
	// conflict reading, accept is ALSO mandated (required, not merely permitted) when
	// configured: obligation(discard via unicast) vs obligation(accept via unicast)
	// over ANTONYM acts (discard ≡ ¬accept) → D ∧ ¬D on the shared act, an unsat-core
	// collision (UNAFFECTED). (obligation(discard) + prohibition(accept)
	// would NOT clash — both assert accept=false.)
	q := ConflictQuestion{
		Actor: "server",
		A:     ClaimSide{ParagraphHash: "p0", Disposition: DispRequired, Action: "discard Information-request via unicast", When: cond("destination_address_type", "unicast")},
		B:     ClaimSide{ParagraphHash: "p1", Disposition: DispRequired, Action: "accept Information-request via unicast", When: cond("server_unicast_configured", "true")},
	}

	corrected := Affirm(falseGreen, q.Claim())

	// The affirmed grounded constraint makes the contradiction REAL: the production gate
	// now fires it (0 → 1), linking the two source paragraphs.
	defects := detectDoc(t, corrected)
	if len(defects) != 1 || defects[0].Kind != defect.KindContradiction {
		t.Fatalf("affirm must materialize exactly one contradiction, got %d: %+v", len(defects), defects)
	}
	var haveP0, haveP1 bool
	for _, h := range defects[0].ParagraphHashes {
		haveP0 = haveP0 || h == "p0"
		haveP1 = haveP1 || h == "p1"
	}
	if !haveP0 || !haveP1 {
		t.Errorf("the materialized contradiction must link p0 and p1, got %v", defects[0].ParagraphHashes)
	}

	// B's affirmed obligation is a DIFFERENT Kind from p1's existing permission, so it
	// is genuinely new (not deduped): p1 now carries the original permission(accept) AND
	// the affirmed obligation(accept). The permission stays inert (a liberty); the
	// obligation is what collides with p0's discard obligation (antonym fold).
	var p1Count int
	for _, p := range corrected.Paragraphs {
		if p.Hash == "p1" {
			p1Count = len(p.Constraints)
		}
	}
	if p1Count != 2 {
		t.Errorf("p1 should have 2 constraints (original permission + affirmed obligation), got %d", p1Count)
	}

	// The repair menu is non-empty and every member is VERIFIED (the existing engine).
	menu := repair.Enumerate(corrected, defects[0], "")
	if len(menu) == 0 {
		t.Fatal("affirmed contradiction must carry a non-empty verified repair menu")
	}
	for _, r := range menu {
		if !r.Verified {
			t.Errorf("every repair must be verified, got %+v", r)
		}
	}

	// End to end: the repair loop drives the corrected doc to certified.
	conv, err := loop.Converge(context.Background(), corrected, loop.GoldPicker{}, "", 16)
	if err != nil {
		t.Fatalf("Converge: %v", err)
	}
	if conv.Status != loop.StatusCertified {
		t.Fatalf("the bridge must reach certified, got %q (final defects=%d)", conv.Status, len(conv.FinalDefects))
	}
	if !conv.FinalAllDecided {
		t.Error("certified but not AllDecided")
	}
}

// TestAffirmAccumulatedDistinctPairsHaveUniqueIDs is the regression for the affirmed-id
// collision. The stateful MCP session loop accumulates affirms across revisions onto ONE
// persisted dsl.Document: it calls Affirm(doc, claim1), then Affirm(result, claim2). Under
// the OLD scheme each affirmed side got a HARDCODED id ("affirmed:A" / "affirmed:B"), so a
// second affirm over a DISTINCT paragraph pair reused those exact two ids. Constraint ids
// key the defect layer's paragraph pairing, so the duplicated ids cross-linked unrelated
// affirmed acts — the P1/P2 contradiction and the P3/P4 contradiction would be pairable by
// id even though they share no paragraph. affirmedID now embeds each side's own paragraph
// hash, making every affirmed id unique. This test FAILS under the old hardcoded scheme:
// the uniqueness assertion (a) sees two "affirmed:A" and two "affirmed:B" ids.
func TestAffirmAccumulatedDistinctPairsHaveUniqueIDs(t *testing.T) {
	// Four DISTINCT paragraphs (distinct hashes). No solver needed: this guards the
	// id-construction + placement contract, which is pure.
	doc := dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		SourceFile:    "accumulated.md",
		Paragraphs: []dsl.Paragraph{
			{Hash: "para0001"}, {Hash: "para0002"}, {Hash: "para0003"}, {Hash: "para0004"},
		},
	}

	// First affirm: P1 obliges replicate vs P2 prohibits replicate (single-region).
	claim1 := ConflictClaim{
		Actor: "server",
		A:     ClaimSide{ParagraphHash: "para0001", Disposition: DispRequired, Action: "replicate the record"},
		B:     ClaimSide{ParagraphHash: "para0002", Disposition: DispForbidden, Action: "replicate the record"},
	}
	// Second affirm, accumulated onto the FIRST result over DISTINCT paragraphs: P3 obliges
	// remove vs P4 prohibits remove (legal hold).
	claim2 := ConflictClaim{
		Actor: "server",
		A:     ClaimSide{ParagraphHash: "para0003", Disposition: DispRequired, Action: "remove the record"},
		B:     ClaimSide{ParagraphHash: "para0004", Disposition: DispForbidden, Action: "remove the record"},
	}

	corrected := Affirm(Affirm(doc, claim1), claim2)

	// (a) Every constraint id across the whole document is UNIQUE. This is the assertion
	// that fails under the old "affirmed:A"/"affirmed:B" scheme (claim2 would reuse them).
	seen := map[string]string{} // id -> paragraph hash it was first seen on
	for _, p := range corrected.Paragraphs {
		for _, c := range p.Constraints {
			if prev, dup := seen[c.ID]; dup {
				t.Errorf("duplicate constraint id %q (on paragraphs %q and %q) — affirmed ids must be globally unique so the defect layer cannot cross-pair unrelated affirms", c.ID, prev, p.Hash)
			}
			seen[c.ID] = p.Hash
		}
	}

	// (b) Each affirmed constraint landed on its CORRECT paragraph with the right action —
	// no cross-contamination between the two accumulated pairs. byHash[hash] = actions.
	byHash := map[string][]string{}
	for _, p := range corrected.Paragraphs {
		for _, c := range p.Constraints {
			byHash[p.Hash] = append(byHash[p.Hash], c.Action)
		}
	}
	wantAction := map[string]string{
		"para0001": "replicate the record",
		"para0002": "replicate the record",
		"para0003": "remove the record",
		"para0004": "remove the record",
	}
	for hash, want := range wantAction {
		got := byHash[hash]
		if len(got) != 1 {
			t.Errorf("paragraph %q must carry exactly its one affirmed constraint, got %d: %v", hash, len(got), got)
			continue
		}
		if got[0] != want {
			t.Errorf("paragraph %q carries the wrong affirmed action: got %q, want %q (cross-contamination)", hash, got[0], want)
		}
	}
}

// TestAffirmSelfPairLandsBothConstraints is defense-in-depth:
// even when both sides cite the SAME paragraph (a self-pair the wire path
// rejects, but the function must not silently drop), Affirm lands BOTH constraints, so
// the intra-paragraph contradiction materializes rather than vanishing to a last-key-wins
// map literal.
func TestAffirmSelfPairLandsBothConstraints(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available")
	}
	doc := dsl.Document{SchemaVersion: dsl.SchemaVersion, Paragraphs: []dsl.Paragraph{{Hash: "p0"}}}
	claim := ConflictClaim{
		Actor: "server",
		A:     ClaimSide{ParagraphHash: "p0", Disposition: DispRequired, Action: "send a response"},
		B:     ClaimSide{ParagraphHash: "p0", Disposition: DispForbidden, Action: "send a response"},
	}
	corrected := Affirm(doc, claim)
	if n := len(corrected.Paragraphs[0].Constraints); n != 2 {
		t.Fatalf("self-pair must land BOTH constraints, got %d", n)
	}
	if got := detectDoc(t, corrected); len(got) != 1 {
		t.Fatalf("the intra-paragraph contradiction must materialize, got %d defects", len(got))
	}
}

// TestAffirmUnconstrainedAddsNoContradiction locks the fail-closed path: affirming a
// question whose side is "unconstrained" (empty kind) adds an inert constraint and
// cannot manufacture a contradiction.
func TestAffirmUnconstrainedAddsNoContradiction(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available")
	}
	// Empty paragraphs so ONLY the affirmed constraints exist: A is unconstrained (adds
	// nothing), B is forbidden. With no obligation to oppose B's prohibition, there is no
	// contradiction — isolating that the unconstrained side contributed nothing. (Had A
	// been DispRequired, A+B would collide — the contrast that makes this meaningful.)
	doc := dsl.Document{SchemaVersion: dsl.SchemaVersion, Paragraphs: []dsl.Paragraph{
		{Hash: "p0"}, {Hash: "p1"},
	}}
	q := ConflictQuestion{
		Actor: "server",
		A:     ClaimSide{ParagraphHash: "p0", Disposition: "unconstrained", Action: "send a response"},
		B:     ClaimSide{ParagraphHash: "p1", Disposition: DispForbidden, Action: "send a response"},
	}
	if got := detectDoc(t, Affirm(doc, q.Claim())); len(got) != 0 {
		t.Fatalf("an unconstrained side must not manufacture a contradiction, got %d: %+v", len(got), got)
	}
}

// TestAffirmDedupsCanonicalSurfaceVariant locks the canonical dedup shared by every
// Affirm caller (the action_identity confirm, the wire affirm move, and the gauntlet):
// a grounded side whose action is the CANONICAL form of an act the paragraph already
// expresses on the surface ("revoke token" vs the author's "revoke the token") must NOT
// be added as a duplicate. hasEquivalentConstraint compares under dsl.CanonicalizeActor
// / CanonicalizeAction — the same folds the lowering keys acts by — so Affirm grounds
// only the sides the doc actually lacks. Before the canonical compare this re-added the
// already-present obligation, doubling the materialized contradiction.
func TestAffirmDedupsCanonicalSurfaceVariant(t *testing.T) {
	doc := dsl.Document{SchemaVersion: dsl.SchemaVersion, Paragraphs: []dsl.Paragraph{
		{Hash: "p0", Constraints: []dsl.Constraint{
			obligation("p0:0", "revoke the token", cond("session", "ended"))}},
		{Hash: "p1"},
	}}
	// Side A grounds the SAME act under the canonical surface ("revoke token"); side B is
	// a genuinely new prohibition on the empty p1.
	q := ConflictQuestion{
		Actor: "server",
		A:     ClaimSide{ParagraphHash: "p0", Disposition: DispRequired, Action: "revoke token", When: cond("session", "ended")},
		B:     ClaimSide{ParagraphHash: "p1", Disposition: DispForbidden, Action: "revoke token", When: cond("refresh", "pending")},
	}
	for _, p := range Affirm(doc, q.Claim()).Paragraphs {
		switch p.Hash {
		case "p0":
			if len(p.Constraints) != 1 {
				t.Errorf("p0 must keep exactly its one original constraint (the canonical-variant grounded side dedups), got %d: %+v", len(p.Constraints), p.Constraints)
			}
		case "p1":
			if len(p.Constraints) != 1 {
				t.Errorf("p1 must gain the one genuinely-new affirmed prohibition, got %d", len(p.Constraints))
			}
		}
	}
}
