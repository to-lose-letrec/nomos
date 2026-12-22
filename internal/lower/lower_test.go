package lower

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

func TestLowerEmpty(t *testing.T) {
	s := Lower(nil)
	if !strings.Contains(s.Source, "(check-sat)") {
		t.Errorf("missing check-sat: %s", s.Source)
	}
	if !strings.Contains(s.Source, "(get-unsat-core)") {
		t.Errorf("missing get-unsat-core: %s", s.Source)
	}
	if !strings.Contains(s.Source, "produce-unsat-cores") {
		t.Errorf("missing produce-unsat-cores option: %s", s.Source)
	}
}

func TestLowerObligationProhibition(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{
			Hash:      "p1",
			StartLine: 1,
			EndLine:   1,
			Text:      "The system shall issue a token.",
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "issue_token"},
			},
		},
		{
			Hash:      "p2",
			StartLine: 3,
			EndLine:   3,
			Text:      "The system shall not issue a token.",
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "system", Action: "issue_token"},
			},
		},
	}
	s := Lower(paragraphs)
	// Both constraints should be present as named assertions, sharing the
	// underlying Bool for system::issue_token. The sanitiser only prepends
	// 'n' when the entire input starts with a digit, so "C:p1:0" becomes
	// "C_p1_0" (no leading-digit prefix needed).
	if !strings.Contains(s.Source, "C_p1_0") {
		t.Errorf("missing C_p1_0 assertion: %s", s.Source)
	}
	if !strings.Contains(s.Source, "C_p2_0") {
		t.Errorf("missing C_p2_0 assertion: %s", s.Source)
	}
	// One declaration of the same act_ Bool, not two.
	if got := strings.Count(s.Source, "declare-fun act_"); got != 1 {
		t.Errorf("expected 1 act_ declaration (shared), got %d in:\n%s", got, s.Source)
	}
}

func TestLowerTimingProducesBounds(t *testing.T) {
	thirty := 30
	sixty := 60
	paragraphs := []dsl.Paragraph{
		{
			Hash: "p1", StartLine: 1, EndLine: 1, Text: "respond within 30s",
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "respond",
					Timing: &dsl.Timing{Bound: dsl.BoundWithin, MaxSec: &thirty}},
			},
		},
		{
			Hash: "p2", StartLine: 3, EndLine: 3, Text: "respond after 60s",
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindObligation, Actor: "system", Action: "respond",
					Timing: &dsl.Timing{Bound: dsl.BoundAfter, MinSec: &sixty}},
			},
		},
	}
	s := Lower(paragraphs)
	if !strings.Contains(s.Source, "<= ") || !strings.Contains(s.Source, "30") {
		t.Errorf("missing <= 30 bound: %s", s.Source)
	}
	if !strings.Contains(s.Source, ">= ") || !strings.Contains(s.Source, "60") {
		t.Errorf("missing >= 60 bound: %s", s.Source)
	}
	// Both timing assertions should be named after their constraints with
	// the :timing suffix, sanitised.
	if !strings.Contains(s.Source, "C_p1_0_timing") {
		t.Errorf("missing timing assertion name for p1:0: %s", s.Source)
	}
	if !strings.Contains(s.Source, "C_p2_0_timing") {
		t.Errorf("missing timing assertion name for p2:0: %s", s.Source)
	}
}

func TestLowerConditionSharedAcrossConstraints(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{
			Hash: "p1", StartLine: 1, EndLine: 1,
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "issue_token",
					When: &dsl.Condition{Variable: "user_signed_in", Op: dsl.OpEq, Value: "true"}},
			},
		},
		{
			Hash: "p2", StartLine: 3, EndLine: 3,
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "system", Action: "issue_token",
					When: &dsl.Condition{Variable: "user_signed_in", Op: dsl.OpEq, Value: "true"}},
			},
		},
	}
	s := Lower(paragraphs)
	// Conditions are not Bool sentinels. The shared
	// antecedent should yield exactly one variable declaration and one
	// symbolic-literal declaration (the value side of the equality).
	if got := strings.Count(s.Source, "declare-fun v_"); got != 1 {
		t.Errorf("expected 1 variable declaration (shared), got %d in:\n%s", got, s.Source)
	}
	if got := strings.Count(s.Source, "declare-fun k_"); got != 1 {
		t.Errorf("expected 1 symbolic-literal declaration (shared), got %d in:\n%s", got, s.Source)
	}
	// The antecedent should appear exactly once in the per-antecedent
	// push/pop tail — both constraints reuse it via shared expression.
	if got := strings.Count(s.Source, "<<CHECK:user_signed_in == true>>"); got != 1 {
		t.Errorf("expected 1 per-antecedent check labelled with the shared signature, got %d in:\n%s", got, s.Source)
	}
	if len(s.Antecedents) != 1 {
		t.Errorf("expected 1 tracked antecedent (shared), got %d: %+v", len(s.Antecedents), s.Antecedents)
	}
}

// TestLowerEmitsPairProbeForDifferentAntecedents: an obligation and a
// prohibition on the SAME actor + act gated on DIFFERENT antecedents are a
// candidate conflicting pair, so the tail carries a multi-antecedent pair
// probe labelled with both constraint names.
func TestLowerEmitsPairProbeForDifferentAntecedents(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindObligation, Actor: "ctl", Action: "release the lock",
				When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}}},
		{Hash: "p2", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "ctl", Action: "release the lock",
				When: &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "maintenance"}}}},
	}
	s := Lower(paragraphs)
	wantLabel := "<<CHECK:" + PairLabel("C_p1_0", "C_p2_0") + ">>"
	if got := strings.Count(s.Source, wantLabel); got != 1 {
		t.Errorf("expected exactly one pair probe labelled %q, got %d in:\n%s", wantLabel, got, s.Source)
	}
	// The probe must carry its own distinctness axiom over the two Sym literals
	// so equality-to-different-literals can be reasoned about (joint sat).
	if !strings.Contains(s.Source, "(assert (distinct ") {
		t.Errorf("pair probe should assert literal distinctness; not found in:\n%s", s.Source)
	}
}

// TestLowerPrunesNonCandidatePairs: no pair probe is emitted when the two
// conditional constraints do not form a candidate conflict — same antecedent
// (already caught by the single-antecedent block), same modality sense, or a
// different act.
func TestLowerPrunesNonCandidatePairs(t *testing.T) {
	cases := []struct {
		name       string
		paragraphs []dsl.Paragraph
	}{
		{
			name: "same antecedent",
			paragraphs: []dsl.Paragraph{
				{Hash: "p1", StartLine: 1, Constraints: []dsl.Constraint{
					{ID: "p1:0", Kind: dsl.KindObligation, Actor: "ctl", Action: "release the lock",
						When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}}},
				{Hash: "p2", StartLine: 3, Constraints: []dsl.Constraint{
					{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "ctl", Action: "release the lock",
						When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}}},
			},
		},
		{
			name: "same sense (both obligation)",
			paragraphs: []dsl.Paragraph{
				{Hash: "p1", StartLine: 1, Constraints: []dsl.Constraint{
					{ID: "p1:0", Kind: dsl.KindObligation, Actor: "ctl", Action: "release the lock",
						When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}}},
				{Hash: "p2", StartLine: 3, Constraints: []dsl.Constraint{
					{ID: "p2:0", Kind: dsl.KindObligation, Actor: "ctl", Action: "release the lock",
						When: &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "maintenance"}}}},
			},
		},
		{
			name: "different act",
			paragraphs: []dsl.Paragraph{
				{Hash: "p1", StartLine: 1, Constraints: []dsl.Constraint{
					{ID: "p1:0", Kind: dsl.KindObligation, Actor: "ctl", Action: "release the lock",
						When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}}},
				{Hash: "p2", StartLine: 3, Constraints: []dsl.Constraint{
					{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "ctl", Action: "open the gate",
						When: &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "maintenance"}}}},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := Lower(tc.paragraphs)
			if strings.Contains(s.Source, "<<CHECK:"+CheckLabelPairPrefix+"|") {
				t.Errorf("%s: expected no pair probe, but one was emitted:\n%s", tc.name, s.Source)
			}
		})
	}
}

func TestLowerMutualExclusion(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{
			Hash: "p1", StartLine: 1, EndLine: 1,
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindMutualExclusion, Actor: "system", Action: "delete_record",
					Excludes: []string{"retain_record"}},
			},
		},
	}
	s := Lower(paragraphs)
	if !strings.Contains(s.Source, "(not (and ") {
		t.Errorf("mutual exclusion should emit negated conjunction: %s", s.Source)
	}
}

// TestLowerTimingActionCanonicalizationCollides proves the TIMING LOCKSTEP
// fix: ensureIntTime now keys its Int time variable on
// actor + "|" + dsl.CanonicalizeAction(action), mirroring ensureBoolAct.
//
// Two timing constraints on the SAME (actor) whose actions differ only by a
// stop-word ("respond within" vs "respond the within" — the dropped article
// canonicalizes both to "respond within") impose CONFLICTING bounds: one
// requires the response within 5s (<= 5), the other after 10s (>= 10). Before
// this change the raw action strings differed, so they keyed to DISTINCT Int
// vars and the contradiction was a silent MISS. After the change both bounds
// land on the SAME Int var, so the deadlines collide and the conjunction is
// UNSAT-by-construction (no integer is both <= 5 and >= 10).
//
// We assert at the lowering/script level (same Int var name) without solving,
// so the test is self-contained and needs no Z3.
func TestLowerTimingActionCanonicalizationCollides(t *testing.T) {
	five := 5
	ten := 10
	// Obfuscated pair: actions differ only by the article "the", which
	// CanonicalizeAction drops, so both canonicalize to "respond within".
	obfuscated := []dsl.Paragraph{
		{
			Hash: "p1", StartLine: 1, EndLine: 1, Text: "respond within 5s",
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindTiming, Actor: "system", Action: "respond within",
					Timing: &dsl.Timing{Bound: dsl.BoundWithin, MaxSec: &five}},
			},
		},
		{
			Hash: "p2", StartLine: 3, EndLine: 3, Text: "respond the within 10s",
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindTiming, Actor: "system", Action: "respond the within",
					Timing: &dsl.Timing{Bound: dsl.BoundAfter, MinSec: &ten}},
			},
		},
	}
	s := Lower(obfuscated)

	// COLLISION: exactly one Int time variable declared (shared), even though
	// the two raw action surfaces differ.
	if got := strings.Count(s.Source, "declare-fun t_"); got != 1 {
		t.Errorf("timing-obfuscated contradiction must collide: expected 1 shared Int time var, got %d in:\n%s", got, s.Source)
	}
	// The shared Int var carries BOTH bounds: <= 5 and >= 10, which no integer
	// satisfies — the contradiction is now lowered to collide.
	timeVar := timeVarName(s.Source)
	if timeVar == "" {
		t.Fatalf("could not locate Int time var declaration in:\n%s", s.Source)
	}
	if !strings.Contains(s.Source, "(<= "+timeVar+" 5)") {
		t.Errorf("expected upper bound (<= %s 5) on the shared time var in:\n%s", timeVar, s.Source)
	}
	if !strings.Contains(s.Source, "(>= "+timeVar+" 10)") {
		t.Errorf("expected lower bound (>= %s 10) on the shared time var in:\n%s", timeVar, s.Source)
	}
	// AUDIT INVARIANT: only the collision key is canonicalized. The shared Int
	// var is declared once on first encounter, so its comment cites the
	// DECLARING constraint's verbatim action ("respond within") — not a mangled
	// canonical key — and the stored dsl.Constraints retain BOTH verbatim
	// actions ("respond within" and "respond the within") for human-facing
	// output, even though they collapsed to one Int var for keying.
	if !strings.Contains(s.Source, "time of system::respond within") {
		t.Errorf("declared time-var comment must cite the verbatim declaring action, not the canonical key, in:\n%s", s.Source)
	}
	gotActions := map[string]bool{}
	for _, c := range s.ConstraintByName {
		gotActions[c.Action] = true
	}
	if !gotActions["respond within"] || !gotActions["respond the within"] {
		t.Errorf("stored Constraints must retain BOTH verbatim actions; got %v", gotActions)
	}

	// 0-FP CONTROL: a genuinely-different timing action must NOT collide.
	// "respond to the within" canonicalizes to "respond to within" (the token
	// "to" is content, only "the" is a stop word), which is distinct from
	// "respond within", so it keys to its OWN Int var.
	distinct := []dsl.Paragraph{
		{
			Hash: "p1", StartLine: 1, EndLine: 1, Text: "respond within 5s",
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindTiming, Actor: "system", Action: "respond within",
					Timing: &dsl.Timing{Bound: dsl.BoundWithin, MaxSec: &five}},
			},
		},
		{
			Hash: "p2", StartLine: 3, EndLine: 3, Text: "respond to the within 10s",
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindTiming, Actor: "system", Action: "respond to the within",
					Timing: &dsl.Timing{Bound: dsl.BoundAfter, MinSec: &ten}},
			},
		},
	}
	sd := Lower(distinct)
	if got := strings.Count(sd.Source, "declare-fun t_"); got != 2 {
		t.Errorf("distinct timing actions must stay separate (0 FP): expected 2 Int time vars, got %d in:\n%s", got, sd.Source)
	}
}

// timeVarName extracts the first declared Int time variable name (t_<hash>)
// from an SMT-LIB source. Returns "" if none is found.
func timeVarName(src string) string {
	const marker = "(declare-fun t_"
	i := strings.Index(src, marker)
	if i < 0 {
		return ""
	}
	rest := src[i+len("(declare-fun "):]
	end := strings.IndexByte(rest, ' ')
	if end < 0 {
		return ""
	}
	return rest[:end]
}

// TestLowerPermissionAloneIsSat proves the first property of the permission lowering:
// a permission constrains NOTHING on its own. The act is gated behind a
// free witness Bool perm_<seq> via `(=> perm D)`; perm is never asserted true in
// the main body, so the implication is satisfiable with perm = false and the
// whole script stays SAT. Verified by running Z3 on the lowered script.
func TestLowerPermissionAloneIsSat(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, EndLine: 1, Text: "The server may split extensions.",
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindPermission, Actor: "server", Action: "split extensions"},
			}},
	}
	s := Lower(paragraphs)

	// A fresh, free witness Bool is declared for the permission.
	if !strings.Contains(s.Source, "(declare-fun perm_0 () Bool)") {
		t.Errorf("permission must declare a free witness Bool perm_0; not found in:\n%s", s.Source)
	}
	// The witness gates the act via an implication; perm_0 is NEVER asserted true
	// in the main body (only `(=> perm_0 ...)` appears, never `(assert perm_0)`).
	if !strings.Contains(s.Source, "(=> perm_0 ") {
		t.Errorf("permission must gate its act behind the witness implication (=> perm_0 ...); not found in:\n%s", s.Source)
	}
	if strings.Contains(s.Source, "(assert perm_0)") || strings.Contains(s.Source, "(assert (! perm_0 ") {
		t.Errorf("witness perm_0 must never be asserted true in the main body, in:\n%s", s.Source)
	}

	// The unconditional check must be SAT: permission alone constrains nothing.
	if status := runZ3Status(t, s.Source); status != "sat" {
		t.Errorf("permission alone must leave the script SAT (witness free); got %q for:\n%s", status, s.Source)
	}
}

// TestLowerPermissionRecordsActWithFlag proves the act of a permission is
// recorded with the permitted flag set (and its witness name). The permitted
// flag is what the obligation×prohibition pair probe reads to EXCLUDE permission
// entries (a permission asserts nothing in the main body). assertedTrue /
// witnessName are still recorded but no longer consumed by any probe after the
// permission-collision reversal.
func TestLowerPermissionRecordsActWithFlag(t *testing.T) {
	st := newLoweringState()
	st.addConstraint(dsl.Constraint{
		ID: "p1:0", Kind: dsl.KindPermission, Actor: "server", Action: "split extensions",
	})
	if len(st.signedActs) != 1 {
		t.Fatalf("expected exactly one recorded signedAct, got %d", len(st.signedActs))
	}
	ref := st.signedActs[0]
	if !ref.permitted {
		t.Errorf("permission act must be recorded with permitted=true; got %+v", ref)
	}
	if ref.witnessName != "perm_0" {
		t.Errorf("permission act must carry its witness name perm_0; got %q", ref.witnessName)
	}
	// "split extensions" has no antonym, so positive == true (obligation's sense).
	if !ref.assertedTrue {
		t.Errorf("permission must carry obligation's sense (assertedTrue=true) for a no-antonym action; got %+v", ref)
	}
	if ref.id != "p1:0" {
		t.Errorf("permission act must cite its constraint id; got %q", ref.id)
	}
}

// TestLowerPermissionNoCollisionProbe is the REVERSAL guard: a permission
// and a prohibition on the same actor + act, gated on DIFFERENT but
// jointly-reachable antecedents (role==admin vs mode==maintenance), must emit NO
// permission collision probe at all and leave the script SAT. The
// permission-collision class was reversed (a permission is a liberty never
// violated by a co-applicable prohibition), so no `<<CHECK:perm|` block is ever
// emitted. This is the guarded co-satisfiable shape — the live FP cause — pinned
// at the lower layer. (It subsumes the former mutex-antecedent control: with no
// probe ever emitted, the mutually-exclusive-antecedent sub-case cannot fire
// either.)
func TestLowerPermissionNoCollisionProbe(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindPermission, Actor: "ctl", Action: "release the lock",
				When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}}},
		{Hash: "p2", StartLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "ctl", Action: "release the lock",
				When: &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "maintenance"}}}},
	}
	s := Lower(paragraphs)
	if strings.Contains(s.Source, "<<CHECK:perm|") {
		t.Errorf("guarded permission+prohibition must emit NO perm collision probe (reversed class):\n%s", s.Source)
	}
	if status := runZ3Status(t, s.Source); status != "sat" {
		t.Errorf("guarded permission+prohibition must stay SAT (reversed class); got %q for:\n%s", status, s.Source)
	}
}

// TestLowerPermissionWithObligationUnprobed is a must-not-fire control:
// permission + obligation on the SAME act +
// SAME sense. Although the Kind guard now ADMITS obligations into the partner
// slot, the OPPOSITE-SENSE filter rejects this pair — permission(split) and
// obligation(split) both record the SAME asserted sense — so NO collision probe
// is emitted and the script stays SAT (you may, and you must). This is the
// load-bearing req-3 control: it must stay green after the isObligation relax.
func TestLowerPermissionWithObligationUnprobed(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindPermission, Actor: "server", Action: "split extensions",
				When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}}},
		{Hash: "p2", StartLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindObligation, Actor: "server", Action: "split extensions",
				When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}}},
	}
	s := Lower(paragraphs)
	if strings.Contains(s.Source, "<<CHECK:perm|") {
		t.Errorf("permission+obligation must form NO collision probe (Kind-restricted):\n%s", s.Source)
	}
	if status := runZ3Status(t, s.Source); status != "sat" {
		t.Errorf("permission + obligation must stay SAT (req 3); got %q for:\n%s", status, s.Source)
	}
}

// TestLowerPermissionAntonymCrossKindNotPaired pins the cross-Kind antonym
// row: permission(accept) vs prohibition(deny). Both fold to ¬D — the SAME
// asserted sense — so the opposite-sense filter does NOT pair them. No collision
// probe is emitted; the script stays SAT. (This is the row antonym_truthtable_
// test.go would pin; that file does not exist, so it is pinned here.)
func TestLowerPermissionAntonymCrossKindNotPaired(t *testing.T) {
	// accept/deny must be a true-binary antonym pair for ResolveAntonym to fold
	// them onto one act Bool; guard the assumption so a lexicon change can't make
	// this control silently vacuous.
	repAccept, _ := dsl.ResolveAntonym(dsl.CanonicalizeAction("accept request"))
	repDeny, _ := dsl.ResolveAntonym(dsl.CanonicalizeAction("deny request"))
	if repAccept != repDeny {
		t.Skipf("accept/deny do not fold to one representative (%q vs %q); antonym lexicon changed", repAccept, repDeny)
	}
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindPermission, Actor: "gw", Action: "accept request",
				When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}}},
		{Hash: "p2", StartLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "gw", Action: "deny request",
				When: &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "maintenance"}}}},
	}
	s := Lower(paragraphs)
	if strings.Contains(s.Source, "<<CHECK:perm|") {
		t.Errorf("permission(accept)+prohibition(deny) fold to same ¬D → must NOT be paired:\n%s", s.Source)
	}
	if status := runZ3Status(t, s.Source); status != "sat" {
		t.Errorf("cross-Kind antonym pair must stay SAT; got %q for:\n%s", status, s.Source)
	}
}

// TestLowerPermissionWithConditionalObligationNoProbe is the REVERSAL guard for
// the opposite-sense-obligation shape: a permission(accept, When A) and a
// CONDITIONAL obligation(deny, When B) on the same folded act must emit NO perm
// collision probe and leave the script SAT. prohibition(accept) ≡
// obligation(deny), so this is the same permission-vs-opposite-modal class — now
// certified clean. (Subsumes the former conditional mutex-antecedent control:
// with no probe ever emitted, the mutually-exclusive sub-case cannot fire.)
func TestLowerPermissionWithConditionalObligationNoProbe(t *testing.T) {
	// accept/deny must fold to one act Bool for the shape to be the collision
	// class at all; guard the assumption so a lexicon change can't make this vacuous.
	repAccept, _ := dsl.ResolveAntonym(dsl.CanonicalizeAction("accept the request"))
	repDeny, _ := dsl.ResolveAntonym(dsl.CanonicalizeAction("deny the request"))
	if repAccept != repDeny {
		t.Skipf("accept/deny do not fold to one representative (%q vs %q); antonym lexicon changed", repAccept, repDeny)
	}
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindPermission, Actor: "gw", Action: "accept the request",
				When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}}},
		{Hash: "p2", StartLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindObligation, Actor: "gw", Action: "deny the request",
				When: &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "maintenance"}}}},
	}
	s := Lower(paragraphs)
	if strings.Contains(s.Source, "<<CHECK:perm|") {
		t.Errorf("permission(accept)+conditional obligation(deny) must emit NO perm probe (reversed class):\n%s", s.Source)
	}
	if status := runZ3Status(t, s.Source); status != "sat" {
		t.Errorf("permission(accept)+conditional obligation(deny) must stay SAT (reversed class); got %q for:\n%s", status, s.Source)
	}
}

// TestLowerPermissionWithObligationIsSat proves that you may do
// X and you must do X is consistent. The obligation asserts D in the body; the
// permission's witness implication is satisfied alongside it. No clash.
func TestLowerPermissionWithObligationIsSat(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindPermission, Actor: "server", Action: "split extensions"}}},
		{Hash: "p2", StartLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindObligation, Actor: "server", Action: "split extensions"}}},
	}
	s := Lower(paragraphs)
	if status := runZ3Status(t, s.Source); status != "sat" {
		t.Errorf("permission + obligation must stay SAT (req 3); got %q for:\n%s", status, s.Source)
	}
}

// TestLowerExistingKindsUnchanged is a regression guard: adding the permission
// case must not alter the emission of any pre-existing kind. An
// obligation/prohibition pair on the same act still collides on one shared Bool
// and still produces UNSAT, unchanged.
func TestLowerExistingKindsUnchanged(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "issue_token"}}},
		{Hash: "p2", StartLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "system", Action: "issue_token"}}},
	}
	s := Lower(paragraphs)
	// No permission witness is declared when no permission is present.
	if strings.Contains(s.Source, "perm_") {
		t.Errorf("non-permission script must not declare any perm_ witness:\n%s", s.Source)
	}
	if got := strings.Count(s.Source, "declare-fun act_"); got != 1 {
		t.Errorf("obligation/prohibition must still share one act Bool, got %d in:\n%s", got, s.Source)
	}
	if status := runZ3Status(t, s.Source); status != "unsat" {
		t.Errorf("obligation+prohibition on the same act must remain UNSAT; got %q for:\n%s", status, s.Source)
	}
}

// runZ3Status runs Z3 on the script and returns the aggregate verdict over all
// check-sat blocks: "unsat" if any block is unsat, else "sat". Skips the test
// when Z3 is unavailable. Kept test-local so the lower package does not depend
// on internal/solve (which depends on lower).
func runZ3Status(t *testing.T, source string) string {
	t.Helper()
	path, err := exec.LookPath("z3")
	if err != nil {
		t.Skip("z3 not available")
	}
	cmd := exec.Command(path, "-smt2", "-in")
	cmd.Stdin = strings.NewReader(source + "\n(exit)\n")
	var out bytes.Buffer
	cmd.Stdout = &out
	_ = cmd.Run() // Z3 may exit non-zero after a valid verdict; we read stdout.
	status := "sat"
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.TrimSpace(line) == "unsat" {
			return "unsat"
		}
	}
	return status
}

// runZ3Blocks runs Z3 on the script and returns a map from each <<CHECK:label>>
// to that block's verdict ("sat"/"unsat"/"unknown"). Used to assert per-check
// verdicts of the two-check permission probe (Check 1 vs Check 2) precisely,
// which the aggregate runZ3Status cannot distinguish. Skips when z3 is absent.
func runZ3Blocks(t *testing.T, source string) map[string]string {
	t.Helper()
	path, err := exec.LookPath("z3")
	if err != nil {
		t.Skip("z3 not available")
	}
	cmd := exec.Command(path, "-smt2", "-in")
	cmd.Stdin = strings.NewReader(source + "\n(exit)\n")
	var out bytes.Buffer
	cmd.Stdout = &out
	_ = cmd.Run()
	blocks := map[string]string{}
	var label string
	for _, raw := range strings.Split(out.String(), "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case strings.HasPrefix(line, "<<CHECK:"):
			label = strings.TrimSuffix(strings.TrimPrefix(line, "<<CHECK:"), ">>")
		case line == "sat" || line == "unsat" || line == "unknown":
			if label != "" {
				blocks[label] = line
			}
		}
	}
	return blocks
}

// TestLowerValueDomainClashUnsatCore is the GENUINE-FIRE case:
// two value-domain bounds on the SAME quantity that are jointly unsatisfiable
// over Int — q >= 1 and q <= 0 — collide on one shared Int and land in the
// existing UNCONDITIONAL check, which goes UNSAT with both constraints in the
// core. No new probe is involved: the unconditional bound IS the assertion.
func TestLowerValueDomainClashUnsatCore(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, EndLine: 1, Text: "The serial number must be at least 1.",
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindValueDomain,
					Bound: &dsl.DomainBound{Var: "serialNumber", Op: dsl.OpGe, Value: "1"}}}},
		{Hash: "p2", StartLine: 3, EndLine: 3, Text: "The serial must not exceed 0.",
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindValueDomain,
					Bound: &dsl.DomainBound{Var: "serial", Op: dsl.OpLe, Value: "0"}}}},
	}
	s := Lower(paragraphs)

	// CanonicalizeQuantity folds "serialNumber" and "serial" onto one key, so
	// exactly one quantity Int is declared and both bounds land on it.
	if got := strings.Count(s.Source, "declare-fun q_"); got != 1 {
		t.Errorf("same-quantity bounds must collide on one Int; got %d q_ declarations in:\n%s", got, s.Source)
	}
	// The bound is emitted UNCONDITIONALLY — no implication wrapper on this path.
	if strings.Contains(s.Source, "(=> ") {
		t.Errorf("value-domain bounds must be unconditional (no (=> ...)); found one in:\n%s", s.Source)
	}

	// The unconditional check goes UNSAT and its core names BOTH constraints.
	core := runZ3UnconditionalCore(t, s.Source)
	if !core.unsat {
		t.Fatalf("q >= 1 ∧ q <= 0 must be UNSAT in the unconditional check; got core %v for:\n%s", core.names, s.Source)
	}
	if !core.names["C_p1_0"] || !core.names["C_p2_0"] {
		t.Errorf("unsat core must name BOTH constraints; got %v in:\n%s", core.names, s.Source)
	}
}

// TestLowerValueDomainCompatibleIsSat is the G-control (§A probe G-control): two
// COMPATIBLE bounds on the same quantity — q >= 0 and q >= 1, both lower bounds
// (the real pkix-serial positive-vs-non-negative with no upper clamp) — stay SAT.
// The single-var path must not over-fire on a satisfiable range.
func TestLowerValueDomainCompatibleIsSat(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "serialNumber", Op: dsl.OpGe, Value: "0"}}}},
		{Hash: "p2", StartLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "serial", Op: dsl.OpGe, Value: "1"}}}},
	}
	s := Lower(paragraphs)
	if got := strings.Count(s.Source, "declare-fun q_"); got != 1 {
		t.Errorf("same-quantity compatible bounds still share one Int; got %d in:\n%s", got, s.Source)
	}
	if status := runZ3Status(t, s.Source); status != "sat" {
		t.Errorf("compatible lower bounds (q >= 0 ∧ q >= 1) must stay SAT; got %q for:\n%s", status, s.Source)
	}
}

// TestLowerValueDomainDistinctQuantitiesNoFalsePositive is the PRECISION GUARD
// (the CanonicalizeQuantity 0-FP control): two bounds that LOOK clash-shaped
// (q1 >= 1, q2 <= 0) but name GENUINELY DIFFERENT quantities ("serial" vs
// "ttl") must NOT canonicalize onto one Int — so they key to two distinct Ints
// and stay SAT. A bad synonym fold would manufacture a false contradiction here.
func TestLowerValueDomainDistinctQuantitiesNoFalsePositive(t *testing.T) {
	// Guard the assumption: the two names must NOT canonicalize together, or the
	// control is vacuous.
	if dsl.CanonicalizeQuantity("serial") == dsl.CanonicalizeQuantity("ttl") {
		t.Skip("serial and ttl canonicalize together; synonym lexicon changed")
	}
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "serial", Op: dsl.OpGe, Value: "1"}}}},
		{Hash: "p2", StartLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "ttl", Op: dsl.OpLe, Value: "0"}}}},
	}
	s := Lower(paragraphs)
	if got := strings.Count(s.Source, "declare-fun q_"); got != 2 {
		t.Errorf("different quantities must key to 2 distinct Ints (0-FP); got %d in:\n%s", got, s.Source)
	}
	if status := runZ3Status(t, s.Source); status != "sat" {
		t.Errorf("look-alike bounds on DIFFERENT quantities must stay SAT (0-FP); got %q for:\n%s", status, s.Source)
	}
}

// TestLowerValueDomainAuditInvariant pins the audit invariant for the new path:
// only the collision key is canonicalized. The shared quantity Int is declared
// once on first encounter, so its comment cites the DECLARING constraint's
// verbatim Var ("serialNumber"), and the stored dsl.Constraints retain BOTH
// verbatim Vars for human-facing output even though they collapsed to one Int.
func TestLowerValueDomainAuditInvariant(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "serialNumber", Op: dsl.OpGe, Value: "1"}}}},
		{Hash: "p2", StartLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "serial", Op: dsl.OpLe, Value: "0"}}}},
	}
	s := Lower(paragraphs)
	if !strings.Contains(s.Source, "quantity serialNumber") {
		t.Errorf("declared quantity comment must cite the verbatim declaring Var, not the canonical key, in:\n%s", s.Source)
	}
	gotVars := map[string]bool{}
	for _, c := range s.ConstraintByName {
		if c.Bound != nil {
			gotVars[c.Bound.Var] = true
		}
	}
	if !gotVars["serialNumber"] || !gotVars["serial"] {
		t.Errorf("stored Constraints must retain BOTH verbatim Vars; got %v", gotVars)
	}
}

// TestLowerNoQuantityWhenNoDomain is a regression guard: a script with no
// value-domain constraint declares no quantity Int (the new case is inert when
// unused), so existing kinds are unchanged.
func TestLowerNoQuantityWhenNoDomain(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "issue_token"}}},
	}
	s := Lower(paragraphs)
	if strings.Contains(s.Source, "declare-fun q_") {
		t.Errorf("non-domain script must declare no quantity Int:\n%s", s.Source)
	}
}

// ratioParagraphs builds a ceiling (q <= ceilVal) + assignment (q == assignVal)
// value-domain pair sharing one quantity, the ratio shape. ceilVal and
// assignVal are fraction-of-another-quantity Values ("3/4·Max", "Max", ...).
func ratioParagraphs(quant, ceilVal, assignVal string) []dsl.Paragraph {
	return []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: quant, Op: dsl.OpLe, Value: ceilVal}}}},
		{Hash: "p2", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: quant, Op: dsl.OpEq, Value: assignVal}}}},
	}
}

// TestLowerDomainRatioProbeFires is the GENUINE-FIRE case:
// default ≤ 0.75·Max with default == Max. The cleared ratio (4·default ≤ 3·Max)
// ∧ (default == Max) ∧ reachable-range is UNSAT — the assignment provably
// violates the ceiling — so the domain probe block goes UNSAT. The overall
// Status stays SAT (the probe is recorded out-of-band; defect reads it).
func TestLowerDomainRatioProbeFires(t *testing.T) {
	s := Lower(ratioParagraphs("default", "3/4·Max", "Max"))

	// Exactly one domain probe block, labeled by the two constraint names.
	label := DomainLabel("C_p1_0", "C_p2_0")
	if got := strings.Count(s.Source, "<<CHECK:"+label+">>"); got != 1 {
		t.Fatalf("want exactly 1 domain probe block %q; got %d in:\n%s", label, got, s.Source)
	}
	// The fragment guard held: every probe product is (* <numeral> <var>) — there
	// is no (* <var> <var>) term that would leave QF_UFLIA and be silently dropped.
	if strings.Contains(s.Source, "(* default Max)") || strings.Contains(s.Source, "(* Max default)") {
		t.Errorf("ratio probe must never emit a var·var product (fragment guard); found one in:\n%s", s.Source)
	}

	blocks := runZ3Blocks(t, s.Source)
	if got := blocks[label]; got != "unsat" {
		t.Errorf("ratio probe (default==Max vs default ≤ 0.75·Max) must be UNSAT (fires); got %q in:\n%s", got, s.Source)
	}
	if got := blocks[CheckLabelUnconditional]; got == "unsat" {
		t.Errorf("the unconditional block must stay SAT (the conflict is the probe's, not the body's); got %q", got)
	}
}

// TestLowerDomainRatioSatControl is the satisfiable control:
// default == Max/2 satisfies default ≤ 0.75·Max, so the probe is SAT and must
// NOT be reported. The 0-FP guard for a satisfiable ratio.
func TestLowerDomainRatioSatControl(t *testing.T) {
	s := Lower(ratioParagraphs("default", "3/4·Max", "1/2·Max"))
	label := DomainLabel("C_p1_0", "C_p2_0")
	blocks := runZ3Blocks(t, s.Source)
	if got := blocks[label]; got != "sat" {
		t.Errorf("ratio probe with default==Max/2 (satisfies the 0.75 ceiling) must be SAT (not reported); got %q in:\n%s", got, s.Source)
	}
}

// TestLowerDomainRatioBoundaryControl is the boundary control:
// default EXACTLY at 0.75·Max. The ceiling is `≤`, so the boundary value is
// legal — the cleared (4·default ≤ 3·Max) ∧ (4·default == 3·Max) is SAT — and
// must NOT over-fire.
func TestLowerDomainRatioBoundaryControl(t *testing.T) {
	s := Lower(ratioParagraphs("default", "3/4·Max", "3/4·Max"))
	label := DomainLabel("C_p1_0", "C_p2_0")
	blocks := runZ3Blocks(t, s.Source)
	if got := blocks[label]; got != "sat" {
		t.Errorf("boundary control (default exactly at 0.75·Max, ≤ includes it) must be SAT; got %q in:\n%s", got, s.Source)
	}
}

// TestLowerDomainRatioNoProbeWithoutPair is a guard: a lone ceiling with no
// matching assignment on the same quantity emits no probe (the ratio question
// needs both halves), and a single-var bound (plain literal Value) is never
// mistaken for a ratio.
func TestLowerDomainRatioNoProbeWithoutPair(t *testing.T) {
	paras := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "default", Op: dsl.OpLe, Value: "3/4·Max"}}}},
		{Hash: "p2", StartLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "serial", Op: dsl.OpGe, Value: "1"}}}},
	}
	s := Lower(paras)
	if strings.Contains(s.Source, "<<CHECK:"+CheckLabelDomainPrefix+"|") {
		t.Errorf("no domain ratio probe must be emitted without a ceiling+assignment pair:\n%s", s.Source)
	}
}

// TestMulTermFragmentGuardPanics is THE FRAGMENT-GUARD test: a
// synthetic non-numeral coefficient — the shape that would lower to a var·var
// term Z3 SILENTLY DROPS (a miss, never a fire) — must error LOUDLY rather than
// emit. mulTerm is the single emission seam every ratio-probe product passes
// through, so the guard is exercised exactly where a lowering bug would surface.
func TestMulTermFragmentGuardPanics(t *testing.T) {
	defer func() {
		r := recover()
		if r == nil {
			t.Fatalf("mulTerm with a non-numeral coefficient must panic (fragment guard), but it returned normally")
		}
		if msg, _ := r.(string); !strings.Contains(msg, "not a literal numeral") {
			t.Errorf("panic message must name the fragment-guard violation; got %v", r)
		}
	}()
	// A variable masquerading as a coefficient — the var·var shape.
	_ = mulTerm("Max", "default")
}

// TestMulTermNumeralPasses guards the happy path: a literal numeral coefficient
// emits the linear product, and a coefficient of "1" collapses to the bare var
// (both stay inside QF_UFLIA).
func TestMulTermNumeralPasses(t *testing.T) {
	if got := mulTerm("3", "Max"); got != "(* 3 Max)" {
		t.Errorf("mulTerm(3, Max) = %q, want (* 3 Max)", got)
	}
	if got := mulTerm("1", "Max"); got != "Max" {
		t.Errorf("mulTerm(1, Max) must collapse to the bare var; got %q", got)
	}
}

// unsatCore is the verdict + named members of one check block's unsat core.
type unsatCore struct {
	unsat bool
	names map[string]bool
}

// runZ3UnconditionalCore runs Z3 and returns the verdict and unsat-core member
// names of the UNCONDITIONAL check block (the first check-sat / get-unsat-core
// pair, before any push/pop). Skips when z3 is absent. Core names are reported
// by Z3 as a parenthesised list on the line following an "unsat" verdict.
func runZ3UnconditionalCore(t *testing.T, source string) unsatCore {
	t.Helper()
	path, err := exec.LookPath("z3")
	if err != nil {
		t.Skip("z3 not available")
	}
	cmd := exec.Command(path, "-smt2", "-in")
	cmd.Stdin = strings.NewReader(source + "\n(exit)\n")
	var out bytes.Buffer
	cmd.Stdout = &out
	_ = cmd.Run()

	res := unsatCore{names: map[string]bool{}}
	lines := strings.Split(out.String(), "\n")
	// Find the unconditional block, then read its verdict and (if unsat) core.
	inUncond := false
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "<<CHECK:") {
			inUncond = line == "<<CHECK:"+CheckLabelUnconditional+">>"
			continue
		}
		if !inUncond {
			continue
		}
		if line == "unsat" {
			res.unsat = true
			// The next non-empty line is the core list, e.g. "(C_p1_0 C_p2_0)".
			for j := i + 1; j < len(lines); j++ {
				core := strings.TrimSpace(lines[j])
				if core == "" {
					continue
				}
				core = strings.TrimPrefix(core, "(")
				core = strings.TrimSuffix(core, ")")
				for _, name := range strings.Fields(core) {
					res.names[name] = true
				}
				break
			}
			return res
		}
		if line == "sat" || line == "unknown" {
			return res
		}
	}
	return res
}

// TestLowerActorSurfaceCanonicalizationCollides proves FOLD B: the ACTOR
// component of ensureBoolAct's `actor|action` collision key is now normalized
// for separator/case (dsl.CanonicalizeActor), so two constraints with the SAME
// action and OPPOSING kind whose actors differ ONLY by surface style
// ("the_server" vs "the server") collide on ONE act Bool and lower to an
// obligation∧prohibition contradiction (UNSAT).
//
// Before this change the raw actor strings differed, so the two halves keyed to
// DISTINCT act_ Bools and the contradiction was a silent MISS.
func TestLowerActorSurfaceCanonicalizationCollides(t *testing.T) {
	// Obfuscated pair: SAME action ("issue token"), OPPOSING kind, actors differ
	// only by the snake_case '_' vs space separator. CanonicalizeActor folds both
	// to "the server", so they key the SAME act Bool.
	obfuscated := []dsl.Paragraph{
		{
			Hash: "p1", StartLine: 1, EndLine: 1, Text: "The_server shall issue a token.",
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindObligation, Actor: "the_server", Action: "issue token"},
			},
		},
		{
			Hash: "p2", StartLine: 3, EndLine: 3, Text: "The server shall not issue a token.",
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "the server", Action: "issue token"},
			},
		},
	}
	s := Lower(obfuscated)

	// COLLISION: exactly one act_ Bool declared (shared), even though the two raw
	// actor surfaces differ.
	if got := strings.Count(s.Source, "declare-fun act_"); got != 1 {
		t.Errorf("actor-obfuscated contradiction must collide: expected 1 shared act_ Bool, got %d in:\n%s", got, s.Source)
	}
	// The collision lowers obligation ∧ prohibition on one Bool -> UNSAT.
	if status := runZ3Status(t, s.Source); status != "unsat" {
		t.Errorf("underscore-vs-space actor pair on same action+opposing kind must be UNSAT; got %q for:\n%s", status, s.Source)
	}

	// A second separator-style variant collides too: "the_symbol_::" vs
	// "the symbol ::" both canonicalize to "the symbol ::".
	symbolPair := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, EndLine: 1,
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindObligation, Actor: "the_symbol_::", Action: "emit value"},
			}},
		{Hash: "p2", StartLine: 3, EndLine: 3,
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "the symbol ::", Action: "emit value"},
			}},
	}
	ss := Lower(symbolPair)
	if got := strings.Count(ss.Source, "declare-fun act_"); got != 1 {
		t.Errorf("the_symbol_:: vs the symbol :: must collide: expected 1 shared act_ Bool, got %d in:\n%s", got, ss.Source)
	}
	if status := runZ3Status(t, ss.Source); status != "unsat" {
		t.Errorf("the_symbol_:: vs the symbol :: on same action+opposing kind must be UNSAT; got %q for:\n%s", status, ss.Source)
	}

	// AUDIT INVARIANT (the action-fold contract): only the collision KEY is
	// canonicalized. The stored dsl.Constraints retain BOTH verbatim actor
	// surfaces for human-facing output / the unsat-core, even though they
	// collapsed to one act Bool for keying.
	gotActors := map[string]bool{}
	for _, c := range s.ConstraintByName {
		gotActors[c.Actor] = true
	}
	if !gotActors["the_server"] || !gotActors["the server"] {
		t.Errorf("stored Constraints must retain BOTH verbatim actors; got %v", gotActors)
	}
}

// TestLowerDistinctActorsStayDistinct is the FOLD B precision control: two
// genuinely-different actors on the SAME action + opposing kind must NOT collide
// — separator/case normalization joins only actors that are LITERALLY the same
// surface, never two different names. "the server" and "the client" differ in a
// CONTENT token, so they key to DISTINCT act_ Bools and the script stays SAT (no
// false contradiction).
func TestLowerDistinctActorsStayDistinct(t *testing.T) {
	distinct := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, EndLine: 1,
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindObligation, Actor: "the server", Action: "issue token"},
			}},
		{Hash: "p2", StartLine: 3, EndLine: 3,
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "the client", Action: "issue token"},
			}},
	}
	s := Lower(distinct)
	if got := strings.Count(s.Source, "declare-fun act_"); got != 2 {
		t.Errorf("distinct actors must stay separate (0 FP): expected 2 act_ Bools, got %d in:\n%s", got, s.Source)
	}
	if status := runZ3Status(t, s.Source); status != "sat" {
		t.Errorf("genuinely-different actors on same action must stay SAT (no false contradiction); got %q for:\n%s", status, s.Source)
	}
}

// TestExpectedDecisionsMatchesEchoCount locks the manifest invariant the repair
// engine's solve-soundness reconciliation depends on: Script.ExpectedDecisions
// equals the number of (check-sat) blocks emitted, which equals the number of
// labeled (echo "<<CHECK:...>>") sentinels. It is checked across a spread of
// shapes — including a script that simultaneously emits a multi-antecedent pair
// probe, a permission collision probe (which contributes TWO sub-checks), and a
// value-domain ratio probe — so the count covers every emission site.
func TestExpectedDecisionsMatchesEchoCount(t *testing.T) {
	cases := []struct {
		name       string
		paragraphs []dsl.Paragraph
	}{
		{
			name:       "empty",
			paragraphs: nil,
		},
		{
			name: "unconditional only",
			paragraphs: []dsl.Paragraph{
				{Hash: "p1", StartLine: 1, Constraints: []dsl.Constraint{
					{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "issue_token"}}},
			},
		},
		{
			name: "multi-antecedent pair probe",
			paragraphs: []dsl.Paragraph{
				{Hash: "p1", StartLine: 1, Constraints: []dsl.Constraint{
					{ID: "p1:0", Kind: dsl.KindObligation, Actor: "ctl", Action: "release the lock",
						When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}}},
				{Hash: "p2", StartLine: 3, Constraints: []dsl.Constraint{
					{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "ctl", Action: "release the lock",
						When: &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "maintenance"}}}},
			},
		},
		{
			// One script that fires the surviving probe families at once: a
			// multi-antecedent obligation/prohibition pair and a value-domain ratio
			// probe. The permission+prohibition pair (p3/p4) emits NO probe (the
			// permission-collision class was reversed) — the echo/check-sat recount
			// stays self-consistent regardless.
			name: "pair + permission (no probe) + domain ratio",
			paragraphs: []dsl.Paragraph{
				// Multi-antecedent pair probe on "release the lock".
				{Hash: "p1", StartLine: 1, Constraints: []dsl.Constraint{
					{ID: "p1:0", Kind: dsl.KindObligation, Actor: "ctl", Action: "release the lock",
						When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}}},
				{Hash: "p2", StartLine: 3, Constraints: []dsl.Constraint{
					{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "ctl", Action: "release the lock",
						When: &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "maintenance"}}}},
				// permission + prohibition on "open the gate" — NO probe (reversed).
				{Hash: "p3", StartLine: 5, Constraints: []dsl.Constraint{
					{ID: "p3:0", Kind: dsl.KindPermission, Actor: "gw", Action: "open the gate",
						When: &dsl.Condition{Variable: "tier", Op: dsl.OpEq, Value: "gold"}}}},
				{Hash: "p4", StartLine: 7, Constraints: []dsl.Constraint{
					{ID: "p4:0", Kind: dsl.KindProhibition, Actor: "gw", Action: "open the gate",
						When: &dsl.Condition{Variable: "phase", Op: dsl.OpEq, Value: "lockdown"}}}},
				// Value-domain ratio probe on quantity "default" vs "Max".
				{Hash: "p5", StartLine: 9, Constraints: []dsl.Constraint{
					{ID: "p5:0", Kind: dsl.KindValueDomain,
						Bound: &dsl.DomainBound{Var: "default", Op: dsl.OpLe, Value: "3/4·Max"}}}},
				{Hash: "p6", StartLine: 11, Constraints: []dsl.Constraint{
					{ID: "p6:0", Kind: dsl.KindValueDomain,
						Bound: &dsl.DomainBound{Var: "default", Op: dsl.OpEq, Value: "1·Max"}}}},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := Lower(tc.paragraphs)
			echoCount := strings.Count(s.Source, "(echo \"<<CHECK:")
			checkSatCount := strings.Count(s.Source, "(check-sat)")
			if s.ExpectedDecisions != echoCount {
				t.Errorf("ExpectedDecisions = %d, want echo count %d for:\n%s",
					s.ExpectedDecisions, echoCount, s.Source)
			}
			if s.ExpectedDecisions != checkSatCount {
				t.Errorf("ExpectedDecisions = %d, want (check-sat) count %d for:\n%s",
					s.ExpectedDecisions, checkSatCount, s.Source)
			}
		})
	}
}

// TestExpectedDecisionsCombinedScriptCovers asserts the rich combined script
// actually exercises the surviving probe families (so the count test above is not
// vacuously covering them), and pins the expected total: 1 unconditional + 4
// per-antecedent blocks (role, mode, tier, phase) + 1 pair probe + 1 domain
// ratio probe = 7. The permission+prohibition pair (p3/p4) emits NO probe — the
// permission-collision class was reversed (certified clean).
func TestExpectedDecisionsCombinedScriptCovers(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindObligation, Actor: "ctl", Action: "release the lock",
				When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}}},
		{Hash: "p2", StartLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "ctl", Action: "release the lock",
				When: &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "maintenance"}}}},
		{Hash: "p3", StartLine: 5, Constraints: []dsl.Constraint{
			{ID: "p3:0", Kind: dsl.KindPermission, Actor: "gw", Action: "open the gate",
				When: &dsl.Condition{Variable: "tier", Op: dsl.OpEq, Value: "gold"}}}},
		{Hash: "p4", StartLine: 7, Constraints: []dsl.Constraint{
			{ID: "p4:0", Kind: dsl.KindProhibition, Actor: "gw", Action: "open the gate",
				When: &dsl.Condition{Variable: "phase", Op: dsl.OpEq, Value: "lockdown"}}}},
		{Hash: "p5", StartLine: 9, Constraints: []dsl.Constraint{
			{ID: "p5:0", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "default", Op: dsl.OpLe, Value: "3/4·Max"}}}},
		{Hash: "p6", StartLine: 11, Constraints: []dsl.Constraint{
			{ID: "p6:0", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "default", Op: dsl.OpEq, Value: "1·Max"}}}},
	}
	s := Lower(paragraphs)

	pairLabel := "<<CHECK:" + PairLabel(constraintName("p1:0"), constraintName("p2:0")) + ">>"
	if !strings.Contains(s.Source, pairLabel) {
		t.Errorf("expected a multi-antecedent pair probe (%s) in:\n%s", pairLabel, s.Source)
	}
	// The permission+prohibition pair must emit NO permission collision probe
	// (reversed class).
	if strings.Contains(s.Source, "<<CHECK:perm|") {
		t.Errorf("permission+prohibition must emit NO perm probe (reversed class) in:\n%s", s.Source)
	}
	domainLabel := "<<CHECK:" + DomainLabel(constraintName("p5:0"), constraintName("p6:0")) + ">>"
	if !strings.Contains(s.Source, domainLabel) {
		t.Errorf("expected a value-domain ratio probe (%s) in:\n%s", domainLabel, s.Source)
	}
	if s.ExpectedDecisions != 7 {
		t.Errorf("ExpectedDecisions = %d, want 7 (1 unconditional + 4 antecedent + 1 pair + 1 domain) for:\n%s",
			s.ExpectedDecisions, s.Source)
	}
}

func TestSanitizeName(t *testing.T) {
	// The 'n' prefix is added only when the entire input starts with a digit.
	// Mid-string digits are passed through unchanged (other than non-alnum
	// surrounding chars being mapped to '_').
	cases := []struct{ in, want string }{
		{"C:p1:0", "C_p1_0"},
		{"abc", "abc"},
		{"1foo", "n1foo"},
		{"a-b.c", "a_b_c"},
		{"", "x"},
	}
	for _, c := range cases {
		if got := sanitizeName(c.in); got != c.want {
			t.Errorf("sanitizeName(%q) = %q; want %q", c.in, got, c.want)
		}
	}
}

// TestLowerOnlyIfRegistersTwoSignedActs proves the core only-if mechanic
// (design resolutions 1 & 3): a conditional OnlyIf obligation registers a SECOND
// signed-act ref — the contrapositive — on the SAME act Bool, with the antecedent
// OP-FLIPPED (negateOp) and the asserted sense INVERTED relative to the forward
// ref, and with isProhibition=false (the Kind discriminator retained on the ref).
func TestLowerOnlyIfRegistersTwoSignedActs(t *testing.T) {
	st := newLoweringState()
	st.addConstraint(dsl.Constraint{
		ID: "p1:0", Kind: dsl.KindObligation, Actor: "server", Action: "respond",
		When: &dsl.Condition{Variable: "want_reply", Op: dsl.OpEq, Value: "true"}, OnlyIf: true,
	})
	if len(st.signedActs) != 2 {
		t.Fatalf("an OnlyIf obligation must register exactly two signed-act refs (forward + contrapositive); got %d: %+v", len(st.signedActs), st.signedActs)
	}
	fwd, contra := st.signedActs[0], st.signedActs[1]

	// Same act Bool — the contrapositive negates the SAME act.
	if fwd.actName != contra.actName {
		t.Errorf("forward and contrapositive must share one act Bool; got %q vs %q", fwd.actName, contra.actName)
	}
	// Both cite the owning constraint id (so the self-pair guard can suppress them).
	if fwd.id != "p1:0" || contra.id != "p1:0" {
		t.Errorf("both refs must cite id p1:0; got %q / %q", fwd.id, contra.id)
	}
	// Inverted sense.
	if fwd.assertedTrue == contra.assertedTrue {
		t.Errorf("contrapositive sense must be INVERTED relative to the forward ref; both %v", fwd.assertedTrue)
	}
	// Op-flipped antecedent: forward is ==, contrapositive is != on the same var/value.
	if contra.cond.Variable != "want_reply" || contra.cond.Value != "true" {
		t.Errorf("contrapositive must keep the same variable/value; got %+v", contra.cond)
	}
	if contra.cond.Op != dsl.OpNe {
		t.Errorf("contrapositive op must be the negation of == (i.e. !=); got %q", contra.cond.Op)
	}
	if contra.condSig == fwd.condSig {
		t.Errorf("contrapositive condSig must differ from the forward (op-flipped); both %q", contra.condSig)
	}
	// Resolution 3: the contrapositive is NOT a literal prohibition.
	if contra.isProhibition {
		t.Errorf("contrapositive must carry isProhibition=false (resolution 3); got true")
	}
}

// TestNegateOp pins the op-flip truth table (design resolution 1):
// ==↔!=, <↔>=, <=↔>, >↔<=, >=↔<.
func TestNegateOp(t *testing.T) {
	cases := []struct{ in, want dsl.Op }{
		{dsl.OpEq, dsl.OpNe}, {dsl.OpNe, dsl.OpEq},
		{dsl.OpLt, dsl.OpGe}, {dsl.OpGe, dsl.OpLt},
		{dsl.OpLe, dsl.OpGt}, {dsl.OpGt, dsl.OpLe},
	}
	for _, c := range cases {
		if got := negateOp(c.in); got != c.want {
			t.Errorf("negateOp(%q) = %q; want %q", c.in, got, c.want)
		}
		// Involutive: negating twice returns the original.
		if got := negateOp(negateOp(c.in)); got != c.in {
			t.Errorf("negateOp is not involutive on %q: got %q", c.in, got)
		}
	}
}

// TestLowerLoneOnlyIfFormsNoReportedContradiction is the NAMED self-pairing
// tripwire (design resolution 2): a lone OnlyIf obligation registers a forward
// ref {act,+,C} and a contrapositive {act,−,¬C} that satisfy the opposite-sense
// + different-antecedent pairing predicate — but share an id, so the ra.id==rb.id
// guard suppresses the self-pair STRUCTURALLY. No pair-probe CHECK block is
// emitted and the script stays SAT.
func TestLowerLoneOnlyIfFormsNoReportedContradiction(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindObligation, Actor: "server", Action: "respond",
				When: &dsl.Condition{Variable: "want_reply", Op: dsl.OpEq, Value: "true"}, OnlyIf: true}}},
	}
	s := Lower(paragraphs)
	if strings.Contains(s.Source, "<<CHECK:"+CheckLabelPairPrefix+"|") {
		t.Errorf("a lone OnlyIf obligation must emit NO pair probe (self-pair suppressed):\n%s", s.Source)
	}
	if status := runZ3Status(t, s.Source); status != "sat" {
		t.Errorf("a lone OnlyIf obligation must stay SAT; got %q for:\n%s", status, s.Source)
	}
}

// TestLowerOnlyIfFormsNoPermissionProbe pins that an OnlyIf obligation alongside
// a permission on the same act forms NO permission collision probe. Post the
// permission-collision reversal NO permission probe is ever emitted for any
// shape, so this holds unconditionally; the script stays SAT.
func TestLowerOnlyIfFormsNoPermissionProbe(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindObligation, Actor: "server", Action: "respond",
				When: &dsl.Condition{Variable: "want_reply", Op: dsl.OpEq, Value: "true"}, OnlyIf: true}}},
		{Hash: "p2", StartLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindPermission, Actor: "server", Action: "respond",
				When: &dsl.Condition{Variable: "want_reply", Op: dsl.OpNe, Value: "true"}}}},
	}
	s := Lower(paragraphs)
	if strings.Contains(s.Source, "<<CHECK:perm|") {
		t.Errorf("an OnlyIf obligation must form NO permission probe (resolution 3):\n%s", s.Source)
	}
	if status := runZ3Status(t, s.Source); status != "sat" {
		t.Errorf("OnlyIf obligation + permission must stay SAT; got %q for:\n%s", status, s.Source)
	}
}

// TestSelfPairGuardSuppressesOnlySameID proves the ra.id==rb.id self-pair guard
// (design resolution 2) is SURGICAL: it suppresses ONLY the forward-vs-
// contrapositive self-pair (two refs sharing one id) and never a legitimate
// CROSS-id pair. This is the regression fence for the prior flavors: the guard
// was added for the only-if capability, and a guard that keyed on anything
// coarser than the constraint id could silently drop a genuine two-paragraph
// obligation/prohibition conflict (the multi_antecedent flavor's bread and
// butter). Here a NON-only-if obligation and prohibition on the same act under
// different antecedents — exactly the pre-existing multi-antecedent shape, with
// DISTINCT ids — must STILL emit its pair probe and solve UNSAT-reachable (SAT
// probe = reported contradiction), proving the guard did not regress it.
func TestSelfPairGuardSuppressesOnlySameID(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindObligation, Actor: "ctl", Action: "release the lock",
				When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}}},
		{Hash: "p2", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "ctl", Action: "release the lock",
				When: &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "maintenance"}}}},
	}
	s := Lower(paragraphs)
	// The cross-id pair (distinct p1:0 / p2:0) must STILL be probed — the guard
	// only fires on ra.id == rb.id.
	wantLabel := "<<CHECK:" + PairLabel("C_p1_0", "C_p2_0") + ">>"
	if got := strings.Count(s.Source, wantLabel); got != 1 {
		t.Errorf("self-pair guard wrongly suppressed a legitimate CROSS-id pair: expected one probe %q, got %d in:\n%s", wantLabel, got, s.Source)
	}
	// And the genuine conflict is reachable (role==admin ∧ mode==maintenance), so
	// the probe is SAT — a reported contradiction. A guard that over-suppressed
	// would leave this UNSAT (no probe) and silently drop the defect.
	if status := runZ3Status(t, s.Source); status != "sat" {
		t.Errorf("the cross-id conflict must stay reachable (probe SAT); got %q for:\n%s", status, s.Source)
	}
}

// TestSelfPairGuardNoEffectAbsentOnlyIf proves the guard is INERT on the prior
// flavors' encoding: WITHOUT any OnlyIf tag, each obligation/prohibition
// registers exactly ONE signed-act ref, so no two refs ever share an id and the
// ra.id==rb.id guard can never fire. The script a plain (non-only-if) spec
// lowers to is therefore byte-identical to what it lowered to before the guard
// existed — the guard adds no probe and removes none. This pins that the
// capability's structural addition cannot perturb the 13 pre-existing flavors.
func TestSelfPairGuardNoEffectAbsentOnlyIf(t *testing.T) {
	st := newLoweringState()
	st.addConstraint(dsl.Constraint{
		ID: "p1:0", Kind: dsl.KindObligation, Actor: "ctl", Action: "release the lock",
		When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"},
	})
	st.addConstraint(dsl.Constraint{
		ID: "p2:0", Kind: dsl.KindProhibition, Actor: "ctl", Action: "release the lock",
		When: &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "maintenance"},
	})
	// No OnlyIf anywhere: exactly two signed-act refs, with DISTINCT ids — so the
	// same-id guard has nothing to suppress.
	if len(st.signedActs) != 2 {
		t.Fatalf("two plain conditional constraints must register exactly two signed-act refs; got %d", len(st.signedActs))
	}
	if st.signedActs[0].id == st.signedActs[1].id {
		t.Errorf("plain conditionals must carry DISTINCT ids (no contrapositive self-ref); both %q", st.signedActs[0].id)
	}
}

// TestNegateOpDelegatesToDSL is the anti-divergence gate: lower's
// unexported negateOp now delegates to dsl.NegateOp, so the only_if contrapositive
// and the scope_antecedent repair share ONE truth table. This asserts the two are
// byte-identical across every op (including a non-enum op, returned unchanged) so a
// future edit to either cannot silently split them.
func TestNegateOpDelegatesToDSL(t *testing.T) {
	for _, op := range []dsl.Op{dsl.OpEq, dsl.OpNe, dsl.OpLt, dsl.OpLe, dsl.OpGt, dsl.OpGe, dsl.Op("bogus")} {
		if negateOp(op) != dsl.NegateOp(op) {
			t.Errorf("negateOp(%q)=%q diverged from dsl.NegateOp(%q)=%q", op, negateOp(op), op, dsl.NegateOp(op))
		}
	}
}

// TestWhenAllSigOrderIndependent is the antecedent-identity gate for conjunctive
// antecedents: a WhenAll signature MUST be canonical and
// order-independent so [A,B] and [B,A] are one antecedent. Without it the
// interpret/gauntlet probers would double-count logically-identical conjunctions.
func TestWhenAllSigOrderIndependent(t *testing.T) {
	a := dsl.Condition{Variable: "object_size", Op: dsl.OpLt, Value: "1048576"}
	b := dsl.Condition{Variable: "cache_control", Op: dsl.OpNe, Value: "no_store"}

	ab := whenAllSig([]dsl.Condition{a, b})
	ba := whenAllSig([]dsl.Condition{b, a})
	if ab != ba {
		t.Fatalf("whenAllSig is order-DEPENDENT: [A,B]=%q != [B,A]=%q", ab, ba)
	}

	// Order-independence must hold across permutations of >2 atoms too.
	c := dsl.Condition{Variable: "region", Op: dsl.OpEq, Value: "us"}
	abc := whenAllSig([]dsl.Condition{a, b, c})
	cba := whenAllSig([]dsl.Condition{c, b, a})
	bac := whenAllSig([]dsl.Condition{b, a, c})
	if abc != cba || abc != bac {
		t.Fatalf("whenAllSig not order-independent over 3 atoms: %q / %q / %q", abc, cba, bac)
	}
}

// TestWhenAllSigDistinctConjunctionsDiffer asserts the signature DISCRIMINATES:
// conjunctions that differ in any atom (variable, op, or value) — or in
// cardinality — must produce distinct signatures, or the prober would conflate
// genuinely different antecedents.
func TestWhenAllSigDistinctConjunctionsDiffer(t *testing.T) {
	a := dsl.Condition{Variable: "object_size", Op: dsl.OpLt, Value: "1048576"}
	b := dsl.Condition{Variable: "cache_control", Op: dsl.OpNe, Value: "no_store"}
	// b' differs from b only in op (== vs !=).
	bEq := dsl.Condition{Variable: "cache_control", Op: dsl.OpEq, Value: "no_store"}

	base := whenAllSig([]dsl.Condition{a, b})
	cases := map[string]string{
		"op differs":       whenAllSig([]dsl.Condition{a, bEq}),
		"value differs":    whenAllSig([]dsl.Condition{a, {Variable: "cache_control", Op: dsl.OpNe, Value: "private"}}),
		"variable differs": whenAllSig([]dsl.Condition{a, {Variable: "etag", Op: dsl.OpNe, Value: "no_store"}}),
		"cardinality (1)":  whenAllSig([]dsl.Condition{a}),
		"cardinality (3)":  whenAllSig([]dsl.Condition{a, b, bEq}),
	}
	for name, sig := range cases {
		if sig == base {
			t.Errorf("whenAllSig failed to discriminate (%s): both = %q", name, sig)
		}
	}
}

// TestWhenAllSigSingleElementContract pins the single-element contract:
// a 1-atom WhenAll signature equals conditionSig of that atom. The dsl
// boundary (NormalizeWhenAll) collapses a 1-element WhenAll back into a single
// When, so a 1-atom conjunction and the equivalent single When MUST key the same
// antecedent slot — this is what guarantees they do.
func TestWhenAllSigSingleElementContract(t *testing.T) {
	a := dsl.Condition{Variable: "object_size", Op: dsl.OpLt, Value: "1048576"}
	if got, want := whenAllSig([]dsl.Condition{a}), conditionSig(a); got != want {
		t.Errorf("single-element whenAllSig=%q; want conditionSig=%q", got, want)
	}
	if got := whenAllSig(nil); got != "" {
		t.Errorf("empty whenAllSig=%q; want \"\"", got)
	}
}
