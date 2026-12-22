package main

import (
	"context"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// apply_affirm_test.go proves the over-the-wire gauntlet affirm move's no-laundering gate:
// the server RE-PROVES the affirmed claim and requires its paragraphs to exist before
// writing the grounded constraints. A claim z3 cannot prove, or against a non-existent
// paragraph, or a missing payload, is a client error — never a silent edit.

func falseGreenDoc() dsl.Document {
	return dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		Paragraphs: []dsl.Paragraph{
			{Hash: "p0", Constraints: []dsl.Constraint{{
				ID: "p0:0", Kind: dsl.KindObligation, Actor: "server", Action: "discard Information-request",
				When: &dsl.Condition{Variable: "destination_address_type", Op: dsl.OpEq, Value: "unicast"}}}},
			{Hash: "p1", Constraints: []dsl.Constraint{{
				ID: "p1:0", Kind: dsl.KindPermission, Actor: "server", Action: "accept Information-request via unicast",
				When: &dsl.Condition{Variable: "server_unicast_configured", Op: dsl.OpEq, Value: "true"}}}},
		},
	}
}

// provableAffirm is the genuine MANDATORY-collision affirm: BOTH sides required
// over ANTONYM acts — obligation(discard) vs obligation(accept) (discard ≡
// ¬accept → D ∧ ¬D). Post the permission-collision reversal the confirmed
// conflicting side must be REQUIRED, not permitted — a permission(accept) is
// never *violated* by the discard mandate, so a permitted side would no longer
// prove.
func provableAffirm() *affirmPayload {
	return &affirmPayload{
		Actor: "server",
		A:     affirmSide{ParagraphHash: "p0", Disposition: "required", Action: "discard Information-request via unicast", ConditionVariable: "destination_address_type", ConditionValue: "unicast"},
		B:     affirmSide{ParagraphHash: "p1", Disposition: "required", Action: "accept Information-request via unicast", ConditionVariable: "server_unicast_configured", ConditionValue: "true"},
	}
}

func TestApplyAffirm(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available; applyAffirm re-proves with the solver")
	}
	ctx := context.Background()
	doc := falseGreenDoc()

	t.Run("provable_claim_materializes_the_contradiction", func(t *testing.T) {
		corrected, err := applyAffirm(ctx, doc, provableAffirm(), "")
		if err != nil {
			t.Fatalf("a provable affirm must succeed, got %v", err)
		}
		script := lower.Lower(corrected.Paragraphs)
		res, _ := solve.Check(ctx, script, solve.Options{})
		var contradictions int
		for _, d := range defect.Classify(corrected, res, script) {
			if d.Kind == defect.KindContradiction {
				contradictions++
			}
		}
		if contradictions != 1 {
			t.Fatalf("the affirmed claim must materialize 1 contradiction, got %d", contradictions)
		}
	})

	t.Run("non_provable_claim_is_rejected", func(t *testing.T) {
		// required vs permitted on the SAME act is consistent → ProveClash false → rejected.
		p := &affirmPayload{
			Actor: "server",
			A:     affirmSide{ParagraphHash: "p0", Disposition: "required", Action: "discard Information-request"},
			B:     affirmSide{ParagraphHash: "p1", Disposition: "permitted", Action: "discard Information-request"},
		}
		_, err := applyAffirm(ctx, doc, p, "")
		if _, ok := err.(*applyClientError); !ok {
			t.Fatalf("a non-provable claim must be a client error, got %v", err)
		}
	})

	t.Run("nonexistent_paragraph_is_rejected", func(t *testing.T) {
		p := provableAffirm()
		p.A.ParagraphHash = "nope"
		_, err := applyAffirm(ctx, doc, p, "")
		if _, ok := err.(*applyClientError); !ok {
			t.Fatalf("affirming against a non-existent paragraph must be a client error, got %v", err)
		}
	})

	t.Run("nil_payload_is_rejected", func(t *testing.T) {
		_, err := applyAffirm(ctx, doc, nil, "")
		if _, ok := err.(*applyClientError); !ok {
			t.Fatalf("a nil affirm payload must be a client error, got %v", err)
		}
	})

	t.Run("self_pair_is_rejected", func(t *testing.T) {
		// Both sides citing the SAME paragraph would prove (two synthetic paragraphs) yet
		// not materialize coherently in the one real paragraph — reject it at the gate.
		p := provableAffirm()
		p.B.ParagraphHash = p.A.ParagraphHash
		_, err := applyAffirm(ctx, doc, p, "")
		if _, ok := err.(*applyClientError); !ok {
			t.Fatalf("a self-pair affirm must be a client error, got %v", err)
		}
	})
}
