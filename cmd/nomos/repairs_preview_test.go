package main

import (
	"encoding/json"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/repair"
)

// repairs_preview_test.go covers the two session-exposure seams the change adds:
//   1. mapCheckOptions accepts the {"action_identity": true} option (the shared
//      allowlist now threads opts.ActionIdentity across every transport).
//   2. newRepairEntry attaches a populated Preview (before/after) to a verified
//      repair, so the menu the /repairs + `repair` + triage surfaces emit carries
//      the source-edit preview.

// TestMapCheckOptionsAcceptsActionIdentity: {"action_identity": true} is on the
// allowlist (no unknown-key error) and sets opts.ActionIdentity.
func TestMapCheckOptionsAcceptsActionIdentity(t *testing.T) {
	raw := map[string]json.RawMessage{"action_identity": json.RawMessage(`true`)}

	opts, _, err := mapCheckOptions(raw, t.TempDir())
	if err != nil {
		t.Fatalf("action_identity must be an accepted option, got error: %v", err)
	}
	if !opts.ActionIdentity {
		t.Error("action_identity:true did not set opts.ActionIdentity")
	}
}

// TestMapCheckOptionsActionIdentityFalse: action_identity:false is accepted and
// leaves ActionIdentity off (the default), distinct from a rejected key.
func TestMapCheckOptionsActionIdentityFalse(t *testing.T) {
	raw := map[string]json.RawMessage{"action_identity": json.RawMessage(`false`)}

	opts, _, err := mapCheckOptions(raw, t.TempDir())
	if err != nil {
		t.Fatalf("action_identity:false must be accepted, got error: %v", err)
	}
	if opts.ActionIdentity {
		t.Error("action_identity:false set opts.ActionIdentity true")
	}
}

// TestMapCheckOptionsActionIdentityBadValue: a non-bool value for action_identity
// is rejected (the allowlist enforces the JSON type), distinguishing a wrong type
// from an unknown key.
func TestMapCheckOptionsActionIdentityBadValue(t *testing.T) {
	raw := map[string]json.RawMessage{"action_identity": json.RawMessage(`"yes"`)}

	if _, _, err := mapCheckOptions(raw, t.TempDir()); err == nil {
		t.Fatal("action_identity with a string value must return a type error")
	}
}

// TestMapCheckOptionsRejectsUnknownKey: a control — an unknown key IS rejected, so
// the action_identity acceptance above is meaningful (not "every key passes").
func TestMapCheckOptionsRejectsUnknownKey(t *testing.T) {
	raw := map[string]json.RawMessage{"no_such_option": json.RawMessage(`true`)}

	if _, _, err := mapCheckOptions(raw, t.TempDir()); err == nil {
		t.Fatal("an unknown option key must be rejected by the allowlist")
	}
}

// previewMenuDoc builds a one-paragraph document a verified Repair can preview
// against, mirroring the repair package's own preview fixtures.
func previewMenuDoc() dsl.Document {
	return dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		SourceFile:    "menu.md",
		Paragraphs: []dsl.Paragraph{{
			Hash:      "h0",
			StartLine: 1,
			EndLine:   1,
			Text:      "On timeout the gateway shall block the client.",
			Constraints: []dsl.Constraint{{
				ID: "c0", Kind: dsl.KindProhibition, Actor: "the gateway", Action: "block the client",
			}},
		}},
	}
}

// TestNewRepairEntryCarriesPopulatedPreview: newRepairEntry (the single mapping
// point every menu surface shares) attaches a Preview whose single change carries
// the verbatim Before and a non-empty After — so the wire menu exposes the
// source-edit preview, not just the structural Repair fields.
func TestNewRepairEntryCarriesPopulatedPreview(t *testing.T) {
	doc := previewMenuDoc()
	r := repair.Repair{
		Kind:               repair.KindWeakenModal,
		TargetConstraintID: "c0",
		ParagraphHash:      "h0",
		StartLine:          1,
		EndLine:            1,
		Description:        "weaken the prohibition",
		Verified:           true,
	}

	entry := newRepairEntry(r, doc)

	if entry.Preview == nil {
		t.Fatal("repairEntry.Preview is nil — the menu must carry the change preview")
	}
	if len(entry.Preview.Changes) != 1 {
		t.Fatalf("preview must carry exactly one change, got %d", len(entry.Preview.Changes))
	}
	ch := entry.Preview.Changes[0]
	if ch.ChangeKind != "replace" {
		t.Errorf("weaken_modal preview change_kind = %q, want %q", ch.ChangeKind, "replace")
	}
	if ch.Before != doc.Paragraphs[0].Text {
		t.Errorf("preview Before = %q, want the verbatim paragraph text %q", ch.Before, doc.Paragraphs[0].Text)
	}
	if ch.After == "" {
		t.Error("weaken_modal preview After is empty — want a populated surface edit / Pretty render")
	}
}

// TestNewRepairEntryRetractPreviewIsDelete: a retract repair's preview is a delete
// with an empty After and the verbatim Before, confirming the menu mapping passes
// PreviewChange's per-kind result through unchanged.
func TestNewRepairEntryRetractPreviewIsDelete(t *testing.T) {
	doc := previewMenuDoc()
	r := repair.Repair{
		Kind:               repair.KindRetract,
		TargetConstraintID: "c0",
		ParagraphHash:      "h0",
		StartLine:          1,
		EndLine:            1,
		Verified:           true,
	}

	entry := newRepairEntry(r, doc)

	if entry.Preview == nil || len(entry.Preview.Changes) != 1 {
		t.Fatalf("retract entry must carry exactly one preview change, got %+v", entry.Preview)
	}
	ch := entry.Preview.Changes[0]
	if ch.ChangeKind != "delete" {
		t.Errorf("retract preview change_kind = %q, want %q", ch.ChangeKind, "delete")
	}
	if ch.After != "" {
		t.Errorf("retract preview After = %q, want empty", ch.After)
	}
	if ch.Before != doc.Paragraphs[0].Text {
		t.Errorf("retract preview Before = %q, want verbatim %q", ch.Before, doc.Paragraphs[0].Text)
	}
}
