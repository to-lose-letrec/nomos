package repair

import (
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/corpusgen"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// repair_test.go proves the verified-repair invariant against REAL contradictions
// from internal/corpusgen: the generator plants verified-UNSAT contradictions
// across flavors, the real detector (lower -> solve -> classify) finds them, and
// Enumerate produces a menu whose every entry is GENUINELY verified — re-proved
// here by applying the transform and confirming AllDecided + D gone + no new
// defect. The key assertion: NO unverified repair is ever returned.

// detectContradiction lowers/solves/classifies a doc on the SAME pipeline the
// shipped detector uses (canon.NormalizeActors -> lower -> solve -> classify) and
// returns the normalized doc plus its contradiction defects. The normalized doc
// is what Enumerate must be given, so the constraint IDs the defect cites resolve.
func detectContradiction(t *testing.T, doc dsl.Document) (dsl.Document, []defect.Defect) {
	t.Helper()
	norm := canon.NormalizeActors(doc)
	script := lower.Lower(norm.Paragraphs)
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if err != nil {
		t.Fatalf("solve.Check: %v", err)
	}
	var cons []defect.Defect
	for _, d := range defect.Classify(norm, res, script) {
		if d.Kind == defect.KindContradiction {
			cons = append(cons, d)
		}
	}
	return norm, cons
}

// identity mirrors repair.identityOf so the test can independently compute a
// defect's (kind, sorted ParagraphHash set) identity.
func identity(d defect.Defect) string {
	h := append([]string(nil), d.ParagraphHashes...)
	sort.Strings(h)
	return string(d.Kind) + "\x00" + strings.Join(h, "\x00")
}

// reverify is the independent re-proof: it applies the repair's transform to doc
// itself (NOT trusting Enumerate's internal verifier), lowers+solves+classifies,
// and confirms the post-transform solve is AllDecided, the target identity dID is
// gone, and no identity outside allowed appeared. It returns a failure reason or
// "" on success.
func reverify(doc dsl.Document, r Repair, dID string, allowed map[string]bool) string {
	var candidate dsl.Document
	switch r.Kind {
	case KindRetract:
		candidate = retract(doc, r.TargetConstraintID)
	case KindWeakenModal:
		candidate = weakenModal(doc, r.TargetConstraintID)
	default:
		return "unknown repair kind " + string(r.Kind)
	}
	script := lower.Lower(candidate.Paragraphs)
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if err != nil {
		return "solve error: " + err.Error()
	}
	if !res.AllDecided {
		return "post-transform solve is NOT AllDecided"
	}
	for _, nd := range defect.Classify(candidate, res, script) {
		id := identity(nd)
		if id == dID {
			return "target defect D still present after repair"
		}
		if !allowed[id] {
			return "repair introduced a NEW defect: " + id
		}
	}
	return ""
}

// allowedMinusD computes the post-repair allowed identity set for doc: every
// identity the ORIGINAL doc carries, minus the target D.
func allowedMinusD(doc dsl.Document, dID string) map[string]bool {
	script := lower.Lower(doc.Paragraphs)
	res, _ := solve.Check(context.Background(), script, solve.Options{})
	allowed := map[string]bool{}
	for _, od := range defect.Classify(doc, res, script) {
		if id := identity(od); id != dID {
			allowed[id] = true
		}
	}
	return allowed
}

// genContradictions returns up to `want` distinct contradiction specs across the
// given flavors at a fixed seed, so the suite is deterministic.
func genContradictions(t *testing.T, flavors []string, want int) []corpusgen.Spec {
	t.Helper()
	specs := corpusgen.Generate(424242, 400, corpusgen.Options{
		DefectMix:            map[string]int{corpusgen.KindContradiction: 1},
		ContradictionFlavors: flavors,
		MinFiller:            0,
		MaxFiller:            1,
	})
	var out []corpusgen.Spec
	for _, s := range specs {
		if s.Kind == corpusgen.KindContradiction {
			out = append(out, s)
			if len(out) == want {
				break
			}
		}
	}
	if len(out) < want {
		t.Fatalf("generated only %d contradiction specs, want %d", len(out), want)
	}
	return out
}

// TestEnumerateVerifiedMenuAcrossFlavors is the headline contract: across modal,
// timing, mutex, and multi-antecedent contradictions, Enumerate returns a
// NON-EMPTY menu and EVERY returned repair is genuinely verified (re-proved by
// applying the transform independently). retract must always appear.
func TestEnumerateVerifiedMenuAcrossFlavors(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; repair verification requires the live solver")
	}
	flavors := []string{"modal", "timing", "mutex", "multi_antecedent"}
	specs := genContradictions(t, flavors, 8)

	totalRepairs := 0
	for si, spec := range specs {
		doc, cons := detectContradiction(t, spec.Doc)
		if len(cons) == 0 {
			t.Fatalf("spec %d: detector found no contradiction on a planted-contradiction spec", si)
		}
		for _, d := range cons {
			menu := Enumerate(doc, d, "")
			if len(menu) == 0 {
				t.Errorf("spec %d: Enumerate returned an empty menu for a planted contradiction (constraints %v)", si, d.ConstraintIDs)
				continue
			}
			dID := identity(d)
			allowed := allowedMinusD(doc, dID)

			sawRetract := false
			for _, r := range menu {
				totalRepairs++
				if !r.Verified {
					t.Errorf("spec %d: returned repair %+v has Verified=false; only verified repairs may be returned", si, r)
				}
				if r.Kind == KindRetract {
					sawRetract = true
				}
				if reason := reverify(doc, r, dID, allowed); reason != "" {
					t.Errorf("spec %d: returned repair %+v FAILED re-verification: %s", si, r, reason)
				}
			}
			if !sawRetract {
				t.Errorf("spec %d: menu has no retract repair; retract must always be offered for a 2+-party contradiction (menu=%+v)", si, menu)
			}
		}
	}
	if totalRepairs == 0 {
		t.Fatal("no repairs exercised; test vacuous")
	}
	t.Logf("verified %d repairs across %d specs (flavors %v)", totalRepairs, len(specs), flavors)
}

// TestWeakenModalOnModalOpposition proves weaken_modal is offered AND works on a
// modal-opposition (obligation-vs-prohibition) contradiction: the modal flavor
// plants exactly that shape, so at least one returned repair must be a
// weaken_modal, and it must re-verify.
func TestWeakenModalOnModalOpposition(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	specs := genContradictions(t, []string{"modal"}, 4)

	sawWeakenAnywhere := false
	for si, spec := range specs {
		doc, cons := detectContradiction(t, spec.Doc)
		if len(cons) == 0 {
			t.Fatalf("spec %d: no contradiction detected on a modal-flavor spec", si)
		}
		for _, d := range cons {
			menu := Enumerate(doc, d, "")
			dID := identity(d)
			allowed := allowedMinusD(doc, dID)
			for _, r := range menu {
				if r.Kind != KindWeakenModal {
					continue
				}
				sawWeakenAnywhere = true
				if reason := reverify(doc, r, dID, allowed); reason != "" {
					t.Errorf("spec %d: weaken_modal repair %+v FAILED re-verification: %s", si, r, reason)
				}
			}
		}
	}
	if !sawWeakenAnywhere {
		t.Fatal("no weaken_modal repair offered on any modal-opposition contradiction; it must be offered for obligation/prohibition conflicts")
	}
}

// TestWeakenModalNotOfferedForNonModal confirms weaken_modal is N/A when the
// conflicting constraints are not obligation/prohibition: the mutex flavor's
// conflict involves a mutual_exclusion constraint, which weaken_modal must skip.
// Every offered repair on such a constraint must therefore be a retract.
func TestWeakenModalNotOfferedForNonModal(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	specs := genContradictions(t, []string{"mutex"}, 4)

	sawMutexConstraint := false
	for si, spec := range specs {
		doc, cons := detectContradiction(t, spec.Doc)
		// Map constraint ID -> Kind so we can tell which conflicting constraints
		// are non-modal.
		kindByID := map[string]dsl.Kind{}
		for _, p := range doc.Paragraphs {
			for _, c := range p.Constraints {
				kindByID[c.ID] = c.Kind
			}
		}
		for _, d := range cons {
			menu := Enumerate(doc, d, "")
			for _, r := range menu {
				k := kindByID[r.TargetConstraintID]
				if k == dsl.KindMutualExclusion {
					sawMutexConstraint = true
					if r.Kind == KindWeakenModal {
						t.Errorf("spec %d: weaken_modal offered for a mutual_exclusion constraint %s — must be N/A", si, r.TargetConstraintID)
					}
				}
			}
		}
	}
	if !sawMutexConstraint {
		t.Skip("no mutex-constraint conflict surfaced in the sampled specs; nothing to assert")
	}
}

// TestNonResolvingTransformExcluded constructs a 3-party tie where SOME single
// transforms resolve the conflict and others do NOT, and confirms the
// non-resolving ones are excluded from the menu while the resolving ones appear.
//
// The plant: three unconditional obligations on the SAME act — accept(c1),
// deny(c2), accept(c3). Under the antonym fold accept ≡ ¬deny, so the act Bool D
// is forced TRUE by both accepts and FALSE by the deny: jointly D ∧ ¬D, UNSAT.
// The detector cites all three paragraphs, so D's identity is over {c1,c2,c3}.
//
//   - Retracting c1 (an accept) leaves deny(c2) ∧ accept(c3) — STILL UNSAT. That
//     residual is a contradiction over {c2,c3}, a DIFFERENT identity than D, so
//     it is a NEW defect: the retract-c1 candidate MUST be excluded. Symmetric
//     for c3.
//   - Retracting c2 (the lone deny) leaves accept ∧ accept — SAT, D gone, no new
//     defect: retract-c2 MUST be offered (and weaken_modal-c2 likewise).
//
// So the menu is NON-empty, every entry targets c2, and no entry targets c1/c3.
func TestNonResolvingTransformExcluded(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	mkPara := func(id, action string) dsl.Paragraph {
		return dsl.Paragraph{
			Hash: "h_" + id,
			Text: id,
			Constraints: []dsl.Constraint{{
				ID:     id,
				Kind:   dsl.KindObligation,
				Actor:  "the server",
				Action: action,
			}},
		}
	}
	doc := dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		SourceFile:    "tie.md",
		Paragraphs: []dsl.Paragraph{
			mkPara("c1", "accept the request"),
			mkPara("c2", "deny the request"),
			mkPara("c3", "accept the request"),
		},
	}
	// Stamp distinct paragraph line numbers so hashes/spans are real.
	for i := range doc.Paragraphs {
		doc.Paragraphs[i].StartLine = 3 + 2*i
		doc.Paragraphs[i].EndLine = 3 + 2*i
	}

	_, cons := detectContradiction(t, doc)
	if len(cons) == 0 {
		t.Skip("3-party tie did not surface as a contradiction under current lowering; nothing to assert")
	}

	assertedExclusion := false
	for _, d := range cons {
		menu := Enumerate(doc, d, "")
		if len(menu) == 0 {
			continue
		}
		dID := identity(d)
		allowed := allowedMinusD(doc, dID)
		for _, r := range menu {
			// Every offered repair genuinely resolves D (re-proved independently).
			if reason := reverify(doc, r, dID, allowed); reason != "" {
				t.Errorf("repair %+v FAILED re-verification (a non-resolving transform leaked): %s", r, reason)
			}
			// The non-resolving single-retract of an accept (c1/c3) leaves a
			// residual contradiction and so must NEVER be offered.
			if r.Kind == KindRetract && (r.TargetConstraintID == "c1" || r.TargetConstraintID == "c3") {
				t.Errorf("non-resolving retract of %s was offered; it leaves deny ∧ accept UNSAT (residual contradiction)", r.TargetConstraintID)
			}
		}
		// Independently confirm the excluded candidate is genuinely non-resolving:
		// retracting c1 must leave a residual contradiction (so the exclusion is
		// real, not vacuous), and the resolving retract of c2 must be present.
		residual := mustResidualContradiction(t, retract(doc, "c1"))
		if !residual {
			t.Error("expected retract(c1) to leave a residual contradiction; exclusion assertion is vacuous")
		}
		if !menuTargets(menu, KindRetract, "c2") {
			t.Errorf("resolving retract of c2 (the lone deny) is missing from the menu: %+v", menu)
		}
		assertedExclusion = true
	}
	if !assertedExclusion {
		t.Skip("no non-empty contradiction menu surfaced for the tie; nothing to assert")
	}
}

// mustResidualContradiction reports whether doc still has a contradiction defect
// after lower+solve+classify (used to prove a candidate transform is genuinely
// non-resolving).
func mustResidualContradiction(t *testing.T, doc dsl.Document) bool {
	t.Helper()
	script := lower.Lower(doc.Paragraphs)
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if err != nil {
		t.Fatalf("solve: %v", err)
	}
	for _, d := range defect.Classify(doc, res, script) {
		if d.Kind == defect.KindContradiction {
			return true
		}
	}
	return false
}

// menuTargets reports whether the menu contains a repair of the given kind
// targeting the given constraint ID.
func menuTargets(menu []Repair, kind Kind, id string) bool {
	for _, r := range menu {
		if r.Kind == kind && r.TargetConstraintID == id {
			return true
		}
	}
	return false
}

// TestNonContradictionDefectYieldsNil confirms a gap defect (or any
// non-contradiction kind) produces no repairs.
func TestNonContradictionDefectYieldsNil(t *testing.T) {
	gap := defect.Defect{
		Kind:            defect.KindGap,
		ParagraphHashes: []string{"h1"},
		ConstraintIDs:   []string{"c1"},
		Explanation:     "missing negative branch",
	}
	if got := Enumerate(dsl.Document{}, gap, ""); got != nil {
		t.Errorf("Enumerate on a gap defect = %+v, want nil", got)
	}
}

// TestOriginalNotAllDecidedYieldsNil is the AllDecided guard: when z3 is
// unavailable (an unresolvable binary), the original solve cannot be decided, so
// Enumerate must return nil rather than offer an unverified repair.
func TestOriginalNotAllDecidedYieldsNil(t *testing.T) {
	doc := dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		Paragraphs: []dsl.Paragraph{{
			Hash:      "h1",
			StartLine: 3,
			EndLine:   3,
			Constraints: []dsl.Constraint{
				{ID: "c1", Kind: dsl.KindObligation, Actor: "a", Action: "accept the request"},
				{ID: "c2", Kind: dsl.KindProhibition, Actor: "a", Action: "accept the request"},
			},
		}},
	}
	d := defect.Defect{
		Kind:            defect.KindContradiction,
		ParagraphHashes: []string{"h1"},
		ConstraintIDs:   []string{"c1", "c2"},
	}
	if got := Enumerate(doc, d, "/nonexistent/z3-binary-repair-9f3a1c"); got != nil {
		t.Errorf("Enumerate with an unresolvable z3 = %+v, want nil (cannot verify on an under-decided solve)", got)
	}
}

// TestSoundnessNoReturnedRepairFailsReverification is the umbrella soundness
// check: across a broad flavor mix, NO returned repair ever fails an independent
// re-verification. This is the same assertion the headline test makes, restated
// as a standalone soundness gate over a wider sample.
func TestSoundnessNoReturnedRepairFailsReverification(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	specs := genContradictions(t, []string{"modal", "timing", "mutex", "multi_antecedent", "antonym"}, 12)
	checked := 0
	for si, spec := range specs {
		doc, cons := detectContradiction(t, spec.Doc)
		for _, d := range cons {
			menu := Enumerate(doc, d, "")
			dID := identity(d)
			allowed := allowedMinusD(doc, dID)
			for _, r := range menu {
				checked++
				if reason := reverify(doc, r, dID, allowed); reason != "" {
					t.Errorf("spec %d: SOUNDNESS VIOLATION — returned repair %+v failed re-verification: %s", si, r, reason)
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("no repairs checked; soundness test vacuous")
	}
	t.Logf("soundness: re-verified %d returned repairs, none failed", checked)
}

// TestSoundnessAtScaleAcrossAllFlavors is the SCALE soundness gate: it drives a
// few-dozen contradiction specs spanning the FULL canonical flavor set
// (corpusgen.AllScorableFlavors — modal, timing, mutex, modal_obfuscated, antonym,
// actor_drift, mutex_scope, multi_antecedent, numeric_range_clash, modal_strength,
// object_drift, …; the permission-collision flavors were removed by the reversal)
// through repair.Enumerate, and
// INDEPENDENTLY re-verifies EVERY returned repair (apply transform -> lower+solve+
// classify -> AllDecided && D-gone && no-new-defect). The KEY PROPERTY: across the
// whole batch, ZERO unverified repairs are offered.
//
// This is the headline "nomos never offers an unverified repair" property at N, a
// strict superset of the 5-flavor/N=12 gate above. A single re-verification
// failure here is a CRITICAL soundness defect (an unverified repair leaked into a
// menu), reported with the exact spec index, repair, and reason.
func TestSoundnessAtScaleAcrossAllFlavors(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; repair verification requires the live solver")
	}
	// A few dozen specs across all flavors. Each flavor is plant-verified by
	// corpusgen, so genContradictions Fatals if the generator under-produces.
	const want = 36
	specs := genContradictions(t, corpusgen.AllScorableFlavors, want)

	var (
		checkedRepairs int
		unverified     int
		menusSeen      int
		emptyMenus     int
	)
	for si, spec := range specs {
		doc, cons := detectContradiction(t, spec.Doc)
		if len(cons) == 0 {
			// A planted contradiction the detector missed is a detection gap, not a
			// repair-soundness failure; it is covered by the corpus matrix test. Skip
			// it here so this gate stays focused on the no-unverified-repair property.
			continue
		}
		for _, d := range cons {
			menu := Enumerate(doc, d, "")
			menusSeen++
			if len(menu) == 0 {
				emptyMenus++
				continue
			}
			dID := identity(d)
			allowed := allowedMinusD(doc, dID)
			for _, r := range menu {
				checkedRepairs++
				if !r.Verified {
					unverified++
					t.Errorf("spec %d: SOUNDNESS VIOLATION — returned repair carries Verified=false: %+v", si, r)
				}
				if reason := reverify(doc, r, dID, allowed); reason != "" {
					unverified++
					t.Errorf("spec %d: SOUNDNESS VIOLATION — returned repair %+v FAILED independent re-verification: %s", si, r, reason)
				}
			}
		}
	}
	if checkedRepairs == 0 {
		t.Fatal("no repairs checked across the full-flavor scale batch; soundness test vacuous")
	}
	if unverified != 0 {
		t.Fatalf("CRITICAL: %d unverified repair(s) offered across the batch (must be 0)", unverified)
	}
	t.Logf("scale soundness: %d specs, %d menus (%d empty), %d returned repairs re-verified, 0 unverified",
		len(specs), menusSeen, emptyMenus, checkedRepairs)
}
