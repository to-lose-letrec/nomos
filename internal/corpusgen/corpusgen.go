// Package corpusgen synthesizes a corpus of spec documents (as dsl.Documents)
// with PLANTED, KNOWN defects, so that Nomos's own detection can be measured
// at scale without an LLM in the loop.
//
// **The load-bearing property: the gold is constructed, never detected.**
//
// Each Spec carries an Expected []GoldDefect that is built directly from what
// the generator plants — the two paragraphs it wired into a contradiction, the
// conditional paragraph it left a gap on, or (for CLEAN specs) nothing at all.
// The gold is NEVER produced by lowering+solving the document or by running
// internal/defect over it. Deriving the gold from detection would make the
// corpus circular: it could only ever "confirm" what the detector already
// believes, and would silently inherit every detector blind spot. Because the
// gold is independent ground truth, a planted defect the detector MISSES shows
// up as a false negative and a CLEAN spec the detector flags shows up as a
// false positive — which is the entire point of the corpus.
//
// The generator is purely structural: it depends on internal/dsl plus the
// standard library (math/rand for deterministic selection). It does NOT import
// internal/lower or internal/solve. Those appear only in the test, where they
// independently PROVE that a planted contradiction is genuinely UNSAT and a
// planted clean spec is SAT — verifying the plant without ever letting the
// solver author the gold.
//
// # Line-layout contract (honoured by the separate emit.go task)
//
// SourceSpans in the gold point at the lines a rendered Markdown file WILL use.
// The emit author MUST render each Spec under this exact layout so the spans
// line up with internal/parse's paragraph splitter:
//
//	line 1:            "# <title>"            (ATX heading; parse.go skips it)
//	line 2:            ""                      (blank separator)
//	line 3:            <paragraph 0 sentence>  (one sentence, no internal blank lines)
//	line 4:            ""                      (blank separator)
//	line 5:            <paragraph 1 sentence>
//	line 6:            ""
//	...
//	line 3 + 2*i:      <paragraph i sentence>
//
// That is: a single ATX heading, then one blank-line-separated, one-sentence
// paragraph per dsl.Paragraph. Under this layout paragraph i (0-indexed)
// occupies exactly line 3 + 2*i, and StartLine == EndLine == 3 + 2*i because
// each paragraph is a single physical line. Generate stamps each
// dsl.Paragraph's StartLine/EndLine to those values, and each GoldDefect.Span
// is copied from the planted paragraphs' StartLine/EndLine — so an emit that
// honours the layout yields spans that match the gold byte-for-byte.
//
// The paragraph Hash is the SHA-256 (hex) of the paragraph's NORMALISED text,
// matching internal/parse.hash: whitespace-collapsed, outer-trimmed. Because
// each rendered paragraph is a single trimmed sentence, the normalised form is
// just that sentence. emit.go MUST write Paragraph.Text verbatim as the
// paragraph body so the on-disk hash equals the in-memory Hash.
package corpusgen

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// Kind names the planted outcome of a Spec. It mirrors the defect kinds the
// gold can carry, plus "clean" for the precision control (no planted defect).
const (
	KindContradiction = "contradiction"
	KindGap           = "gap"
	KindClean         = "clean"
)

// Span locates a planted paragraph in the file emit.go will render. It is the
// gold-side analogue of report.SourceSpan; the score task compares the two.
type Span struct {
	File      string `json:"file"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

// GoldDefect is one entry of ground truth: the kind of defect planted and the
// paragraph spans it was planted across. It is CONSTRUCTED from the plant, not
// derived from any detection run. SourceSpans are sorted by (File, StartLine)
// so equality against a detector's reported spans is order-insensitive.
type GoldDefect struct {
	Kind        string `json:"kind"`
	SourceSpans []Span `json:"source_spans"`
}

// Spec is one synthesized document together with its ground truth. Doc is a
// multi-paragraph dsl.Document ready to lower/solve or emit; Expected is the
// gold (empty for a CLEAN spec); Kind names the planted outcome.
type Spec struct {
	Doc      dsl.Document
	Expected []GoldDefect
	Kind     string
}

// Options tunes Generate. The zero value is usable: Generate fills sane
// defaults (see normalize) so callers can pass Options{} for a balanced mix.
type Options struct {
	// DefectMix is the relative weight of each planted Kind. Keys are the
	// Kind* constants; values are non-negative weights. A Kind with weight 0
	// is never planted. When the whole map is empty, Generate uses an even
	// 1:1:1 contradiction:gap:clean split.
	DefectMix map[string]int

	// ContradictionFlavors restricts which contradiction flavors may be
	// planted (see the flavor* constants). Empty means all flavors are
	// eligible, chosen deterministically per spec.
	ContradictionFlavors []string

	// Domains restricts the technical-domain vocabularies in play (see
	// domains.go). Empty means all registered domains are eligible.
	Domains []string

	// ObfuscatedCleanControls, when true, augments every CLEAN spec with the
	// obfuscated-clean precision tripwires (see plantObfuscatedCleanControls):
	// a stop-word-varied and a synonym-varied action surface deliberately
	// placed on INDEPENDENT, NON-contradictory constraints. These are the
	// false-positive tripwires for the action-canonicalisation / synonym
	// folds: a future fold that collapses those surfaces to one act
	// must keep these specs at 0 FP (they remain clean/SAT). Opt-in, like
	// ContradictionFlavors, so the default mix is unaffected.
	ObfuscatedCleanControls bool

	// AntonymCleanControls, when true, augments every CLEAN spec with the
	// antonym-CONSISTENT false-positive tripwires (see
	// plantAntonymCleanControls): cross-modality antonym pairs that BOTH demand
	// the same decision (prohibition("accept request")+obligation("deny request")
	// and obligation("accept request")+prohibition("deny request")), plus a
	// cross-object and a cross-actor pair where antonym verbs land on distinct
	// decisions. All stay SAT/0-FP on current code AND must stay 0-FP under the antonym
	// sign-fold: an antonym-aware canonicaliser that flips polarity on a same-(actor,
	// object, When) antonym pair must NOT fire a contradiction on these
	// consistent shapes. Opt-in, like ObfuscatedCleanControls, so the default mix
	// is unaffected.
	AntonymCleanControls bool

	// ActorDriftCleanControls, when true, augments every CLEAN spec with the
	// actor-defaulting false-positive tripwires (see plantActorDriftCleanControls)
	// that actor defaulting (cross-paragraph actor-defaulting in SINGLE-actor documents)
	// must NEVER fire on:
	//
	//   (a) CROSS-ACTOR — obligation(A,X,W) + prohibition(B,X,W) with two
	//       genuinely-DIFFERENT named actors A != B (neither blank). Two real
	//       actors, not a dropped one, so defaulting does not apply; SAT.
	//   (b) MULTI-ACTOR-with-blank — a blank-actor opposing constraint in a
	//       document that names TWO distinct actors. Because >1 distinct actor
	//       exists, the single-anchor precondition fails and defaulting must NOT
	//       happen; SAT.
	//   (c) ALL-BLANK — every actor blank, so there is no single non-blank anchor
	//       to default to; defaulting must NOT happen; SAT.
	//
	// All three stay SAT / 0-FP on current code AND must stay 0-FP after actor defaulting:
	// an actor-defaulting normalizer must default a blank actor ONLY when the
	// document carries exactly ONE distinct non-blank actor, and must never invent
	// or merge an anchor in any of these shapes. Opt-in, like the other clean
	// controls, so the default mix is unaffected.
	ActorDriftCleanControls bool

	// MutuallyExclusiveAntecedentControls, when true, augments every CLEAN spec
	// with the multi-antecedent precision tripwire (see
	// plantMutuallyExclusiveAntecedentControls): an obligation and a prohibition
	// on the SAME actor + SAME action, gated on the SAME variable at TWO
	// MUTUALLY-EXCLUSIVE values (state == open vs state == closed). The shape
	// mirrors flavorMultiAntecedent's contradiction, but because the two
	// antecedents can never both hold the rules never co-apply — it is NOT a
	// contradiction. It must stay SAT / 0 FP on current code AND with the
	// multi-antecedent probe: a detector that flags it has ignored
	// antecedent satisfiability. Opt-in, like the other clean controls, so the
	// default mix is unaffected.
	MutuallyExclusiveAntecedentControls bool

	// PermissionCleanControls, when true, augments every CLEAN spec with the FOUR
	// must-not-fire precision tripwires for the permission Kind (see
	// plantPermissionVsProhibitionCleanControls): (1) permission + obligation on
	// the same act/antecedent (consistent — "may" and "must" agree), (2) the
	// cross-Kind antonym pair permission("accept request") + prohibition("deny
	// request") (same sense, never paired), (3) a permission standing alone
	// (constrains nothing), and (4) permission + prohibition on the SAME act gated
	// on MUTUALLY-EXCLUSIVE antecedents (state == open vs state == closed). All
	// stay SAT / 0 FP on current code AND must stay 0-FP for the permission
	// collision probe: a detector that fires on any of them has misread the
	// permission semantics. Opt-in, like the other clean controls, so the default
	// mix is unaffected.
	PermissionCleanControls bool

	// NumericCleanControls, when true, augments every CLEAN spec with the
	// must-not-fire precision tripwires for the value-domain Kind (see
	// plantNumericRangeCleanControls): (1) two COMPATIBLE bounds on one
	// canonicalized quantity (both lower bounds — jointly SAT), (2) a
	// DIFFERENT-QUANTITY look-alike pair on two quantities that must NOT
	// canonicalize together (independent — SAT), (3) a RATIO-SAT pair (ceiling
	// default <= 3/4·Max with assignment default == Max/2, under the ceiling), and
	// (4) a RATIO-BOUNDARY pair (assignment exactly on the ceiling, default ==
	// 3/4·Max — <= includes the boundary, SAT). All stay SAT / 0 FP on current
	// code AND must stay 0-FP for the single-var unsat core and the ratio
	// probe: a detector that fires on any of them has misread the value-domain
	// semantics. Opt-in, like the other clean controls, so the default mix is
	// unaffected.
	NumericCleanControls bool

	// ModalStrengthCleanControls, when true, augments every CLEAN spec with the
	// two must-not-fire precision tripwires for the modal-strength frame (see
	// plantModalStrengthCleanControls): (1) SHOULD + MUST — two obligations on the
	// SAME act (a strengthening with no omit pole, co-satisfiable => SAT), and
	// (2) the permission+obligation case — permission("include <attr>") + obligation("set
	// <attr>") on the same actor (the permission witness never activates, so it
	// asserts nothing => SAT). Both stay SAT / 0 FP on current code AND forever
	// after: the conflict keys on the PROHIBITION omit pole, so a detector that
	// fired on either of these has misread the strength ladder. Opt-in, like the
	// other clean controls, so the default mix is unaffected.
	ModalStrengthCleanControls bool

	// ObjectDriftCleanControls, when true, augments every CLEAN spec with the
	// DISTINCTNESS must-not-over-canonicalize tripwire (the mime-FP guard; see
	// plantObjectDriftCleanControls): two paragraphs on genuinely DIFFERENT objects
	// that share a head token ("set content-length to 0" vs "set content-type to
	// json"). The object word survives dsl.CanonicalizeAction, so the two acts key
	// DISTINCT Bools and never collide => SAT. It stays SAT / 0 FP on current code
	// AND must stay 0-FP under any object-granularity recognition step: a
	// model (or canonicalizer) that over-aligned two genuinely-different objects on
	// their shared head verb would manufacture a false positive, and this control is
	// exactly the negative that catches it. Opt-in, like the other clean controls,
	// so the default mix is unaffected.
	ObjectDriftCleanControls bool

	// DescriptiveNegativeControls, when true, augments every CLEAN spec with the
	// normative-vs-descriptive contrast pairs (see plantDescriptiveNegative).
	// Unlike every other control it plants NO contradiction and NO false-positive
	// tripwire: each unit is a PAIR on a SHARED surface — a descriptive /
	// consequence / capability paragraph whose gold lift is EMPTY
	// ([]dsl.Constraint{}, serialising to "constraints":[]), and a normative twin
	// on the SAME subject and SAME action differing ONLY in modal force (MUST /
	// MUST NOT), whose gold is the corresponding obligation/prohibition. The pair
	// teaches the model the normative/descriptive boundary by CONTRAST: every
	// confound (subject, action, topic) is held constant across the pair, so the
	// only feature separating the EMPTY target from the constraint target is the
	// modal token. This is the empty-lift class — the descriptive half supplies an
	// exemplar whose gold is the empty set. The empty bucket is bounded to genuinely non-normative prose: no
	// MUST/SHALL/SHOULD/MAY token appears in any empty-target paragraph (the
	// recall-safety boundary). Opt-in, default OFF, like the other clean controls,
	// so the default mix is unaffected.
	DescriptiveNegativeControls bool

	// SignatureConsistencyControls, when true, augments every CLEAN spec with the
	// DISTINCTNESS over-alignment tripwire for the signature_consistency flavor
	// (see plantSignatureConsistencyCleanControls): two paragraphs on genuinely
	// DIFFERENT objects ("set serial number" vs "set sequence number") that share
	// incidental surface (head verb, actor, When) and carry OPPOSING modalities. The
	// object word survives dsl.CanonicalizeAction, so the two acts key DISTINCT Bools
	// and never collide => SAT, empty gold. It stays SAT / 0 FP on current code AND
	// must stay 0-FP for the surface-invariant-lift class: a model (or
	// canonicalizer) that over-aligned two genuinely-different objects on their shared
	// surface would manufacture a false positive, and this control is exactly the
	// negative that catches it. Opt-in, like the other clean controls, so the default
	// mix is unaffected.
	SignatureConsistencyControls bool

	// OnlyIfContrapositiveControls, when true, augments every CLEAN spec with the
	// FOUR must-not-fire precision tripwires for the only-if contrapositive (see
	// plantOnlyIfContrapositiveCleanControls): (a) a plain conditional (OnlyIf
	// false — no contrapositive, the precision tripwire), (b) an only-if whose
	// ¬C∧D is unreachable (Check1 UNSAT, not reported), (c) a lone only-if
	// obligation (the self-pairing tripwire — the forward-vs-contrapositive probe
	// is suppressed by the ra.id==rb.id guard), and (d) a permission mis-tagged
	// only_if plus a permission on ¬C (OnlyIf is inert on a permission). All stay
	// SAT / 0 FP on current code AND must stay 0-FP for the contrapositive
	// derivation: a detector that fires on any of them has manufactured a false
	// prohibition on ¬C. Opt-in, default OFF, like the other clean controls, so
	// the default mix is unaffected.
	OnlyIfContrapositiveControls bool

	// ValueDistinctnessControls, when true, augments every CLEAN spec with the
	// must-not-fire precision tripwires for the value-distinctness capability (see
	// plantValueDistinctnessCleanControls): (1) two mandates with the SAME value on
	// one outcome (not paired), (2) a DIFFERENT-attribute pair that must NOT
	// canonicalize together (distinct outcomes), (3) a separator-only attribute
	// variance with the SAME value (folds the attribute but values are equal =>
	// SAT), (4) MUTUALLY-EXCLUSIVE triggers on one outcome with different values
	// (Check1 UNSAT), and (5) a lone mandate (no partner). All stay SAT / 0 FP on
	// current code AND must stay 0-FP for the mandate collision probe: a detector
	// that fires on any of them has misread the value-distinctness semantics.
	// Opt-in, default OFF, like the other clean controls, so the default mix is
	// unaffected.
	ValueDistinctnessControls bool

	// MinFiller and MaxFiller bound the number of non-conflicting filler
	// paragraphs added to each spec for realism. Both default to 0..2 when
	// MaxFiller is 0 (and MinFiller is 0). MinFiller is clamped to <= MaxFiller.
	MinFiller int
	MaxFiller int

	// FilePrefix is prepended to each generated document's SourceFile (and to
	// every Span.File). Defaults to "synth". The per-spec basename is
	// "<FilePrefix>-<index>.md".
	FilePrefix string
}

// normalize returns a copy of opts with defaults applied. Pure; no randomness.
func (o Options) normalize() Options {
	out := o
	if len(out.DefectMix) == 0 {
		out.DefectMix = map[string]int{
			KindContradiction: 1,
			KindGap:           1,
			KindClean:         1,
		}
	}
	if out.MaxFiller == 0 && out.MinFiller == 0 {
		out.MaxFiller = 2
	}
	if out.MinFiller < 0 {
		out.MinFiller = 0
	}
	if out.MinFiller > out.MaxFiller {
		out.MinFiller = out.MaxFiller
	}
	if out.FilePrefix == "" {
		out.FilePrefix = "synth"
	}
	return out
}

// lineForParagraph returns the 1-based line the i-th (0-indexed) paragraph
// occupies under the documented line-layout contract: heading on line 1, blank
// on line 2, then one blank-separated sentence per paragraph. Paragraph i sits
// on line 3 + 2*i.
func lineForParagraph(i int) int {
	return 3 + 2*i
}

// paragraphHash mirrors internal/parse.hash: SHA-256 (hex) of the text after
// whitespace normalisation (internal runs collapsed to single spaces, outer
// whitespace trimmed). Keeping the algorithm identical here lets emit.go's
// on-disk paragraphs hash to the same value Generate stamps in memory.
func paragraphHash(text string) string {
	normalized := strings.Join(strings.Fields(text), " ")
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}
