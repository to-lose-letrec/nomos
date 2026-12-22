package defect

import (
	"context"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

func TestClassifyContradictionFromUnsatCore(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{
			Hash: "p1", StartLine: 1, EndLine: 1,
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "issue_token"},
			},
		},
		{
			Hash: "p2", StartLine: 3, EndLine: 3,
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "system", Action: "issue_token"},
			},
		},
	}
	doc := dsl.Document{Paragraphs: paragraphs}
	script := lower.Lower(paragraphs)
	// Synthesize a solver result naming both constraints in the core.
	result := solve.Result{
		Status: solve.StatusUnsat,
		UnsatCore: []string{
			lookupNameForConstraint(t, script, "p1:0"),
			lookupNameForConstraint(t, script, "p2:0"),
		},
	}
	defects := Classify(doc, result, script)
	if len(defects) != 1 {
		t.Fatalf("expected 1 defect, got %d: %+v", len(defects), defects)
	}
	d := defects[0]
	if d.Kind != KindContradiction {
		t.Errorf("kind = %q, want %q", d.Kind, KindContradiction)
	}
	if len(d.ParagraphHashes) != 2 {
		t.Errorf("expected 2 paragraph hashes, got %v", d.ParagraphHashes)
	}
	if len(d.ConstraintIDs) != 2 {
		t.Errorf("expected 2 constraint ids, got %v", d.ConstraintIDs)
	}
	if !strings.Contains(d.Explanation, "p1:0") || !strings.Contains(d.Explanation, "p2:0") {
		t.Errorf("explanation should mention both constraint ids, got %q", d.Explanation)
	}
}

func TestClassifyContradictionSingleCoreMixedAntecedents(t *testing.T) {
	// Mirrors testdata/contradiction-mutual-exclusion.md: an unconditional
	// prohibition on "delete" is jointly unsatisfiable with a "when age >
	// 90, delete" obligation. The two constraints carry different
	// antecedents (none vs record_age>90) but form ONE unsat core, hence
	// ONE contradiction — not one defect per antecedent group.
	paragraphs := []dsl.Paragraph{
		{
			Hash: "p1", StartLine: 3, EndLine: 3,
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindProhibition, Actor: "system", Action: "delete record"},
			},
		},
		{
			Hash: "p2", StartLine: 5, EndLine: 5,
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindObligation, Actor: "system", Action: "delete record",
					When: &dsl.Condition{Variable: "record_age", Op: dsl.OpGt, Value: "90"}},
			},
		},
	}
	doc := dsl.Document{Paragraphs: paragraphs}
	script := lower.Lower(paragraphs)
	result := solve.Result{
		Status: solve.StatusUnsat,
		UnsatCore: []string{
			lookupNameForConstraint(t, script, "p1:0"),
			lookupNameForConstraint(t, script, "p2:0"),
		},
	}
	var contradictions []Defect
	for _, d := range Classify(doc, result, script) {
		if d.Kind == KindContradiction {
			contradictions = append(contradictions, d)
		}
	}
	if len(contradictions) != 1 {
		t.Fatalf("expected 1 contradiction for one unsat core, got %d: %+v", len(contradictions), contradictions)
	}
	if len(contradictions[0].ConstraintIDs) != 2 {
		t.Errorf("expected both constraints cited in the single defect, got %v", contradictions[0].ConstraintIDs)
	}
}

func TestClassifyContradictionsPerBlock(t *testing.T) {
	// Two INDEPENDENT contradictions under different antecedents form two
	// separate check-sat blocks. Each UNSAT block is a distinct
	// contradiction and must be reported separately — not merged into one
	// (the union-merge overfit) nor split further.
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindObligation, Actor: "ctl", Action: "hold red",
				When: &dsl.Condition{Variable: "emergency", Op: dsl.OpEq, Value: "active"}}}},
		{Hash: "p2", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "ctl", Action: "hold red",
				When: &dsl.Condition{Variable: "emergency", Op: dsl.OpEq, Value: "active"}}}},
		{Hash: "p3", StartLine: 5, EndLine: 5, Constraints: []dsl.Constraint{
			{ID: "p3:0", Kind: dsl.KindObligation, Actor: "ctl", Action: "flash",
				When: &dsl.Condition{Variable: "power", Op: dsl.OpEq, Value: "degraded"}}}},
		{Hash: "p4", StartLine: 7, EndLine: 7, Constraints: []dsl.Constraint{
			{ID: "p4:0", Kind: dsl.KindProhibition, Actor: "ctl", Action: "flash",
				When: &dsl.Condition{Variable: "power", Op: dsl.OpEq, Value: "degraded"}}}},
	}
	doc := dsl.Document{Paragraphs: paragraphs}
	result := solve.Result{
		Status: solve.StatusUnsat,
		CoreBlocks: []solve.CoreBlock{
			{Label: "emergency == active", Names: []string{"c_p1_0", "c_p2_0"}},
			{Label: "power == degraded", Names: []string{"c_p3_0", "c_p4_0"}},
		},
	}
	script := lower.Script{ConstraintByName: map[string]dsl.Constraint{
		"c_p1_0": paragraphs[0].Constraints[0],
		"c_p2_0": paragraphs[1].Constraints[0],
		"c_p3_0": paragraphs[2].Constraints[0],
		"c_p4_0": paragraphs[3].Constraints[0],
	}}
	var contradictions []Defect
	for _, d := range classifyContradictions(doc, result, script) {
		if d.Kind == KindContradiction {
			contradictions = append(contradictions, d)
		}
	}
	if len(contradictions) != 2 {
		t.Fatalf("two independent unsat blocks should yield 2 contradictions, got %d: %+v", len(contradictions), contradictions)
	}
}

func TestClassifyContradictionDedupesIdenticalBlocks(t *testing.T) {
	// The same unconditional contradiction resurfaces in the unconditional
	// block AND every antecedent push block (each push is a superset). With
	// identical resolved-constraint sets, it is ONE finding.
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "issue_token"}}},
		{Hash: "p2", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "system", Action: "issue_token"}}},
	}
	doc := dsl.Document{Paragraphs: paragraphs}
	result := solve.Result{
		Status: solve.StatusUnsat,
		CoreBlocks: []solve.CoreBlock{
			{Label: "unconditional", Names: []string{"c_p1_0", "c_p2_0"}},
			{Label: "x == 1", Names: []string{"c_p2_0", "c_p1_0"}}, // same set, different order
		},
	}
	script := lower.Script{ConstraintByName: map[string]dsl.Constraint{
		"c_p1_0": paragraphs[0].Constraints[0],
		"c_p2_0": paragraphs[1].Constraints[0],
	}}
	var n int
	for _, d := range classifyContradictions(doc, result, script) {
		if d.Kind == KindContradiction {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("identical-set blocks should dedupe to 1 contradiction, got %d", n)
	}
}

// TestClassifyPairContradictionFromSatProbe: a multi-antecedent contradiction
// (obligation when A, prohibition when B, same actor + act, A != B jointly
// satisfiable) surfaces through a SAT pair probe even though the overall solve
// Status is SAT. The reported defect cites BOTH paragraphs and BOTH conditions.
func TestClassifyPairContradictionFromSatProbe(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{Hash: "pa", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{
			{ID: "pa:0", Kind: dsl.KindObligation, Actor: "ctl", Action: "release the lock",
				When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}}}},
		{Hash: "pb", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{
			{ID: "pb:0", Kind: dsl.KindProhibition, Actor: "ctl", Action: "release the lock",
				When: &dsl.Condition{Variable: "mode", Op: dsl.OpEq, Value: "maintenance"}}}},
	}
	doc := dsl.Document{Paragraphs: paragraphs}
	n1, n2 := "C_pa_0", "C_pb_0"
	result := solve.Result{
		Status:     solve.StatusSat,
		PairProbes: []solve.PairProbe{{Label: lower.PairLabel(n1, n2), Sat: true}},
	}
	script := lower.Script{ConstraintByName: map[string]dsl.Constraint{
		n1: paragraphs[0].Constraints[0],
		n2: paragraphs[1].Constraints[0],
	}}
	defects := Classify(doc, result, script)
	var c *Defect
	for i := range defects {
		if defects[i].Kind == KindContradiction {
			c = &defects[i]
		}
	}
	if c == nil {
		t.Fatalf("SAT pair probe must yield a contradiction, got %+v", defects)
	}
	if len(c.ParagraphHashes) != 2 {
		t.Errorf("multi-antecedent defect must cite both paragraphs, got %v", c.ParagraphHashes)
	}
	if !strings.Contains(c.Explanation, "role == admin") || !strings.Contains(c.Explanation, "mode == maintenance") {
		t.Errorf("explanation must cite BOTH conditions A and B, got %q", c.Explanation)
	}
}

// TestClassifyPairProbeUnsatIsNotAContradiction: an UNSAT pair probe means the
// two antecedents are mutually exclusive (e.g. state == open vs state ==
// closed) — the rules never co-apply, so NO defect is reported. This is the
// precision gate that keeps the mutually-exclusive-antecedent control at 0 FP.
func TestClassifyPairProbeUnsatIsNotAContradiction(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{Hash: "pa", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{
			{ID: "pa:0", Kind: dsl.KindObligation, Actor: "ctl", Action: "open the gate",
				When: &dsl.Condition{Variable: "state", Op: dsl.OpEq, Value: "open"}}}},
		{Hash: "pb", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{
			{ID: "pb:0", Kind: dsl.KindProhibition, Actor: "ctl", Action: "open the gate",
				When: &dsl.Condition{Variable: "state", Op: dsl.OpEq, Value: "closed"}}}},
	}
	doc := dsl.Document{Paragraphs: paragraphs}
	n1, n2 := "C_pa_0", "C_pb_0"
	result := solve.Result{
		Status:     solve.StatusSat,
		PairProbes: []solve.PairProbe{{Label: lower.PairLabel(n1, n2), Sat: false}},
	}
	script := lower.Script{ConstraintByName: map[string]dsl.Constraint{
		n1: paragraphs[0].Constraints[0],
		n2: paragraphs[1].Constraints[0],
	}}
	for _, d := range Classify(doc, result, script) {
		if d.Kind == KindContradiction {
			t.Fatalf("UNSAT pair probe (mutually-exclusive antecedents) must NOT yield a contradiction, got %+v", d)
		}
	}
}

// permProbeFixture builds the (doc, script) pair for a permission constraint
// and a prohibition constraint on the same actor+act, named the way the
// lowering names them (C_<para>_<idx>). Post the permission-collision reversal
// there is no perm probe verdict to supply — the shape is fed straight to
// Classify, which must return ZERO contradictions for it.
func permProbeFixture(permAction, prohibAction string, permWhen, prohibWhen *dsl.Condition) (dsl.Document, lower.Script, string, string) {
	paragraphs := []dsl.Paragraph{
		{Hash: "pp", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{
			{ID: "pp:0", Kind: dsl.KindPermission, Actor: "server", Action: permAction, When: permWhen}}},
		{Hash: "pq", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{
			{ID: "pq:0", Kind: dsl.KindProhibition, Actor: "server", Action: prohibAction, When: prohibWhen}}},
	}
	permName, prohibName := "C_pp_0", "C_pq_0"
	script := lower.Script{ConstraintByName: map[string]dsl.Constraint{
		permName:   paragraphs[0].Constraints[0],
		prohibName: paragraphs[1].Constraints[0],
	}}
	return dsl.Document{Paragraphs: paragraphs}, script, permName, prohibName
}

// TestClassifyPermissionYieldsNoContradiction is the REVERSAL guard at the defect
// layer: a permission and a prohibition on the SAME actor + act (the shape that
// used to be reported as a genuine permission contradiction) now yields ZERO
// KindContradiction. The permission-collision class was reversed (a permission is
// a liberty never violated by a co-applicable prohibition), and the perm probe /
// PermProbes plumbing was removed, so Classify simply never emits the verdict.
func TestClassifyPermissionYieldsNoContradiction(t *testing.T) {
	// Same actor+act, no guards (the unguarded baseline the reversal anchors on).
	doc, script, _, _ := permProbeFixture("split extensions", "split extensions", nil, nil)
	result := solve.Result{Status: solve.StatusSat}
	for _, d := range Classify(doc, result, script) {
		if d.Kind == KindContradiction {
			t.Errorf("permission+prohibition must yield ZERO contradictions (reversed class), got %+v", d)
		}
	}

	// Guarded co-satisfiable shape (the FP cause): distinct,
	// jointly-reachable guards. Also clean.
	docGuarded, scriptGuarded, _, _ := permProbeFixture(
		"split extensions", "split extensions",
		&dsl.Condition{Variable: "public", Op: dsl.OpEq, Value: "true"},
		&dsl.Condition{Variable: "no_store", Op: dsl.OpEq, Value: "true"},
	)
	for _, d := range Classify(docGuarded, solve.Result{Status: solve.StatusSat}, scriptGuarded) {
		if d.Kind == KindContradiction {
			t.Errorf("guarded co-satisfiable permission+prohibition must yield ZERO contradictions, got %+v", d)
		}
	}
}

// domainProbeFixture builds the (doc, script) pair for a value-domain ratio
// collision: a ceiling bound (default ≤ 0.75·Max) and an assignment (default ==
// Max) on the same quantity, named the way the lowering names them
// (C_<para>_<idx>). The DomainProbe verdict is supplied per test to exercise the
// Decided && !Sat gate.
func domainProbeFixture() (dsl.Document, lower.Script, string, string) {
	paragraphs := []dsl.Paragraph{
		{Hash: "pc", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{
			{ID: "pc:0", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "default", Op: dsl.OpLe, Value: "3/4*Max"}}}},
		{Hash: "pd", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{
			{ID: "pd:0", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "default", Op: dsl.OpEq, Value: "Max"}}}},
	}
	ceilingName, assignName := "C_pc_0", "C_pd_0"
	script := lower.Script{ConstraintByName: map[string]dsl.Constraint{
		ceilingName: paragraphs[0].Constraints[0],
		assignName:  paragraphs[1].Constraints[0],
	}}
	return dsl.Document{Paragraphs: paragraphs}, script, ceilingName, assignName
}

// TestClassifyDomainContradictionRatioPlant: the NDP ratio plant (a probe
// with Sat==false — the cleared ratio, the assignment, and the reachable-range
// guard are jointly UNSAT) yields exactly one KindContradiction citing both the
// ceiling and the assignment constraints verbatim through buildContradictionDefect.
func TestClassifyDomainContradictionRatioPlant(t *testing.T) {
	doc, script, ceilingName, assignName := domainProbeFixture()
	result := solve.Result{
		Status:       solve.StatusSat,
		DomainProbes: []solve.DomainProbe{{CeilingName: ceilingName, AssignName: assignName, Sat: false, Decided: true}},
	}
	var contradictions []Defect
	for _, d := range Classify(doc, result, script) {
		if d.Kind == KindContradiction {
			contradictions = append(contradictions, d)
		}
	}
	if len(contradictions) != 1 {
		t.Fatalf("genuine ratio plant must yield exactly one contradiction, got %d: %+v", len(contradictions), contradictions)
	}
	c := contradictions[0]
	if len(c.ParagraphHashes) != 2 {
		t.Errorf("defect must cite both paragraphs, got %v", c.ParagraphHashes)
	}
	if len(c.ConstraintIDs) != 2 {
		t.Errorf("defect must cite both constraints (ceiling + assignment), got %v", c.ConstraintIDs)
	}
	if !strings.Contains(c.Explanation, "pc:0") || !strings.Contains(c.Explanation, "pd:0") {
		t.Errorf("explanation must cite both constraint IDs verbatim, got %q", c.Explanation)
	}
}

// TestClassifyDomainControlsYieldZeroDefects: the ratio-SAT control (assignment
// fits under the ceiling, e.g. default == Max/2 or default exactly at the
// boundary) and the boundary control both present at the defect layer as a
// DomainProbe with Sat==true — the !Sat gate's condition fails, so zero defects.
// A Result with no DomainProbe at all (no candidate pair) likewise yields zero.
func TestClassifyDomainControlsYieldZeroDefects(t *testing.T) {
	docSat, scriptSat, ceilingName, assignName := domainProbeFixture()
	cases := []struct {
		name   string
		result solve.Result
	}{
		{"ratio-sat-control", solve.Result{
			Status:       solve.StatusSat,
			DomainProbes: []solve.DomainProbe{{CeilingName: ceilingName, AssignName: assignName, Sat: true, Decided: true}},
		}},
		// An UNDECIDED probe (unknown, or z3 killed before the verdict arrived)
		// carries the same Sat==false zero value as an observed UNSAT — the
		// Decided gate must keep it from laundering into a "proven" contradiction.
		{"undecided-probe", solve.Result{
			Status:       solve.StatusSat,
			DomainProbes: []solve.DomainProbe{{CeilingName: ceilingName, AssignName: assignName, Sat: false, Decided: false}},
		}},
		{"no-probe", solve.Result{Status: solve.StatusSat}},
	}
	for _, tc := range cases {
		for _, d := range Classify(docSat, tc.result, scriptSat) {
			if d.Kind == KindContradiction {
				t.Errorf("%s: must yield zero contradictions, got %+v", tc.name, d)
			}
		}
	}
}

// mandateProbeFixture builds the (doc, script) pair for a value-distinctness
// mandate collision: two obligations on the same actor+act mandating DISTINCT
// values for the same single-valued attribute (the tls13 alert-code shape),
// named the way the lowering names them (C_<para>_<idx>). The MandateProbe
// verdicts are supplied per test to exercise the
// Check1Decided && Check1Sat && Check2Decided && !Check2Sat gate.
func mandateProbeFixture() (dsl.Document, lower.Script, string, string) {
	guard := &dsl.Condition{Variable: "extension_misplaced", Op: dsl.OpEq, Value: "true"}
	paragraphs := []dsl.Paragraph{
		{Hash: "pm", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{
			{ID: "pm:0", Kind: dsl.KindObligation, Actor: "endpoint", Action: "abort the handshake",
				Mandate: &dsl.ValueMandate{Attribute: "alert", Value: "illegal_parameter"}, When: guard}}},
		{Hash: "pn", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{
			{ID: "pn:0", Kind: dsl.KindObligation, Actor: "endpoint", Action: "abort the handshake",
				Mandate: &dsl.ValueMandate{Attribute: "alert", Value: "unsupported_extension"}, When: guard}}},
	}
	name1, name2 := "C_pm_0", "C_pn_0"
	script := lower.Script{ConstraintByName: map[string]dsl.Constraint{
		name1: paragraphs[0].Constraints[0],
		name2: paragraphs[1].Constraints[0],
	}}
	return dsl.Document{Paragraphs: paragraphs}, script, name1, name2
}

// TestClassifyValueDistinctnessDecidedClashFires is the POSITIVE control for the
// two-check Decided gate: a probe whose BOTH sub-verdicts were definitively
// observed in the reportable shape (check-1 sat: triggers jointly reachable;
// check-2 unsat: the outcome pinned to two distinct values) yields exactly one
// KindContradiction citing both mandate constraints — pinning that the Decided
// gating costs recall ONLY on undecided verdicts, never on a proven clash.
func TestClassifyValueDistinctnessDecidedClashFires(t *testing.T) {
	doc, script, name1, name2 := mandateProbeFixture()
	result := solve.Result{
		Status: solve.StatusSat,
		MandateProbes: []solve.MandateProbe{{
			Name1: name1, Name2: name2,
			Check1Sat: true, Check1Decided: true,
			Check2Sat: false, Check2Decided: true,
		}},
	}
	var contradictions []Defect
	for _, d := range Classify(doc, result, script) {
		if d.Kind == KindContradiction {
			contradictions = append(contradictions, d)
		}
	}
	if len(contradictions) != 1 {
		t.Fatalf("definitively-observed mandate clash must yield exactly one contradiction, got %d: %+v", len(contradictions), contradictions)
	}
	c := contradictions[0]
	if len(c.ConstraintIDs) != 2 {
		t.Errorf("defect must cite both mandate constraints, got %v", c.ConstraintIDs)
	}
	if !strings.Contains(c.Explanation, "pm:0") || !strings.Contains(c.Explanation, "pn:0") {
		t.Errorf("explanation must cite both constraint IDs verbatim, got %q", c.Explanation)
	}
}

// TestClassifyValueDistinctnessSkipsUndecidedProbes is the classifier-literal
// no-launder control for the MANDATE probe (the mandate sibling of the
// undecided-probe case in TestClassifyDomainControlsYieldZeroDefects): a probe
// with ANY undecided sub-check must yield ZERO contradictions, even though its
// Sat fields sit at exactly the values the reportable shape carries. The
// check-2-undecided rows are the literal shapes a mid-stream kill (truncation
// after check-1's sat) and a check-2 `unknown` produce at the parse layer —
// Check2Sat's false zero value is indistinguishable from an observed UNSAT, so
// only Check2Decided=false keeps it from laundering into a "proven" clash.
func TestClassifyValueDistinctnessSkipsUndecidedProbes(t *testing.T) {
	doc, script, name1, name2 := mandateProbeFixture()
	cases := []struct {
		name  string
		probe solve.MandateProbe
	}{
		// z3 killed after check-1's sat (truncation), or check-2 `unknown`:
		// check-1 definitively reachable, check-2 never decided.
		{"check2-undecided-after-check1-sat", solve.MandateProbe{
			Name1: name1, Name2: name2,
			Check1Sat: true, Check1Decided: true,
			Check2Sat: false, Check2Decided: false,
		}},
		// check-1 `unknown` (or its block lost) with a definitive check-2 unsat:
		// reachability was never proven, so the clash world may be unreachable.
		{"check1-undecided-despite-check2-unsat", solve.MandateProbe{
			Name1: name1, Name2: name2,
			Check1Sat: false, Check1Decided: false,
			Check2Sat: false, Check2Decided: true,
		}},
		// Nothing decided at all (e.g. z3 died before either sub-check echoed).
		{"both-undecided", solve.MandateProbe{
			Name1: name1, Name2: name2,
		}},
	}
	for _, tc := range cases {
		result := solve.Result{Status: solve.StatusSat, MandateProbes: []solve.MandateProbe{tc.probe}}
		for _, d := range Classify(doc, result, script) {
			if d.Kind == KindContradiction {
				t.Errorf("%s: an undecided mandate probe must yield zero contradictions (recall cost, never a false positive), got %+v", tc.name, d)
			}
		}
	}
}

// TestClassifyDomainSingleVarThroughExistingCore verifies that no new
// classifier is needed for the single-variable domain clash (q ≥ 1 ∧ q ≤ 0,
// the pkix-serial 0-boundary case). Such a clash lands in the unconditional
// check-sat and surfaces as an ordinary UNSAT core — so a solve.Result shaped
// like the single-variable unconditional clash (Status UNSAT, both domain-bound constraint
// names in the core, NO DomainProbe) yields exactly one KindContradiction
// through the EXISTING classifyContradictions path, with classifyDomainContradictions
// contributing nothing (it returns early on the empty DomainProbes).
func TestClassifyDomainSingleVarThroughExistingCore(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{Hash: "pa", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{
			{ID: "pa:0", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "serialNumber", Op: dsl.OpGe, Value: "1"}}}},
		{Hash: "pb", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{
			{ID: "pb:0", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "serial", Op: dsl.OpLe, Value: "0"}}}},
	}
	doc := dsl.Document{Paragraphs: paragraphs}
	n1, n2 := "C_pa_0", "C_pb_0"
	result := solve.Result{
		Status:    solve.StatusUnsat,
		UnsatCore: []string{n1, n2},
		// No DomainProbes: the single-var clash is an unconditional UNSAT core,
		// not a ratio probe.
	}
	script := lower.Script{ConstraintByName: map[string]dsl.Constraint{
		n1: paragraphs[0].Constraints[0],
		n2: paragraphs[1].Constraints[0],
	}}
	var contradictions []Defect
	for _, d := range Classify(doc, result, script) {
		if d.Kind == KindContradiction {
			contradictions = append(contradictions, d)
		}
	}
	if len(contradictions) != 1 {
		t.Fatalf("single-var domain clash must yield exactly one contradiction via the EXISTING core path, got %d: %+v", len(contradictions), contradictions)
	}
	c := contradictions[0]
	if len(c.ConstraintIDs) != 2 {
		t.Errorf("core contradiction must cite both domain constraints, got %v", c.ConstraintIDs)
	}
}

func TestClassifyNoDefectsWhenSat(t *testing.T) {
	doc := dsl.Document{}
	script := lower.Script{}
	result := solve.Result{Status: solve.StatusSat}
	if got := Classify(doc, result, script); len(got) != 0 {
		t.Errorf("expected no defects from SAT result, got %+v", got)
	}
}

func TestClassifyContradictionGroupedByAntecedent(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{
			Hash: "p1", StartLine: 1, EndLine: 1,
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "log",
					When: &dsl.Condition{Variable: "signed_in", Op: dsl.OpEq, Value: "true"}},
			},
		},
		{
			Hash: "p2", StartLine: 3, EndLine: 3,
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "system", Action: "log",
					When: &dsl.Condition{Variable: "signed_in", Op: dsl.OpEq, Value: "true"}},
			},
		},
	}
	doc := dsl.Document{Paragraphs: paragraphs}
	script := lower.Lower(paragraphs)
	result := solve.Result{
		Status: solve.StatusUnsat,
		UnsatCore: []string{
			lookupNameForConstraint(t, script, "p1:0"),
			lookupNameForConstraint(t, script, "p2:0"),
		},
	}
	defects := Classify(doc, result, script)
	// We expect exactly one contradiction (both constraints grouped under
	// the shared antecedent). The gap classifier may also fire on this
	// fixture because only one branch of `signed_in` is covered; filter to
	// contradictions before asserting the grouping property.
	var contradictions []Defect
	for _, d := range defects {
		if d.Kind == KindContradiction {
			contradictions = append(contradictions, d)
		}
	}
	if len(contradictions) != 1 {
		t.Fatalf("expected 1 contradiction (same antecedent group), got %d (full list: %+v)", len(contradictions), defects)
	}
	if !strings.Contains(contradictions[0].Explanation, "signed_in") {
		t.Errorf("explanation should cite the shared antecedent, got %q", contradictions[0].Explanation)
	}
	if len(contradictions[0].ConstraintIDs) != 2 {
		t.Errorf("expected 2 constraint ids in the grouped contradiction, got %v", contradictions[0].ConstraintIDs)
	}
}

// TestContradictionExplanationCitesOriginalActionSurfaces is the action-canonicalisation AUDIT
// INVARIANT. The stop-word-axis plant ("deny the request" obligation vs "deny
// request" prohibition under one antecedent) is now RECOVERED because
// dsl.CanonicalizeAction folds both surfaces onto one Bool in the collision key.
// But the operator must still see the REAL prose: the unsat-core explanation
// must cite the verbatim, ORIGINAL action strings — never the canonical form.
// This guards that canonicalization stayed confined to the collision key and did
// not leak into the stored Constraint or the rendered defect text.
func TestContradictionExplanationCitesOriginalActionSurfaces(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the recovered-contradiction explanation needs the live solver")
	}
	when := &dsl.Condition{Variable: "code_reused", Op: dsl.OpEq, Value: "true"}
	paragraphs := []dsl.Paragraph{
		{
			Hash: "p1", StartLine: 1, EndLine: 1,
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindObligation, Actor: "the authorization server",
					Action: "deny the request", When: when},
			},
		},
		{
			Hash: "p2", StartLine: 3, EndLine: 3,
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "the authorization server",
					Action: "deny request", When: when},
			},
		},
	}
	doc := dsl.Document{Paragraphs: paragraphs}
	script := lower.Lower(paragraphs)
	result, err := solve.Check(context.Background(), script, solve.Options{})
	if err != nil {
		t.Fatalf("solve error: %v", err)
	}
	if result.Status != solve.StatusUnsat {
		t.Fatalf("stop-word plant must solve UNSAT after canonicalization, got %s", result.Status)
	}

	var contradiction *Defect
	for _, d := range Classify(doc, result, script) {
		if d.Kind == KindContradiction {
			d := d
			contradiction = &d
			break
		}
	}
	if contradiction == nil {
		t.Fatal("expected a recovered contradiction defect, got none")
	}

	// Both ORIGINAL surfaces must appear verbatim in the explanation.
	if !strings.Contains(contradiction.Explanation, "deny the request") {
		t.Errorf("explanation must cite the original surface %q (the real prose), got %q",
			"deny the request", contradiction.Explanation)
	}
	if !strings.Contains(contradiction.Explanation, "deny request") {
		t.Errorf("explanation must cite the original surface %q (the real prose), got %q",
			"deny request", contradiction.Explanation)
	}
	// And the stored constraints must be UNTOUCHED by canonicalization.
	if got := paragraphs[0].Constraints[0].Action; got != "deny the request" {
		t.Errorf("stored Constraint.Action mutated by canonicalization: got %q, want %q", got, "deny the request")
	}
	if got := paragraphs[1].Constraints[0].Action; got != "deny request" {
		t.Errorf("stored Constraint.Action mutated by canonicalization: got %q, want %q", got, "deny request")
	}
}

func TestClassifyGap(t *testing.T) {
	// A lone-conditional gap is only flagged for a DEFINED state. Here the
	// "full" state is defined (entries > 1024), so the use-site obligation
	// gated on cache_state==full has a genuine undefined negative branch.
	paragraphs := []dsl.Paragraph{
		{
			Hash: "p1", StartLine: 1, EndLine: 1,
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "evict lru entry",
					When: &dsl.Condition{Variable: "cache_state", Op: dsl.OpEq, Value: "full"}},
			},
		},
		{
			Hash: "p2", StartLine: 3, EndLine: 3,
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindObligation, Actor: "cache", Action: "consider full when entries > 1024",
					When: &dsl.Condition{Variable: "cache_entries", Op: dsl.OpGt, Value: "1024"}},
			},
		},
	}
	doc := dsl.Document{Paragraphs: paragraphs}
	defects := classifyGaps(doc)
	if len(defects) != 1 {
		t.Fatalf("expected 1 gap defect, got %d: %+v", len(defects), defects)
	}
	if defects[0].Kind != KindGap {
		t.Errorf("kind = %q, want %q", defects[0].Kind, KindGap)
	}
	if !strings.Contains(defects[0].Explanation, "cache_state") {
		t.Errorf("explanation should mention the gap variable, got %q", defects[0].Explanation)
	}
}

func TestClassifyNoGapForBooleanBranch(t *testing.T) {
	// A boolean-valued guard never gaps: var==false has an IMPLICIT complement
	// (var==true), so the negative branch is covered by construction. Even when a
	// definitional constraint mentions "false" (making it a "defined term"), a
	// single var==false guard must NOT flag — the RFC 7233 whole-doc false positive
	// (content_range_valid==false etc.). See gapBooleanLiterals in defect.go.
	paragraphs := []dsl.Paragraph{
		{
			Hash: "p1", StartLine: 1, EndLine: 1,
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindProhibition, Actor: "recipient", Action: "recombine the ranges",
					When: &dsl.Condition{Variable: "content_range_valid", Op: dsl.OpEq, Value: "false"}},
			},
		},
		{
			// A definitional constraint whose action mentions "false" — this is what
			// made "false" a defined term and triggered the spurious gap pre-fix.
			Hash: "p2", StartLine: 3, EndLine: 3,
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindObligation, Actor: "server", Action: "evaluate the condition as false when the validator does not match",
					When: &dsl.Condition{Variable: "validator_match", Op: dsl.OpEq, Value: "false"}},
			},
		},
	}
	doc := dsl.Document{Paragraphs: paragraphs}
	for _, d := range classifyGaps(doc) {
		if d.Kind == KindGap {
			t.Errorf("a boolean-valued single-branch guard must not gap; got %q", d.Explanation)
		}
	}
}

func TestClassifyNoGapForUndefinedLoneConditional(t *testing.T) {
	// Policy: a lone conditional whose state is NOT defined
	// elsewhere is self-contained, not a gap. "notify when account
	// locked" with no definition of "locked" must not flag.
	paragraphs := []dsl.Paragraph{
		{
			Hash: "p1", StartLine: 1, EndLine: 1,
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "notify account owner by email",
					When: &dsl.Condition{Variable: "account_state", Op: dsl.OpEq, Value: "locked"}},
			},
		},
	}
	if got := classifyGaps(dsl.Document{Paragraphs: paragraphs}); len(got) != 0 {
		t.Errorf("undefined lone conditional should not flag a gap, got %+v", got)
	}
}

func TestClassifyGapSuppressedWhenVariableInContradiction(t *testing.T) {
	// state==active drives a contradiction (issue vs prohibit). The same
	// variable has a single signature, so classifyGaps would also flag it
	// — but that gap is fully redundant with the contradiction and must be
	// suppressed. An independent defined-state gap (cache_state==full,
	// with "full" defined in p4) must still surface.
	paragraphs := []dsl.Paragraph{
		{
			Hash: "p1", StartLine: 1, EndLine: 1,
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "issue_token",
					When: &dsl.Condition{Variable: "state", Op: dsl.OpEq, Value: "active"}},
			},
		},
		{
			Hash: "p2", StartLine: 3, EndLine: 3,
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "system", Action: "issue_token",
					When: &dsl.Condition{Variable: "state", Op: dsl.OpEq, Value: "active"}},
			},
		},
		{
			Hash: "p3", StartLine: 5, EndLine: 5,
			Constraints: []dsl.Constraint{
				{ID: "p3:0", Kind: dsl.KindObligation, Actor: "system", Action: "evict lru entry",
					When: &dsl.Condition{Variable: "cache_state", Op: dsl.OpEq, Value: "full"}},
			},
		},
		{
			Hash: "p4", StartLine: 7, EndLine: 7,
			Constraints: []dsl.Constraint{
				{ID: "p4:0", Kind: dsl.KindObligation, Actor: "cache", Action: "consider full when entries > 1024",
					When: &dsl.Condition{Variable: "cache_entries", Op: dsl.OpGt, Value: "1024"}},
			},
		},
	}
	doc := dsl.Document{Paragraphs: paragraphs}
	script := lower.Lower(paragraphs)
	result := solve.Result{
		Status: solve.StatusUnsat,
		UnsatCore: []string{
			lookupNameForConstraint(t, script, "p1:0"),
			lookupNameForConstraint(t, script, "p2:0"),
		},
	}
	defects := Classify(doc, result, script)

	var contradictions, gaps int
	for _, d := range defects {
		switch d.Kind {
		case KindContradiction:
			contradictions++
		case KindGap:
			gaps++
			if strings.Contains(d.Explanation, "\"state\"") {
				t.Errorf("gap on contradiction variable should be suppressed, got %q", d.Explanation)
			}
			if !strings.Contains(d.Explanation, "cache_state") {
				t.Errorf("surviving gap should be the independent cache_state one, got %q", d.Explanation)
			}
		}
	}
	if contradictions != 1 {
		t.Errorf("expected 1 contradiction, got %d", contradictions)
	}
	if gaps != 1 {
		t.Errorf("expected 1 surviving gap (cache_state), got %d", gaps)
	}
}

func TestClassifyGapSkipsDefinitionalConstraint(t *testing.T) {
	// Mirrors testdata/gap-undefined-condition.md: one paragraph USES a
	// defined state (evict when cache full), one DEFINES it (considered
	// full when entries > 1024). Only the use-site should seed a gap; the
	// definitional constraint (action restates its own condition) must not.
	paragraphs := []dsl.Paragraph{
		{
			Hash: "p1", StartLine: 3, EndLine: 3,
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "evict least-recently-used cache entry",
					When: &dsl.Condition{Variable: "cache_state", Op: dsl.OpEq, Value: "full"}},
			},
		},
		{
			Hash: "p2", StartLine: 5, EndLine: 5,
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindObligation, Actor: "cache", Action: "consider full when entries > 1024",
					When: &dsl.Condition{Variable: "cache_entries", Op: dsl.OpGt, Value: "1024"}},
			},
		},
	}
	defects := classifyGaps(dsl.Document{Paragraphs: paragraphs})
	if len(defects) != 1 {
		t.Fatalf("expected exactly 1 gap (the true cache_state one), got %d: %+v", len(defects), defects)
	}
	if !strings.Contains(defects[0].Explanation, "cache_state") {
		t.Errorf("surviving gap should be cache_state (the use-site), got %q", defects[0].Explanation)
	}
	if strings.Contains(defects[0].Explanation, "cache_entries") {
		t.Errorf("definitional cache_entries gap should have been suppressed, got %q", defects[0].Explanation)
	}
}

func TestIsDefinitionalNarrow(t *testing.T) {
	// Real imperative obligations must NOT be treated as definitional,
	// even when their condition value is numeric/categorical.
	cases := []struct {
		name string
		c    dsl.Constraint
		want bool
	}{
		{"definitional with when", dsl.Constraint{Action: "consider full when entries > 1024",
			When: &dsl.Condition{Variable: "cache_entries", Op: dsl.OpGt, Value: "1024"}}, true},
		{"imperative lock", dsl.Constraint{Action: "lock account",
			When: &dsl.Condition{Variable: "failed_login_attempts", Op: dsl.OpEq, Value: "5"}}, false},
		{"imperative notify", dsl.Constraint{Action: "notify account owner by email",
			When: &dsl.Condition{Variable: "account_state", Op: dsl.OpEq, Value: "locked"}}, false},
		{"value present but no clause cue", dsl.Constraint{Action: "retry up to 5 times",
			When: &dsl.Condition{Variable: "retry_count", Op: dsl.OpGt, Value: "5"}}, false},
		{"clause cue but value absent", dsl.Constraint{Action: "log when authenticated state changes",
			When: &dsl.Condition{Variable: "x", Op: dsl.OpEq, Value: "frobnicate"}}, false},
		{"nil when", dsl.Constraint{Action: "consider full when entries > 1024"}, false},
	}
	for _, tc := range cases {
		if got := isDefinitional(tc.c); got != tc.want {
			t.Errorf("%s: isDefinitional = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestClassifyNoGapWhenBothBranchesPresent(t *testing.T) {
	paragraphs := []dsl.Paragraph{
		{
			Hash: "p1",
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "evict",
					When: &dsl.Condition{Variable: "cache_full", Op: dsl.OpEq, Value: "true"}},
			},
		},
		{
			Hash: "p2",
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindObligation, Actor: "system", Action: "noop",
					When: &dsl.Condition{Variable: "cache_full", Op: dsl.OpEq, Value: "false"}},
			},
		},
	}
	if got := classifyGaps(dsl.Document{Paragraphs: paragraphs}); len(got) != 0 {
		t.Errorf("expected no gap when both branches are constrained, got %+v", got)
	}
}

func TestClassifyUnresolvedCoreStillReportsContradiction(t *testing.T) {
	doc := dsl.Document{}
	script := lower.Script{
		ConstraintByName: map[string]dsl.Constraint{},
	}
	result := solve.Result{
		Status:    solve.StatusUnsat,
		UnsatCore: []string{"mystery_name_1", "mystery_name_2"},
	}
	defects := Classify(doc, result, script)
	if len(defects) != 1 {
		t.Fatalf("expected 1 fallback defect, got %d", len(defects))
	}
	if !strings.Contains(defects[0].Explanation, "mystery_name_1") {
		t.Errorf("explanation should cite the raw core names, got %q", defects[0].Explanation)
	}
}

// TestClassifyUnattributedUnsatEmptyCoreBackstop pins the DEFENSE-IN-DEPTH
// backstop: a decided Status==unsat with an EMPTY unsat core (no CoreBlocks, no
// names to attribute) must still classify to exactly ONE fallback contradiction
// — never zero defects, which would let the caller exit 0 on a contradictory
// spec (a false green). Unreachable with today's lowering (every assertion is:
// named, so an UNSAT always carries core names), but the soundness invariant
// must not depend on that staying true.
func TestClassifyUnattributedUnsatEmptyCoreBackstop(t *testing.T) {
	doc := dsl.Document{}
	script := lower.Script{ConstraintByName: map[string]dsl.Constraint{}}
	result := solve.Result{Status: solve.StatusUnsat} // decided UNSAT, empty core

	defects := Classify(doc, result, script)
	if len(defects) != 1 {
		t.Fatalf("decided UNSAT with an empty core must yield exactly 1 fallback defect, got %d: %+v", len(defects), defects)
	}
	d := defects[0]
	if d.Kind != KindContradiction {
		t.Errorf("fallback kind = %q, want %q", d.Kind, KindContradiction)
	}
	if len(d.ConstraintIDs) != 0 {
		t.Errorf("empty-core fallback must cite no constraint IDs, got %v", d.ConstraintIDs)
	}
	if !strings.Contains(d.Explanation, "no unsat core") || !strings.Contains(d.Explanation, "document as a whole") {
		t.Errorf("empty-core fallback explanation must honestly cite the whole document, got %q", d.Explanation)
	}
}

func TestTierForMatrix(t *testing.T) {
	cases := []struct {
		name  string
		kind  Kind
		ratio float64
		want  Tier
	}{
		{"contradiction unanimous", KindContradiction, 1.0, TierHigh},
		{"contradiction split", KindContradiction, 0.5, TierMedium},
		{"gap unanimous", KindGap, 1.0, TierMedium},
		{"gap split", KindGap, 0.5, TierLow},
	}
	for _, tc := range cases {
		if got := tierFor(tc.kind, tc.ratio); got != tc.want {
			t.Errorf("%s: tierFor(%q, %v) = %q, want %q", tc.name, tc.kind, tc.ratio, got, tc.want)
		}
	}
}

func TestTierForStabilityMatrix(t *testing.T) {
	cases := []struct {
		name      string
		kind      Kind
		stability float64
		want      Tier
	}{
		// contradiction: 1.0 → high, [0.5,1.0) → medium, <0.5 → low.
		{"contradiction full", KindContradiction, 1.0, TierHigh},
		{"contradiction at half", KindContradiction, 0.5, TierMedium},
		{"contradiction mid", KindContradiction, 0.75, TierMedium},
		{"contradiction just below half", KindContradiction, 0.49, TierLow},
		{"contradiction zero", KindContradiction, 0.0, TierLow},
		// gap: 1.0 → medium, <1.0 → low.
		{"gap full", KindGap, 1.0, TierMedium},
		{"gap just below full", KindGap, 0.99, TierLow},
		{"gap at half", KindGap, 0.5, TierLow},
		{"gap just below half", KindGap, 0.49, TierLow},
		{"gap zero", KindGap, 0.0, TierLow},
	}
	for _, tc := range cases {
		if got := TierForStability(tc.kind, tc.stability); got != tc.want {
			t.Errorf("%s: TierForStability(%q, %v) = %q, want %q", tc.name, tc.kind, tc.stability, got, tc.want)
		}
	}
}

func TestClassifyConfidenceContradictionUnanimous(t *testing.T) {
	// Both source paragraphs graded at 1.0 → contradiction is high.
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, EndLine: 1,
			Agreement: &dsl.LiftAgreement{Ratio: 1.0, Agreed: 3, Samples: 3},
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "issue_token"}}},
		{Hash: "p2", StartLine: 3, EndLine: 3,
			Agreement: &dsl.LiftAgreement{Ratio: 1.0, Agreed: 3, Samples: 3},
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "system", Action: "issue_token"}}},
	}
	doc := dsl.Document{Paragraphs: paragraphs}
	script := lower.Lower(paragraphs)
	result := solve.Result{Status: solve.StatusUnsat, UnsatCore: []string{
		lookupNameForConstraint(t, script, "p1:0"),
		lookupNameForConstraint(t, script, "p2:0"),
	}}
	d := onlyContradiction(t, Classify(doc, result, script))
	if d.Confidence != TierHigh {
		t.Errorf("confidence = %q, want %q", d.Confidence, TierHigh)
	}
	if d.AgreementRatio != 1.0 {
		t.Errorf("agreement ratio = %v, want 1.0", d.AgreementRatio)
	}
}

func TestClassifyConfidenceContradictionSplit(t *testing.T) {
	// One source paragraph graded below 1.0 → contradiction drops to medium.
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, EndLine: 1,
			Agreement: &dsl.LiftAgreement{Ratio: 1.0, Agreed: 3, Samples: 3},
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "issue_token"}}},
		{Hash: "p2", StartLine: 3, EndLine: 3,
			Agreement: &dsl.LiftAgreement{Ratio: 0.5, Agreed: 1, Samples: 2},
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "system", Action: "issue_token"}}},
	}
	doc := dsl.Document{Paragraphs: paragraphs}
	script := lower.Lower(paragraphs)
	result := solve.Result{Status: solve.StatusUnsat, UnsatCore: []string{
		lookupNameForConstraint(t, script, "p1:0"),
		lookupNameForConstraint(t, script, "p2:0"),
	}}
	d := onlyContradiction(t, Classify(doc, result, script))
	if d.Confidence != TierMedium {
		t.Errorf("confidence = %q, want %q", d.Confidence, TierMedium)
	}
	// MIN over {1.0, 0.5} governs.
	if d.AgreementRatio != 0.5 {
		t.Errorf("agreement ratio = %v, want 0.5 (min over two paragraphs)", d.AgreementRatio)
	}
}

func TestClassifyConfidenceGapUnanimous(t *testing.T) {
	// A defined-state gap whose source paragraphs are graded at 1.0 →
	// medium (gap + unanimous).
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, EndLine: 1,
			Agreement: &dsl.LiftAgreement{Ratio: 1.0, Agreed: 3, Samples: 3},
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "evict lru entry",
					When: &dsl.Condition{Variable: "cache_state", Op: dsl.OpEq, Value: "full"}}}},
		{Hash: "p2", StartLine: 3, EndLine: 3,
			Agreement: &dsl.LiftAgreement{Ratio: 1.0, Agreed: 3, Samples: 3},
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindObligation, Actor: "cache", Action: "consider full when entries > 1024",
					When: &dsl.Condition{Variable: "cache_entries", Op: dsl.OpGt, Value: "1024"}}}},
	}
	doc := dsl.Document{Paragraphs: paragraphs}
	result := solve.Result{Status: solve.StatusSat}
	d := onlyGap(t, Classify(doc, result, lower.Lower(paragraphs)))
	if d.Confidence != TierMedium {
		t.Errorf("confidence = %q, want %q", d.Confidence, TierMedium)
	}
	if d.AgreementRatio != 1.0 {
		t.Errorf("agreement ratio = %v, want 1.0", d.AgreementRatio)
	}
}

func TestClassifyConfidenceGapSplit(t *testing.T) {
	// The gap's source paragraph is graded below 1.0 → low (gap + split).
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, EndLine: 1,
			Agreement: &dsl.LiftAgreement{Ratio: 0.6, Agreed: 3, Samples: 5},
			Constraints: []dsl.Constraint{
				{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "evict lru entry",
					When: &dsl.Condition{Variable: "cache_state", Op: dsl.OpEq, Value: "full"}}}},
		{Hash: "p2", StartLine: 3, EndLine: 3,
			Agreement: &dsl.LiftAgreement{Ratio: 1.0, Agreed: 3, Samples: 3},
			Constraints: []dsl.Constraint{
				{ID: "p2:0", Kind: dsl.KindObligation, Actor: "cache", Action: "consider full when entries > 1024",
					When: &dsl.Condition{Variable: "cache_entries", Op: dsl.OpGt, Value: "1024"}}}},
	}
	doc := dsl.Document{Paragraphs: paragraphs}
	result := solve.Result{Status: solve.StatusSat}
	d := onlyGap(t, Classify(doc, result, lower.Lower(paragraphs)))
	if d.Confidence != TierLow {
		t.Errorf("confidence = %q, want %q", d.Confidence, TierLow)
	}
	// MIN over {0.6, 1.0} = 0.6.
	if d.AgreementRatio != 0.6 {
		t.Errorf("agreement ratio = %v, want 0.6 (min over the gap's two paragraphs)", d.AgreementRatio)
	}
}

func TestClassifyConfidenceNilAgreementIsUnanimous(t *testing.T) {
	// Neither paragraph carries an Agreement (ungraded lift). Ungraded must
	// be treated as unanimous (1.0): a contradiction over ungraded
	// paragraphs is high, a gap over ungraded paragraphs is medium.
	contraParas := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "issue_token"}}},
		{Hash: "p2", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "system", Action: "issue_token"}}},
	}
	contraDoc := dsl.Document{Paragraphs: contraParas}
	contraScript := lower.Lower(contraParas)
	contraResult := solve.Result{Status: solve.StatusUnsat, UnsatCore: []string{
		lookupNameForConstraint(t, contraScript, "p1:0"),
		lookupNameForConstraint(t, contraScript, "p2:0"),
	}}
	cd := onlyContradiction(t, Classify(contraDoc, contraResult, contraScript))
	if cd.Confidence != TierHigh {
		t.Errorf("ungraded contradiction: confidence = %q, want %q", cd.Confidence, TierHigh)
	}
	if cd.AgreementRatio != 1.0 {
		t.Errorf("ungraded contradiction: ratio = %v, want 1.0", cd.AgreementRatio)
	}

	gapParas := []dsl.Paragraph{
		{Hash: "g1", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{
			{ID: "g1:0", Kind: dsl.KindObligation, Actor: "system", Action: "evict lru entry",
				When: &dsl.Condition{Variable: "cache_state", Op: dsl.OpEq, Value: "full"}}}},
		{Hash: "g2", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{
			{ID: "g2:0", Kind: dsl.KindObligation, Actor: "cache", Action: "consider full when entries > 1024",
				When: &dsl.Condition{Variable: "cache_entries", Op: dsl.OpGt, Value: "1024"}}}},
	}
	gapDoc := dsl.Document{Paragraphs: gapParas}
	gd := onlyGap(t, Classify(gapDoc, solve.Result{Status: solve.StatusSat}, lower.Lower(gapParas)))
	if gd.Confidence != TierMedium {
		t.Errorf("ungraded gap: confidence = %q, want %q", gd.Confidence, TierMedium)
	}
	if gd.AgreementRatio != 1.0 {
		t.Errorf("ungraded gap: ratio = %v, want 1.0", gd.AgreementRatio)
	}
}

func TestClassifyLeavesConflationUnflagged(t *testing.T) {
	// Conflation is stamped by internal/conflation post-classification, not by
	// Classify. A freshly-Classified defect must carry the zero value.
	paragraphs := []dsl.Paragraph{
		{Hash: "p1", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{
			{ID: "p1:0", Kind: dsl.KindObligation, Actor: "system", Action: "issue_token"}}},
		{Hash: "p2", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{
			{ID: "p2:0", Kind: dsl.KindProhibition, Actor: "system", Action: "issue_token"}}},
	}
	doc := dsl.Document{Paragraphs: paragraphs}
	script := lower.Lower(paragraphs)
	result := solve.Result{Status: solve.StatusUnsat, UnsatCore: []string{
		lookupNameForConstraint(t, script, "p1:0"),
		lookupNameForConstraint(t, script, "p2:0"),
	}}
	for _, d := range Classify(doc, result, script) {
		if d.Conflation != "" {
			t.Errorf("Classify should leave Conflation unflagged, got %q", d.Conflation)
		}
		if d.ConflationReason != "" {
			t.Errorf("Classify should leave ConflationReason empty, got %q", d.ConflationReason)
		}
	}
}

func TestConflationFieldRoundTrips(t *testing.T) {
	// A defect with Conflation set (as internal/conflation would stamp it)
	// retains the field independently of Confidence.
	d := Defect{
		Kind:             KindContradiction,
		Confidence:       TierHigh,
		Conflation:       ConflationSuspected,
		ConflationReason: "confident-wrong-lift",
	}
	if d.Conflation != ConflationSuspected {
		t.Errorf("Conflation = %q, want %q", d.Conflation, ConflationSuspected)
	}
	if d.ConflationReason != "confident-wrong-lift" {
		t.Errorf("ConflationReason = %q, want %q", d.ConflationReason, "confident-wrong-lift")
	}
	// Conflation is independent of Confidence: high confidence AND suspected.
	if d.Confidence != TierHigh {
		t.Errorf("Confidence = %q, want %q (conflation must not disturb it)", d.Confidence, TierHigh)
	}
}

// onlyContradiction returns the single contradiction defect in the list,
// failing if there is not exactly one.
func onlyContradiction(t *testing.T, defects []Defect) Defect {
	t.Helper()
	return onlyOfKind(t, defects, KindContradiction)
}

// onlyGap returns the single gap defect in the list, failing if there is
// not exactly one.
func onlyGap(t *testing.T, defects []Defect) Defect {
	t.Helper()
	return onlyOfKind(t, defects, KindGap)
}

func onlyOfKind(t *testing.T, defects []Defect, kind Kind) Defect {
	t.Helper()
	var matches []Defect
	for _, d := range defects {
		if d.Kind == kind {
			matches = append(matches, d)
		}
	}
	if len(matches) != 1 {
		t.Fatalf("expected exactly 1 %s defect, got %d (full list: %+v)", kind, len(matches), defects)
	}
	return matches[0]
}

// lookupNameForConstraint reverses script.ConstraintByName to find the
// SMT-LIB name that maps to a given constraint ID. Used in tests to
// synthesize unsat-core inputs without running Z3.
func lookupNameForConstraint(t *testing.T, script lower.Script, id string) string {
	t.Helper()
	for name, c := range script.ConstraintByName {
		if c.ID == id && !strings.HasSuffix(name, "_timing") {
			return name
		}
	}
	t.Fatalf("no SMT name found for constraint id %q in script: %+v", id, script.ConstraintByName)
	return ""
}
