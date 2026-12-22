package check

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/parse"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// collisionClient is a deterministic stub lift.Client that reproduces the BYOM
// constraint-id label collision: it lifts the FIRST paragraph to an obligation
// and the SECOND to a prohibition on the SAME actor+action, and stamps BOTH
// constraints with the SAME agent-supplied id "c0" and NO guards. This is the
// exact shape of the live repro:
// "MUST log" / "MUST NOT log", same actor+action, ids c0/c0.
//
// Before the fix, both constraints lower to the single z3 :named label C_c0, z3
// silently drops one assertion, and the genuine obligation/prohibition
// contradiction collapses to a single satisfiable act → the document certifies
// CLEAN (the cardinal-sin false green). After reKeyConstraintIDs re-keys both to
// engine-controlled <paragraph-hash>:0 labels, the two assertions survive and the
// contradiction is detected.
type collisionClient struct{}

func (collisionClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	// First paragraph (StartLine 1) is the obligation; any later paragraph is the
	// prohibition. Both share actor+action and the colliding id "c0".
	kind := dsl.KindObligation
	if chunk.StartLine > 1 {
		kind = dsl.KindProhibition
	}
	p := dsl.Paragraph{
		Hash:       chunk.Hash,
		SourceFile: chunk.SourceFile,
		StartLine:  chunk.StartLine,
		EndLine:    chunk.EndLine,
		Text:       chunk.Text,
		Constraints: []dsl.Constraint{
			{ID: "c0", Kind: kind, Actor: "system", Action: "log_event"},
		},
	}
	bs, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return string(bs), nil
}

// collisionContent is two paragraphs: an unconditional obligation to log and an
// unconditional prohibition on the same act. The collisionClient lifts them to a
// genuine act ∧ ¬act contradiction.
const collisionContent = "The system shall log the event.\n\nThe system shall not log the event.\n"

// findContradictions returns only the contradiction-kind defects, so the
// assertion is unaffected by any incidental gap/advisory defects.
func findContradictions(defects []defect.Defect) []defect.Defect {
	out := make([]defect.Defect, 0, len(defects))
	for _, d := range defects {
		if d.Kind == defect.KindContradiction {
			out = append(out, d)
		}
	}
	return out
}

// TestCheckColocatedDuplicateIDStillContradicts is THE headline regression: two
// paragraphs whose lifts both carry the colliding agent id "c0", obligation vs
// prohibition on the same actor+action, no guards → exactly ONE contradiction.
// It FAILS pre-fix (the c0/c0 collision drops one assertion → defects:[], the
// false green) and PASSES post-fix (reKeyConstraintIDs namespaces by paragraph).
// Gated on a live solver: without z3 there is no unsat core to classify.
func TestCheckColocatedDuplicateIDStillContradicts(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; contradiction detection requires the solver")
	}
	res, err := Check(context.Background(), "spec.md", []byte(collisionContent), Options{
		SampleCount: 1,
		NoCache:     true,
	}, collisionClient{}, io.Discard)
	if err != nil {
		t.Fatalf("Check returned error: %v", err)
	}
	if len(res.Document.Paragraphs) != 2 {
		t.Fatalf("expected 2 lifted paragraphs, got %d", len(res.Document.Paragraphs))
	}

	contras := findContradictions(res.Defects)
	if len(contras) != 1 {
		t.Fatalf("expected exactly 1 contradiction from the c0/c0 collision (the false green is dead); got %d: %+v", len(contras), res.Defects)
	}

	// Round-trip: the detected contradiction must cite BOTH source paragraphs and
	// resolve to the engine-stamped <hash>:0 ids — proving the label→constraint map
	// still resolves after the re-key.
	c := contras[0]
	if len(c.ParagraphHashes) != 2 {
		t.Errorf("contradiction must cite both source paragraphs; got hashes=%v", c.ParagraphHashes)
	}
	h0, h1 := res.Document.Paragraphs[0].Hash, res.Document.Paragraphs[1].Hash
	if !containsAll(c.ParagraphHashes, h0, h1) {
		t.Errorf("contradiction hashes %v must contain both paragraph hashes %q and %q", c.ParagraphHashes, h0, h1)
	}
	// Engine-stamped ids are <hash>:<index>; the agent id "c0" must NOT survive.
	for _, id := range c.ConstraintIDs {
		if id == "c0" {
			t.Errorf("constraint id %q is the discarded agent id; ids must be engine-stamped <hash>:<index>", id)
		}
		if !strings.Contains(id, ":") {
			t.Errorf("constraint id %q is not in the engine <hash>:<index> scheme", id)
		}
	}
	if !containsAll(c.ConstraintIDs, h0+":0", h1+":0") {
		t.Errorf("constraint ids %v must be the engine-stamped %q and %q", c.ConstraintIDs, h0+":0", h1+":0")
	}
}

// TestCheckColocatedDuplicateIDStillContradictsOnResample locks the resample
// detect-closure re-key path: the SAME
// c0/c0 contradiction must still be caught when ResampleRounds>0, where variants
// are rebuilt from the raw samplesByHash (carrying the lifter's un-stamped ids)
// rather than from the already-re-keyed doc.Paragraphs. Gated on a live solver.
func TestCheckColocatedDuplicateIDStillContradictsOnResample(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; contradiction detection requires the solver")
	}
	res, err := Check(context.Background(), "spec.md", []byte(collisionContent), Options{
		SampleCount:    1,
		ResampleRounds: 2,
		NoCache:        true,
	}, collisionClient{}, io.Discard)
	if err != nil {
		t.Fatalf("Check returned error: %v", err)
	}
	contras := findContradictions(res.Defects)
	if len(contras) != 1 {
		t.Fatalf("expected exactly 1 contradiction under --resample (the collision must not be reintroduced in variant assembly); got %d: %+v", len(contras), res.Defects)
	}
}

// TestReKeyConstraintIDsStampsHashIndex is the focused unit test for the helper:
// it stamps <paragraph-hash>:<within-paragraph-index>, is idempotent, produces
// distinct labels within a paragraph and across paragraphs, and ignores the
// agent-supplied id entirely.
func TestReKeyConstraintIDsStampsHashIndex(t *testing.T) {
	paras := []dsl.Paragraph{
		{Hash: "aaaa", Constraints: []dsl.Constraint{
			{ID: "c0", Kind: dsl.KindObligation, Actor: "a", Action: "x"},
			{ID: "c0", Kind: dsl.KindProhibition, Actor: "a", Action: "y"}, // dup agent id in one para
		}},
		{Hash: "bbbb", Constraints: []dsl.Constraint{
			{ID: "c0", Kind: dsl.KindObligation, Actor: "b", Action: "z"}, // same agent id as para 0
		}},
	}

	reKeyConstraintIDs(paras)

	// Exact stamp scheme: <hash>:<within-paragraph-index>.
	want := map[[2]int]string{
		{0, 0}: "aaaa:0",
		{0, 1}: "aaaa:1",
		{1, 0}: "bbbb:0",
	}
	got := map[[2]int]string{
		{0, 0}: paras[0].Constraints[0].ID,
		{0, 1}: paras[0].Constraints[1].ID,
		{1, 0}: paras[1].Constraints[0].ID,
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("constraint[%d][%d].ID = %q, want %q", k[0], k[1], got[k], w)
		}
	}

	// Distinct within a paragraph.
	if paras[0].Constraints[0].ID == paras[0].Constraints[1].ID {
		t.Errorf("two constraints in the same paragraph must get distinct labels; both = %q", paras[0].Constraints[0].ID)
	}
	// Distinct across paragraphs even though the agent ids collided.
	if paras[0].Constraints[0].ID == paras[1].Constraints[0].ID {
		t.Errorf("same agent id in different paragraphs must get distinct labels; both = %q", paras[0].Constraints[0].ID)
	}

	// Idempotent: re-applying yields the same labels.
	before := []string{paras[0].Constraints[0].ID, paras[0].Constraints[1].ID, paras[1].Constraints[0].ID}
	reKeyConstraintIDs(paras)
	after := []string{paras[0].Constraints[0].ID, paras[0].Constraints[1].ID, paras[1].Constraints[0].ID}
	for i := range before {
		if before[i] != after[i] {
			t.Errorf("re-key is not idempotent at %d: %q -> %q", i, before[i], after[i])
		}
	}
}

// TestReKeyConstraintIDsIgnoresAgentID proves the agent id is DISCARDED, not
// incorporated: two paragraphs with wildly different agent id schemes (a bare id,
// an id containing the internal separator) both end at the SAME engine label for
// the same (hash, index), so no agent id string can influence the label.
func TestReKeyConstraintIDsIgnoresAgentID(t *testing.T) {
	withWeirdIDs := []dsl.Paragraph{
		{Hash: "ffff", Constraints: []dsl.Constraint{{ID: "x:y|z", Kind: dsl.KindObligation}}},
	}
	withBareID := []dsl.Paragraph{
		{Hash: "ffff", Constraints: []dsl.Constraint{{ID: "c0", Kind: dsl.KindObligation}}},
	}
	reKeyConstraintIDs(withWeirdIDs)
	reKeyConstraintIDs(withBareID)
	if withWeirdIDs[0].Constraints[0].ID != withBareID[0].Constraints[0].ID {
		t.Errorf("the engine label must be independent of the agent id: %q vs %q",
			withWeirdIDs[0].Constraints[0].ID, withBareID[0].Constraints[0].ID)
	}
	if withWeirdIDs[0].Constraints[0].ID != "ffff:0" {
		t.Errorf("engine label = %q, want %q", withWeirdIDs[0].Constraints[0].ID, "ffff:0")
	}
}

// TestReKeyThenLowerProducesTwoDistinctNamedLabels is the lower-level round-trip
// guard: two constraints in DIFFERENT paragraphs that
// both carry the agent id "c0" must, after reKeyConstraintIDs, lower to TWO
// DISTINCT z3 :named assertions (not one) and populate ConstraintByName with two
// entries — i.e. z3 can no longer silently drop one under a shared label.
func TestReKeyThenLowerProducesTwoDistinctNamedLabels(t *testing.T) {
	paras := []dsl.Paragraph{
		{Hash: "aaaa", Constraints: []dsl.Constraint{{ID: "c0", Kind: dsl.KindObligation, Actor: "s", Action: "log_event"}}},
		{Hash: "bbbb", Constraints: []dsl.Constraint{{ID: "c0", Kind: dsl.KindProhibition, Actor: "s", Action: "log_event"}}},
	}

	// Pre-key: both agent ids are "c0" → a single shared label, one map entry.
	preKey := lower.Lower(paras)
	if strings.Count(preKey.Source, ":named C_c0") != 1 {
		// Sanity-check the bug shape only when present; this documents WHY the
		// re-key matters. (Some lower versions sanitize differently; if the
		// shared-label assumption ever changes this guard surfaces it.)
		t.Logf("pre-key shared-label count for C_c0 = %d (expected the collision shape: 1)",
			strings.Count(preKey.Source, ":named C_c0"))
	}

	// Post-key: distinct labels, two map entries.
	reKeyConstraintIDs(paras)
	script := lower.Lower(paras)
	if got := len(script.ConstraintByName); got != 2 {
		t.Fatalf("after re-key, ConstraintByName must have 2 entries (no collision); got %d: %v", got, namesOf(script.ConstraintByName))
	}
	if !strings.Contains(script.Source, "C_aaaa_0") {
		t.Errorf("missing distinct label C_aaaa_0 in:\n%s", script.Source)
	}
	if !strings.Contains(script.Source, "C_bbbb_0") {
		t.Errorf("missing distinct label C_bbbb_0 in:\n%s", script.Source)
	}
	// The colliding shared label must be GONE.
	if strings.Contains(script.Source, ":named C_c0") {
		t.Errorf("the colliding C_c0 label must not survive the re-key:\n%s", script.Source)
	}
}

// containsAll reports whether haystack contains every needle.
func containsAll(haystack []string, needles ...string) bool {
	set := make(map[string]bool, len(haystack))
	for _, h := range haystack {
		set[h] = true
	}
	for _, n := range needles {
		if !set[n] {
			return false
		}
	}
	return true
}

// namesOf returns the keys of a ConstraintByName map for diagnostic output.
func namesOf(m map[string]dsl.Constraint) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
