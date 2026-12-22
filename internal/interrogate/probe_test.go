package interrogate

import (
	"context"
	"errors"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/repair"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// stubInterrogator is a scripted Interrogator: CrossExamine returns a fixed Proposal
// (or error); Disposition returns whatever the paraphrase-reading map says for an
// action (defaulting to the proposed disposition so independence holds unless a test
// overrides it); Paraphrase echoes the prose with a marker.
type stubInterrogator struct {
	prop       Proposal
	examineErr error
	paraDisp   map[string]Disposition // action -> disposition seen on the paraphrase (overrides)
	dispErr    error
	paraErr    error
}

func (s stubInterrogator) CrossExamine(ctx context.Context, a, b string) (Proposal, error) {
	if s.examineErr != nil {
		return Proposal{}, s.examineErr
	}
	return s.prop, nil
}

func (s stubInterrogator) Disposition(ctx context.Context, prose, actor, action string, when *dsl.Condition) (Disposition, error) {
	if s.dispErr != nil {
		return "", s.dispErr
	}
	if d, ok := s.paraDisp[action]; ok {
		return d, nil
	}
	// Default: the paraphrase agrees with whichever proposal side names this action.
	if s.prop.A.Action == action {
		return s.prop.A.Disposition, nil
	}
	return s.prop.B.Disposition, nil
}

func (s stubInterrogator) Paraphrase(ctx context.Context, prose string) (string, error) {
	if s.paraErr != nil {
		return "", s.paraErr
	}
	return "(paraphrase) " + prose, nil
}

// dhcpv6Proposal is the genuine MANDATORY-collision shape: BOTH sides required
// over ANTONYM acts — obligation(discard) vs obligation(accept). discard ≡
// ¬accept, so requiring both forces D ∧ ¬D on the shared act, an unsat-core
// collision. Post the permission-collision reversal the B side must be REQUIRED,
// not permitted: a permission(accept) is never *violated* by the discard mandate
// (the holder declines to accept), so a permitted side would no longer prove.
// (obligation(discard) + prohibition(accept) would NOT clash either — both assert
// accept=false.)
func dhcpv6Proposal(conflict bool) Proposal {
	return Proposal{
		Conflict: conflict,
		Actor:    "server",
		A:        ProposalSide{Disposition: DispRequired, Action: "discard Information-request messages", When: cond("destination_address_type", "unicast")},
		B:        ProposalSide{Disposition: DispRequired, Action: "accept Information-request messages", When: cond("server_unicast_configured", "true")},
	}
}

func onePair() []Pair {
	return []Pair{{HashA: "p0", ProseA: "MUST discard ...", HashB: "p1", ProseB: "allowed only if ..."}}
}

func TestProbe(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available; Probe's proof step needs a live solver")
	}
	ctx := context.Background()

	t.Run("proven_and_independent_surfaces_one_question", func(t *testing.T) {
		qs, w := Probe(ctx, onePair(), stubInterrogator{prop: dhcpv6Proposal(true)}, "", 1, nil)
		if len(qs) != 1 {
			t.Fatalf("want 1 question, got %d", len(qs))
		}
		if w.PairsProbed != 1 || w.Flagged != 1 || w.PairsSkipped != 0 {
			t.Errorf("warrant = %+v, want probed=1 flagged=1 skipped=0", w)
		}
		if qs[0].DefectID == "" {
			t.Error("question must carry the proven defect identity")
		}
	})

	t.Run("proven_but_independence_fails_is_dropped", func(t *testing.T) {
		// The paraphrase re-read of side A flips its disposition → independence fails →
		// the (z3-proven) candidate is dropped (a precision filter, not a soundness one).
		stub := stubInterrogator{
			prop:     dhcpv6Proposal(true),
			paraDisp: map[string]Disposition{"discard Information-request messages": DispPermitted},
		}
		qs, w := Probe(ctx, onePair(), stub, "", 1, nil)
		if len(qs) != 0 {
			t.Fatalf("want 0 questions (independence failed), got %d", len(qs))
		}
		if w.PairsProbed != 1 || w.Flagged != 0 {
			t.Errorf("warrant = %+v, want probed=1 flagged=0", w)
		}
	})

	t.Run("proposed_but_not_provable_is_dropped", func(t *testing.T) {
		// A CONSISTENT shape (required vs permitted on the same act) the model wrongly
		// calls a conflict: z3 refuses → dropped before any paraphrase spend.
		prop := Proposal{
			Conflict: true, Actor: "server",
			A: ProposalSide{Disposition: DispRequired, Action: "send a response"},
			B: ProposalSide{Disposition: DispPermitted, Action: "send a response"},
		}
		qs, w := Probe(ctx, onePair(), stubInterrogator{prop: prop}, "", 1, nil)
		if len(qs) != 0 {
			t.Fatalf("want 0 questions (not provable), got %d", len(qs))
		}
		if w.PairsProbed != 1 || w.Flagged != 0 {
			t.Errorf("warrant = %+v, want probed=1 flagged=0", w)
		}
	})

	t.Run("no_conflict_proposed_counts_as_probed_clean", func(t *testing.T) {
		qs, w := Probe(ctx, onePair(), stubInterrogator{prop: dhcpv6Proposal(false)}, "", 1, nil)
		if len(qs) != 0 || w.Flagged != 0 {
			t.Errorf("want no questions, got %d (flagged=%d)", len(qs), w.Flagged)
		}
		if w.PairsProbed != 1 {
			t.Errorf("a no-conflict pair is still PROBED: want probed=1, got %d", w.PairsProbed)
		}
	})

	t.Run("examine_error_fails_closed_as_skipped", func(t *testing.T) {
		qs, w := Probe(ctx, onePair(), stubInterrogator{examineErr: errors.New("api down")}, "", 1, nil)
		if len(qs) != 0 {
			t.Fatalf("want 0 questions on error, got %d", len(qs))
		}
		// Fail-closed: a pair we could not examine is UNPROBED (skipped), never
		// counted as certified-clean.
		if w.PairsSkipped != 1 || w.PairsProbed != 0 {
			t.Errorf("warrant = %+v, want skipped=1 probed=0 (fail-closed)", w)
		}
	})

	t.Run("paraphrase_error_fails_closed_drops", func(t *testing.T) {
		qs, _ := Probe(ctx, onePair(), stubInterrogator{prop: dhcpv6Proposal(true), paraErr: errors.New("api down")}, "", 1, nil)
		if len(qs) != 0 {
			t.Fatalf("paraphrase error must fail closed (drop), got %d questions", len(qs))
		}
	})

	t.Run("dedup_suppresses_a_known_defect_identity", func(t *testing.T) {
		// The dhcpv6 proposal proves a defect over {p0,p1}. If another channel
		// already surfaced that identity, the gauntlet must NOT re-emit it — count it
		// in Deduped, not Flagged.
		id := repair.IdentityOf(defect.Defect{Kind: defect.KindContradiction, ParagraphHashes: []string{"p0", "p1"}})
		qs, w := Probe(ctx, onePair(), stubInterrogator{prop: dhcpv6Proposal(true)}, "", 1, map[string]bool{id: true})
		if len(qs) != 0 {
			t.Fatalf("a known (interpret-surfaced) defect must not be re-flagged, got %d", len(qs))
		}
		if w.Deduped != 1 || w.Flagged != 0 {
			t.Errorf("warrant = %+v, want deduped=1 flagged=0", w)
		}
	})
}
