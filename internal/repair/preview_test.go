package repair

import (
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// preview_test.go proves repair.PreviewChange: the harness-agnostic SURFACE
// preview of each structural repair (retract / weaken_modal / scope_antecedent).
// PreviewChange is a pure, deterministic, non-mutating derivation, so these tests
// need no solver — they construct a Repair + a one-paragraph dsl.Document directly
// and assert the Before/After/ChangeKind/AfterRendered fields.
//
// The load-bearing case is TestPreviewScopeAntecedentDirection: it guards against
// an inverted-direction bug where the "unless C" surface clause disagreed with the
// applied When = ¬C. That test pins the two in lockstep so the inversion can never
// return.

// previewDoc builds a one-paragraph document whose single constraint c carries the
// given verbatim paragraph text. The constraint id "c0" / paragraph hash "h0" are
// what the Repair targets.
func previewDoc(text string, c dsl.Constraint) dsl.Document {
	c.ID = "c0"
	return dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		SourceFile:    "preview.md",
		Paragraphs: []dsl.Paragraph{{
			Hash:        "h0",
			StartLine:   1,
			EndLine:     1,
			Text:        text,
			Constraints: []dsl.Constraint{c},
		}},
	}
}

// previewRepair builds a Repair of the given kind targeting c0/h0 in previewDoc.
func previewRepair(kind Kind) Repair {
	return Repair{Kind: kind, TargetConstraintID: "c0", ParagraphHash: "h0", StartLine: 1, EndLine: 1, Verified: true}
}

// 1. RETRACT → ChangeKind "delete", After "", Before == verbatim Paragraph.Text.
func TestPreviewRetractDeletesVerbatim(t *testing.T) {
	text := "The gateway shall block the client."
	doc := previewDoc(text, dsl.Constraint{Kind: dsl.KindObligation, Actor: "the gateway", Action: "block the client"})

	ch := PreviewChange(previewRepair(KindRetract), doc)

	if ch.ChangeKind != "delete" {
		t.Errorf("retract ChangeKind = %q, want %q", ch.ChangeKind, "delete")
	}
	if ch.After != "" {
		t.Errorf("retract After = %q, want empty (the line is removed)", ch.After)
	}
	if ch.Before != text {
		t.Errorf("retract Before = %q, want the verbatim paragraph text %q", ch.Before, text)
	}
}

// 2. WEAKEN_MODAL on a PROHIBITION: "...shall not block the client." → "replace"
// with After a SURFACE edit ("may block the client"), AfterRendered false, Before
// verbatim.
func TestPreviewWeakenModalProhibitionSurfaceEdit(t *testing.T) {
	text := "Under normal operation the gateway shall not block the client."
	doc := previewDoc(text, dsl.Constraint{Kind: dsl.KindProhibition, Actor: "the gateway", Action: "block the client"})

	ch := PreviewChange(previewRepair(KindWeakenModal), doc)

	if ch.ChangeKind != "replace" {
		t.Errorf("weaken_modal ChangeKind = %q, want %q", ch.ChangeKind, "replace")
	}
	if ch.AfterRendered {
		t.Errorf("a clean surface edit must NOT be flagged AfterRendered; got true with After=%q", ch.After)
	}
	if !strings.Contains(ch.After, "may block the client") {
		t.Errorf("weaken_modal After = %q, want it to contain the surface weakening %q", ch.After, "may block the client")
	}
	if strings.Contains(strings.ToLower(ch.After), "shall not") {
		t.Errorf("weaken_modal After = %q still contains the prohibition modal", ch.After)
	}
	if ch.Before != text {
		t.Errorf("weaken_modal Before = %q, want verbatim %q", ch.Before, text)
	}
}

// 3. WEAKEN_MODAL on an OBLIGATION: "...shall block..." → "may block".
func TestPreviewWeakenModalObligationSurfaceEdit(t *testing.T) {
	text := "On timeout the gateway shall block the client."
	doc := previewDoc(text, dsl.Constraint{Kind: dsl.KindObligation, Actor: "the gateway", Action: "block the client"})

	ch := PreviewChange(previewRepair(KindWeakenModal), doc)

	if ch.AfterRendered {
		t.Errorf("a clean obligation surface edit must not be AfterRendered; After=%q", ch.After)
	}
	if !strings.Contains(ch.After, "may block") {
		t.Errorf("weaken_modal After = %q, want it to contain %q", ch.After, "may block")
	}
	// The bare obligation "shall" must be gone; "shall not" was never present.
	if strings.Contains(ch.After, "shall block") {
		t.Errorf("weaken_modal After = %q still contains the obligation modal %q", ch.After, "shall block")
	}
}

// 4. WEAKEN_MODAL GERUND GUARD: "...is forbidden from deleting the record." must
// NOT produce the ungrammatical "may deleting". The gerund guard refuses the
// surface edit and forces the Pretty FALLBACK: AfterRendered true, After is a
// dsl.Pretty render of the permission, and never contains "may deleting".
func TestPreviewWeakenModalGerundGuardForcesPrettyFallback(t *testing.T) {
	text := "The operator is forbidden from deleting the record."
	c := dsl.Constraint{Kind: dsl.KindProhibition, Actor: "the operator", Action: "delete the record"}
	doc := previewDoc(text, c)

	ch := PreviewChange(previewRepair(KindWeakenModal), doc)

	if strings.Contains(ch.After, "may deleting") {
		t.Fatalf("gerund guard FAILED: After produced the ungrammatical %q (After=%q)", "may deleting", ch.After)
	}
	if !ch.AfterRendered {
		t.Errorf("the gerund guard must force the Pretty fallback (AfterRendered=true); After=%q", ch.After)
	}
	// After must be the Pretty render of the constraint weakened to a permission.
	want := dsl.Pretty(dsl.Constraint{ID: "c0", Kind: dsl.KindPermission, Actor: "the operator", Action: "delete the record"})
	if ch.After != want {
		t.Errorf("gerund-guard fallback After = %q, want the Pretty permission render %q", ch.After, want)
	}
}

// 5. WEAKEN_MODAL with NO recognized modal phrase in the prose → AfterRendered
// true (Pretty fallback) and After non-empty.
func TestPreviewWeakenModalNoModalForcesPrettyFallback(t *testing.T) {
	// No "shall"/"must"/"forbidden"/… phrase appears, so surfaceWeaken returns
	// ok==false and the Pretty fallback fires.
	text := "The gateway blocks the client whenever it is overloaded."
	c := dsl.Constraint{Kind: dsl.KindObligation, Actor: "the gateway", Action: "block the client"}
	doc := previewDoc(text, c)

	ch := PreviewChange(previewRepair(KindWeakenModal), doc)

	if !ch.AfterRendered {
		t.Errorf("no recognized modal must force the Pretty fallback (AfterRendered=true); After=%q", ch.After)
	}
	if ch.After == "" {
		t.Error("Pretty fallback After must be non-empty")
	}
	want := dsl.Pretty(dsl.Constraint{ID: "c0", Kind: dsl.KindPermission, Actor: "the gateway", Action: "block the client"})
	if ch.After != want {
		t.Errorf("no-modal fallback After = %q, want the Pretty permission render %q", ch.After, want)
	}
}

// 6. SCOPE_ANTECEDENT DIRECTION — the regression test for the inverted-direction
// bug.
//
// scope_antecedent sets When = ¬C on the unconditional side, so ScopedWhen IS ¬C.
// With C = (legal_hold == true), ¬C = (legal_hold != true). The applied semantics
// are "the rule fires when legal_hold != true". The surface preview renders the
// POSITIVE C after "unless": "… unless legal hold is true" — and "X unless C"
// reads as "X holds when ¬C", i.e. when legal_hold != true. The two MUST agree.
//
// This test asserts BOTH:
//   - the surface After reads "… unless legal hold is true." (the positive C), and
//   - the Pretty render of the constraint with When = ScopedWhen (¬C) describes the
//     SAME firing condition (legal_hold != true),
//
// so the surface "unless C" and the structural "when ¬C" agree in direction. An
// inverted preview (rendering ¬C after "unless", i.e. "unless legal hold is not
// true") would read as "fires when legal_hold == true" and disagree — this test
// fails loudly if that inversion ever returns.
func TestPreviewScopeAntecedentDirection(t *testing.T) {
	text := "The operator shall purge the record."
	c := dsl.Constraint{Kind: dsl.KindObligation, Actor: "the operator", Action: "purge the record"}
	doc := previewDoc(text, c)

	// ScopedWhen is ¬C, where C = legal_hold == true. So ScopedWhen = legal_hold != true.
	scopedWhen := &dsl.Condition{Variable: "legal_hold", Op: dsl.OpNe, Value: "true"}
	r := previewRepair(KindScopeAntecedent)
	r.ScopedWhen = scopedWhen

	ch := PreviewChange(r, doc)

	if ch.ChangeKind != "replace" {
		t.Errorf("scope_antecedent ChangeKind = %q, want %q", ch.ChangeKind, "replace")
	}
	// The surface After must render the POSITIVE C ("legal hold is true") after
	// "unless" — NOT the negated ¬C ("legal hold is not true").
	const wantClause = "unless legal hold is true"
	if !strings.Contains(ch.After, wantClause) {
		t.Errorf("scope After = %q, want it to contain %q (the positive C after \"unless\")", ch.After, wantClause)
	}
	if strings.Contains(ch.After, "unless legal hold is not true") {
		t.Fatalf("DIRECTION INVERTED: scope After = %q renders ¬C after \"unless\" — it reads as \"fires when C\", the opposite of the applied semantics", ch.After)
	}
	// The applied semantics: render the constraint with When = ScopedWhen (¬C) and
	// confirm Pretty describes the rule firing when legal_hold != true. The surface
	// "unless legal hold is true" (fires when ¬C) and this Pretty (When=¬C) must
	// agree in direction.
	applied := c
	applied.ID = "c0"
	when := *scopedWhen
	applied.When = &when
	prettyApplied := dsl.Pretty(applied)
	if !strings.Contains(prettyApplied, "legal_hold != true") {
		t.Fatalf("applied Pretty = %q, want it to describe firing when legal_hold != true (When=¬C)", prettyApplied)
	}
	// Both descriptions agree on the firing condition ¬C (legal_hold != true): the
	// surface via "unless <positive C>", the structural via "When <¬C>". If the
	// preview had rendered ¬C after "unless", it would describe firing when C
	// (legal_hold == true) and CONTRADICT the applied When = ¬C above.
}

// TestPreviewScopeAntecedentDirectionOpEq: the mirror orientation. C = (mode != safe)
// so ¬C = (mode == safe); the surface must read "unless mode is not safe" (positive
// C with OpNe → "is not"), agreeing with applied When = (mode == safe).
func TestPreviewScopeAntecedentDirectionOpEq(t *testing.T) {
	text := "The system shall reject the upload."
	c := dsl.Constraint{Kind: dsl.KindObligation, Actor: "the system", Action: "reject the upload"}
	doc := previewDoc(text, c)

	// C = mode != safe; ScopedWhen = ¬C = mode == safe.
	scopedWhen := &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "safe"}
	r := previewRepair(KindScopeAntecedent)
	r.ScopedWhen = scopedWhen

	ch := PreviewChange(r, doc)

	// Positive C = mode != safe → "mode is not safe".
	const wantClause = "unless mode is not safe"
	if !strings.Contains(ch.After, wantClause) {
		t.Errorf("scope After = %q, want it to contain %q (positive C for ScopedWhen mode==safe)", ch.After, wantClause)
	}
	// Applied When = ScopedWhen (mode == safe).
	applied := c
	applied.ID = "c0"
	when := *scopedWhen
	applied.When = &when
	if pretty := dsl.Pretty(applied); !strings.Contains(pretty, "mode == safe") {
		t.Fatalf("applied Pretty = %q, want When=¬C (mode == safe)", pretty)
	}
}

// 7. Determinism: the SAME input yields the SAME Change every time (PreviewChange
// is pure and deterministic).
func TestPreviewChangeDeterministic(t *testing.T) {
	text := "On timeout the gateway shall block the client."
	doc := previewDoc(text, dsl.Constraint{Kind: dsl.KindProhibition, Actor: "the gateway", Action: "block the client"})
	r := previewRepair(KindWeakenModal)

	first := PreviewChange(r, doc)
	for i := 0; i < 5; i++ {
		got := PreviewChange(r, doc)
		if got != first {
			t.Fatalf("PreviewChange is non-deterministic: run %d = %+v, first = %+v", i, got, first)
		}
	}
}

// TestPreviewChangeDoesNotMutateDoc: PreviewChange must NEVER mutate doc — the
// Pretty-fallback paths deep-copy the target constraint before changing its
// Kind/When. After a weaken_modal preview (gerund-guard fallback path), the
// document's stored constraint Kind is unchanged.
func TestPreviewChangeDoesNotMutateDoc(t *testing.T) {
	text := "The operator is forbidden from deleting the record."
	c := dsl.Constraint{Kind: dsl.KindProhibition, Actor: "the operator", Action: "delete the record"}
	doc := previewDoc(text, c)

	_ = PreviewChange(previewRepair(KindWeakenModal), doc) // forces the Pretty fallback

	if got := doc.Paragraphs[0].Constraints[0].Kind; got != dsl.KindProhibition {
		t.Errorf("PreviewChange MUTATED doc: stored constraint Kind = %q, want %q", got, dsl.KindProhibition)
	}
	if got := doc.Paragraphs[0].Constraints[0].When; got != nil {
		t.Errorf("PreviewChange MUTATED doc: stored constraint When = %+v, want nil", got)
	}
}

// TestPreviewUnresolvedTargetYieldsZeroChange: a Repair whose ParagraphHash does
// not resolve in doc yields a zero-ish Change (it should always resolve when r
// came from Enumerate, but the contract is a graceful zero, not a panic).
func TestPreviewUnresolvedTargetYieldsZeroChange(t *testing.T) {
	doc := previewDoc("The gateway shall block the client.",
		dsl.Constraint{Kind: dsl.KindObligation, Actor: "the gateway", Action: "block the client"})
	r := Repair{Kind: KindRetract, TargetConstraintID: "nope", ParagraphHash: "missing"}

	ch := PreviewChange(r, doc)

	if (ch != Change{}) {
		t.Errorf("unresolved target should yield a zero Change, got %+v", ch)
	}
}
