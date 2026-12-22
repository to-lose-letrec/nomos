package interrogate

import (
	"context"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

func cond(v, val string) *dsl.Condition {
	return &dsl.Condition{Variable: v, Op: dsl.OpEq, Value: val}
}

// TestProveClash exercises the proof core: a model-proposed claim PROVES iff the
// production detector finds a real contradiction on a fully-decided solve. The
// soundness direction is the load-bearing half — a consistent / same-sense /
// unreachable / different-act claim must NEVER prove (z3 is the authority, the model's
// proposal is never trusted).
func TestProveClash(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available; ProveClash needs a live solver")
	}
	ctx := context.Background()

	cases := []struct {
		name       string
		claim      ConflictClaim
		wantProven bool
	}{
		{
			// The cleanest positive: obligation vs prohibition on the SAME act under a
			// jointly-reachable scenario (each side's single condition, ANDed by the
			// detector's joint reachability).
			name: "required_vs_forbidden_same_act",
			claim: ConflictClaim{
				Actor: "server",
				A:     ClaimSide{ParagraphHash: "pA", Disposition: DispRequired, Action: "send a response", When: cond("unrecognized", "true")},
				B:     ClaimSide{ParagraphHash: "pB", Disposition: DispForbidden, Action: "send a response", When: cond("want_reply", "false")},
			},
			wantProven: true,
		},
		{
			// The dhcpv6 shape, as a genuine MANDATORY collision: BOTH sides required
			// over ANTONYM acts — obligation(discard) vs obligation(accept). discard ≡
			// ¬accept (ResolveAntonym folds them), so requiring discard forces
			// accept=false while requiring accept forces accept=true: D ∧ ¬D on the
			// shared act, an unsat-core contradiction. When the author affirms the
			// dhcpv6 conflict, the confirmed reading is that accept is ALSO mandated
			// (not merely permitted) — a permission(accept) would NOT prove post the
			// permission-collision reversal (a permission is never violated by a
			// co-applicable mandate; see the permitted cases below). Note that
			// obligation(discard) + prohibition(accept) would NOT clash — both assert
			// accept=false — so the mandatory-opposite reading uses two obligations.
			name: "dhcpv6_obligation_discard_vs_obligation_accept",
			claim: ConflictClaim{
				Actor: "server",
				A:     ClaimSide{ParagraphHash: "p0", Disposition: DispRequired, Action: "discard Information-request messages", When: cond("destination_address_type", "unicast")},
				B:     ClaimSide{ParagraphHash: "p1", Disposition: DispRequired, Action: "accept Information-request messages", When: cond("server_unicast_configured", "true")},
			},
			wantProven: true,
		},
		{
			// Consistent: a permission and an obligation to do the SAME act do NOT clash
			// (you may AND must → fine). Must not prove.
			name: "required_vs_permitted_same_act_consistent",
			claim: ConflictClaim{
				Actor: "server",
				A:     ClaimSide{ParagraphHash: "pA", Disposition: DispRequired, Action: "send a response"},
				B:     ClaimSide{ParagraphHash: "pB", Disposition: DispPermitted, Action: "send a response"},
			},
			wantProven: false,
		},
		{
			// Post the permission-collision REVERSAL: permission vs OPPOSITE-sense
			// obligation/prohibition is CLEAN. A permission(accept) against an
			// obligation(discard) (accept ≡ ¬discard) is a liberty never *violated* by
			// the co-applicable mandate — the holder declines to accept — so it must
			// NOT prove. This is the case the dhcpv6 affirm above can no longer use a
			// permitted side for.
			name: "permitted_vs_opposite_obligation_clean",
			claim: ConflictClaim{
				Actor: "server",
				A:     ClaimSide{ParagraphHash: "p0", Disposition: DispRequired, Action: "discard Information-request messages", When: cond("destination_address_type", "unicast")},
				B:     ClaimSide{ParagraphHash: "p1", Disposition: DispPermitted, Action: "accept Information-request messages", When: cond("server_unicast_configured", "true")},
			},
			wantProven: false,
		},
		{
			// Same sense on the same act → no contradiction.
			name: "forbidden_vs_forbidden_same_sense",
			claim: ConflictClaim{
				Actor: "server",
				A:     ClaimSide{ParagraphHash: "pA", Disposition: DispForbidden, Action: "send a response"},
				B:     ClaimSide{ParagraphHash: "pB", Disposition: DispForbidden, Action: "send a response"},
			},
			wantProven: false,
		},
		{
			// Opposite sense but MUTUALLY EXCLUSIVE scenarios (same var, different value)
			// → not jointly reachable → not a contradiction (the multicast-sibling FP a
			// blind strip would have created; here z3 correctly rejects it).
			name: "opposite_sense_unreachable_scenario",
			claim: ConflictClaim{
				Actor: "server",
				A:     ClaimSide{ParagraphHash: "pA", Disposition: DispRequired, Action: "discard Information-request messages", When: cond("destination_address_type", "unicast")},
				B:     ClaimSide{ParagraphHash: "pB", Disposition: DispForbidden, Action: "discard Information-request messages", When: cond("destination_address_type", "multicast")},
			},
			wantProven: false,
		},
		{
			// Opposite sense but DIFFERENT acts → no shared act to clash on.
			name: "opposite_sense_different_acts",
			claim: ConflictClaim{
				Actor: "server",
				A:     ClaimSide{ParagraphHash: "pA", Disposition: DispForbidden, Action: "send a response"},
				B:     ClaimSide{ParagraphHash: "pB", Disposition: DispPermitted, Action: "close the connection"},
			},
			wantProven: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			proven, d, err := ProveClash(ctx, tc.claim, "")
			if err != nil {
				t.Fatalf("ProveClash error: %v", err)
			}
			if proven != tc.wantProven {
				t.Fatalf("proven = %v, want %v (defect=%+v)", proven, tc.wantProven, d)
			}
			if proven {
				if d == nil {
					t.Fatal("proven but nil defect")
				}
				if !linksBothSides(*d, tc.claim) {
					t.Errorf("proven defect must link both sides' paragraphs, got %v", d.ParagraphHashes)
				}
			}
		})
	}
}

// TestUnconstrainedFailsClosed locks the fail-closed mapping of the fourth disposition
// the live cross-examination schema accepts: "unconstrained" maps to the empty kind
// (kindOf), which materializes to a constraint the detector ignores — so a claim with
// an unconstrained side can NEVER prove, even paired with a forbidden side over the same
// act. (A model that hedges one side to "unconstrained" yields no surfaced question.)
func TestUnconstrainedFailsClosed(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available")
	}
	if kindOf("unconstrained") != "" {
		t.Fatalf("kindOf(unconstrained) = %q, want empty (the ignored kind)", kindOf("unconstrained"))
	}
	claim := ConflictClaim{
		Actor: "server",
		A:     ClaimSide{ParagraphHash: "pA", Disposition: "unconstrained", Action: "send a response"},
		B:     ClaimSide{ParagraphHash: "pB", Disposition: DispForbidden, Action: "send a response"},
	}
	proven, _, err := ProveClash(context.Background(), claim, "")
	if err != nil {
		t.Fatalf("ProveClash error: %v", err)
	}
	if proven {
		t.Fatal("a claim with an unconstrained side must NOT prove (fail-closed)")
	}
}
