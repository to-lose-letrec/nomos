package corpusgen

import (
	"context"
	"flag"
	"os"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// only_if_contrapositive_scale_test.go is the LOAD-BEARING self-consistency proof
// for the only-if contrapositive capability, driven at LARGER N across many seeds
// than the small-N gate in only_if_contrapositive_test.go. It EXTENDS that gate:
// where TestOnlyIfSelfConsistencyGate runs N=32 and checks aggregate FP, the tests
// here run N=scaleN (200) per seed, attribute every FP to the EXACT (seed, control act, source
// file) that produced it, and fail LOUDLY — because a plain-conditional control
// that ever produces a contradiction is the false-prohibition FP the entire
// capability exists to avoid.

// scaleN is the per-seed batch size for the scale self-consistency proof:
// 200 per seed over six seeds drives >1200 plants and >1200 clean control
// batches through the real Lower->solve->Classify path, so the recall/FP claim
// is not an artifact of a handful of specs. Under `go test -short` TestMain
// lowers it to scaleNShort so the race-detector and daily-cycle runs stay fast;
// the full size runs in the plain `go test ./...` CI job and at release.
var scaleN = 200

// scaleNShort is the per-seed batch size under -short.
const scaleNShort = 40

// TestMain applies the -short batch size before any test runs.
func TestMain(m *testing.M) {
	flag.Parse()
	if testing.Short() {
		scaleN = scaleNShort
	}
	os.Exit(m.Run())
}

// scaleSeeds spreads the proof across independent deterministic streams so a
// recall/FP regression that only manifests on some filler placements cannot hide
// behind a single lucky seed.
var scaleSeeds = []int64{1, 7, 42, 99, 2024, 2025}

// scoreOneSpec runs Nomos's real detection over a SINGLE spec and returns its
// predicted defects, lowering through the same shipped normalization Score uses
// (canon.NormalizeActors) so the per-spec verdict matches the aggregate path
// byte-for-byte. It exists so the scale tests can name the offending spec rather
// than only report an aggregate FP count.
func scoreOneSpec(t *testing.T, spec Spec) []defect.Defect {
	t.Helper()
	doc := canon.NormalizeActors(spec.Doc)
	script := lower.Lower(doc.Paragraphs)
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if err != nil {
		t.Fatalf("spec %s: solve error: %v", spec.Doc.SourceFile, err)
	}
	return defect.Classify(doc, res, script)
}

// TestOnlyIfPlantRecallAtScale drives the genuine only-if contrapositive plant at
// N=scaleN over every seed in scaleSeeds and asserts recall == 1.0 PER SEED:
// every planted only-if contradiction must lower (model-free, via the derived
// ¬C→¬act colliding with the plain half's D→act under the reachable ¬C∧D) to a
// DETECTED contradiction. A single missed plant fails the test NAMING the seed,
// so a lowering/solver/classification regression cannot hide in an average.
func TestOnlyIfPlantRecallAtScale(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the only-if scale recall proof needs the live solver")
	}
	for _, seed := range scaleSeeds {
		specs := Generate(seed, scaleN, onlyIfOpts())
		rep := Score(specs, "")
		if rep.SkippedZ3 {
			t.Skip("z3 unavailable mid-run")
		}
		if rep.Unscored != 0 {
			t.Fatalf("seed %d: %d specs went unscored (solver error)", seed, rep.Unscored)
		}
		cc := rep.ByKind[KindContradiction]
		if cc.TP+cc.FN == 0 {
			t.Fatalf("seed %d: ZERO planted contradiction gold — flavor stopped planting; the scale recall proof would be vacuous", seed)
		}
		if r := cc.Recall(); r != 1.0 {
			t.Errorf("seed %d (N=%d): planted contradiction recall %.4f != 1.0 (TP=%d FN=%d) — a contrapositive pair did NOT lower to a reported contradiction", seed, scaleN, r, cc.TP, cc.FN)
		}
		// The plant batch must itself be FP-free: the genuine plant's own
		// contrapositive must collide with EXACTLY the planted half and nothing
		// else, and the filler must stay inert.
		if rep.Overall.FP != 0 {
			t.Errorf("seed %d (N=%d): planted batch produced %d FP (a spurious extra contradiction)", seed, scaleN, rep.Overall.FP)
		}
	}
}

// TestOnlyIfControlsZeroFPAtScale is the CRITICAL precision proof at scale. It
// generates N=scaleN clean specs carrying all four only-if must-not-fire controls
// over every seed and scores each spec INDIVIDUALLY, so any false positive is
// attributed to the exact (seed, source file) and — when the FP touches a
// plain-conditional control act — flagged as the false-prohibition FP the whole
// capability must avoid. A control batch that ever produces a defect
// fails LOUDLY naming the seed, the spec, and the defect.
func TestOnlyIfControlsZeroFPAtScale(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the only-if scale control proof needs the live solver")
	}
	for _, seed := range scaleSeeds {
		clean := Generate(seed, scaleN, onlyIfCleanOpts())
		sawControl := false
		for _, spec := range clean {
			if spec.Kind != KindClean {
				t.Fatalf("seed %d spec %s: onlyIfCleanOpts must produce only clean specs, got %s", seed, spec.Doc.SourceFile, spec.Kind)
			}
			// The plain-conditional control (a) lives on the oiAct surface with
			// OnlyIf=false; its presence makes the FP attribution below meaningful.
			if specHasAction(spec, "emit a heartbeat") {
				sawControl = true
			}
			det := scoreOneSpec(t, spec)
			if len(det) == 0 {
				continue
			}
			// ANY defect on a clean control spec is a false positive. Determine
			// whether it lands on the plain-conditional control act — the
			// false-prohibition FP the capability is built to prevent — and fail
			// loudly with the seed either way.
			plainConditionalFP := specHasAction(spec, oiAct)
			if plainConditionalFP {
				t.Errorf("CRITICAL seed %d spec %s: a plain-conditional control (OnlyIf=false) produced %d defect(s) — this is the FALSE-PROHIBITION FP the only-if capability must NEVER manufacture: %+v",
					seed, spec.Doc.SourceFile, len(det), det)
			} else {
				t.Errorf("seed %d spec %s: only-if control drew %d false positive(s): %+v",
					seed, spec.Doc.SourceFile, len(det), det)
			}
		}
		if !sawControl {
			t.Fatalf("seed %d: no only-if control act planted across %d specs; the precision proof is vacuous", seed, scaleN)
		}
	}
}

// TestOnlyIfLoneSelfPairTripwireAtScale makes design resolution 2's self-pairing
// tripwire airtight at scale: a LONE only-if obligation (no opposing constraint)
// registers a forward ref {act,+,C} and a contrapositive {act,−,¬C} that satisfy
// the opposite-sense + different-antecedent pairing predicate — and MUST be
// suppressed by the ra.id==rb.id structural guard so it never self-pairs into a
// false C∧¬C contradiction. It asserts BOTH the structural guarantee (no pair
// CHECK block names the lone constraint's id against itself) AND the solved
// outcome (zero defects, SAT) over many independently-constructed lone-only-if
// documents, varying the actor, act, variable, op, and value so the guard cannot
// pass by accident on one shape.
func TestOnlyIfLoneSelfPairTripwireAtScale(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the lone self-pair tripwire needs the live solver")
	}
	cases := []struct {
		actor, act, variable string
		op                   dsl.Op
		value                string
	}{
		{"the server", "respond to the peer", "want_reply", dsl.OpEq, "true"},
		{"the gateway", "forward the frame", "link_up", dsl.OpNe, "false"},
		{"the controller", "release the lock", "retries", dsl.OpLt, "3"},
		{"the daemon", "flush the buffer", "depth", dsl.OpGe, "16"},
		{"the proxy", "cache the token", "ttl", dsl.OpGt, "0"},
		{"the agent", "emit a heartbeat", "interval", dsl.OpLe, "30"},
	}
	for i, c := range cases {
		doc := dsl.Document{
			SourceFile: "lone-only-if.md",
			Paragraphs: []dsl.Paragraph{{
				Hash: "lone", StartLine: 1, EndLine: 1,
				Constraints: []dsl.Constraint{{
					ID: "lone:0", Kind: dsl.KindObligation, Actor: c.actor, Action: c.act,
					When:   &dsl.Condition{Variable: c.variable, Op: c.op, Value: c.value},
					OnlyIf: true,
				}},
			}},
		}
		// STRUCTURAL guarantee (the load-bearing half): the ra.id==rb.id guard
		// must suppress the self-pair at the SMT-emission layer, not merely leave
		// it for the solver to find UNSAT. Assert no pair-probe CHECK block names
		// the lone constraint against ITSELF. This is what catches a guard
		// regression — a solved-outcome-only check would pass even with the guard
		// removed, because the op-flipped self-probe C∧¬C is independently UNSAT.
		script := lower.Lower(canon.NormalizeActors(doc).Paragraphs)
		selfLabel := "<<CHECK:" + lower.PairLabel("C_lone_0", "C_lone_0") + ">>"
		if strings.Contains(script.Source, selfLabel) {
			t.Errorf("case %d (%s %s): the self-pair guard failed STRUCTURALLY — a self-probe %q was emitted:\n%s",
				i, c.actor, c.act, selfLabel, script.Source)
		}
		// SOLVED outcome: zero reported defects (SAT), the user-visible guarantee.
		spec := Spec{Doc: doc, Kind: KindClean}
		det := scoreOneSpec(t, spec)
		if len(det) != 0 {
			t.Errorf("case %d (%s %s only-if %s%s%s): a lone OnlyIf obligation self-paired into %d false defect(s): %+v",
				i, c.actor, c.act, c.variable, c.op, c.value, len(det), det)
		}
	}
}

// TestOnlyIfMutexAntecedentStaysSatAtScale isolates op-flip correctness on the
// must-NOT-fire side: an only-if obligation whose contrapositive antecedent ¬C is
// MUTUALLY EXCLUSIVE with the opposing half's antecedent D. The op-flip yields a
// well-formed ¬C, the pair forms, but Check-1 of the probe is UNSAT (¬C∧D
// unreachable), so nothing is reported. It builds the control directly (rather
// than through the stacked clean batch) so a fire here is unambiguously an
// op-flip / reachability defect, not a cross-control artifact. Varied across
// several mutually-exclusive symbolic partitions.
func TestOnlyIfMutexAntecedentStaysSatAtScale(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the mutex-antecedent op-flip control needs the live solver")
	}
	// Each case: the only-if half gates on (var != exVal) so ¬C is (var == exVal);
	// the plain half pins (var == otherVal). ¬C∧D = (exVal ∧ otherVal) over distinct
	// Sym literals is UNSAT, so the pair probe's Check-1 is UNSAT -> SAT spec.
	cases := []struct {
		variable, exVal, otherVal string
	}{
		{"session_state", "open", "closed"},
		{"mode", "active", "draining"},
		{"phase", "init", "ready"},
	}
	for i, c := range cases {
		doc := dsl.Document{
			SourceFile: "mutex-only-if.md",
			Paragraphs: []dsl.Paragraph{
				{Hash: "a", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{{
					ID: "a:0", Kind: dsl.KindObligation, Actor: "the server", Action: "flush the buffer",
					When:   &dsl.Condition{Variable: c.variable, Op: dsl.OpNe, Value: c.exVal},
					OnlyIf: true,
				}}},
				{Hash: "b", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{{
					ID: "b:0", Kind: dsl.KindObligation, Actor: "the server", Action: "flush the buffer",
					When: &dsl.Condition{Variable: c.variable, Op: dsl.OpEq, Value: c.otherVal},
				}}},
			},
		}
		det := scoreOneSpec(t, Spec{Doc: doc, Kind: KindClean})
		if len(det) != 0 {
			t.Errorf("case %d (%s: ¬C=%s∧D=%s unreachable): mutex-antecedent control fired %d false defect(s) — op-flip reachability gate failed: %+v",
				i, c.variable, c.exVal, c.otherVal, len(det), det)
		}
	}
}

// TestOnlyIfContrapositiveFiresWhenReachable isolates op-flip correctness on the
// must-FIRE side: an only-if obligation whose contrapositive antecedent ¬C is
// JOINTLY REACHABLE with the opposing half's D (independent variables) and whose
// acts align must lower to EXACTLY ONE detected contradiction citing both
// paragraphs. This is the positive complement of the mutex control — together
// they prove the op-flip both fires the collision when ¬C∧D is reachable and
// withholds it when it is not. Built directly so the fire is attributed to the
// op-flip, not the corpus generator.
func TestOnlyIfContrapositiveFiresWhenReachable(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the contrapositive firing proof needs the live solver")
	}
	doc := dsl.Document{
		SourceFile: "fire-only-if.md",
		Paragraphs: []dsl.Paragraph{
			{Hash: "a", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{{
				ID: "a:0", Kind: dsl.KindObligation, Actor: "the server", Action: "respond to the peer",
				When:   &dsl.Condition{Variable: "reply_requested", Op: dsl.OpEq, Value: "true"},
				OnlyIf: true,
			}}},
			{Hash: "b", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{{
				ID: "b:0", Kind: dsl.KindObligation, Actor: "the server", Action: "respond to the peer",
				When: &dsl.Condition{Variable: "message_kind", Op: dsl.OpEq, Value: "unrecognized"},
			}}},
		},
	}
	det := scoreOneSpec(t, Spec{Doc: doc, Kind: KindContradiction})
	contras := filterKind(det, defect.KindContradiction)
	if len(contras) != 1 {
		t.Fatalf("reachable ¬C∧D must yield exactly one contradiction; got %d defect(s): %+v", len(contras), det)
	}
	// The detected contradiction must cite BOTH planted paragraphs (the only-if
	// half and the plain half), not a self-pair on one.
	if n := len(contras[0].ParagraphHashes); n != 2 {
		t.Errorf("the contrapositive contradiction must cite both paragraphs; cited %d: %v", n, contras[0].ParagraphHashes)
	}
}

// TestOnlyIfPermissionMisTagInertAtScale pins design resolution 5 at scale: a
// permission mis-tagged only_if (which NormalizeOnlyIf must strip) alongside a
// permission on ¬C forms NO collision and stays SAT — across several actor/act/
// variable shapes built directly. OnlyIf must be inert on a permission both
// because NormalizeOnlyIf drops the tag AND because permissions never enter the
// obligation×prohibition pair probe; a fire here would mean either guard failed.
func TestOnlyIfPermissionMisTagInertAtScale(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the permission mis-tag control needs the live solver")
	}
	cases := []struct {
		actor, act, variable, value string
	}{
		{"the server", "cache the token", "reply_requested", "true"},
		{"the gateway", "buffer the frame", "link_up", "up"},
		{"the proxy", "log the request", "verbose", "on"},
	}
	for i, c := range cases {
		doc := dsl.Document{
			SourceFile: "perm-mistag.md",
			Paragraphs: []dsl.Paragraph{
				{Hash: "a", StartLine: 1, EndLine: 1, Constraints: []dsl.Constraint{{
					ID: "a:0", Kind: dsl.KindPermission, Actor: c.actor, Action: c.act,
					When:   &dsl.Condition{Variable: c.variable, Op: dsl.OpEq, Value: c.value},
					OnlyIf: true, // mis-tag: NormalizeOnlyIf must strip this.
				}}},
				{Hash: "b", StartLine: 3, EndLine: 3, Constraints: []dsl.Constraint{{
					ID: "b:0", Kind: dsl.KindPermission, Actor: c.actor, Action: c.act,
					When: &dsl.Condition{Variable: c.variable, Op: dsl.OpNe, Value: c.value},
				}}},
			},
		}
		// NormalizeOnlyIf must drop the mis-tag at the dsl boundary.
		if doc.Paragraphs[0].Constraints[0].NormalizeOnlyIf().OnlyIf {
			t.Errorf("case %d: NormalizeOnlyIf must strip only_if on a permission", i)
		}
		det := scoreOneSpec(t, Spec{Doc: doc, Kind: KindClean})
		if len(det) != 0 {
			t.Errorf("case %d (%s permission %s only_if): mis-tagged permission fired %d false defect(s) — OnlyIf must be inert on a permission: %+v",
				i, c.actor, c.act, len(det), det)
		}
	}
}
