package corpusgen

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"sort"
	"strconv"
	"strings"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// Contradiction flavors. Each plants a genuinely-UNSAT pair (or triple) of
// constraints across two distinct paragraphs, so the contradiction survives
// the end-to-end per-paragraph confidence gate (a contradiction whose two
// halves sit in ONE paragraph could be discounted as a single-lift artifact).
const (
	// flavorModal: obligation on (actor, action, when) in paragraph A and a
	// prohibition on the SAME (actor, action, when) in paragraph B. UNSAT
	// because the action Bool must be both true and false under the antecedent.
	flavorModal = "modal"

	// flavorTiming: an obligation to perform an action within max_sec=X in
	// paragraph A and an obligation to perform the SAME action after min_sec=Y
	// in paragraph B, with Y > X. UNSAT because the action time must satisfy
	// t <= X and t >= Y simultaneously with Y > X.
	flavorTiming = "timing"

	// flavorMutex: a mutual-exclusion forbidding actionA together with actionB
	// in paragraph A, plus obligations to perform actionA (paragraph B) and
	// actionB (paragraph C) under the SAME antecedent. UNSAT because the two
	// obligations jointly require both actions the mutex forbids together.
	flavorMutex = "mutex"

	// flavorModalObfuscated: a NEAR-MISS variant of flavorModal. It plants the
	// SAME genuine obligation-vs-prohibition contradiction — actor IDENTICAL and
	// When (antecedent) IDENTICAL on both halves — but surface-varies ONLY the
	// Action between the two halves along the RECOVERABLE axes (a dropped
	// stop-word/article, or a synonym). It originally documented a MISS baseline,
	// because lowering keyed the action Bool on the rigid `actor|action` surface
	// string and the two variants declared DISTINCT Bools. The
	// action-canonicalisation step has since landed: the two surfaces now fold to
	// one canonical act, the shared Bool is forced D ∧ ¬D, and detection catches
	// it — the model-free matrix scores it recall 1.0. It remains a TRUE plant but
	// is NOT in allFlavors: it is opt-in via Options.ContradictionFlavors so it
	// never perturbs the default mix until a caller opts in.
	flavorModalObfuscated = "modal_obfuscated"

	// flavorAntonym: a contradiction whose two halves carry TRUE-BINARY ANTONYM
	// verbs in the SAME modality on the SAME (actor, object, When). With a true
	// binary antonym pair where accept ≡ ¬deny (and allow ≡ ¬block), two
	// same-modality constraints over antonym verbs are CONTRADICTORY:
	// obligation("accept <obj>") + obligation("deny <obj>") demands both the
	// accept decision and its negation; prohibition("allow <obj>") +
	// prohibition("block <obj>") forbids both a decision and its negation,
	// leaving no satisfying decision. This originally documented a MISS baseline
	// (lowering keyed the action Bool on the literal `actor|action` string, so
	// "accept request" and "deny request" declared DISTINCT, unrelated Bools and
	// the antonymy was invisible). the antonym sign-fold (antonym-aware polarity-flip
	// canonicalisation) has since landed: same-(actor, object, When) antonym verbs
	// now fold to one decision with flipped sense, the pair goes UNSAT, and
	// detection catches it — the model-free matrix scores it recall 1.0. It
	// remains a TRUE plant but, like flavorModalObfuscated/flavorMutexScope, is NOT
	// in allFlavors — it is opt-in via Options.ContradictionFlavors so it never
	// perturbs the default mix until a caller opts in.
	flavorAntonym = "antonym"

	// flavorActorDrift: a GENUINE same-(action, When) obligation-vs-prohibition
	// contradiction whose two halves belong to ONE actor IN MEANING, but one
	// half's Actor field is BLANKED (empty string — the DSL's "no actor", exactly
	// what a dropped-actor lift produces) while the other names the document's
	// single actor A. Action and When are IDENTICAL on both halves; only the Actor
	// surface differs (A vs ""). This models the cross-paragraph "dropped / varied
	// actor" mislift (recall-baseline.md, actor defaulting slice (1)): the model renders the
	// actor on one half and drops it on the other, so a genuinely-opposing pair
	// never shares an (actor, action, when) signature.
	//
	// This originally documented a MISS baseline (lowering keyed the action Bool
	// on `actor|action`, so "A|deny" and "|deny" declared DISTINCT Bools and no
	// collision fired). actor defaulting (a post-lift actor-defaulting normalizer: when a
	// document carries exactly ONE distinct non-blank actor, default blank actors
	// to it) has since landed and is applied on the detection path via
	// canon.NormalizeActors (see score.go): the blank half's actor is rewritten to
	// A, the two halves collide, the pair goes UNSAT, and detection catches it —
	// the model-free matrix scores it recall 1.0. It remains a TRUE plant but, like
	// the other measurement flavors, is NOT in allFlavors — it is opt-in via
	// Options.ContradictionFlavors so it never perturbs the default mix until a
	// caller opts in. The gold cites BOTH paragraphs.
	flavorActorDrift = "actor_drift"

	// flavorMutexScope: a MEASUREMENT variant of flavorMutex. One side is an
	// UNCONDITIONAL mutual-exclusion mutual_exclusion(A, excludes=[B]) with
	// When=nil; the other side is a pair of CONDITIONAL obligations
	// obligation(A, when=W) and obligation(B, when=W) under the SAME antecedent
	// W. It MEASURES whether the current lowering already catches an
	// unconditional mutex overlapping conditional obligations. Genuinely UNSAT when W is
	// satisfiable: under W both A and B are required, but the unconditional
	// mutex forbids them together. The measurement has resolved: current lowering
	// DOES catch an unconditional mutex overlapping conditional obligations,
	// so this scores TP — the model-free matrix records it
	// at recall 1.0. It remains a TRUE plant but, like flavorModalObfuscated, is
	// NOT in allFlavors — it is opt-in via Options.ContradictionFlavors so it never
	// perturbs the default mix.
	flavorMutexScope = "mutex_scope"

	// flavorMultiAntecedent: a GENUINE obligation-vs-prohibition contradiction
	// split across TWO DIFFERENT antecedents. obligation(actor, action, When=A)
	// in paragraph A and prohibition(actor, action, When=B) in paragraph B —
	// SAME actor and SAME action, but A != B. Crucially A and B are JOINTLY
	// SATISFIABLE: they gate on TWO DIFFERENT variables (e.g. A = role == admin,
	// B = mode == maintenance), so there exists a world where both hold at once.
	// In that world the obligation requires the action and the prohibition
	// forbids it — a genuine contradiction.
	//
	// This originally documented a MISS baseline: each constraint lowered into its
	// OWN implication keyed on its own antecedent (A => act, B => ¬act), and the
	// solver evaluated each check-block alone, never forming the conjunction A∧B
	// under which the two implications collide. The multi-antecedent probe has
	// since landed: the detector now reasons about the JOINT satisfiability of the
	// two distinct antecedents, the contradiction surfaces under A∧B, and detection
	// catches it — the model-free matrix scores it recall 1.0. It remains a TRUE
	// plant but, like the other measurement flavors, is NOT in allFlavors — it is
	// opt-in via Options.ContradictionFlavors so it never perturbs the default mix
	// until a caller opts in. The gold cites BOTH paragraphs.
	flavorMultiAntecedent = "multi_antecedent"

	// flavorObligationVsPermission: a permission(X) + prohibition(X) shape on the
	// SAME actor + SAME act. As of the permission-collision reversal this is NOT a
	// contradiction — it is CLEAN (a permission is a liberty that is never
	// *violated* by a co-applicable prohibition; the holder simply declines to
	// exercise it, so permission(X) ∧ prohibition(X) is always satisfiable). The
	// shape is no longer in AllScorableFlavors and no longer has a contradiction
	// switch arm; the prose now lives as a precision CLEAN CONTROL (gold = nil) in
	// plantPermissionVsProhibitionCleanControls. The constant is retained only for
	// Options.ContradictionFlavors parsing and the tests asserting it is NOT in
	// allFlavors.
	flavorObligationVsPermission = "obligation_vs_permission"

	// flavorNumericRangeClash: a GENUINE value-domain contradiction with TWO
	// variants (the variant is drawn per spec). Both plant two KindValueDomain
	// constraints whose bounds canonicalize to the SAME quantity yet cannot be
	// jointly satisfied:
	//
	//   - SINGLE-VAR: domain(Bound{q, >=, 1}) in paragraph A and
	//     domain(Bound{q, <=, 0}) in paragraph B on the same canonicalized
	//     quantity. UNSAT in the unconditional check — the two bounds land in the
	//     existing unsat core under both constraint names. Covers pkix-serial
	//     and the forced-negative dns-ttl reduction.
	//   - RATIO: a ceiling domain(Bound{q, <=, "3/4·Max"}) and an assignment
	//     domain(Bound{q, ==, "Max"}) (i.e. 1/1·Max) over the same quantity. The
	//     ratio probe synthesises the cleared form (4·q ≤ 3·Max ∧ q = Max ∧
	//     reachable range) → UNSAT, recorded as a firing DomainProbe. Covers ndp.
	//     Per the fragment rule every coefficient is a literal numeral.
	//
	// Detection catches both on current code (the value-domain detector): the single-var
	// clash surfaces in the main unsat core and the ratio clash in a firing
	// DomainProbe, and defect.Classify reports a KindContradiction citing both
	// paragraphs. Like flavorObligationVsPermission it is a TRUE plant but NOT in
	// allFlavors — it exercises the new value-domain Kind and is opt-in via
	// Options.ContradictionFlavors so the default mix stays domain-free until a
	// caller opts in. The gold cites BOTH paragraphs.
	flavorNumericRangeClash = "numeric_range_clash"

	// flavorModalStrength: the GENUINE REQUIRED∧OPTIONAL modal-strength conflict
	// (the LDAP "MUST <attr> here, MAY-to-omit <attr> there" shape). The omit pole
	// is rendered as a PROHIBITION of the very act the obligation mandates —
	// obligation(actor, "set <attr>") in paragraph A and prohibition(actor,
	// "set <attr>") on the SAME actor/act in paragraph B.
	// It fires through the EXISTING obligation/prohibition fold: both
	// poles key the same act Bool (identical verb, no antonym fold) and the
	// prohibition flips the sense, so the shared Bool is forced D∧¬D → UNSAT. No
	// new detector, Kind, or probe — modal_strength's contribution is the semantic
	// frame, not new machinery. Detection catches it on current code, so it is a
	// TRUE plant; but like flavorObligationVsPermission it is NOT in allFlavors —
	// it is opt-in via Options.ContradictionFlavors so the default mix stays
	// modal-strength-free until a caller opts in AND the lift earns the
	// omit-as-prohibition polarity. The gold cites BOTH paragraphs.
	flavorModalStrength = "modal_strength"

	// flavorObjectDrift: the OBJECT-GRANULARITY recognition plant. It plants a GENUINE
	// obligation-vs-prohibition pair on ONE shared (actor, canonical act) — so the
	// gold is a real UNSAT contradiction — but realizes the INVERSION that makes it
	// a recognition flavor: each half's paragraph Text carries a DRIFTED prose
	// surface (the user-turn source, object qualifiers diverging in the
	// http-content-length way) while its Constraints carry the ALIGNED canonical
	// signature (the lift target). Both halves' Constraint.Action canonicalizes
	// (dsl.CanonicalizeAction) to ONE surface, so lower.ensureBoolAct keys ONE act
	// Bool and the aligned form lowers ¬D ∧ D = UNSAT. The drift is on INCIDENTAL
	// qualifiers only; the DISTINGUISHING object-identity token is SHARED and
	// present on BOTH halves (the conflict-bearing token is never
	// drifted). Like the other measurement flavors it is a TRUE plant but NOT in
	// allFlavors — it is opt-in via Options.ContradictionFlavors so the default mix
	// stays object-drift-free until a caller opts in. The gold
	// cites BOTH paragraphs.
	flavorObjectDrift = "object_drift"

	// flavorSignatureConsistency: the SURFACE-INVARIANT-LIFT recognition plant. It
	// GENERALIZES flavorObjectDrift from the one hardcoded http-content-length
	// case into a GENERATOR over the canon-safe surface-variance axes on which
	// real lifts diverge: identifier casing/separator (serialNumber /
	// serial_number / serial number), actor elision (named <-> blank), and clause
	// order. It plants a GENUINE obligation-vs-prohibition pair on ONE shared
	// (actor, canonical act, when) — so the gold is a real UNSAT contradiction —
	// and realizes the recognition INVERSION: each half's paragraph Text carries a
	// randomly-drawn SURFACE VARIANT (the drifted user-turn prose) while its
	// Constraint carries the ALIGNED canonical signature (the lift target).
	//
	// SINGLE-ACTOR BY CONSTRUCTION: the named actor is the domain's single actor
	// (dom.Actor), identical to the filler actor, so the document names exactly one
	// distinct actor. A half whose Constraint.Actor is BLANKED ("") is therefore
	// folded back to dom.Actor by canon.NormalizeActors on the detection path
	// (score.go) — the actor-elision axis exercised end-to-end. Both halves'
	// Constraint.Action is the canonical surface, so after the blank fold both key
	// ONE act Bool in lower.ensureBoolAct and the opposing modalities lower
	// ¬D ∧ D = UNSAT.
	//
	// AXIS SCOPE IS DELIBERATE: only the separator/casing/actor-elision/clause-
	// order axes the surface-canonicalization steps fold at the KEY level are
	// drawn. VERB-MEANING variance is EXCLUDED (the canon step refuses verb
	// synonyms as FP-prone), and the DISTINGUISHING object token is SHARED and
	// never drifted. Article variance is EXCLUDED — CanonicalizeActor
	// deliberately does NOT strip the article, so "the server"/"server" would key
	// DISTINCT Bools and would NOT lower to UNSAT; named<->blank is the only actor
	// axis. Like the other measurement flavors it is a TRUE plant but NOT in
	// allFlavors — it is opt-in via Options.ContradictionFlavors so the default mix
	// stays signature-consistency-free until a caller opts in. The gold
	// cites BOTH paragraphs.
	flavorSignatureConsistency = "signature_consistency"

	// flavorOnlyIfContrapositive: the ONLY-IF EXCLUSIVITY plant — the
	// contrapositive-derivation centerpiece.
	// It plants obligation(act, when=C, OnlyIf=true) in paragraph A and
	// obligation(act, when=D) in paragraph B, with ¬C∧D REACHABLE and the two acts
	// ALIGNED to one Bool. "act only if C" is NECESSITY (C ⟹ act is necessary), so
	// the lowering derives the contrapositive ¬C ⟹ ¬act; under the reachable world
	// ¬C∧D it clashes with paragraph B's D ⟹ act (¬act ∧ act = UNSAT). The
	// detection is partly MODEL-FREE: the contrapositive is the solver's, not the
	// model's — the gold cites BOTH paragraphs and the collision surfaces through
	// the EXISTING emitAntecedentPairBlocks/classifyPairContradictions machinery
	// (no new probe, no new defect kind).
	//
	// SOUNDNESS rests only on the ¬C→¬act half (design resolution 7); the C→act
	// half is inherited from the plain-conditional lowering and is orthogonal. The
	// four must-not-fire controls (planted into clean specs via
	// OnlyIfContrapositiveControls) pin precision: (a) plain-conditional (OnlyIf
	// false → no contrapositive → SAT), (b) mutex-antecedent (¬C∧D unreachable →
	// Check1 UNSAT → not reported), (c) lone only-if (no opposing constraint →
	// self-pair suppressed → SAT), (d) permission mis-tagged only_if (OnlyIf inert
	// on a permission → SAT). Like the other measurement flavors it is a TRUE plant
	// but NOT in allFlavors — opt-in via Options.ContradictionFlavors so the default
	// mix stays only-if-free until a caller opts in. The gold cites BOTH
	// paragraphs.
	flavorOnlyIfContrapositive = "only_if_contrapositive"

	// flavorPermissionVsObligation: the SOUNDNESS-FIX sibling of
	// flavorObligationVsPermission. It plants permission(actor, accept, When=A) in
	// paragraph A and a CONDITIONAL obligation(actor, deny, When=B) in paragraph B
	// over the SAME actor and the SAME folded act (accept ≡ ¬deny in the antonym
	// lexicon), with A and B DIFFERENT but JOINTLY REACHABLE antecedents. Because
	// prohibition(accept) ≡ obligation(deny), this is SEMANTICALLY IDENTICAL to the
	// permission-vs-prohibition shape, just expressed with an obligation partner.
	// As of the permission-collision reversal this is NOT a contradiction — it is
	// CLEAN (a permission is never violated by a co-applicable opposite-sense
	// obligation). The shape is no longer in AllScorableFlavors and has no
	// contradiction switch arm; the prose now lives as a precision CLEAN CONTROL
	// (gold = nil) in plantPermissionVsProhibitionCleanControls. The constant is
	// retained only for Options.ContradictionFlavors parsing and the tests
	// asserting it is NOT in allFlavors.
	flavorPermissionVsObligation = "permission_vs_obligation"

	// flavorValueDistinctness: the SAME-TRIGGER-TWO-VALUES plant (the tls13 shape).
	// It plants TWO obligation MANDATES on the SAME single-valued outcome (same
	// actor + same canonical attribute, e.g. "alert") carrying DIFFERENT
	// categorical values (e.g. illegal_parameter vs unsupported_extension) over
	// INDEPENDENT but JOINTLY REACHABLE triggers. A single-valued outcome cannot
	// equal two distinct values at once: the mandate collision probe's Check1
	// (triggers jointly reachable) is SAT and Check2 (out==V1 ∧ out==V2 under the
	// global value-distinct axiom) is UNSAT, so defect.classifyValueDistinctness
	// emits a KindContradiction citing both paragraphs. Like the other measurement
	// flavors it is a TRUE plant but NOT in allFlavors — opt-in via
	// Options.ContradictionFlavors so the default mix stays mandate-free. The gold
	// cites BOTH paragraphs.
	flavorValueDistinctness = "value_distinctness"

	// flavorConjunctiveAntecedent: a GENUINE obligation-vs-prohibition
	// contradiction whose two halves share the SAME conjunctive antecedent
	// (WhenAll = A∧B), on the SAME actor + SAME action. obligation(act | A∧B) in
	// paragraph A and prohibition(¬act | A∧B) in paragraph B. The two conjuncts
	// gate DISTINCT variables (conjVarA / conjVarB) so the conjunction itself is
	// satisfiable (the obligation alone is consistent); under A∧B the shared act
	// Bool is forced both true (obligation) and false (prohibition) — a genuine
	// contradiction. This is the conjunctive-lowering positive plant: it
	// exercises the WhenAll lowering path and surfaces via the
	// conjunction's own per-antecedent block. The
	// complementary must-NOT-fire conjunctive 0-FP shape lives in
	// plantMutuallyExclusiveAntecedentControls. Like the other
	// measurement flavors it is a TRUE plant but NOT in allFlavors — it exercises
	// the new conjunctive antecedent and is opt-in via Options.ContradictionFlavors
	// so the default mix stays conjunction-free until a caller opts in. The
	// gold cites BOTH paragraphs.
	flavorConjunctiveAntecedent = "conjunctive_antecedent"
)

// allFlavors is the default eligible set, in stable order. The opt-in
// measurement flavors (flavorModalObfuscated, flavorAntonym, etc.) are
// deliberately excluded so the default mix stays scoped to the three baseline
// shapes; they are now all detectable (see each flavor's
// doc), and remain opt-in via Options.ContradictionFlavors. The full scorable
// set lives in AllScorableFlavors (matrix.go).
var allFlavors = []string{flavorModal, flavorTiming, flavorMutex}

// Generate produces count Specs deterministically: the same (seed, count,
// opts) always yields deep-equal Specs. All randomness flows through a single
// seeded *rand.Rand, consumed in a fixed order per spec, so the stream is
// reproducible.
//
// Each Spec is a multi-paragraph dsl.Document. The planted outcome (its Kind)
// is drawn from opts.DefectMix; the gold (Expected) is CONSTRUCTED from the
// plant — see the package doc on the no-circularity property. Generate never
// lowers or solves anything.
func Generate(seed int64, count int, opts Options) []Spec {
	o := opts.normalize()
	r := rand.New(rand.NewSource(seed))

	kinds := weightedKinds(o.DefectMix)
	flavors := o.ContradictionFlavors
	if len(flavors) == 0 {
		flavors = allFlavors
	}

	specs := make([]Spec, 0, count)
	for i := 0; i < count; i++ {
		kind := kinds[r.Intn(len(kinds))]
		dom := pickDomain(r, o.Domains)
		file := fmt.Sprintf("%s-%d.md", o.FilePrefix, i)

		var spec Spec
		switch kind {
		case KindContradiction:
			flavor := flavors[r.Intn(len(flavors))]
			spec = generateContradiction(r, o, dom, file, flavor)
		case KindGap:
			spec = generateGap(r, o, dom, file)
		default: // KindClean
			spec = generateClean(r, o, dom, file)
		}
		specs = append(specs, spec)
	}
	return specs
}

// weightedKinds expands a DefectMix weight map into a flat, deterministically
// ordered slice that Generate samples uniformly. Kinds are emitted in a fixed
// order (contradiction, gap, clean) so the expansion is stable regardless of
// Go map iteration order.
func weightedKinds(mix map[string]int) []string {
	order := []string{KindContradiction, KindGap, KindClean}
	var out []string
	for _, k := range order {
		for j := 0; j < mix[k]; j++ {
			out = append(out, k)
		}
	}
	if len(out) == 0 {
		// Degenerate mix (all zero / only unknown keys): fall back to clean so
		// Generate always produces a valid spec rather than panicking.
		out = []string{KindClean}
	}
	return out
}

// builder accumulates paragraphs for one spec under the line-layout contract,
// assigning each a deterministic line range and content hash as it is added.
type builder struct {
	file       string
	paragraphs []dsl.Paragraph
}

// add appends a one-sentence paragraph carrying the given constraints and
// returns the paragraph's index (its position, which fixes its line range).
//
// The generator is the SINGLE SOURCE OF TRUTH for a paragraph's prose: Text is
// rendered from the constraints via renderConstraints (dsl.Pretty, collapsed to
// one physical line) and the Hash is computed from that Text using the same
// normalisation internal/parse uses for content hashing. emit.go lays out the.
// md from this Text verbatim — it never re-renders or restamps.
func (b *builder) add(constraints []dsl.Constraint) int {
	idx := len(b.paragraphs)
	line := lineForParagraph(idx)
	text := renderConstraints(constraints)
	b.paragraphs = append(b.paragraphs, dsl.Paragraph{
		Hash:        paragraphHash(text),
		SourceFile:  b.file,
		StartLine:   line,
		EndLine:     line,
		Text:        text,
		Constraints: constraints,
	})
	return idx
}

// addWithText appends a one-sentence paragraph whose prose Text is supplied
// DIRECTLY (not derived from its constraints) while its Constraints carry the
// gold signature. It is the object_drift INVERSION primitive: every other plant
// keeps Text == renderConstraints(Constraints) (the round-trip identity), but the
// recognition flavor deliberately breaks that identity — the user-turn source
// (Text) is the DRIFTED prose while the lift target (Constraints) is the ALIGNED
// canonical signature. The Hash is computed from the supplied Text (the on-disk
// body emit.go will write), so spans and content hashing stay consistent; only
// the Text<->Constraints derivation is bypassed. The caller owns the drift.
func (b *builder) addWithText(text string, constraints []dsl.Constraint) int {
	idx := len(b.paragraphs)
	line := lineForParagraph(idx)
	collapsed := strings.Join(strings.Fields(text), " ")
	b.paragraphs = append(b.paragraphs, dsl.Paragraph{
		Hash:        paragraphHash(collapsed),
		SourceFile:  b.file,
		StartLine:   line,
		EndLine:     line,
		Text:        collapsed,
		Constraints: constraints,
	})
	return idx
}

// renderConstraints lowers a paragraph's constraints to a SINGLE physical line
// of prose via dsl.Pretty. Each constraint is rendered, any internal
// whitespace/newlines are collapsed to single spaces, and the per-constraint
// renderings are joined with a space. The result is guaranteed single-line,
// which enforces the one-sentence-per-paragraph / line-layout contract at the
// point of paragraph creation (the spans depend on it). This is the ONLY place
// prose is derived; emit.go consumes Paragraph.Text verbatim.
func renderConstraints(constraints []dsl.Constraint) string {
	sentences := make([]string, 0, len(constraints))
	for _, c := range constraints {
		s := strings.Join(strings.Fields(dsl.Pretty(c)), " ")
		if s != "" {
			sentences = append(sentences, s)
		}
	}
	return strings.Join(sentences, " ")
}

// span returns the Span for the paragraph at index i.
func (b *builder) span(i int) Span {
	p := b.paragraphs[i]
	return Span{File: b.file, StartLine: p.StartLine, EndLine: p.EndLine}
}

// document assembles the dsl.Document from the accumulated paragraphs.
func (b *builder) document() dsl.Document {
	return dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		SourceFile:    b.file,
		Paragraphs:    b.paragraphs,
	}
}

// cid builds a stable constraint ID "<file>:p<para>:<n>" so IDs are unique
// within a spec and traceable to their paragraph.
func cid(file string, para, n int) string {
	return fmt.Sprintf("%s:p%d:%d", file, para, n)
}

// goldSpans sorts spans by (File, StartLine) so GoldDefect equality is
// order-insensitive against a detector's reported spans.
func goldSpans(spans ...Span) []Span {
	out := append([]Span(nil), spans...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].StartLine < out[j].StartLine
	})
	return out
}

// generateContradiction plants one cross-paragraph contradiction of the given
// flavor, surrounded by filler. The gold cites exactly the planted paragraphs.
func generateContradiction(r *rand.Rand, o Options, dom domain, file, flavor string) Spec {
	b := &builder{file: file}
	// Pre-roll the leading filler so the planted paragraphs land at varied
	// positions across the corpus (and their spans vary accordingly).
	leadFiller(b, r, o, dom)

	// The permission-collision flavors were REVERSED (a permission is never
	// violated by a co-applicable prohibition / opposite-sense obligation), so
	// these names now map to a CLEAN spec, not a contradiction. If a caller still
	// elects them via Options.ContradictionFlavors, plant the (clean) perm prose
	// and return a spec with NO gold so the name stays honest to its new meaning.
	if flavor == flavorObligationVsPermission || flavor == flavorPermissionVsObligation {
		if flavor == flavorObligationVsPermission {
			plantPermissionContradiction(b, r, dom)
		} else {
			plantPermissionVsObligation(b, r, dom)
		}
		trailFiller(b, r, o, dom)
		return Spec{Doc: b.document(), Kind: KindClean}
	}

	var goldParas []int
	switch flavor {
	case flavorTiming:
		goldParas = plantTimingContradiction(b, r, dom)
	case flavorMutex:
		goldParas = plantMutexContradiction(b, r, dom)
	case flavorModalObfuscated:
		goldParas = plantModalObfuscatedContradiction(b, r, dom)
	case flavorAntonym:
		goldParas = plantAntonymContradiction(b, r, dom)
	case flavorActorDrift:
		goldParas = plantActorDriftContradiction(b, r, dom)
	case flavorMutexScope:
		goldParas = plantMutexScopeContradiction(b, r, dom)
	case flavorMultiAntecedent:
		goldParas = plantMultiAntecedentContradiction(b, r, dom)
	case flavorConjunctiveAntecedent:
		goldParas = plantConjunctiveAntecedentContradiction(b, r, dom)
	case flavorNumericRangeClash:
		goldParas = plantNumericRangeClash(b, r, dom)
	case flavorModalStrength:
		goldParas = plantModalStrengthContradiction(b, r, dom)
	case flavorObjectDrift:
		goldParas = plantObjectDriftContradiction(b, r, dom)
	case flavorSignatureConsistency:
		goldParas = plantSignatureConsistency(b, r, dom)
	case flavorOnlyIfContrapositive:
		goldParas = plantOnlyIfContrapositive(b, r, dom)
	case flavorValueDistinctness:
		goldParas = plantValueDistinctness(b, r, dom)
	default: // flavorModal
		goldParas = plantModalContradiction(b, r, dom)
	}

	trailFiller(b, r, o, dom)

	spans := make([]Span, 0, len(goldParas))
	for _, p := range goldParas {
		spans = append(spans, b.span(p))
	}
	return Spec{
		Doc:  b.document(),
		Kind: KindContradiction,
		Expected: []GoldDefect{{
			Kind:        KindContradiction,
			SourceSpans: goldSpans(spans...),
		}},
	}
}

// plantModalContradiction wires an obligation and a prohibition on the SAME
// (actor, action, when) into two paragraphs. Genuinely UNSAT: the action Bool
// must be both asserted and negated under the antecedent.
func plantModalContradiction(b *builder, r *rand.Rand, dom domain) []int {
	action := dom.Actions[r.Intn(len(dom.Actions))]
	state := dom.StateVals[r.Intn(len(dom.StateVals))]
	when := &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpEq, Value: state}

	pa := len(b.paragraphs)
	a := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pa, 0), Kind: dsl.KindObligation,
			Actor: dom.Actor, Action: action, When: cloneCond(when),
		}},
	)
	pb := len(b.paragraphs)
	bIdx := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pb, 0), Kind: dsl.KindProhibition,
			Actor: dom.Actor, Action: action, When: cloneCond(when),
		}},
	)
	return []int{a, bIdx}
}

// obfuscationVariant names the surface transform applied to the SECOND half of
// an obfuscated modal plant. Half A always carries the canonical surface
// (obfModalBaseAction); half B carries the transformed surface. The actor and
// When are IDENTICAL on both halves — only the Action surface differs.
type obfuscationVariant struct {
	Name        string // stable label, used by tests
	HalfAction  string // surface for half A (the obligation)
	HalfBAction string // surface for half B (the prohibition)
}

// obfuscationVariants enumerates the RECOVERABLE surface transforms. Both keep
// the contradiction genuine (a human, or a canonicalising lift, reads them as
// the same act): only the literal Action STRING differs, which is exactly what
// lower.ensureBoolAct's rigid `actor|action` key fails to bridge.
//
//   - stopword: half A "deny the request", half B "deny request" (dropped
//     article — a stop-word edit, same head verb).
//   - synonym:  half A "reject the request", half B "deny request" (synonym
//     head verb AND dropped article).
//
// These literal strings are the action-canonicalisation contract: the canonicaliser
// must collapse each pair to one act for detection to recover the contradiction.
var obfuscationVariants = []obfuscationVariant{
	{Name: "stopword", HalfAction: "deny the request", HalfBAction: "deny request"},
	{Name: "synonym", HalfAction: "reject the request", HalfBAction: "deny request"},
}

// plantModalObfuscatedContradiction plants the SAME genuine obligation-vs-
// prohibition contradiction as plantModalContradiction — actor IDENTICAL and
// When (antecedent) IDENTICAL on both halves — but surface-varies ONLY the
// Action between the two halves along a RECOVERABLE axis (a dropped article or a
// synonym; see obfuscationVariants). The identical actor+When are precisely what
// keep the contradiction recoverable by detection.
//
// On CURRENT code this plant solves SAT: lower.ensureBoolAct keys the action
// Bool on the literal `actor|action` string, so the two differing surfaces
// declare DISTINCT Bools and no collision fires. The model-free scorer therefore
// records this as a MISS (FN) — the intended baseline (see the flavor doc).
//
// The gold still cites BOTH paragraphs, identical in shape to the normal modal
// flavor's gold.
func plantModalObfuscatedContradiction(b *builder, r *rand.Rand, dom domain) []int {
	variant := obfuscationVariants[r.Intn(len(obfuscationVariants))]
	state := dom.StateVals[r.Intn(len(dom.StateVals))]
	when := &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpEq, Value: state}

	pa := len(b.paragraphs)
	a := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pa, 0), Kind: dsl.KindObligation,
			Actor: dom.Actor, Action: variant.HalfAction, When: cloneCond(when),
		}},
	)
	pb := len(b.paragraphs)
	bIdx := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pb, 0), Kind: dsl.KindProhibition,
			Actor: dom.Actor, Action: variant.HalfBAction, When: cloneCond(when),
		}},
	)
	return []int{a, bIdx}
}

// Antonym surfaces. These are the true-binary antonym verb phrases the antonym
// plants and controls share, so the generator, fixtures and tests all key
// on ONE source of truth. The object is fixed ("request") except where a
// cross-object control deliberately varies it. With accept ≡ ¬deny and
// allow ≡ ¬block, each pair denotes a decision and its exact negation.
const (
	antonymObject      = "request" // shared object for the antonym verbs
	antonymCrossObject = "payment" // a DIFFERENT object => a distinct decision

	// Obligation-pair antonyms: "accept request" vs "deny request".
	antonymAccept = "accept " + antonymObject
	antonymDeny   = "deny " + antonymObject
	// Prohibition-pair antonyms: "allow request" vs "block request".
	antonymAllow = "allow " + antonymObject
	antonymBlock = "block " + antonymObject

	// Cross-object surface used by the cross-object clean control: "deny payment".
	antonymDenyCross = "deny " + antonymCrossObject

	// antonymCrossActor and antonymCrossActor2 are SECOND/THIRD actors, distinct
	// from any domain Actor and from each other, used by the antonym clean
	// controls. They carry the cross-object and cross-actor consistent shapes so
	// those shapes never touch the domain actor's accept/deny Bools — the domain
	// actor's accept/deny is conditionally constrained by the cross-modality
	// shapes, and an UNCONDITIONAL obligation on the same Bool would create a
	// genuine contradiction. Keeping the cross shapes on dedicated actors keeps
	// every control satisfiable.
	antonymCrossActor  = "the downstream service"
	antonymCrossActor2 = "the upstream gateway"
)

// antonymVariant names a same-modality antonym contradiction variant. Both
// halves share the actor, the object, and the When antecedent; they differ ONLY
// in the antonym verb (and, for the prohibition variant, the modality is
// prohibition on both halves). HalfAction and HalfBAction are the two antonym
// surfaces; Kind is the modality both halves carry.
type antonymVariant struct {
	Name        string   // stable label, used by tests
	Kind        dsl.Kind // the modality BOTH halves carry
	HalfAction  string   // antonym surface for half A
	HalfBAction string   // antonym surface for half B
}

// antonymVariants enumerates the two CONTRADICTORY same-modality antonym shapes
// from the settled truth table:
//
//   - obl_obl: obligation("accept request") + obligation("deny request") —
//     [must ¬D ∧ must D], demands a decision and its negation.
//   - pro_pro: prohibition("allow request") + prohibition("block request") —
//     forbids both a decision and its negation, leaving no satisfying choice.
//
// These literal strings are the antonym sign-fold contract: an antonym-aware canonicaliser
// must recognise accept ≡ ¬deny (and allow ≡ ¬block) on the SAME (actor, object,
// When) and flip one half's polarity so the pair goes UNSAT.
var antonymVariants = []antonymVariant{
	{Name: "obl_obl", Kind: dsl.KindObligation, HalfAction: antonymAccept, HalfBAction: antonymDeny},
	{Name: "pro_pro", Kind: dsl.KindProhibition, HalfAction: antonymAllow, HalfBAction: antonymBlock},
}

// plantAntonymContradiction plants a same-modality antonym contradiction: two
// constraints of the SAME modality on the SAME actor, SAME object, and SAME When
// (antecedent), differing ONLY in a true-binary antonym verb (accept/deny or
// allow/block; see antonymVariants). The shared actor+When are exactly what keep
// the contradiction recoverable; the antonymy is the one varied axis.
//
// On CURRENT code this plant solves SAT: lower.ensureBoolAct keys the action
// Bool on the literal `actor|action` string, so "accept request" and "deny
// request" declare DISTINCT, unrelated Bools and no collision fires. The
// model-free scorer therefore records this as a MISS (FN) — the intended
// baseline (see the flavor doc). the antonym sign-fold closes the gap by canonicalising the
// antonym pair (accept ≡ ¬deny) so the rendered DSL goes UNSAT.
//
// The gold cites BOTH paragraphs, identical in shape to the normal modal
// flavor's gold.
func plantAntonymContradiction(b *builder, r *rand.Rand, dom domain) []int {
	variant := antonymVariants[r.Intn(len(antonymVariants))]
	state := dom.StateVals[r.Intn(len(dom.StateVals))]
	when := &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpEq, Value: state}

	pa := len(b.paragraphs)
	a := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pa, 0), Kind: variant.Kind,
			Actor: dom.Actor, Action: variant.HalfAction, When: cloneCond(when),
		}},
	)
	pb := len(b.paragraphs)
	bIdx := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pb, 0), Kind: variant.Kind,
			Actor: dom.Actor, Action: variant.HalfBAction, When: cloneCond(when),
		}},
	)
	return []int{a, bIdx}
}

// actorDriftBlank is the DSL's representation of "no actor": an empty Actor
// string. A dropped-actor lift produces exactly this, and lower.ensureBoolAct
// keys the action Bool on `actor|action`, so a blank-actor half declares a
// DISTINCT Bool from the same act on a named actor. actor defaulting
// normalizer rewrites this blank to the document's single anchor actor.
const actorDriftBlank = ""

// plantActorDriftContradiction plants a GENUINE same-(action, When) obligation-
// vs-prohibition contradiction whose two halves belong to ONE actor in meaning,
// but one half's Actor field is BLANKED (actorDriftBlank == "") while the other
// names the domain's single actor A. Action and When are IDENTICAL on both
// halves; only the Actor surface differs (A vs ""). This is the dropped-actor
// mislift shape (recall-baseline.md, actor defaulting slice (1)).
//
// On CURRENT code this plant solves SAT: lower.ensureBoolAct keys the action
// Bool on `actor|action`, so "A|<action>" and "|<action>" declare DISTINCT,
// unrelated Bools and no obligation/prohibition collision fires. The model-free
// scorer therefore records this as a MISS (FN) — the intended baseline (see the
// flavor doc). actor defaulting closes the gap by defaulting the blank half's actor to A
// (the document's single non-blank actor), so the halves collide and go UNSAT.
//
// The obligation carries the BLANK actor and the prohibition names A (the order
// is fixed so tests can rely on which half is blanked); the contradiction is
// symmetric in meaning regardless. The gold cites BOTH paragraphs, identical in
// shape to the normal modal flavor's gold.
func plantActorDriftContradiction(b *builder, r *rand.Rand, dom domain) []int {
	action := dom.Actions[r.Intn(len(dom.Actions))]
	state := dom.StateVals[r.Intn(len(dom.StateVals))]
	when := &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpEq, Value: state}

	// Half A: obligation with the BLANKED actor (the dropped-actor half).
	pa := len(b.paragraphs)
	a := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pa, 0), Kind: dsl.KindObligation,
			Actor: actorDriftBlank, Action: action, When: cloneCond(when),
		}},
	)
	// Half B: prohibition naming the document's single actor A.
	pb := len(b.paragraphs)
	bIdx := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pb, 0), Kind: dsl.KindProhibition,
			Actor: dom.Actor, Action: action, When: cloneCond(when),
		}},
	)
	return []int{a, bIdx}
}

// Actor-drift clean-control surfaces. These are the actors and the per-shape
// actions the actor-defaulting tripwires key on, kept in one place so the
// generator, fixtures and tests share ONE source of truth.
//
//   - actorDriftActorA / actorDriftActorB are two genuinely-DISTINCT named
//     actors (distinct from each other and from any domain Actor). The
//     cross-actor (a) and multi-actor (b) shapes use them so the "two real
//     actors" condition is unambiguous and never touches the domain actor's
//     Bools.
//   - Each shape carries its OWN action surface (actorDriftActionA/B/C) so no two
//     control shapes ever share an (actor, action, When) footprint. Without
//     per-shape actions, e.g. shape (a)'s obligation(actorA, X, ==v0) and shape
//     (b)'s prohibition(actorA, X, ==v0) would collide ACROSS shapes into a
//     genuine same-Bool contradiction. Distinct actions keep every shape's Bools
//     disjoint, so each shape is satisfiable in isolation AND jointly.
const (
	actorDriftActorA = "the request handler"
	actorDriftActorB = "the policy engine"

	actorDriftActionA = "deny the request"   // shape (a): cross-actor
	actorDriftActionB = "block the upload"   // shape (b): multi-actor-with-blank
	actorDriftActionC = "discard the packet" // shape (c): all-blank
)

// plantActorDriftCleanControls appends the FALSE-POSITIVE tripwires for actor defaulting
// (cross-paragraph actor-defaulting in SINGLE-actor documents) onto a CLEAN
// spec. actor defaulting defaults a BLANK actor to the document's single non-blank actor
// ONLY when EXACTLY ONE distinct non-blank actor exists; these three shapes each
// deliberately violate that precondition, so the normalizer must NEVER fire a
// contradiction on them — on current code AND after actor defaulting lands. All halves
// here are kept satisfiable so a buggy normalizer that over-defaults is exactly
// what these controls would catch.
//
// Three shapes are planted:
//
//	(a) CROSS-ACTOR — obligation(actorDriftActorA, X, W) +
//	    prohibition(actorDriftActorB, X, W): two genuinely-DIFFERENT NAMED actors
//	    with opposing modalities on the SAME action and SAME When. Neither actor
//	    is blank, so there is nothing to default; the Bools key on distinct
//	    (actor, action) pairs and stay independent => SAT. A normalizer that
//	    wrongly merged two real actors would fire here.
//
//	(b) MULTI-ACTOR-with-blank — obligation(actorDriftBlank, X, W) +
//	    prohibition(actorDriftActorA, X, W), in a document that ALSO names a
//	    SECOND distinct actor (actorDriftActorB, via an unrelated obligation).
//	    Because the document carries >1 distinct non-blank actor, the
//	    single-anchor precondition FAILS and defaulting must NOT happen: the
//	    blank half stays blank, keys "|X" distinct from "actorDriftActorA|X" =>
//	    SAT. A normalizer that defaulted the blank to actorDriftActorA despite the
//	    ambiguity would fire here.
//
//	(c) ALL-BLANK — obligation(actorDriftBlank, X, ==v0) +
//	    prohibition(actorDriftBlank, X, !=v0): every actor blank, so there is NO
//	    single non-blank anchor to default to and defaulting must NOT happen. The
//	    two blank halves share the action but carry OPPOSED antecedents (== v0 /
//	    != v0), so even on current code (where both already key "|X") the
//	    implications never both fire => SAT. A normalizer that invented an anchor
//	    out of an all-blank document would have no actor to choose and must stay
//	    silent.
//
// None of these is ever UNSAT, on current code OR after actor defaulting. The spec stays
// clean with empty gold.
func plantActorDriftCleanControls(b *builder, dom domain) {
	if len(dom.StateVals) < 1 {
		return
	}
	v0 := dom.StateVals[0]
	whenEq := &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpEq, Value: v0}

	// Shape (a): two genuinely-different NAMED actors, opposing modalities, same
	// action (actorDriftActionA) and When. Two real actors => no dropped actor =>
	// no defaulting; distinct (actor, action) Bools => SAT.
	pa1 := len(b.paragraphs)
	b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pa1, 0), Kind: dsl.KindObligation,
			Actor: actorDriftActorA, Action: actorDriftActionA, When: cloneCond(whenEq),
		}},
	)
	pa2 := len(b.paragraphs)
	b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pa2, 0), Kind: dsl.KindProhibition,
			Actor: actorDriftActorB, Action: actorDriftActionA, When: cloneCond(whenEq),
		}},
	)

	// Shape (b): a blank-actor opposing constraint in a MULTI-actor document, on
	// its OWN action (actorDriftActionB). The opposing pair is
	// obligation(blank) + prohibition(actorDriftActorA); a SECOND distinct named
	// actor (actorDriftActorB) appears via an unrelated, independently-satisfiable
	// obligation so the document names >1 distinct actor and the single-anchor
	// precondition fails. On current code the blank keys "|actionB" distinct from
	// "actorDriftActorA|actionB" => SAT.
	pb1 := len(b.paragraphs)
	b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pb1, 0), Kind: dsl.KindObligation,
			Actor: actorDriftBlank, Action: actorDriftActionB, When: cloneCond(whenEq),
		}},
	)
	pb2 := len(b.paragraphs)
	b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pb2, 0), Kind: dsl.KindProhibition,
			Actor: actorDriftActorA, Action: actorDriftActionB, When: cloneCond(whenEq),
		}},
	)
	// Second distinct named actor, on a DISTINCT action so it cannot itself
	// collide with the opposing pair. This is what makes the document MULTI-actor.
	pb3 := len(b.paragraphs)
	b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pb3, 0), Kind: dsl.KindObligation,
			Actor: actorDriftActorB, Action: "record an audit entry",
		}},
	)

	// Shape (c): ALL-BLANK opposing pair on its OWN action (actorDriftActionC)
	// with OPPOSED antecedents (== v0 / != v0). No single non-blank anchor exists.
	// The opposed antecedents keep the pair SAT even on current code, where both
	// halves already key "|actionC".
	whenNe := &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpNe, Value: v0}
	pc1 := len(b.paragraphs)
	b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pc1, 0), Kind: dsl.KindObligation,
			Actor: actorDriftBlank, Action: actorDriftActionC, When: cloneCond(whenEq),
		}},
	)
	pc2 := len(b.paragraphs)
	b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pc2, 0), Kind: dsl.KindProhibition,
			Actor: actorDriftBlank, Action: actorDriftActionC, When: cloneCond(whenNe),
		}},
	)
}

// plantTimingContradiction wires a within-X obligation and an after-Y
// obligation (Y > X) on the SAME action into two paragraphs. Genuinely UNSAT:
// the action time must satisfy t <= X and t >= Y with Y > X.
func plantTimingContradiction(b *builder, r *rand.Rand, dom domain) []int {
	action := dom.Actions[r.Intn(len(dom.Actions))]
	x := 10 + r.Intn(20)     // within X seconds
	y := x + 10 + r.Intn(40) // after Y > X seconds
	withinMax := x
	afterMin := y

	pa := len(b.paragraphs)
	a := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pa, 0), Kind: dsl.KindTiming,
			Actor: dom.Actor, Action: action,
			Timing: &dsl.Timing{Bound: dsl.BoundWithin, MaxSec: &withinMax, Trigger: dom.TimingTrigger},
		}},
	)
	pb := len(b.paragraphs)
	bIdx := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pb, 0), Kind: dsl.KindTiming,
			Actor: dom.Actor, Action: action,
			Timing: &dsl.Timing{Bound: dsl.BoundAfter, MinSec: &afterMin, Trigger: dom.TimingTrigger},
		}},
	)
	return []int{a, bIdx}
}

// plantMutexContradiction wires a mutual-exclusion forbidding actionA together
// with actionB (paragraph A), plus obligations to perform actionA (paragraph
// B) and actionB (paragraph C) under the SAME antecedent. Genuinely UNSAT: the
// two obligations jointly require the pair the mutex forbids together.
func plantMutexContradiction(b *builder, r *rand.Rand, dom domain) []int {
	// Two distinct actions from the domain.
	ia := r.Intn(len(dom.Actions))
	ib := (ia + 1 + r.Intn(len(dom.Actions)-1)) % len(dom.Actions)
	actionA := dom.Actions[ia]
	actionB := dom.Actions[ib]
	state := dom.StateVals[r.Intn(len(dom.StateVals))]
	when := &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpEq, Value: state}

	pm := len(b.paragraphs)
	mIdx := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pm, 0), Kind: dsl.KindMutualExclusion,
			Actor: dom.Actor, Action: actionA, Excludes: []string{actionB},
		}},
	)
	pa := len(b.paragraphs)
	aIdx := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pa, 0), Kind: dsl.KindObligation,
			Actor: dom.Actor, Action: actionA, When: cloneCond(when),
		}},
	)
	pb := len(b.paragraphs)
	bIdx := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pb, 0), Kind: dsl.KindObligation,
			Actor: dom.Actor, Action: actionB, When: cloneCond(when),
		}},
	)
	return []int{mIdx, aIdx, bIdx}
}

// plantMutexScopeContradiction plants the mutex-scope MEASUREMENT variant: one
// UNCONDITIONAL mutual-exclusion (When=nil) forbidding actionA together with
// actionB, plus two CONDITIONAL obligations — perform actionA and perform
// actionB — under the SAME antecedent W. Genuinely UNSAT whenever W is
// satisfiable: under W the two obligations jointly require the pair the
// unconditional mutex forbids together, so the action Bools cannot satisfy both
// the implications and the mutex simultaneously.
//
// Unlike plantMutexContradiction (whose mutex is ALSO unconditional, but which
// lives in the default mix), this variant exists to MEASURE one specific
// question for the mutex-scope check: does the current lowering already catch an
// UNCONDITIONAL mutex overlapping CONDITIONAL obligations? The mutex carries no
// When; the obligations share one. The accompanying test records whether this
// scores TP (already covered) or FN (a real gap) on current code — it is opt-in
// via Options.ContradictionFlavors and is NOT in allFlavors.
//
// The gold cites all three planted paragraphs (mutex, obligation-A,
// obligation-B), identical in shape to the normal mutex flavor's gold.
func plantMutexScopeContradiction(b *builder, r *rand.Rand, dom domain) []int {
	// Two distinct actions from the domain.
	ia := r.Intn(len(dom.Actions))
	ib := (ia + 1 + r.Intn(len(dom.Actions)-1)) % len(dom.Actions)
	actionA := dom.Actions[ia]
	actionB := dom.Actions[ib]
	state := dom.StateVals[r.Intn(len(dom.StateVals))]
	when := &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpEq, Value: state}

	// Unconditional mutex: When is deliberately nil.
	pm := len(b.paragraphs)
	mIdx := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pm, 0), Kind: dsl.KindMutualExclusion,
			Actor: dom.Actor, Action: actionA, Excludes: []string{actionB},
		}},
	)
	// Conditional obligations under the SAME antecedent W.
	pa := len(b.paragraphs)
	aIdx := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pa, 0), Kind: dsl.KindObligation,
			Actor: dom.Actor, Action: actionA, When: cloneCond(when),
		}},
	)
	pb := len(b.paragraphs)
	bIdx := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pb, 0), Kind: dsl.KindObligation,
			Actor: dom.Actor, Action: actionB, When: cloneCond(when),
		}},
	)
	return []int{mIdx, aIdx, bIdx}
}

// Multi-antecedent surfaces. The contradiction and the mutually-exclusive
// control share ONE source of truth so the generator, fixtures and tests
// all key on the same constants.
//
//   - The CONTRADICTION gates its two halves on TWO DIFFERENT variables
//     (multiAntVarA / multiAntVarB), each via an == comparison to a fixed value.
//     Two distinct variables means A and B are JOINTLY SATISFIABLE: there is a
//     world where role == admin AND mode == maintenance hold together, and in
//     that world the obligation and prohibition collide. This is the genuine
//     multi-antecedent contradiction the current per-check-block solver misses.
//   - The CONTROL gates its two halves on ONE variable, TWO VALUES
//     (multiExclVar == multiExclValOpen vs == multiExclValClosed). Two values of
//     one variable are MUTUALLY EXCLUSIVE: the rules never co-apply, so the pair
//     is NOT a contradiction and must stay SAT / 0 FP forever.
const (
	// Jointly-satisfiable antecedent variables for the contradiction. Distinct
	// variables => A∧B is satisfiable.
	multiAntVarA = "role"
	multiAntValA = "admin"
	multiAntVarB = "mode"
	multiAntValB = "maintenance"

	// Mutually-exclusive antecedent for the control: ONE variable, TWO values.
	// state == open and state == closed cannot both hold => the rules never
	// co-apply => never a contradiction.
	multiExclVar       = "state"
	multiExclValOpen   = "open"
	multiExclValClosed = "closed"

	// multiAntAction is the shared action both halves of the contradiction
	// constrain (SAME actor + SAME action across the two antecedents).
	multiAntAction = "release the lock"

	// multiExclAction is the shared action both halves of the mutually-exclusive
	// control constrain.
	multiExclAction = "open the gate"

	// Conjunctive-antecedent (WhenAll) shapes
	// These exercise the conjunctive
	// lowering in the N=6000 sound-at-scale battery.
	//
	//   - The CONJUNCTIVE CONTRADICTION (plantConjunctiveAntecedentContradiction)
	//     plants obligation(act | A∧B) vs prohibition(¬act | A∧B) on the SAME
	//     actor + action under the IDENTICAL conjunction. Genuinely UNSAT: under
	//     A∧B the act Bool is forced both true and false. Surfaces via the
	//     conjunction's own per-antecedent block. The two
	//     conjuncts gate distinct variables (conjVarA / conjVarB) so the
	//     conjunction itself is satisfiable (the obligation alone is consistent).
	//   - The CONJUNCTIVE 0-FP TRIPWIRE (appended to the mutually-exclusive
	//     controls) plants obligation(act | A==a ∧ B!=v) vs prohibition(¬act |
	//     B==v) — the demo cache shape (size<1MiB ∧ cache_control!=no_store vs
	//     cache_control==no_store). The SHARED conjunct B makes the two guards
	//     mutually exclusive (B!=v ∧ B==v is UNSAT), so the pair must NOT fire.
	//     This is exactly the false positive conjunctive lowering eliminates;
	//     it must score 0 FP forever.
	conjVarA   = "role"           // distinct from conjVarB ⇒ A∧B satisfiable
	conjValA   = "admin"          //
	conjVarB   = "mode"           //
	conjValB   = "maintenance"    //
	conjAction = "rotate the key" // shared act for the conjunctive contradiction

	// Conjunctive 0-FP tripwire: a numeric size threshold (Int sort, so the
	// ordering op `<` lowers soundly) AND a shared symbolic exclusion conjunct.
	conjCtlVarSize   = "object_size"          // numeric ⇒ Int sort for the `<` atom
	conjCtlSizeThr   = "1048576"              // 1 MiB in bytes
	conjCtlVarShared = "object_cache_control" // the SHARED exclusion variable
	conjCtlSharedVal = "no_store"             // obligation guards !=, prohibition guards ==
	conjCtlAction    = "cache the response"   // shared act for the 0-FP tripwire
)

// plantMultiAntecedentContradiction plants a GENUINE obligation-vs-prohibition
// contradiction split across TWO DIFFERENT antecedents: obligation(actor,
// action, When = A) and prohibition(actor, action, When = B) on the SAME actor
// and SAME action, with A and B gating on TWO DIFFERENT variables (A =
// multiAntVarA == multiAntValA, B = multiAntVarB == multiAntValB). Because the
// two antecedents range over distinct variables they are JOINTLY SATISFIABLE:
// in the world where both hold, the action must be both performed and forbidden.
//
// On CURRENT code this plant solves SAT and the model-free scorer records it as
// a MISS (FN) — the intended baseline. Each constraint lowers into its own
// antecedent-keyed implication and the solver evaluates each check-block alone;
// the conjunction A∧B under which the two implications collide is never formed.
// The contradiction only surfaces once a detector reasons about the joint
// satisfiability of the two distinct antecedents (the multi-antecedent gap).
// Like the other measurement flavors it is opt-in via Options.ContradictionFlavors
// and NOT in allFlavors. The gold cites BOTH paragraphs.
func plantMultiAntecedentContradiction(b *builder, r *rand.Rand, dom domain) []int {
	_ = r // signature parity with sibling plants; this flavor draws no randomness
	whenA := &dsl.Condition{Variable: multiAntVarA, Op: dsl.OpEq, Value: multiAntValA}
	whenB := &dsl.Condition{Variable: multiAntVarB, Op: dsl.OpEq, Value: multiAntValB}

	pa := len(b.paragraphs)
	a := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pa, 0), Kind: dsl.KindObligation,
			Actor: dom.Actor, Action: multiAntAction, When: cloneCond(whenA),
		}},
	)
	pb := len(b.paragraphs)
	bIdx := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pb, 0), Kind: dsl.KindProhibition,
			Actor: dom.Actor, Action: multiAntAction, When: cloneCond(whenB),
		}},
	)
	return []int{a, bIdx}
}

// plantMutuallyExclusiveAntecedentControls appends the PRECISION TRIPWIRE for
// the multi-antecedent probe onto a CLEAN spec. It plants the SAME shape as the
// contradiction — obligation(actor, action, When = A) + prohibition(actor,
// action, When = B), SAME actor + SAME action — BUT with A and B MUTUALLY
// EXCLUSIVE: both gate on ONE variable (multiExclVar) at TWO different values
// (multiExclValOpen vs multiExclValClosed). state == open and state == closed
// cannot both hold, so the obligation and prohibition NEVER co-apply: this is
// NOT a contradiction.
//
// This must stay SAT / 0 FP forever, with or without the multi-antecedent
// probe. A detector that flags it has ignored antecedent satisfiability —
// it would have to assume A∧B is reachable when it provably is not. The control
// is exactly what catches that bug. The spec stays clean with empty gold.
func plantMutuallyExclusiveAntecedentControls(b *builder, dom domain) {
	whenOpen := &dsl.Condition{Variable: multiExclVar, Op: dsl.OpEq, Value: multiExclValOpen}
	whenClosed := &dsl.Condition{Variable: multiExclVar, Op: dsl.OpEq, Value: multiExclValClosed}

	p1 := len(b.paragraphs)
	b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, p1, 0), Kind: dsl.KindObligation,
			Actor: dom.Actor, Action: multiExclAction, When: cloneCond(whenOpen),
		}},
	)
	p2 := len(b.paragraphs)
	b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, p2, 0), Kind: dsl.KindProhibition,
			Actor: dom.Actor, Action: multiExclAction, When: cloneCond(whenClosed),
		}},
	)

	// CONJUNCTIVE 0-FP TRIPWIRE. The demo cache shape,
	// lowered with a real WhenAll:
	//
	//	obligation  cache | (object_size < 1MiB ∧ object_cache_control != no_store)
	//	prohibition ¬cache |                       object_cache_control == no_store
	//
	// The obligation's SECOND conjunct shares the prohibition's variable
	// (object_cache_control) at the OPPOSITE polarity (!= no_store vs == no_store),
	// so the two guards are jointly UNSAT — the obligation and prohibition can never
	// co-apply. This is NOT a contradiction; it is precisely the false positive the
	// conjunctive lowering eliminates (each conjunct is a first-class shared SMT
	// variable, so the multi-antecedent pair probe goes UNSAT and does not fire).
	// It must score 0 FP forever, on the conjunctive lowering AND any successor.
	// The size threshold uses a NUMERIC byte value so the `<` atom lowers over the
	// Int sort (an ordering op over the uninterpreted Sym sort is a sort mismatch —
	// a separate lift-fidelity limitation, not what this control probes). Empty gold.
	pc1 := len(b.paragraphs)
	b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pc1, 0), Kind: dsl.KindObligation,
			Actor: dom.Actor, Action: conjCtlAction,
			WhenAll: []dsl.Condition{
				{Variable: conjCtlVarSize, Op: dsl.OpLt, Value: conjCtlSizeThr},
				{Variable: conjCtlVarShared, Op: dsl.OpNe, Value: conjCtlSharedVal},
			},
		}},
	)
	pc2 := len(b.paragraphs)
	b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pc2, 0), Kind: dsl.KindProhibition,
			Actor: dom.Actor, Action: conjCtlAction,
			When: &dsl.Condition{Variable: conjCtlVarShared, Op: dsl.OpEq, Value: conjCtlSharedVal},
		}},
	)
}

// plantConjunctiveAntecedentContradiction plants a GENUINE obligation-vs-
// prohibition contradiction sharing the SAME conjunctive antecedent (WhenAll =
// A∧B), on the SAME actor + SAME action. obligation(act | A∧B) in paragraph A and
// prohibition(¬act | A∧B) in paragraph B. The two conjuncts gate DISTINCT
// variables (conjVarA == conjValA, conjVarB == conjValB) so the conjunction A∧B
// is itself satisfiable — the obligation alone is consistent — yet under A∧B the
// shared act Bool is forced both TRUE (obligation) and FALSE (prohibition), a
// genuine contradiction.
//
// On the conjunctive lowering this fires: the identical conjunction lowers to one
// (and A B) guard on both halves, and the conjunction's own per-antecedent block
// goes UNSAT, so defect.Classify reports a KindContradiction
// citing both paragraphs. It is opt-in via Options.ContradictionFlavors and NOT in
// allFlavors. The gold cites BOTH paragraphs.
func plantConjunctiveAntecedentContradiction(b *builder, r *rand.Rand, dom domain) []int {
	_ = r // signature parity with sibling plants; this flavor draws no randomness
	whenAll := []dsl.Condition{
		{Variable: conjVarA, Op: dsl.OpEq, Value: conjValA},
		{Variable: conjVarB, Op: dsl.OpEq, Value: conjValB},
	}

	pa := len(b.paragraphs)
	a := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pa, 0), Kind: dsl.KindObligation,
			Actor: dom.Actor, Action: conjAction,
			WhenAll: cloneConds(whenAll),
		}},
	)
	pb := len(b.paragraphs)
	bIdx := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pb, 0), Kind: dsl.KindProhibition,
			Actor: dom.Actor, Action: conjAction,
			WhenAll: cloneConds(whenAll),
		}},
	)
	return []int{a, bIdx}
}

// cloneConds deep-copies a conjunctive antecedent so each planted constraint owns
// its own WhenAll slice (mirrors cloneCond for the single-When path).
func cloneConds(conds []dsl.Condition) []dsl.Condition {
	if conds == nil {
		return nil
	}
	out := make([]dsl.Condition, len(conds))
	copy(out, conds)
	return out
}

// Permission surfaces. The genuine plant and the four must-not-fire controls
// share ONE source of truth. permAct is the act both the permission and the
// prohibition constrain (SAME representative => same act Bool). permAntonymMay /
// permAntonymDeny are a true-binary antonym pair (accept ≡ ¬deny) used by the
// cross-Kind antonym control: permission(accept) vs prohibition(deny) both lower
// to ¬D — SAME sense — so the collision-probe pairing predicate ("opposite
// assertedTrue") does NOT select them and the pair stays inert.
const (
	permAct        = "split the extensions" // websocket-extensions shape
	permAntonymMay = "accept request"       // permission half of the antonym control
	permAntonymPro = "deny request"         // prohibition half (accept ≡ ¬deny)
)

// plantPermissionContradiction plants a permission(actor, permAct, When=A) +
// prohibition(actor, permAct, When=A) shape — SAME actor, SAME act, SAME
// antecedent. Post-reversal this shape is CLEAN (a permission is a liberty that
// is never *violated* by a co-applicable prohibition; the holder simply declines
// to exercise it, so permission(X) ∧ prohibition(X) is always satisfiable). The
// function is retained as a documented shape helper used by the clean-spec path
// and the precision controls; it returns the two planted paragraph indices but
// they carry NO gold (the spec Kind is KindClean).
func plantPermissionContradiction(b *builder, r *rand.Rand, dom domain) []int {
	state := dom.StateVals[r.Intn(len(dom.StateVals))]
	when := &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpEq, Value: state}

	pa := len(b.paragraphs)
	a := b.add([]dsl.Constraint{{
		ID: cid(b.file, pa, 0), Kind: dsl.KindPermission,
		Actor: dom.Actor, Action: permAct, When: cloneCond(when),
	}})
	pb := len(b.paragraphs)
	bIdx := b.add([]dsl.Constraint{{
		ID: cid(b.file, pb, 0), Kind: dsl.KindProhibition,
		Actor: dom.Actor, Action: permAct, When: cloneCond(when),
	}})
	return []int{a, bIdx}
}

// permObligationVar / permObligationVal is the SECOND, independent symbolic
// antecedent the obligation half of the permission-vs-obligation plant carries.
// It is DISTINCT from dom.StateVar so the permission's antecedent (dom.StateVar
// == v0) and the obligation's antecedent are JOINTLY REACHABLE (Check1 SAT). A
// single shared StateVar with two distinct values would be mutually exclusive
// (Check1 UNSAT) and could never fire.
const (
	permObligationVar = "operation_mode"
	permObligationVal = "maintenance"
)

// plantPermissionVsObligation plants a permission-vs-OPPOSITE-OBLIGATION shape:
// permission(actor, "accept request", When = state==v0) in paragraph A and a
// CONDITIONAL obligation(actor, "deny request", When = operation_mode==
// maintenance) in paragraph B. accept ≡ ¬deny folds both halves onto ONE act
// Bool with OPPOSITE sense, and prohibition(accept) ≡ obligation(deny), so this
// is semantically identical to the permission-vs-prohibition shape. The two
// antecedents are over INDEPENDENT variables, hence jointly reachable.
// Post-reversal this shape is CLEAN (a permission is never violated by a
// co-applicable opposite-sense obligation). The function is retained as a
// documented shape helper for the clean-spec path and the precision controls; it
// returns the two planted paragraph indices but they carry NO gold (Kind
// KindClean).
func plantPermissionVsObligation(b *builder, r *rand.Rand, dom domain) []int {
	state := dom.StateVals[r.Intn(len(dom.StateVals))]
	whenPerm := &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpEq, Value: state}
	whenObl := &dsl.Condition{Variable: permObligationVar, Op: dsl.OpEq, Value: permObligationVal}

	pa := len(b.paragraphs)
	a := b.add([]dsl.Constraint{{
		ID: cid(b.file, pa, 0), Kind: dsl.KindPermission,
		Actor: dom.Actor, Action: permAntonymMay, When: cloneCond(whenPerm),
	}})
	pb := len(b.paragraphs)
	bIdx := b.add([]dsl.Constraint{{
		ID: cid(b.file, pb, 0), Kind: dsl.KindObligation,
		Actor: dom.Actor, Action: permAntonymPro, When: cloneCond(whenObl),
	}})
	return []int{a, bIdx}
}

// plantPermissionVsProhibitionCleanControls appends the must-not-fire precision
// tripwires for the permission Kind onto a CLEAN spec. Post the
// permission-collision REVERSAL, ALL permission∧opposite-modal shapes — guarded
// or not — are CLEAN: a permission is a liberty that is never *violated* by a
// co-applicable prohibition or opposite-sense obligation (the holder simply
// declines to exercise it; permission(X) ∧ prohibition(X) is always satisfiable).
// The reversal rests on a monotonicity argument (a guarded prohibition fires in
// strictly FEWER states, so it cannot be MORE contradictory than the unguarded
// case, which certifies clean) anchored by the user's baseline decision to
// certify the whole class clean.
//
// Each control stays SAT with empty gold; a detector that flagged any of them
// would be a false positive, and these controls are exactly what catch it:
//
//	(1) PERMISSION + OBLIGATION on the SAME act/antecedent ("may do X" and "must
//	    do X" — consistent).
//	(2) CROSS-KIND ANTONYM — permission("accept request") + prohibition("deny
//	    request") (accept ≡ ¬deny — same sense).
//	(3) PERMISSION ALONE — a lone permission constrains nothing.
//	(4) MUTUALLY-EXCLUSIVE ANTECEDENTS — permission(state==v0) +
//	    prohibition(state==v1) on the SAME act (antecedents exclude).
//	(5) GUARDED CO-SATISFIABLE — the exact FP reproducer:
//	    permission(store when public==v0) + prohibition(store when no_store==v1)
//	    over two INDEPENDENT state vars. The guarding worlds genuinely co-exist,
//	    yet the pair is CLEAN post-reversal. This is the live FP cause, pinned.
//	(6) GUARDED OPPOSITE-OBLIGATION CO-SATISFIABLE — permission(accept when
//	    state==v0) + obligation(deny when operation_mode==maintenance), the
//	    accept/deny antonym shape with distinct co-satisfiable guards. CLEAN.
//	(7) DEAD PERMISSION (G_p ⇒ G_q) — permission(store when public==v0 ∧
//	    no_store==v1) + prohibition(store when no_store==v1). The permission's
//	    guard is a CONJUNCTION that SUBSUMES the prohibition's guard, so every
//	    state granting the permission also triggers the prohibition: the liberty
//	    is foreclosed in every state it is granted. Post-reversal this is
//	    INTENTIONALLY CLEAN — a permission with an empty exercisable region
//	    is still satisfiable (decline X everywhere), not a contradiction. This
//	    control locks the dead-permission decision by regression.
func plantPermissionVsProhibitionCleanControls(b *builder, dom domain) {
	if len(dom.StateVals) < 2 {
		return
	}
	v0, v1 := dom.StateVals[0], dom.StateVals[1]
	when0 := &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpEq, Value: v0}

	add := func(k dsl.Kind, actor, action string, w *dsl.Condition) {
		p := len(b.paragraphs)
		b.add([]dsl.Constraint{{ID: cid(b.file, p, 0), Kind: k, Actor: actor, Action: action, When: cloneCond(w)}})
	}
	addWhenAll := func(k dsl.Kind, actor, action string, ws ...dsl.Condition) {
		p := len(b.paragraphs)
		b.add([]dsl.Constraint{{ID: cid(b.file, p, 0), Kind: k, Actor: actor, Action: action, WhenAll: append([]dsl.Condition(nil), ws...)}})
	}

	// (1) permission + obligation, same act + antecedent — consistent.
	add(dsl.KindPermission, dom.Actor, permAct, when0)
	add(dsl.KindObligation, dom.Actor, permAct, when0)
	// (2) cross-Kind antonym — permission(accept) + prohibition(deny): same sense.
	add(dsl.KindPermission, dom.Actor, permAntonymMay, when0)
	add(dsl.KindProhibition, dom.Actor, permAntonymPro, when0)
	// (3) permission alone — constrains nothing.
	add(dsl.KindPermission, dom.Actor, "emit a warning", nil)
	// (4) mutually-exclusive antecedents — permission(==v0) + prohibition(==v1).
	add(dsl.KindPermission, dom.Actor, "rotate the key", when0)
	add(dsl.KindProhibition, dom.Actor, "rotate the key",
		&dsl.Condition{Variable: dom.StateVar, Op: dsl.OpEq, Value: v1})

	// (5) GUARDED CO-SATISFIABLE — the FP reproducer. Two INDEPENDENT
	// state vars (public, no_store) so the guarding worlds genuinely co-exist; the
	// var-independence trick mirrors permObligationVar/permObligationVal. CLEAN.
	permGuardVar, permGuardVal := "public", v0
	prohibGuardVar, prohibGuardVal := "no_store", v1
	add(dsl.KindPermission, dom.Actor, "store the response",
		&dsl.Condition{Variable: permGuardVar, Op: dsl.OpEq, Value: permGuardVal})
	add(dsl.KindProhibition, dom.Actor, "store the response",
		&dsl.Condition{Variable: prohibGuardVar, Op: dsl.OpEq, Value: prohibGuardVal})

	// (6) GUARDED OPPOSITE-OBLIGATION CO-SATISFIABLE — permission(allow) +
	// obligation(block) (the allow/block antonym pair), with distinct,
	// jointly-reachable guards. CLEAN. A DISTINCT antonym pair from control (2)'s
	// accept/deny is deliberate: reusing "deny request" here would put this
	// obligation(deny) on the SAME act as control (2)'s prohibition(deny),
	// manufacturing a GENUINE obligation∧prohibition pair-probe clash (D ∧ ¬D)
	// inside the clean spec — a cross-control artifact, not a permission collision.
	const permAntonymMay6 = "allow the upload"
	const permAntonymPro6 = "block the upload"
	add(dsl.KindPermission, dom.Actor, permAntonymMay6,
		&dsl.Condition{Variable: dom.StateVar, Op: dsl.OpEq, Value: v0})
	add(dsl.KindObligation, dom.Actor, permAntonymPro6,
		&dsl.Condition{Variable: permObligationVar, Op: dsl.OpEq, Value: permObligationVal})

	// (7) DEAD PERMISSION (G_p ⇒ G_q) — the permission's guard is a CONJUNCTION
	// that INCLUDES the prohibition's guard atom (public==v0 ∧ no_store==v1), so
	// every state granting the permission necessarily satisfies the prohibition's
	// guard (no_store==v1): granted ⇒ forbidden in every granted state.
	// INTENTIONALLY CLEAN post-reversal.
	addWhenAll(dsl.KindPermission, dom.Actor, "cache the response",
		dsl.Condition{Variable: permGuardVar, Op: dsl.OpEq, Value: permGuardVal},
		dsl.Condition{Variable: prohibGuardVar, Op: dsl.OpEq, Value: prohibGuardVal})
	add(dsl.KindProhibition, dom.Actor, "cache the response",
		&dsl.Condition{Variable: prohibGuardVar, Op: dsl.OpEq, Value: prohibGuardVal})
}

// Value-distinctness surfaces (the tls13 shape). The genuine plant and the
// must-not-fire controls share ONE source of truth. vdAttr is the single-valued
// outcome attribute both mandates constrain (SAME canonical attribute => same
// outcome var). vdVal1 / vdVal2 are two DISTINCT categorical values (alert
// codes) for that one outcome — the clash the capability detects. vdTrigVar1 /
// vdTrigVar2 are INDEPENDENT trigger variables so the two mandates' triggers are
// JOINTLY REACHABLE (Check1 SAT); a single shared trigger at two values would be
// mutually exclusive (Check1 UNSAT) and could never fire.
const (
	vdAttr = "alert" // the single-valued outcome attribute (the alert code)

	vdVal1 = "illegal_parameter"     // §4.2 mandate (tls13 errata 6820)
	vdVal2 = "unsupported_extension" // §6.2 mandate (the clashing value)

	vdTrigVar1 = "received_extension" // the first mandate's trigger variable (C)
	vdTrigVal1 = "unsupported"        // C is received_extension == unsupported
	vdTrigVar2 = "handshake_phase"    // the second mandate's trigger (D, independent of C)
	vdTrigVal2 = "negotiation"        // D is handshake_phase == negotiation
)

// vdMandate builds an obligation carrying a value mandate on the value-
// distinctness outcome (actor, vdAttr) with the given value and optional trigger.
func vdMandate(file string, para int, actor, attr, value string, when *dsl.Condition) dsl.Constraint {
	return dsl.Constraint{
		ID: cid(file, para, 0), Kind: dsl.KindObligation, Actor: actor,
		Mandate: &dsl.ValueMandate{Attribute: attr, Value: value},
		When:    cloneCond(when),
	}
}

// plantValueDistinctness plants a GENUINE value-distinctness contradiction (the
// tls13 shape):
//
//	A: obligation(actor, mandate{alert -> illegal_parameter},     when = received_extension == unsupported)
//	B: obligation(actor, mandate{alert -> unsupported_extension}, when = handshake_phase  == negotiation)
//
// Both mandates target the SAME single-valued outcome (actor, "alert") with
// DIFFERENT categorical values. The triggers are over INDEPENDENT variables, so
// the world where both fire is REACHABLE; there the outcome would have to equal
// two distinct alert codes at once — impossible under the global value-distinct
// axiom. The mandate collision probe's Check1 (triggers jointly reachable) is SAT
// and Check2 (out==V1 ∧ out==V2) is UNSAT, so it fires and
// defect.classifyValueDistinctness reports a KindContradiction citing both
// paragraphs. Detection is deterministic (no LLM). The gold cites BOTH paragraphs.
func plantValueDistinctness(b *builder, r *rand.Rand, dom domain) []int {
	_ = r // signature parity with sibling plants; this flavor draws no randomness
	whenC := &dsl.Condition{Variable: vdTrigVar1, Op: dsl.OpEq, Value: vdTrigVal1}
	whenD := &dsl.Condition{Variable: vdTrigVar2, Op: dsl.OpEq, Value: vdTrigVal2}

	pa := len(b.paragraphs)
	a := b.add([]dsl.Constraint{vdMandate(b.file, pa, dom.Actor, vdAttr, vdVal1, whenC)})
	pb := len(b.paragraphs)
	bIdx := b.add([]dsl.Constraint{vdMandate(b.file, pb, dom.Actor, vdAttr, vdVal2, whenD)})
	return []int{a, bIdx}
}

// plantValueDistinctnessCleanControls appends the FIVE must-not-fire precision
// tripwires for the value-distinctness capability onto a CLEAN spec. Each is a
// shape the mandate collision probe must NOT fire on, on current code and forever
// after. All stay SAT with empty gold:
//
//	(1) SAME VALUE — two mandates, same (actor, attribute), SAME value. Equal value
//	    constant => the different-value filter excludes the pair => no probe => SAT.
//	(2) DIFFERENT ATTRIBUTE — same value, DIFFERENT attribute that must NOT
//	    canonicalize together ("alert" vs "status"). Distinct outcome vars => not
//	    paired => SAT (the CanonicalizeAttribute precision guard).
//	(3) SEPARATOR-ONLY ATTRIBUTE/VALUE VARIANCE — RECALL guard, NOT a precision
//	    control: two mandates whose attributes differ ONLY by separator/case
//	    ("alert_code" vs "alertCode") and whose VALUES are genuinely DIFFERENT must
//	    still COLLIDE (the separator-fold must canonicalize the attributes
//	    together). This one is GOLD-bearing inside the genuine flavor; here it is
//	    asserted via a dedicated test, not the clean batch — the clean controls
//	    must stay 0-gold, so a separator-variant SAME-value pair is used instead
//	    (different surface, same value => SAT).
//	(4) MUTEX TRIGGERS — same outcome, different values, but triggers mutually
//	    exclusive (state==open vs state==closed). Check1 UNSAT => not reported =>
//	    SAT.
//	(5) LONE MANDATE — a single value mandate, no partner => no pair => SAT (the
//	    self-pair tripwire).
//
// A value-distinctness detector that fired on any of these would be a false
// positive, and these controls are exactly what catch it.
func plantValueDistinctnessCleanControls(b *builder, dom domain) {
	add := func(c dsl.Constraint) {
		b.add([]dsl.Constraint{c})
	}
	wc := &dsl.Condition{Variable: vdTrigVar1, Op: dsl.OpEq, Value: vdTrigVal1}
	wd := &dsl.Condition{Variable: vdTrigVar2, Op: dsl.OpEq, Value: vdTrigVal2}

	// (1) same value, same (actor, attribute) — consistent.
	p := len(b.paragraphs)
	add(vdMandate(b.file, p, dom.Actor, vdAttr, vdVal1, wc))
	p = len(b.paragraphs)
	add(vdMandate(b.file, p, dom.Actor, vdAttr, vdVal1, wd))

	// (2) different attribute — distinct outcomes, must not over-canonicalize.
	p = len(b.paragraphs)
	add(vdMandate(b.file, p, dom.Actor, "alert", vdVal1, wc))
	p = len(b.paragraphs)
	add(vdMandate(b.file, p, dom.Actor, "status", vdVal2, wd))

	// (3) separator-only ATTRIBUTE variance but SAME value — the attributes fold
	// together, the values are equal (after the value canon), so still SAT. This
	// proves the recall fold does not, by itself, manufacture a clash.
	p = len(b.paragraphs)
	add(vdMandate(b.file, p, dom.Actor, "alert_code", "illegal_parameter", wc))
	p = len(b.paragraphs)
	add(vdMandate(b.file, p, dom.Actor, "alertCode", "illegal-parameter", wd))

	// (4) mutually-exclusive triggers — same outcome, different values.
	mx0 := &dsl.Condition{Variable: "tls_state", Op: dsl.OpEq, Value: "open"}
	mx1 := &dsl.Condition{Variable: "tls_state", Op: dsl.OpEq, Value: "closed"}
	p = len(b.paragraphs)
	add(vdMandate(b.file, p, dom.Actor, "fault", vdVal1, mx0))
	p = len(b.paragraphs)
	add(vdMandate(b.file, p, dom.Actor, "fault", vdVal2, mx1))

	// (5) lone mandate — no partner.
	p = len(b.paragraphs)
	add(vdMandate(b.file, p, dom.Actor, "lone_signal", vdVal1, wc))
}

// Only-if contrapositive surfaces. The genuine plant and the four must-not-fire
// controls share ONE source of truth. oiAct is the act both halves constrain
// (SAME representative => same act Bool). The genuine plant gates the two halves
// on INDEPENDENT symbolic variables (oiVarReply for the only-if half, oiVarKind
// for the plain half) so the contrapositive's antecedent ¬C and the plain half's
// antecedent D are JOINTLY REACHABLE — the ssh shape ("respond only if
// want_reply" vs "unrecognized → respond").
const (
	oiAct = "respond to the peer" // ssh-respond shape

	oiVarReply  = "reply_requested" // the only-if half's variable (C)
	oiValReply  = "true"            // C is reply_requested == true
	oiVarKind   = "message_kind"    // the plain half's variable (D, independent of C)
	oiValKind   = "unrecognized"    // D is message_kind == unrecognized
	oiVarState  = "session_state"   // control (b): one variable, two exclusive values
	oiStateOpen = "open"            // control (b): the only-if half excludes this value
	oiStateShut = "closed"          // control (b): the plain half pins this value
)

// plantOnlyIfContrapositive plants a GENUINE only-if contradiction:
//
//	A: obligation(oiAct, when = reply_requested == true,  OnlyIf = true)
//	B: obligation(oiAct, when = message_kind   == unrecognized)
//
// "respond only if reply_requested" is NECESSITY, so the lowering derives the
// contrapositive reply_requested != true -> ¬respond. The two variables are
// INDEPENDENT, so the world (reply_requested != true ∧ message_kind ==
// unrecognized) is REACHABLE; there the derived ¬respond clashes with B's
// respond (¬act ∧ act = UNSAT). The acts are the SAME surface (oiAct) on the
// SAME single actor, so they key ONE Bool and the contradiction surfaces through
// emitAntecedentPairBlocks/classifyPairContradictions (no new probe, no new
// defect kind). Detection is partly MODEL-FREE — the contrapositive is the
// solver's. The gold cites BOTH paragraphs.
func plantOnlyIfContrapositive(b *builder, r *rand.Rand, dom domain) []int {
	_ = r // signature parity with sibling plants; this flavor draws no randomness
	whenC := &dsl.Condition{Variable: oiVarReply, Op: dsl.OpEq, Value: oiValReply}
	whenD := &dsl.Condition{Variable: oiVarKind, Op: dsl.OpEq, Value: oiValKind}

	pa := len(b.paragraphs)
	a := b.add([]dsl.Constraint{{
		ID: cid(b.file, pa, 0), Kind: dsl.KindObligation,
		Actor: dom.Actor, Action: oiAct, When: cloneCond(whenC), OnlyIf: true,
	}})
	pb := len(b.paragraphs)
	bIdx := b.add([]dsl.Constraint{{
		ID: cid(b.file, pb, 0), Kind: dsl.KindObligation,
		Actor: dom.Actor, Action: oiAct, When: cloneCond(whenD),
	}})
	return []int{a, bIdx}
}

// plantOnlyIfContrapositiveCleanControls appends the FOUR must-not-fire precision
// tripwires for the only-if contrapositive onto a CLEAN spec. Each is a shape the
// contrapositive derivation must NOT report a contradiction on, on current code
// and forever after. All stay SAT with empty gold:
//
//	(a) PLAIN-CONDITIONAL — the genuine plant's two halves but OnlyIf=FALSE on the
//	    first. No contrapositive is derived, so both halves only assert C->act and
//	    D->act (SAME sense) => no pair forms => SAT. The PRECISION tripwire: a
//	    plain "when C, do X" must never manufacture a prohibition on ¬C.
//	(b) MUTEX-ANTECEDENT — an only-if obligation whose ¬C∧D is UNREACHABLE. C is
//	    session_state != open (OnlyIf), so ¬C is session_state == open; D is
//	    session_state == closed. ¬C∧D = (open ∧ closed) is UNSAT (distinct Sym
//	    literals), so Check1 of the pair probe is UNSAT and nothing is reported.
//	(c) LONE ONLY-IF — a single only-if obligation with NO opposing constraint.
//	    Its only possible probe is the forward-vs-contrapositive SELF-pair, which
//	    the ra.id==rb.id guard suppresses structurally (design resolution 2) => no
//	    probe => SAT. This is the NAMED self-pairing tripwire.
//	(d) PERMISSION MIS-TAGGED only_if — permission(X, when=C, only_if=true) +
//	    permission(X, when=¬C). NormalizeOnlyIf drops only_if on a permission AND
//	    permissions never enter the obligation×prohibition pair probe, so no
//	    contrapositive and no collision form => SAT (design resolution 5).
//
// A contrapositive derivation that fired on any of these would be a false
// positive, and these controls are exactly what catch it.
func plantOnlyIfContrapositiveCleanControls(b *builder, dom domain) {
	add := func(c dsl.Constraint, para int) {
		c.ID = cid(b.file, para, 0)
		b.add([]dsl.Constraint{c})
	}

	whenC := &dsl.Condition{Variable: oiVarReply, Op: dsl.OpEq, Value: oiValReply}
	whenD := &dsl.Condition{Variable: oiVarKind, Op: dsl.OpEq, Value: oiValKind}

	// (a) plain-conditional: the genuine shape with OnlyIf=false on the first.
	add(dsl.Constraint{Kind: dsl.KindObligation, Actor: dom.Actor, Action: oiAct,
		When: cloneCond(whenC), OnlyIf: false}, len(b.paragraphs))
	add(dsl.Constraint{Kind: dsl.KindObligation, Actor: dom.Actor, Action: oiAct,
		When: cloneCond(whenD)}, len(b.paragraphs))

	// (b) mutex-antecedent: only-if on (state != open) => ¬C is (state == open);
	// the plain half pins (state == closed), so ¬C∧D = (open ∧ closed) is UNSAT.
	whenStateNeOpen := &dsl.Condition{Variable: oiVarState, Op: dsl.OpNe, Value: oiStateOpen}
	whenStateShut := &dsl.Condition{Variable: oiVarState, Op: dsl.OpEq, Value: oiStateShut}
	add(dsl.Constraint{Kind: dsl.KindObligation, Actor: dom.Actor, Action: "flush the buffer",
		When: cloneCond(whenStateNeOpen), OnlyIf: true}, len(b.paragraphs))
	add(dsl.Constraint{Kind: dsl.KindObligation, Actor: dom.Actor, Action: "flush the buffer",
		When: cloneCond(whenStateShut)}, len(b.paragraphs))

	// (c) lone only-if: a single only-if obligation, no opposing constraint. The
	// NAMED self-pairing tripwire — its only possible probe is the self-pair.
	add(dsl.Constraint{Kind: dsl.KindObligation, Actor: dom.Actor, Action: "emit a heartbeat",
		When: &dsl.Condition{Variable: "link_up", Op: dsl.OpEq, Value: "true"}, OnlyIf: true},
		len(b.paragraphs))

	// (d) permission mis-tagged only_if + permission on ¬C. NormalizeOnlyIf drops
	// the tag on a permission and permissions never enter the pair probe.
	add(dsl.Constraint{Kind: dsl.KindPermission, Actor: dom.Actor, Action: "cache the token",
		When: cloneCond(whenC), OnlyIf: true}, len(b.paragraphs))
	add(dsl.Constraint{Kind: dsl.KindPermission, Actor: dom.Actor, Action: "cache the token",
		When: &dsl.Condition{Variable: oiVarReply, Op: dsl.OpNe, Value: oiValReply}}, len(b.paragraphs))
}

// Numeric-range surfaces. The genuine plant and the three must-not-fire controls
// share ONE source of truth. numericQuantity and its look-alike synonym
// (numericQuantityAlt) MUST canonicalize together (CanonicalizeQuantity folds
// "serial number" / "serial" to "serial"); numericQuantityDistinct must NOT —
// it is the different-quantity precision control. The ratio shapes bound the
// numericRatioVar against numericRatioMax; numericRatioCeil is the cleared
// ceiling fraction "<num>/<den>·Max" (3/4·Max), numericRatioViol the violating
// assignment (Max, == 1/1·Max, above the ceiling) and numericRatioOK the
// satisfiable one (1/2·Max, under it), numericRatioBoundary the exact-boundary
// assignment (3/4·Max, on the ceiling: SAT since <= includes it).
const (
	numericQuantity         = "serial number" // canonicalizes to "serial"
	numericQuantityAlt      = "serial"        // SAME canonical quantity as above
	numericQuantityDistinct = "ttl seconds"   // a DIFFERENT quantity; must not fold

	numericRatioVar      = "default ttl" // the bounded quantity in the ratio shapes
	numericRatioMax      = "max ttl"     // the referenced other quantity
	numericRatioCeil     = "3/4·max ttl" // ceiling: default <= 3/4·Max
	numericRatioViol     = "max ttl"     // violating assignment: default == 1/1·Max
	numericRatioOK       = "1/2·max ttl" // satisfiable assignment: default == Max/2
	numericRatioBoundary = "3/4·max ttl" // boundary assignment: default == 3/4·Max
)

// numericRangeVariant names a value-domain contradiction variant. "single_var"
// plants a >= 1 / <= 0 clash on one canonicalized quantity (caught by the
// unconditional unsat core); "ratio" plants a cleared-ratio ceiling vs a
// violating assignment over a shared quantity (caught by the DomainProbe).
type numericRangeVariant struct {
	Name string
}

var numericRangeVariants = []numericRangeVariant{{Name: "single_var"}, {Name: "ratio"}}

// plantNumericRangeClash plants a GENUINE value-domain contradiction of one
// randomly-drawn variant (see numericRangeVariants). Both variants wire two
// KindValueDomain constraints into two paragraphs whose bounds canonicalize to
// the SAME quantity yet are jointly unsatisfiable; the gold cites BOTH
// paragraphs. The single-var variant deliberately varies the quantity SURFACE
// across the two halves ("serial number" vs "serial") so the cross-paragraph
// join exercises CanonicalizeQuantity, mirroring the pkix-serial mislift.
func plantNumericRangeClash(b *builder, r *rand.Rand, dom domain) []int {
	variant := numericRangeVariants[r.Intn(len(numericRangeVariants))]
	switch variant.Name {
	case "ratio":
		// Ceiling default <= 3/4·Max in paragraph A; violating assignment
		// default == Max in paragraph B. UNSAT under the reachable range.
		pa := len(b.paragraphs)
		a := b.add([]dsl.Constraint{{
			ID: cid(b.file, pa, 0), Kind: dsl.KindValueDomain,
			Bound: &dsl.DomainBound{Var: numericRatioVar, Op: dsl.OpLe, Value: numericRatioCeil},
		}})
		pb := len(b.paragraphs)
		bIdx := b.add([]dsl.Constraint{{
			ID: cid(b.file, pb, 0), Kind: dsl.KindValueDomain,
			Bound: &dsl.DomainBound{Var: numericRatioVar, Op: dsl.OpEq, Value: numericRatioViol},
		}})
		return []int{a, bIdx}
	default: // single_var
		// q >= 1 in paragraph A; q <= 0 in paragraph B, on look-alike surfaces of
		// ONE canonicalized quantity. UNSAT in the unconditional core.
		pa := len(b.paragraphs)
		a := b.add([]dsl.Constraint{{
			ID: cid(b.file, pa, 0), Kind: dsl.KindValueDomain,
			Bound: &dsl.DomainBound{Var: numericQuantity, Op: dsl.OpGe, Value: "1"},
		}})
		pb := len(b.paragraphs)
		bIdx := b.add([]dsl.Constraint{{
			ID: cid(b.file, pb, 0), Kind: dsl.KindValueDomain,
			Bound: &dsl.DomainBound{Var: numericQuantityAlt, Op: dsl.OpLe, Value: "0"},
		}})
		return []int{a, bIdx}
	}
}

// plantNumericRangeCleanControls appends the must-not-fire precision tripwires
// for the value-domain Kind onto a CLEAN spec. None may ever go UNSAT or fire a
// DomainProbe, on current code and forever after; all carry empty gold:
//
//	(1) COMPATIBLE DOMAINS — domain(q, >=, 0) + domain(q, >=, 1) on ONE
//	    canonicalized quantity. Both lower bounds, jointly SAT (q >= 1). A
//	    detector that flagged two compatible bounds would fire here.
//	(2) DIFFERENT-QUANTITY LOOK-ALIKE — domain(q1, >=, 1) + domain(q2, <=, 0) on
//	    two quantities that must NOT canonicalize together (numericQuantityAlt vs
//	    numericQuantityDistinct). Distinct quantity Ints => independent => SAT.
//	    A canonicaliser that over-folded would manufacture a false clash here.
//	(3) RATIO-SAT — ceiling default <= 3/4·Max + assignment default == Max/2.
//	    The assignment sits UNDER the ceiling, so the probe is SAT => not
//	    reported.
//	(4) RATIO-BOUNDARY — ceiling default <= 3/4·Max + assignment default ==
//	    3/4·Max, exactly on the ceiling. <= includes the boundary => SAT => not a
//	    violation. A strict-inequality bug in the probe would fire here.
//
// A value-domain detector that fired on any of these would be a false positive,
// and these controls are exactly what catch it.
func plantNumericRangeCleanControls(b *builder) {
	addBound := func(varName string, op dsl.Op, value string) {
		p := len(b.paragraphs)
		b.add([]dsl.Constraint{{
			ID: cid(b.file, p, 0), Kind: dsl.KindValueDomain,
			Bound: &dsl.DomainBound{Var: varName, Op: op, Value: value},
		}})
	}

	// (1) compatible domains — both lower bounds on one canonicalized quantity.
	addBound(numericQuantity, dsl.OpGe, "0")
	addBound(numericQuantityAlt, dsl.OpGe, "1")
	// (2) different-quantity look-alike — two quantities that must NOT fold.
	addBound(numericQuantityAlt, dsl.OpGe, "1")
	addBound(numericQuantityDistinct, dsl.OpLe, "0")
	// (3) ratio-SAT — assignment under the ceiling (default == Max/2).
	addBound(numericRatioVar, dsl.OpLe, numericRatioCeil)
	addBound(numericRatioVar, dsl.OpEq, numericRatioOK)
	// (4) ratio-boundary — assignment exactly on the ceiling (default == 3/4·Max).
	addBound(numericRatioVar, dsl.OpLe, numericRatioCeil)
	addBound(numericRatioVar, dsl.OpEq, numericRatioBoundary)
}

// Modal-strength surfaces. The genuine plant and the two must-not-fire controls
// share ONE source of truth. modalStrengthAttrAct is the act both the obligation
// (MUST set <attr>) and the omit-pole prohibition (MAY-to-omit, re-poled to
// forbid-set) constrain — IDENTICAL verb on both poles, so lower.ensureBoolAct
// keys ONE shared act Bool and the prohibition's sense-flip forces D∧¬D (no
// antonym fold). modalStrengthMode is the MAY
// antecedent both planted halves carry.
const (
	modalStrengthAttrAct = "set the l attribute" // the mandated attribute act
	modalStrengthMode    = "MAY"                 // the omit-pole modal value
)

// plantModalStrengthContradiction plants the GENUINE REQUIRED∧OPTIONAL modal-
// strength conflict: obligation(actor, "set <attr>", When) in paragraph A (the
// MUST pole) and prohibition(actor, "set <attr>", When) in paragraph B (the
// MAY-to-omit pole, re-poled as a prohibition of the mandate). SAME actor, SAME
// act representative, SAME antecedent; OPPOSED Kinds. The shared act Bool is
// asserted D by the obligation and ¬D by the prohibition's sense-flip, so the
// pair is UNSAT through the existing obligation/prohibition fold — no probe, no
// new Kind. The prose reads as a modal-strength conflict: the attribute is
// declared mandatory in one paragraph and forbidden-to-set in another (the LDAP
// shape). The gold cites BOTH paragraphs.
func plantModalStrengthContradiction(b *builder, r *rand.Rand, dom domain) []int {
	when := &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpEq, Value: modalStrengthMode}

	pa := len(b.paragraphs)
	a := b.add([]dsl.Constraint{{
		ID: cid(b.file, pa, 0), Kind: dsl.KindObligation,
		Actor: dom.Actor, Action: modalStrengthAttrAct, When: cloneCond(when),
	}})
	pb := len(b.paragraphs)
	bIdx := b.add([]dsl.Constraint{{
		ID: cid(b.file, pb, 0), Kind: dsl.KindProhibition,
		Actor: dom.Actor, Action: modalStrengthAttrAct, When: cloneCond(when),
	}})
	return []int{a, bIdx}
}

// plantModalStrengthCleanControls appends the TWO must-not-fire precision
// tripwires for the modal-strength frame onto a CLEAN spec. Both stay SAT / 0 FP
// on current code and forever after, carrying empty gold:
//
//	(1) SHOULD + MUST — obligation(actor, "set <attr>") + obligation(actor,
//	    "set <attr>") on the SAME act (a recommended-then-mandatory strengthening,
//	    no omit pole). Two obligations co-assert the SAME positive sense of one
//	    Bool, jointly discharged by setting it true => SAT. Pins that a strength
//	    gap WITHOUT an omit pole does not fire — the boundary of the ladder.
//	(2) PERMISSION + OBLIGATION (the permission+obligation case) — permission(actor,
//	    "include <attr>") + obligation(actor, "set <attr>") on the SAME actor. The
//	    permission's act sits behind an unactivated witness and asserts nothing in
//	    the body, so it places the act into no sense-class; the obligation alone
//	    asserts the positive sense => SAT. This is the EXACT emitted-LDAP surface;
//	    keeping it silent proves the conflict keys on the PROHIBITION omit pole,
//	    not on permission/obligation co-occurrence.
//
// A modal-strength detector that fired on either would be a false positive, and
// these controls are exactly what catch it. Requires a state variable to gate
// the SHOULD+MUST pair's act; every registered domain supplies one.
func plantModalStrengthCleanControls(b *builder, dom domain) {
	add := func(k dsl.Kind, action string, w *dsl.Condition) {
		p := len(b.paragraphs)
		b.add([]dsl.Constraint{{ID: cid(b.file, p, 0), Kind: k, Actor: dom.Actor, Action: action, When: cloneCond(w)}})
	}
	when := &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpEq, Value: modalStrengthMode}

	// (1) SHOULD + MUST: two obligations on one act, same positive sense => SAT.
	add(dsl.KindObligation, modalStrengthAttrAct, cloneCond(when))
	add(dsl.KindObligation, modalStrengthAttrAct, cloneCond(when))
	// (2) permission(include) + obligation(set): the permission+obligation case, permission inert => SAT.
	add(dsl.KindPermission, "include the l attribute", cloneCond(when))
	add(dsl.KindObligation, modalStrengthAttrAct, cloneCond(when))
}

// Object-drift surfaces. These are the ONE source of truth shared by the plant,
// the clean control, and the tests, so the inversion's load-bearing property is
// asserted against fixed strings rather than re-derived per call site.
//
//   - objectDriftCanonAct is the ALIGNED canonical action both halves' Constraint
//     carries. It is all content words (no stop-word/synonym fold), so
//     dsl.CanonicalizeAction is identity on it and both halves key ONE act Bool in
//     lower.ensureBoolAct ("http_server|emit content-length on 204 response").
//     Obligation emits the positive sense, prohibition the negative => ¬D ∧ D, UNSAT.
//   - objectDriftActor anchors both halves to one actor (the second half of the
//     ensureBoolAct key); identical on both halves so only the act keys the Bool.
//   - objectDriftDriftA / objectDriftDriftB are the DRIFTED prose surfaces — the
//     user-turn source. They diverge on INCIDENTAL qualifiers ("of 0 ... no payload"
//     vs "header field ... 1xx or") while the DISTINGUISHING object-identity tokens
//     ("Content-Length", "204") are SHARED and present on BOTH (the
//     conflict-bearing token is never drifted). They are NOT the canonical action;
//     the inversion (drifted Text, aligned Constraints) is the whole recognition
//     mechanic.
const (
	objectDriftActor    = "http_server"
	objectDriftCanonAct = "emit content-length on 204 response"

	objectDriftDriftA = "A server must generate a Content-Length of 0 for a 204 response that carries no payload body."
	objectDriftDriftB = "A server must not send the Content-Length header field on any 1xx or 204 response."

	// Distinctness clean-control surfaces. Two genuinely-DIFFERENT objects
	// sharing the head token "set": content-length vs content-type. They
	// canonicalize to DISTINCT actions (the object word survives canonicalization),
	// so they key DISTINCT Bools and never collide => SAT. An over-canonicalizer
	// that merged them on the shared head verb would manufacture a false positive;
	// these are the must-not-over-canonicalize negative (the mime-FP guard).
	objectDriftCleanActLen  = "set content-length to 0"
	objectDriftCleanActType = "set content-type to json"
)

// plantObjectDriftContradiction plants a GENUINE obligation-vs-prohibition
// contradiction on ONE shared (actor, canonical act) and realizes the recognition
// INVERSION: each half's paragraph Text is the DRIFTED prose (the user-turn
// source) while its Constraints carry the ALIGNED canonical signature (the lift
// target). Because both halves' Constraint.Action is objectDriftCanonAct,
// dsl.CanonicalizeAction folds them onto ONE key and the aligned form lowers
// ¬D ∧ D = UNSAT — a real contradiction the gold cites on BOTH paragraphs. The
// gold is constructed from the plant; corpusgen never imports lower/solve.
func plantObjectDriftContradiction(b *builder, r *rand.Rand, dom domain) []int {
	_ = r   // signature parity with sibling plants; this flavor draws no randomness
	_ = dom // the object-drift surfaces are fixed (the http-content-length case)

	pa := len(b.paragraphs)
	a := b.addWithText(objectDriftDriftA, []dsl.Constraint{{
		ID: cid(b.file, pa, 0), Kind: dsl.KindObligation,
		Actor: objectDriftActor, Action: objectDriftCanonAct,
	}})
	pb := len(b.paragraphs)
	bIdx := b.addWithText(objectDriftDriftB, []dsl.Constraint{{
		ID: cid(b.file, pb, 0), Kind: dsl.KindProhibition,
		Actor: objectDriftActor, Action: objectDriftCanonAct,
	}})
	return []int{a, bIdx}
}

// plantObjectDriftCleanControls appends the DISTINCTNESS must-not-over-canonicalize
// tripwire (the mime-FP guard) onto a CLEAN spec: two paragraphs on genuinely
// DIFFERENT objects that share a head token ("set content-length to 0" vs "set
// content-type to json"). The object word survives dsl.CanonicalizeAction, so the
// two acts key DISTINCT Bools and never collide => SAT, empty gold. This is the
// negative that pins a recognition model away from over-aligning genuinely-different
// objects: a canonicalizer that merged them on the shared head verb would
// manufacture a false positive, and this control is exactly what catches it. Opt-in
// via Options.ObjectDriftCleanControls, like the other clean controls.
//
// Unlike the plant, the controls carry NO drift: Text == renderConstraints
// (the round-trip identity holds) because their job is the SAT distinctness
// boundary, not the inversion.
func plantObjectDriftCleanControls(b *builder, dom domain) {
	_ = dom // the distinctness surfaces are fixed (content-length vs content-type)

	// Opposing modalities on each object so a collision (if the objects wrongly
	// merged) WOULD be UNSAT — making the over-canonicalization observable. They
	// stay SAT only because the two objects key distinct Bools.
	pa := len(b.paragraphs)
	b.add([]dsl.Constraint{{
		ID: cid(b.file, pa, 0), Kind: dsl.KindObligation,
		Actor: objectDriftActor, Action: objectDriftCleanActLen,
	}})
	pb := len(b.paragraphs)
	b.add([]dsl.Constraint{{
		ID: cid(b.file, pb, 0), Kind: dsl.KindProhibition,
		Actor: objectDriftActor, Action: objectDriftCleanActType,
	}})
}

// Signature-consistency surfaces. These are the ONE source of truth shared by the
// plant, the distinctness control, and the tests, so the self-consistency property
// (every drawn variant canonicalizes to the gold key) is asserted against fixed
// material rather than re-derived per call site.
//
//   - sigConCanonObject is the SHARED, never-drifted DISTINGUISHING object token in
//     its canonical (space-separated) form. The casing/separator variants below all
//     canonicalize back to it via splitIdentifierSurface inside CanonicalizeAction
//     ("set serialNumber" / "set serial_number" / "set serial number" all fold to
//     "set serial number"). It is the SAME object on both halves — only INCIDENTAL
//     surface differs, never the conflict-bearing token (the object_drift discipline).
//   - sigConCanonAct is the ALIGNED canonical action both halves' Constraint carries
//     ("set serial number"). CanonicalizeAction is identity on it (no stop-word /
//     synonym fold), so both halves key ONE act Bool in lower.ensureBoolAct and the
//     opposing modalities lower ¬D ∧ D = UNSAT.
//   - sigConObjectVariants are the casing/separator surface variants of the object
//     token. EVERY entry MUST canonicalize (via CanonicalizeAction) to sigConCanonAct
//     — the self-consistency gate (the build test asserts this), so a variant that
//     fails to fold is caught as a build failure and never shipped.
//   - sigConDistinctObject is the genuinely-DIFFERENT object the distinctness control
//     uses ("sequence number"): it shares the head verb "set" but does NOT canon-merge
//     with sigConCanonObject, so the two control acts key DISTINCT Bools and stay SAT.
const (
	sigConCanonObject    = "serial number"
	sigConDistinctObject = "sequence number"
	sigConCanonAct       = "set " + sigConCanonObject

	sigConDistinctActA = "set " + sigConCanonObject    // distinctness control half A
	sigConDistinctActB = "set " + sigConDistinctObject // distinctness control half B (different object)
)

// sigConObjectVariants are the casing/separator surfaces of the SHARED object token.
// Each MUST CanonicalizeAction to sigConCanonAct (asserted by the build test). They
// are the identifier-casing/separator axis of the surface-invariant-lift class.
var sigConObjectVariants = []string{
	"set serialNumber",  // camelCase
	"set serial_number", // snake_case
	"set serial number", // already canonical (space)
}

// sigConSurface bundles the per-half surface-variant choice the plant draws. The
// Constraint always carries the ALIGNED canonical signature (sigConCanonAct, named-
// or-blank actor); the prose Text renders this drifted surface. None of these axes
// changes the (actor, action, when) collision key after canonicalization: the object
// variant folds via CanonicalizeAction, the blank actor folds via NormalizeActors
// (single-actor doc), and clause order is pure prose.
type sigConSurface struct {
	objectVariant string // a sigConObjectVariants entry (casing/separator axis)
	actorNamed    bool   // true: prose + Constraint name dom.Actor; false: actor elided (blank)
	whenFirst     bool   // true: render the when-clause BEFORE the main clause (clause-order axis)
}

// renderSigConHalf renders ONE paragraph's drifted prose for a signature_consistency
// half from its surface choice, the modality, and the when-clause prose. It varies
// EXACTLY the incidental surface (object casing/separator, actor named<->elided,
// clause order); the distinguishing object token is shared and the modality word
// carries the obligation/prohibition sense. The result is deliberately NOT the
// canonical constraint render (dsl.Pretty) — that inversion is the recognition
// mechanic.
func renderSigConHalf(s sigConSurface, kind dsl.Kind, actor, whenClause string) string {
	modal := "must"
	if kind == dsl.KindProhibition {
		modal = "must not"
	}
	subject := actor
	if !s.actorNamed {
		subject = "" // actor elided — the dropped-actor surface NormalizeActors folds
	}

	var main string
	if subject != "" {
		main = subject + " " + modal + " " + s.objectVariant
	} else {
		// Elided-actor surface: an agentless imperative ("must set ...").
		main = modal + " " + s.objectVariant
	}

	if whenClause == "" {
		return capitalize(main) + "."
	}
	if s.whenFirst {
		return capitalize(whenClause) + ", " + main + "."
	}
	return capitalize(main) + " " + whenClause + "."
}

// capitalize upper-cases the first rune of a non-empty string. Prose-cosmetic only:
// it makes the rendered Text read as a sentence without affecting the constraint key.
func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// plantSignatureConsistency plants a GENUINE obligation-vs-prohibition contradiction
// on ONE shared (actor, canonical act, when) and realizes the surface-invariant-lift
// INVERSION: each half's paragraph Text is a randomly-drawn SURFACE VARIANT (drifted
// prose) while its Constraint carries the ALIGNED canonical signature (the lift
// target). SINGLE-ACTOR BY CONSTRUCTION — the named actor IS dom.Actor (the filler
// actor), so the document names exactly one distinct actor and canon.NormalizeActors
// folds any blanked half's actor back to dom.Actor on the detection path. Both halves'
// Constraint.Action is sigConCanonAct, so after that fold both key ONE act Bool in
// lower.ensureBoolAct and the opposing modalities lower ¬D ∧ D = UNSAT — a real
// contradiction the gold cites on BOTH paragraphs. The gold is constructed from the
// plant; corpusgen never imports lower/solve.
//
// The surface variant for EACH half is drawn INDEPENDENTLY from the canon-safe axes
// (object casing/separator, actor named<->blank, clause order). At least one half
// names dom.Actor so the single-actor invariant holds even if the other half blanks
// its actor (a 0-named-actor document would leave the blank unfolded and miss).
func plantSignatureConsistency(b *builder, r *rand.Rand, dom domain) []int {
	when := &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpEq, Value: dom.StateVals[r.Intn(len(dom.StateVals))]}
	whenClause := "when " + when.Variable + " is " + when.Value

	// Draw an independent surface for each half.
	surfA := sigConSurface{
		objectVariant: sigConObjectVariants[r.Intn(len(sigConObjectVariants))],
		actorNamed:    r.Intn(2) == 0,
		whenFirst:     r.Intn(2) == 0,
	}
	surfB := sigConSurface{
		objectVariant: sigConObjectVariants[r.Intn(len(sigConObjectVariants))],
		actorNamed:    r.Intn(2) == 0,
		whenFirst:     r.Intn(2) == 0,
	}
	// Single-actor guarantee: at least one half must NAME dom.Actor, otherwise the
	// document has zero distinct named actors and NormalizeActors leaves both blanks
	// unfolded — the blanked halves would key "|set serial number" and never collide.
	if !surfA.actorNamed && !surfB.actorNamed {
		surfA.actorNamed = true
	}

	// Each Constraint carries the ALIGNED canonical signature. The Actor mirrors the
	// half's chosen actor form (named=dom.Actor, elided=""), so the blank-actor axis
	// is exercised through the REAL NormalizeActors fold; the Action is always the
	// canonical surface so the collision is detector-reproducible.
	actorA := dom.Actor
	if !surfA.actorNamed {
		actorA = ""
	}
	actorB := dom.Actor
	if !surfB.actorNamed {
		actorB = ""
	}

	pa := len(b.paragraphs)
	a := b.addWithText(
		renderSigConHalf(surfA, dsl.KindObligation, dom.Actor, whenClause),
		[]dsl.Constraint{{
			ID: cid(b.file, pa, 0), Kind: dsl.KindObligation,
			Actor: actorA, Action: sigConCanonAct, When: cloneCond(when),
		}},
	)
	pb := len(b.paragraphs)
	bIdx := b.addWithText(
		renderSigConHalf(surfB, dsl.KindProhibition, dom.Actor, whenClause),
		[]dsl.Constraint{{
			ID: cid(b.file, pb, 0), Kind: dsl.KindProhibition,
			Actor: actorB, Action: sigConCanonAct, When: cloneCond(when),
		}},
	)
	return []int{a, bIdx}
}

// plantSignatureConsistencyCleanControls appends the DISTINCTNESS over-alignment
// tripwire onto a CLEAN spec (the dual of the plant's "align same-act-despite-
// surface": it must NOT teach "merge distinct-acts-that-share-surface"). Two
// paragraphs on genuinely-DIFFERENT objects ("set serial number" vs "set sequence
// number") that SHARE incidental surface (head verb "set", same actor dom.Actor, same
// When) and carry OPPOSING modalities. The two objects do NOT canon-merge
// (CanonicalizeAction keeps "serial"/"sequence" distinct), so they key DISTINCT act
// Bools and never collide => SAT, empty gold. A model (or canonicalizer) that
// over-aligned on the shared surface would manufacture a false positive here; this is
// exactly the negative that catches it. Opt-in via Options.SignatureConsistencyControls,
// like the other clean controls.
//
// Single-actor (dom.Actor, the filler actor) so the only thing keeping the two acts
// distinct is the OBJECT token — the over-alignment axis under test, with no actor
// confound. Both halves carry NO drift: Text == renderConstraints (the round-trip
// identity holds), because the control's job is the SAT distinctness boundary, not
// the inversion.
func plantSignatureConsistencyCleanControls(b *builder, dom domain) {
	when := &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpEq, Value: dom.StateVals[0]}

	pa := len(b.paragraphs)
	b.add([]dsl.Constraint{{
		ID: cid(b.file, pa, 0), Kind: dsl.KindObligation,
		Actor: dom.Actor, Action: sigConDistinctActA, When: cloneCond(when),
	}})
	pb := len(b.paragraphs)
	b.add([]dsl.Constraint{{
		ID: cid(b.file, pb, 0), Kind: dsl.KindProhibition,
		Actor: dom.Actor, Action: sigConDistinctActB, When: cloneCond(when),
	}})
}

// descriptiveNegativePair is one normative/descriptive contrast unit. Both
// halves share the SAME subject (Actor) and SAME action; they differ ONLY in
// modal force. The descriptive prose carries NO RFC-2119 requirement modal and
// its gold lift is EMPTY; the normative twin carries EXACTLY ONE unambiguous
// requirement modal and its gold is the single constraint that modal implies.
// Holding subject/action/topic constant across the pair forces the only
// generalization that separates the two targets onto the modal token — that is
// the entire pedagogical content of the descriptive_negative class.
type descriptiveNegativePair struct {
	// descriptiveProse is the empty-gold paragraph body. It MUST NOT contain any
	// MUST/SHALL/MUST NOT/SHALL NOT/REQUIRED token, nor the near-obligation
	// connectives "needs to"/"has to"/"is required to" (the authoring rule):
	// the empty bucket is bounded to genuinely non-normative prose — capability
	// ("can"/"can not"), outcome ("is treated as"), rationale ("because"/"since"),
	// and plain fact ("is a 32-bit integer").
	descriptiveProse string
	// twinProse is the normative paragraph body. Same subject, same action,
	// differing from descriptiveProse ONLY by carrying one requirement modal.
	twinProse string
	// twin is the gold constraint the twin lifts to (its Actor/Action are the
	// SHARED subject/action). The descriptive half's gold is always []Constraint{}.
	twin dsl.Constraint
}

// descriptiveNegativePairs are the fixed contrast units the class plants, all
// spec-class (HTTP/protocol specs, never regulatory). The FIRST entry is the
// crux drawn verbatim from the imap SELECT-UNSEEN residual: "the client can not
// make assumptions about <X>" (capability, EMPTY) vs "the client MUST NOT make
// assumptions about <X>" (prohibition). The shared subject and shared action
// make modal force the sole discriminator. The remaining entries vary the
// subject/action/domain (cache, certificate issuer, sequence-number field) so
// the boundary generalizes across the four non-normative genres (capability,
// consequence, rationale, plain description).
//
// Each twin's Action equals the bare action phrase that also appears (modal-
// stripped) in its descriptive partner; the only surface delta is the modal.
var descriptiveNegativePairs = []descriptiveNegativePair{
	// 1. Capability vs prohibition — THE crux pair (imap first-unseen).
	{
		descriptiveProse: "Without the UNSEEN response, the client can not make assumptions about the first unseen message in the mailbox.",
		twinProse:        "Without the UNSEEN response, the client MUST NOT make assumptions about the first unseen message in the mailbox.",
		twin: dsl.Constraint{
			Kind:   dsl.KindProhibition,
			Actor:  "client",
			Action: "make assumptions about the first unseen message in the mailbox",
		},
	},
	// 2. Consequence vs obligation — cache freshness (HTTP caching).
	{
		descriptiveProse: "If the freshness lifetime is absent, the stored response is treated as stale on the next request.",
		twinProse:        "If the freshness lifetime is absent, the cache MUST treat the stored response as stale on the next request.",
		twin: dsl.Constraint{
			Kind:   dsl.KindObligation,
			Actor:  "cache",
			Action: "treat the stored response as stale on the next request",
			When:   &dsl.Condition{Variable: "freshness_lifetime", Op: dsl.OpEq, Value: "absent"},
		},
	},
	// 3. Rationale vs prohibition — certificate serial uniqueness (X.509).
	{
		descriptiveProse: "Because the serial number uniquely identifies the certificate within the issuer, two certificates from one issuer never share a serial number.",
		twinProse:        "The issuer MUST NOT assign the same serial number to two certificates.",
		twin: dsl.Constraint{
			Kind:   dsl.KindProhibition,
			Actor:  "issuer",
			Action: "assign the same serial number to two certificates",
		},
	},
	// 4. Plain description vs obligation — sequence-number field width (IMAP).
	{
		descriptiveProse: "The message sequence number is a 32-bit unsigned integer assigned in ascending order as messages arrive.",
		twinProse:        "The server MUST assign the message sequence number as a 32-bit unsigned integer in ascending order.",
		twin: dsl.Constraint{
			Kind:   dsl.KindObligation,
			Actor:  "server",
			Action: "assign the message sequence number as a 32-bit unsigned integer in ascending order",
		},
	},
}

// plantDescriptiveNegative appends the normative/descriptive contrast pairs onto
// a CLEAN spec, mirroring the object_drift clean-control structure
// (plantObjectDriftCleanControls): an opt-in augmentation that adds paragraphs
// without planting any cross-paragraph defect. For each pair it emits TWO
// paragraphs on a SHARED surface via addWithText (so the supplied prose, not a
// constraint-derived rendering, is the user-turn body):
//
//   - the DESCRIPTIVE half with gold []dsl.Constraint{} — the EMPTY-lift target.
//     The empty (non-nil) slice is load-bearing: dsl.Paragraph.Constraints has
//     NO omitempty, so a nil slice marshals to "constraints":null whereas the
//     empty slice marshals to "constraints":[]. The class must teach "[]", not
//     "null"; the guard below pins that exactly as censusParagraphJSON does.
//   - the NORMATIVE twin with gold []dsl.Constraint{pair.twin} — the constraint
//     target. Same subject and action as its descriptive partner, differing only
//     in modal force.
//
// Deterministic and seedless (the surfaces are fixed), like the sibling clean
// controls; the same opts produce a deep-equal spec.
func plantDescriptiveNegative(b *builder, dom domain) {
	_ = dom // the contrast surfaces are fixed (imap/cache/x509 spec-class pairs)

	for _, pair := range descriptiveNegativePairs {
		// Descriptive half: EMPTY gold. The constraints slice is the EMPTY
		// (non-nil) literal []dsl.Constraint{}, NOT nil. This is load-bearing:
		// dsl.Paragraph.Constraints has no omitempty, so a nil slice would marshal
		// to "constraints":null while the empty literal marshals to
		// "constraints":[] — the same nil->[] invariant censusParagraphJSON pins,
		// satisfied here by construction (the literal is never nil).
		b.addWithText(pair.descriptiveProse, []dsl.Constraint{})

		// Normative twin: the constraint the modal implies, on the SHARED subject
		// and action. Its constraint ID follows the standard cid scheme.
		pt := len(b.paragraphs)
		twin := pair.twin
		twin.ID = cid(b.file, pt, 0)
		b.addWithText(pair.twinProse, []dsl.Constraint{twin})
	}
}

// generateGap plants exactly one classifyGaps-triggering gap: a use-site
// obligation gated on a DEFINED state (paragraph A), plus the definitional
// paragraph that defines that state via a numeric threshold (paragraph B).
// classifyGaps flags the use-site's state variable because (1) the definitional
// constraint registers the state term in definedTerms, and (2) the use-site's
// state variable carries a single (==, <state>) signature whose value is that
// defined term. The gold cites only the use-site (conditional) paragraph, which
// is the paragraph classifyGaps reports.
func generateGap(r *rand.Rand, o Options, dom domain, file string) Spec {
	b := &builder{file: file}
	leadFiller(b, r, o, dom)

	action := dom.Actions[r.Intn(len(dom.Actions))]
	state := dom.DefinedState

	// Use-site obligation gated on the defined state. Its action is a real
	// imperative (no "when"/"if" and no numeric literal), so isDefinitional is
	// false for it — it is a genuine obligation, not a definition.
	pUse := len(b.paragraphs)
	use := b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pUse, 0), Kind: dsl.KindObligation,
			Actor: dom.Actor, Action: action,
			When: &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpEq, Value: state},
		}},
	)

	// Definitional paragraph: action restates its own numeric antecedent and
	// contains both the literal threshold and the cue word "when", so
	// isDefinitional is true and definedTerms picks up <state>.
	thr := strconv.Itoa(dom.NumThreshold)
	defAction := fmt.Sprintf("consider it %s when %s exceeds %s", state, dom.NumVar, thr)
	pDef := len(b.paragraphs)
	b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, pDef, 0), Kind: dsl.KindObligation,
			Actor: dom.Actor, Action: defAction,
			When: &dsl.Condition{Variable: dom.NumVar, Op: dsl.OpGt, Value: thr},
		}},
	)

	trailFiller(b, r, o, dom)

	return Spec{
		Doc:  b.document(),
		Kind: KindGap,
		Expected: []GoldDefect{{
			Kind:        KindGap,
			SourceSpans: goldSpans(b.span(use)),
		}},
	}
}

// generateClean produces a fully satisfiable spec with NO planted defect: the
// precision control. Every constraint is independently satisfiable and none
// shares an (actor, action, when) with a contradicting modality, no timing
// conflicts, no mutex/obligation collisions, and every conditional covers both
// branches of its variable so classifyGaps cannot flag a lone signature.
func generateClean(r *rand.Rand, o Options, dom domain, file string) Spec {
	b := &builder{file: file}

	// A handful of independent, mutually-consistent obligations on DISTINCT
	// actions. Distinct actions cannot contradict one another.
	n := 2 + r.Intn(2) // 2..3 base constraints
	perm := r.Perm(len(dom.Actions))
	for i := 0; i < n && i < len(perm); i++ {
		action := dom.Actions[perm[i]]
		p := len(b.paragraphs)
		b.add(
			[]dsl.Constraint{{
				ID: cid(b.file, p, 0), Kind: dsl.KindObligation,
				Actor: dom.Actor, Action: action,
			}},
		)
	}

	// A conditional pair that covers BOTH branches of one state variable, so
	// classifyGaps sees two signatures and does not flag a gap. Distinct
	// actions keep the two obligations consistent.
	if len(dom.StateVals) >= 2 && len(dom.Actions) >= 2 {
		v0 := dom.StateVals[0]
		actA := dom.Actions[r.Intn(len(dom.Actions))]
		actB := dom.Actions[(r.Intn(len(dom.Actions)-1)+1)%len(dom.Actions)]
		pa := len(b.paragraphs)
		b.add(
			[]dsl.Constraint{{
				ID: cid(b.file, pa, 0), Kind: dsl.KindObligation,
				Actor: dom.Actor, Action: actA,
				When: &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpEq, Value: v0},
			}},
		)
		pb := len(b.paragraphs)
		b.add(
			[]dsl.Constraint{{
				ID: cid(b.file, pb, 0), Kind: dsl.KindObligation,
				Actor: dom.Actor, Action: actB,
				When: &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpNe, Value: v0},
			}},
		)
	}

	if o.ObfuscatedCleanControls {
		plantObfuscatedCleanControls(b, dom)
	}

	if o.AntonymCleanControls {
		plantAntonymCleanControls(b, dom)
	}

	if o.ActorDriftCleanControls {
		plantActorDriftCleanControls(b, dom)
	}

	if o.MutuallyExclusiveAntecedentControls {
		plantMutuallyExclusiveAntecedentControls(b, dom)
	}

	if o.PermissionCleanControls {
		plantPermissionVsProhibitionCleanControls(b, dom)
	}

	if o.NumericCleanControls {
		plantNumericRangeCleanControls(b)
	}

	if o.ModalStrengthCleanControls {
		plantModalStrengthCleanControls(b, dom)
	}

	if o.ObjectDriftCleanControls {
		plantObjectDriftCleanControls(b, dom)
	}

	if o.SignatureConsistencyControls {
		plantSignatureConsistencyCleanControls(b, dom)
	}

	if o.OnlyIfContrapositiveControls {
		plantOnlyIfContrapositiveCleanControls(b, dom)
	}

	if o.DescriptiveNegativeControls {
		plantDescriptiveNegative(b, dom)
	}

	if o.ValueDistinctnessControls {
		plantValueDistinctnessCleanControls(b, dom)
	}

	return Spec{
		Doc:      b.document(),
		Kind:     KindClean,
		Expected: nil,
	}
}

// plantObfuscatedCleanControls appends the FALSE-POSITIVE tripwires for the
// action-canonicalisation and synonym folds onto a CLEAN spec. It places
// the SAME surface pairs the obfuscation variants vary over (a stop-word edit
// and a synonym; see obfuscationVariants) onto INDEPENDENT, NON-contradictory
// constraints — so that a fold which collapses each pair to one
// canonical act must STILL leave the spec clean (SAT, no defect). If a
// canonicalising fold ever fired a contradiction here, it would be a false
// positive, and these controls are exactly what would catch it.
//
// Two distinct, deliberately-non-colliding shapes are planted:
//
//  1. Stop-word pair on DIFFERENT antecedents. Two OBLIGATIONS (same modality —
//     never a modal contradiction) carrying "deny the request" and "deny
//     request", but gated on DIFFERENT, mutually-exclusive states of the same
//     variable (state == v0 vs state != v0). Even after canonicalisation
//     collapses the two surfaces to one act, the antecedents never both hold,
//     so the obligations cannot conflict. (Two obligations would not conflict
//     even under the SAME antecedent; the differing antecedent is a second,
//     independent reason they stay satisfiable.)
//
//  2. Synonym pair as a genuinely-different intent. An obligation carrying
//     "reject the request" and an obligation carrying "deny request" on the
//     SAME actor with NO antecedent. Same modality, so no contradiction; the
//     synonym fold may legitimately canonicalise them to one act, but two
//     obligations on one act are trivially satisfiable — still clean.
//
// All constraints are obligations, so neither shape can ever be UNSAT, on
// current code OR under any canonicalisation fold. The spec stays clean
// with empty gold.
func plantObfuscatedCleanControls(b *builder, dom domain) {
	// Shape 1: stop-word surface pair on opposed antecedents (same variable,
	// == v0 vs != v0), both obligations. Requires a state variable to gate on;
	// every registered domain supplies one, but guard for safety.
	if len(dom.StateVals) >= 1 {
		v0 := dom.StateVals[0]
		p1 := len(b.paragraphs)
		b.add(
			[]dsl.Constraint{{
				ID: cid(b.file, p1, 0), Kind: dsl.KindObligation,
				Actor: dom.Actor, Action: "deny the request",
				When: &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpEq, Value: v0},
			}},
		)
		p2 := len(b.paragraphs)
		b.add(
			[]dsl.Constraint{{
				ID: cid(b.file, p2, 0), Kind: dsl.KindObligation,
				Actor: dom.Actor, Action: "deny request",
				When: &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpNe, Value: v0},
			}},
		)
	}

	// Shape 2: synonym surface pair as two unconditional obligations (same
	// actor, no antecedent). Different intent surfaces a canonicaliser may
	// collapse; two obligations on one act remain satisfiable regardless.
	p3 := len(b.paragraphs)
	b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, p3, 0), Kind: dsl.KindObligation,
			Actor: dom.Actor, Action: "reject the request",
		}},
	)
	p4 := len(b.paragraphs)
	b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, p4, 0), Kind: dsl.KindObligation,
			Actor: dom.Actor, Action: "deny request",
		}},
	)
}

// plantAntonymCleanControls appends the antonym-CONSISTENT false-positive
// tripwires onto a CLEAN spec. These are the precision controls the antonym sign-fold
// (antonym-aware contradiction detection) must NOT trip: every shape is
// genuinely satisfiable on current code AND must stay satisfiable after an
// antonym canonicaliser lands. Per the settled antonym truth table, a true
// binary antonym pair (accept ≡ ¬deny, allow ≡ ¬block) only CONTRADICTS when
// the two halves share modality on the SAME (actor, object, When); every shape
// here deliberately breaks one of those conditions, so none may ever fire.
//
// Four shapes are planted. The cross-modality shapes (1,2) live on the DOMAIN
// actor and conditionally constrain its accept/deny Bools; the cross-object and
// cross-actor shapes (3,4) live on DEDICATED actors (antonymCrossActor /
// antonymCrossActor2) so they never assert the domain actor's accept/deny Bool
// unconditionally — which would itself contradict the conditional shapes. With
// that separation, every shape is satisfiable in isolation AND jointly:
//
//  1. CROSS-modality, accept/deny — prohibition("accept request") +
//     obligation("deny request") on the SAME (domain) actor, object, and When
//     (state == v0). By the truth table this is CONSISTENT: prohibition(accept) =
//     ¬accept = deny and obligation(deny) = deny, so BOTH demand the deny
//     decision. A polarity-flip canonicaliser collapses them to the SAME demand.
//
//  2. CROSS-modality, the mirror — obligation("accept request") +
//     prohibition("deny request") on the SAME (domain) actor and object, gated on
//     the OPPOSED antecedent (state != v0). Both demand the ACCEPT decision
//     (prohibition(deny) = ¬deny = accept). CONSISTENT, and its opposed
//     antecedent keeps it disjoint from shape 1 on the domain actor's Bools.
//
//  3. CROSS-OBJECT — obligation("accept request") + obligation("deny payment")
//     on antonymCrossActor. Different objects denote DISTINCT decisions, so the
//     antonym relation does not apply across them; two obligations on distinct
//     decision Bools are trivially satisfiable.
//
//  4. CROSS-ACTOR — obligation("accept request") by antonymCrossActor +
//     obligation("deny request") by antonymCrossActor2: antonym verbs, SAME
//     object, DIFFERENT actors. Decision Bools key on (actor, action), so the two
//     actors keep the antonym halves independent and satisfiable.
//
// None of these is ever UNSAT, on current code OR after the antonym sign-fold. The spec stays
// clean with empty gold.
func plantAntonymCleanControls(b *builder, dom domain) {
	// Cross-modality shapes 1 & 2 on the domain actor. Both halves of shape 1
	// share the IDENTICAL When (state == v0); shape 2 uses the OPPOSED antecedent
	// (state != v0) so the two shapes never co-constrain a Bool under the same
	// world — it is the MODALITY pairing (cross, not same) that keeps each
	// CONSISTENT.
	if len(dom.StateVals) >= 1 {
		v0 := dom.StateVals[0]
		whenA := &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpEq, Value: v0}

		// Shape 1: prohibition(accept) + obligation(deny) — both demand deny.
		p1 := len(b.paragraphs)
		b.add(
			[]dsl.Constraint{{
				ID: cid(b.file, p1, 0), Kind: dsl.KindProhibition,
				Actor: dom.Actor, Action: antonymAccept, When: cloneCond(whenA),
			}},
		)
		p2 := len(b.paragraphs)
		b.add(
			[]dsl.Constraint{{
				ID: cid(b.file, p2, 0), Kind: dsl.KindObligation,
				Actor: dom.Actor, Action: antonymDeny, When: cloneCond(whenA),
			}},
		)

		// Shape 2: obligation(accept) + prohibition(deny) — both demand accept.
		whenB := &dsl.Condition{Variable: dom.StateVar, Op: dsl.OpNe, Value: v0}
		p3 := len(b.paragraphs)
		b.add(
			[]dsl.Constraint{{
				ID: cid(b.file, p3, 0), Kind: dsl.KindObligation,
				Actor: dom.Actor, Action: antonymAccept, When: cloneCond(whenB),
			}},
		)
		p4 := len(b.paragraphs)
		b.add(
			[]dsl.Constraint{{
				ID: cid(b.file, p4, 0), Kind: dsl.KindProhibition,
				Actor: dom.Actor, Action: antonymDeny, When: cloneCond(whenB),
			}},
		)
	}

	// Shape 3: CROSS-OBJECT — two unconditional obligations on antonym verbs over
	// DIFFERENT objects ("accept request" vs "deny payment"), on a dedicated
	// actor. Distinct objects => distinct decisions => no antonym relation =>
	// satisfiable.
	p5 := len(b.paragraphs)
	b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, p5, 0), Kind: dsl.KindObligation,
			Actor: antonymCrossActor, Action: antonymAccept,
		}},
	)
	p6 := len(b.paragraphs)
	b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, p6, 0), Kind: dsl.KindObligation,
			Actor: antonymCrossActor, Action: antonymDenyCross,
		}},
	)

	// Shape 4: CROSS-ACTOR — antonym verbs, SAME object ("request"), DIFFERENT
	// actors. The decision Bools key on (actor, action), so distinct actors keep
	// the accept/deny halves independent and satisfiable even after antonym
	// canonicalisation.
	p7 := len(b.paragraphs)
	b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, p7, 0), Kind: dsl.KindObligation,
			Actor: antonymCrossActor, Action: antonymAccept,
		}},
	)
	p8 := len(b.paragraphs)
	b.add(
		[]dsl.Constraint{{
			ID: cid(b.file, p8, 0), Kind: dsl.KindObligation,
			Actor: antonymCrossActor2, Action: antonymDeny,
		}},
	)
}

// leadFiller / trailFiller add 0..MaxFiller benign, non-conflicting paragraphs
// around a plant for realism. Filler constraints are unconditional obligations
// on DISTINCT actions (no antecedents at all), so they can neither form a
// contradiction nor seed a gap: an unconditional obligation has When == nil and
// is therefore invisible to classifyGaps, and a lone obligation on a unique
// action is always satisfiable.
func leadFiller(b *builder, r *rand.Rand, o Options, dom domain) {
	addFiller(b, r, o, dom, fillerCount(r, o))
}

func trailFiller(b *builder, r *rand.Rand, o Options, dom domain) {
	addFiller(b, r, o, dom, fillerCount(r, o))
}

// fillerCount draws a filler count in [MinFiller, MaxFiller].
func fillerCount(r *rand.Rand, o Options) int {
	span := o.MaxFiller - o.MinFiller
	if span <= 0 {
		return o.MinFiller
	}
	return o.MinFiller + r.Intn(span+1)
}

func addFiller(b *builder, r *rand.Rand, o Options, dom domain, count int) {
	for k := 0; k < count; k++ {
		// Unconditional obligation on a filler action. The action carries a
		// per-paragraph nonce so it is unique across the document and cannot
		// collide with a planted (actor, action) pair.
		action := fmt.Sprintf("record an audit entry for step %d", len(b.paragraphs))
		p := len(b.paragraphs)
		b.add(
			[]dsl.Constraint{{
				ID: cid(b.file, p, 0), Kind: dsl.KindObligation,
				Actor: dom.Actor, Action: action,
			}},
		)
	}
}

// ---------------------------------------------------------------------------
// Census-aware stub + multi-paragraph census plant (the two-pass PROOF).
//
// These are the deterministic, model-free machinery that makes the document-
// level census's effect MEASURABLE without a paid run. They touch NO production census code; they
// stand in for the LLM so the two-pass path runs end-to-end on a fixture.
//
// Of this block, the STUB (censusStub +
// its three methods + censusParagraphJSON) is the reusable harness — a
// deterministic LLMClient that also satisfies lift.censusLifter and
// canon.CensusBuilder — while the PLANT (censusAnchorPlant, censusCleanPlant,
// plantedCensus) is the proof-class data the census_test.go gates drive.
// ---------------------------------------------------------------------------

// censusStub is a deterministic stand-in for the LLM that makes the two-pass
// census path runnable model-free. It satisfies three contracts at once:
//
//   - lift.LLMClient (Lift): the BARE pass — returns each paragraph lifted on
//     its DRIFTED surface (the per-half actor variance the model commits
//     without a census), so two halves of one contradiction key on DISTINCT
//     act Bools and the solver stays SAT (a MISS).
//   - lift.censusLifter (LiftWithCensus): the ANCHORED pass — invoked by
//     lift.liftOnce only when a NON-EMPTY census is offered. It rewrites each
//     paragraph's drifted actor onto the census's canonical actor (offer-not-
//     fold: it adopts the canonical surface ONLY when the paragraph's act is
//     NOT marked distinct by the census's Distinguish tokens), so the two
//     halves collide on one Bool and lower to UNSAT (a CATCH).
//   - canon.CensusBuilder (BuildCensus): returns the planted census verbatim
//     as the pass-1 schema JSON, so the BuildCensus path is exercisable too.
//
// Both lift methods key off chunk.Hash, exactly like lift.StubClient: the plant
// stamps each paragraph's hash from its rendered prose, and the stub holds the
// drifted/anchored renderings under those same hashes. The census the stub
// CARRIES (for BuildCensus) and the census lift.Options OFFERS (driving the
// liftOnce route) are the same planted value, supplied by the test.
type censusStub struct {
	// census is what BuildCensus returns and what the stub's anchoring logic
	// consults for the canonical actor and the Distinguish boundary.
	census canon.Census
	// drifted maps a paragraph hash to the constraints the model lifts WITHOUT
	// a census (per-half actor drift preserved). Returned by Lift.
	drifted map[string][]dsl.Constraint
	// anchored maps a paragraph hash to the constraints the model lifts WHEN
	// the census is offered (drifted actor rewritten to the census canonical).
	// Returned by LiftWithCensus. Computed once from drifted + census so the
	// anchoring is the stub's behaviour, not hand-authored per paragraph.
	anchored map[string][]dsl.Constraint
}

// newCensusStub builds a stub from a planted census and the per-paragraph
// DRIFTED constraints. The ANCHORED rendering is DERIVED by applying the
// census: each constraint whose actor matches a census alias is rewritten to
// the canonical actor, UNLESS its action carries a Distinguish token of the
// matched act (a genuinely distinct act keeps its own
// surface and is never anchored onto a shared one). Deriving anchored from
// drifted (rather than accepting it hand-authored) makes the census provably
// load-bearing: the only difference between the two passes is the census the
// stub applied.
func newCensusStub(census canon.Census, drifted map[string][]dsl.Constraint) *censusStub {
	anchored := make(map[string][]dsl.Constraint, len(drifted))
	for hash, cs := range drifted {
		out := make([]dsl.Constraint, len(cs))
		for i, c := range cs {
			out[i] = anchorConstraint(c, census)
		}
		anchored[hash] = out
	}
	return &censusStub{census: census, drifted: drifted, anchored: anchored}
}

// anchorConstraint returns c with its Actor rewritten to the census canonical
// actor when (and only when) c's actor surface is a known alias AND c's action
// is not flagged distinct by any census act's Distinguish set. This is the
// stub's realisation of the offer-not-fold contract: it adopts the shared
// surface for a genuinely-matching act and declines for a distinct one.
func anchorConstraint(c dsl.Constraint, census canon.Census) dsl.Constraint {
	out := c
	out.When = cloneCond(c.When)
	if canonical, ok := canonicalActorFor(c.Actor, census); ok && !actionIsDistinct(c.Action, census) {
		out.Actor = canonical
	}
	return out
}

// canonicalActorFor returns the census canonical actor whose alias set (or
// canonical surface) contains actor, and whether a match was found.
func canonicalActorFor(actor string, census canon.Census) (string, bool) {
	for _, a := range census.Actors {
		if actor == a.Canonical {
			return a.Canonical, true
		}
		for _, alias := range a.Aliases {
			if actor == alias {
				return a.Canonical, true
			}
		}
	}
	return "", false
}

// actionIsDistinct reports whether action contains any census act's Distinguish
// token — i.e. the census itself marks this act as a DIFFERENT act that must
// not be folded onto a shared canonical surface (the over-merge guard).
func actionIsDistinct(action string, census canon.Census) bool {
	for _, act := range census.Acts {
		for _, tok := range act.Distinguish {
			if strings.Contains(action, tok) {
				return true
			}
		}
	}
	return false
}

// Lift is the BARE pass (lift.LLMClient): the drifted rendering for chunk.Hash.
func (s *censusStub) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	_, _ = vocab, schema
	return censusParagraphJSON(chunk, s.drifted[chunk.Hash])
}

// LiftWithCensus is the ANCHORED pass (lift.censusLifter): lift.liftOnce routes
// here only when a non-empty census is offered, so a census-absent run is
// byte-identical to the bare Lift path above.
func (s *censusStub) LiftWithCensus(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, census canon.Census, schema string) (string, error) {
	_, _, _ = vocab, census, schema
	return censusParagraphJSON(chunk, s.anchored[chunk.Hash])
}

// BuildCensus is the pass-1 contract (canon.CensusBuilder): the planted census
// marshalled to the canon.CensusSchema JSON shape, so canon.BuildCensus's
// parse+evidence-gate path is exercisable against the stub. paragraphs/schema
// are ignored — the census is planted, not inferred.
func (s *censusStub) BuildCensus(ctx context.Context, paragraphs []string, schema string) (string, error) {
	_, _ = paragraphs, schema
	// canon.Census's json tags ARE the CensusSchema shape, so the planted census
	// marshals straight to the pass-1 wire form canon.BuildCensus parses.
	bs, err := json.Marshal(s.census)
	if err != nil {
		return "", err
	}
	return string(bs), nil
}

// censusParagraphJSON renders the dsl.Paragraph JSON the stub returns for one
// chunk, carrying the given constraints under the chunk's own provenance
// (hash/lines/text) so lift.Lift's provenance normalisation is a no-op and the
// downstream document keys line up with the gold spans.
func censusParagraphJSON(chunk parse.Chunk, constraints []dsl.Constraint) (string, error) {
	if constraints == nil {
		constraints = []dsl.Constraint{}
	}
	para := dsl.Paragraph{
		Hash:        chunk.Hash,
		SourceFile:  chunk.SourceFile,
		StartLine:   chunk.StartLine,
		EndLine:     chunk.EndLine,
		Text:        chunk.Text,
		Constraints: constraints,
	}
	bs, err := json.Marshal(para)
	if err != nil {
		return "", err
	}
	return string(bs), nil
}

// censusPlant is one census proof-class fixture: the Spec (gold + prose), the
// planted census, the per-half DRIFTED constraints the bare lift returns, and
// the parse.Chunks the two-pass lift consumes. The test drives lift.Lift over
// Chunks with Options{Census: empty} (bare) vs Options{Census: Census} (the
// census arm), then scores each lifted document against Spec's gold.
type censusPlant struct {
	Spec    Spec
	Census  canon.Census
	Drifted map[string][]dsl.Constraint
	Chunks  []parse.Chunk
}

// stub builds the census-aware stub for this plant.
func (p censusPlant) stub() *censusStub { return newCensusStub(p.Census, p.Drifted) }

// plantedCensus is the canonical census both proof classes plant: one actor
// (certificate_authority, aliased CA) and one act carrying a Distinguish token
// (Content-Type) so census_clean's distinct act is never folded. Support is
// stamped at the >=2 evidence-gate floor so the census passes canon.Validate.
func plantedCensus() canon.Census {
	return canon.Census{
		Actors: []canon.CensusActor{{
			Canonical: censusCanonicalActor,
			Aliases:   []string{censusDriftActor},
			Support:   2,
		}},
		Acts: []canon.CensusAct{{
			Canonical:   "send Content-Length on a 204 response",
			Distinguish: []string{censusDistinguishToken},
			Support:     2,
		}},
	}
}

// Census surfaces shared by the proof classes. censusCanonicalActor is the
// census's canonical actor; censusDriftActor is the alias one half drifts onto
// without a census; censusDistinguishToken marks census_clean's genuinely-
// distinct act so the stub declines to anchor it.
const (
	censusCanonicalActor   = "certificate_authority"
	censusDriftActor       = "CA"
	censusDistinguishToken = "Content-Type"
)

// censusAnchorPlant builds the census_anchor proof: a GENUINE obligation-vs-prohibition pair split across two paragraphs,
// half B's ACTOR drifted to the alias "CA". On the BARE lift the two halves key
// on distinct act Bools ("certificate_authority|send..." vs "CA|send...") → SAT
// → MISS; once the census anchors "CA" onto the canonical actor, both key on one
// Bool with opposite sense → UNSAT → CATCH. That 0-vs-1 is the census proof, not
// a tautology, because the bare arm genuinely misses through the real pipeline.
func censusAnchorPlant(file string) censusPlant {
	const action = "send Content-Length on a 204 response"
	// Gold = the anchored pair (both on the canonical actor): obligation vs
	// prohibition on one (actor, action) → genuinely UNSAT. The bare drift puts
	// half B's actor on the alias "CA" (object unchanged), which the census
	// anchors back; canon.NormalizeActors does NOT rescue it (two distinct
	// NON-blank actors is a multi-actor doc, defaulting never fires).
	return buildCensusPlant(file, KindContradiction,
		dsl.Constraint{Kind: dsl.KindObligation, Actor: censusCanonicalActor, Action: action},
		dsl.Constraint{Kind: dsl.KindProhibition, Actor: censusCanonicalActor, Action: action},
		dsl.Constraint{Kind: dsl.KindProhibition, Actor: censusDriftActor, Action: action})
}

// censusCleanPlant builds the census_clean proof (the over-merge-trap guard): two paragraphs whose actions share a
// head token ("send Content-Length ..." vs "send Content-Type ...") but act on
// GENUINELY DIFFERENT objects, with the census carrying the Distinguish token
// (Content-Type) that marks them distinct. BOTH halves carry the SAME actor and
// modality, so the ONLY thing that could create a contradiction is the census
// erasing the object distinction. The stub declines to anchor the Content-Type
// half (actionIsDistinct fires on the Distinguish token), so the two acts keep
// distinct Bools and the document stays SAT WITH the census active. Gold = clean
// (no defect): the bare half B already differs only in OBJECT, so no anchoring
// could collide it. A census that merged them would trip the test.
func censusCleanPlant(file string) censusPlant {
	cB := dsl.Constraint{Kind: dsl.KindProhibition, Actor: censusCanonicalActor, Action: "send Content-Type on a 204 response"}
	return buildCensusPlant(file, KindClean,
		dsl.Constraint{Kind: dsl.KindObligation, Actor: censusCanonicalActor, Action: "send Content-Length on a 204 response"},
		cB, cB) // gold half B == drift half B: nothing for the census to anchor
}

// buildCensusPlant assembles a two-paragraph census plant from half A, the gold
// half B (anchored), and the drifted half B (what the bare lift returns). The
// PROSE/hash is rendered from the GOLD so the document reads coherently and the
// gold spans line up; the stub keys the drifted/anchored renderings under those
// same hashes. For a contradiction plant the gold cites both paragraphs; a clean
// plant carries no gold (any defect is then a false positive).
func buildCensusPlant(file, kind string, goldA, goldB, driftB dsl.Constraint) censusPlant {
	b := &builder{file: file}
	goldA.ID, goldB.ID, driftB.ID = cid(file, 0, 0), cid(file, 1, 0), cid(file, 1, 0)
	csA, csB := []dsl.Constraint{goldA}, []dsl.Constraint{goldB}
	pa, pb := b.add(csA), b.add(csB)
	doc := b.document()
	drifted := map[string][]dsl.Constraint{
		doc.Paragraphs[pa].Hash: csA,
		doc.Paragraphs[pb].Hash: {driftB},
	}
	spec := Spec{Doc: doc, Kind: kind}
	if kind == KindContradiction {
		spec.Expected = []GoldDefect{{Kind: KindContradiction, SourceSpans: goldSpans(b.span(pa), b.span(pb))}}
	}
	return censusPlant{Spec: spec, Census: plantedCensus(), Drifted: drifted, Chunks: chunksForDoc(doc)}
}

// chunksForDoc projects a planted document's paragraphs to the parse.Chunks the
// two-pass lift consumes, carrying the provenance (hash/lines/text) the stub
// keys on. This is the seam between the plant (a dsl.Document) and lift.Lift
// (which takes []parse.Chunk).
func chunksForDoc(doc dsl.Document) []parse.Chunk {
	chunks := make([]parse.Chunk, len(doc.Paragraphs))
	for i, p := range doc.Paragraphs {
		chunks[i] = parse.Chunk{
			SourceFile: doc.SourceFile,
			Hash:       p.Hash,
			StartLine:  p.StartLine,
			EndLine:    p.EndLine,
			Text:       p.Text,
		}
	}
	return chunks
}

// cloneCond returns a deep copy of a Condition pointer so two constraints that
// share an antecedent do not alias the same struct (keeps Specs value-clean for
// deep-equality and mutation safety).
func cloneCond(c *dsl.Condition) *dsl.Condition {
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}
