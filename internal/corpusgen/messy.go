package corpusgen

import (
	"math/rand"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// MessySpec is a synthesized MESSY specification for the agent-loop demo:
// one dsl.Document carrying SEVERAL planted
// contradictions across distinct flavors PLUS an only-if near-miss, together with
// the gold count of each. It is the structural fixture the convergence loop drives
// directly (lift is out of scope here), so the demo runs on Doc with no LLM.
//
// The gold counts are CONSTRUCTED from the plant (the no-circularity property of
// this package): PlantedContradictions is how many genuinely-UNSAT contradictions
// were wired in, and OnlyIfNearMisses is how many flippable plain-conditionals
// were planted whose only-if reading is solver-proven to create a NEW conflict. The
// demo asserts the loop certifies in exactly the rounds these imply.
type MessySpec struct {
	Doc                   dsl.Document
	PlantedContradictions int
	OnlyIfNearMisses      int
}

// SynthesizeMessyDoc builds the demo's messy specification deterministically from
// seed. It composes, in ONE document over DISTINCT technical domains (so every
// plant's actor/action/state vocabulary is disjoint and no two clusters collide
// into an unintended shared Bool — and, critically, no genuine contradiction MASKS
// another in the joint solve):
//
//   - a MODAL contradiction (obligation vs prohibition on one act/antecedent),
//   - a MULTI-ANTECEDENT contradiction (obligation vs prohibition on one act, two
//     jointly-satisfiable antecedents — the joint-satisfiability probe shape),
//   - a SECOND MODAL contradiction in a disjoint domain (the third genuine
//     contradiction; formerly a permission-vs-prohibition cluster, which the
//     permission-collision reversal certified clean — a permission is never
//     *violated* by a co-applicable prohibition — so a genuine modal pair replaces
//     it to keep three genuine contradictions in the demo),
//
// each a genuinely-UNSAT pair the detector catches on current code AND whose
// retract repair verifies cleanly in the presence of the others (each cluster's
// Bools are disjoint, so retracting one leaves the others as ALLOWED pre-existing
// defects, not new ones). PLUS:
//
//   - an ONLY-IF NEAR-MISS: a plain conditional obligation (OnlyIf=false) on the
//     SAME act as a second plain obligation under an INDEPENDENT antecedent, with
//     ¬C∧D reachable. Under the plain reading it is SAT (no contradiction); reading
//     the first "if" as "only if" derives the contrapositive ¬C ⟹ ¬act, which under
//     ¬C∧D clashes with the second obligation's act — so interpret.Probe emits a
//     QUESTION. The gold picker ANSWERS it (set only_if), which REVEALS a real
//     contradiction the repair loop then resolves: the answer→reveal→
//     repair arc, every step carrying its proof.
//
// A leading benign filler paragraph (an unrelated unconditional obligation) pads
// the document for realism without adding any conflict. Distinct domains keep the
// clusters independent, so the loop resolves each in turn and the post-step defect
// set is a STRICT SUBSET of the pre-step (the demo's per-step proof). The timing and
// mutex flavors are deliberately NOT used here: their retract repairs do not verify
// cleanly alongside other live contradictions (the joint solve under-decides the
// candidate), which would stall the loop — a real limitation of the structural
// repair layer the demo stays clear of, not a loop bug.
//
// The returned MessySpec carries the gold counts the demo asserts the loop's
// rounds-to-sound against: 3 planted contradictions + 1 near-miss, so the loop
// answers once (round 0, revealing the 4th contradiction) and then retracts each of
// the 4 contradictions → 5 rounds to certified.
func SynthesizeMessyDoc(seed int64) MessySpec {
	r := rand.New(rand.NewSource(seed))

	// Distinct domains per cluster so their actors/actions/state-vars never collide.
	domModal := domains[0]  // traffic-control
	domMulti := domains[1]  // battery-management
	domModal2 := domains[2] // auth (the third genuine modal contradiction)
	domOnlyIf := domains[3] // deploy

	b := &builder{file: "demo-messy.md"}

	// A leading benign filler paragraph (unrelated unconditional obligation).
	b.add([]dsl.Constraint{{
		ID: cid(b.file, len(b.paragraphs), 0), Kind: dsl.KindObligation,
		Actor: domModal.Actor, Action: domModal.Actions[0],
	}})

	// Cluster 1: modal obligation-vs-prohibition contradiction.
	plantModalContradiction(b, r, domModal)
	// Cluster 2: multi-antecedent obligation-vs-prohibition contradiction.
	plantMultiAntecedentContradiction(b, r, domMulti)
	// Cluster 3: a second modal obligation-vs-prohibition contradiction in a
	// disjoint domain. (Formerly a permission-vs-prohibition cluster, certified
	// clean by the permission-collision reversal — replaced with a genuine pair.)
	plantModalContradiction(b, r, domModal2)

	// Cluster 4: only-if near-miss (the plain-conditional pair). C and D are
	// INDEPENDENT antecedents on the SAME act so ¬C∧D is reachable; the first half is
	// a PLAIN conditional (OnlyIf=false), flippable by interpret.Probe.
	plantOnlyIfNearMiss(b, domOnlyIf)

	return MessySpec{
		Doc:                   b.document(),
		PlantedContradictions: 3, // modal + multi-antecedent + second modal
		OnlyIfNearMisses:      1, // the plain-conditional pair
	}
}

// plantOnlyIfNearMiss wires the only-if near-miss: obligation(act, when=C,
// OnlyIf=FALSE) in paragraph A and obligation(act, when=D) in paragraph B, on the
// SAME actor and the SAME act, with C and D on INDEPENDENT variables so ¬C∧D is
// reachable. Under the plain reading this is SAT (both are forward implications of
// the same act, same sense). interpret.Probe flips the first to only_if, derives the
// contrapositive ¬C ⟹ ¬act, and finds the ¬C∧D clash — so it emits a QUESTION on
// paragraph A's constraint. The gold near-miss count is 1.
//
// It deliberately reuses the only-if flavor's act/variable constants so the shape
// is identical to flavorOnlyIfContrapositive control (a), but planted directly into
// the messy doc (not a separate Spec). dom only supplies the actor.
func plantOnlyIfNearMiss(b *builder, dom domain) {
	whenC := &dsl.Condition{Variable: oiVarReply, Op: dsl.OpEq, Value: oiValReply}
	whenD := &dsl.Condition{Variable: oiVarKind, Op: dsl.OpEq, Value: oiValKind}

	pa := len(b.paragraphs)
	b.add([]dsl.Constraint{{
		ID: cid(b.file, pa, 0), Kind: dsl.KindObligation,
		Actor: dom.Actor, Action: oiAct, When: cloneCond(whenC), OnlyIf: false,
	}})
	pb := len(b.paragraphs)
	b.add([]dsl.Constraint{{
		ID: cid(b.file, pb, 0), Kind: dsl.KindObligation,
		Actor: dom.Actor, Action: oiAct, When: cloneCond(whenD),
	}})
}
