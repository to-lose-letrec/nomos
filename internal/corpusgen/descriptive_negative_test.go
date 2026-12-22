package corpusgen

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// rfc2119RequirementModal matches an RFC-2119 requirement-modal token on a word
// boundary, case-insensitively. It deliberately covers MUST (and "MUST NOT" via
// the MUST hit), SHALL, SHOULD, MAY, and REQUIRED — the tokens forbidden
// in any empty-target (descriptive) paragraph. Word-boundary anchoring avoids
// false hits inside larger words (e.g. "MAY" inside "dismayed", "MUST" inside a
// hypothetical "mustard"), so the guard fires on genuine normative tokens only.
var rfc2119RequirementModal = regexp.MustCompile(`(?i)\b(MUST|SHALL|SHOULD|MAY|REQUIRED)\b`)

// descriptiveNegativeOpts forces only CLEAN specs with the normative/descriptive
// contrast pairs turned on.
func descriptiveNegativeOpts() Options {
	return Options{
		DefectMix:                   map[string]int{KindClean: 1},
		DescriptiveNegativeControls: true,
		MinFiller:                   0,
		MaxFiller:                   2,
	}
}

// findParaByText returns the first paragraph whose collapsed Text equals the
// collapsed form of want, or nil if none. addWithText collapses internal
// whitespace, so the lookup collapses want the same way.
func findParaByText(s Spec, want string) *dsl.Paragraph {
	want = strings.Join(strings.Fields(want), " ")
	for i := range s.Doc.Paragraphs {
		if s.Doc.Paragraphs[i].Text == want {
			return &s.Doc.Paragraphs[i]
		}
	}
	return nil
}

// TestDescriptiveNegativeControlsAreOptIn pins that the contrast pairs are NOT
// planted by default: a plain clean spec must carry neither half of any pair,
// and turning the flag on must actually plant them (non-vacuous).
func TestDescriptiveNegativeControlsAreOptIn(t *testing.T) {
	def := Generate(7, 12, Options{DefectMix: map[string]int{KindClean: 1}, MinFiller: 0, MaxFiller: 2})
	for _, s := range def {
		for _, pair := range descriptiveNegativePairs {
			if findParaByText(s, pair.descriptiveProse) != nil || findParaByText(s, pair.twinProse) != nil {
				t.Fatalf("spec %s: default clean spec must not carry a descriptive_negative paragraph", s.Doc.SourceFile)
			}
		}
	}

	on := Generate(7, 12, descriptiveNegativeOpts())
	saw := false
	for _, s := range on {
		if findParaByText(s, descriptiveNegativePairs[0].descriptiveProse) != nil &&
			findParaByText(s, descriptiveNegativePairs[0].twinProse) != nil {
			saw = true
		}
	}
	if !saw {
		t.Fatal("DescriptiveNegativeControls produced no contrast pair; test vacuous")
	}
}

// TestDescriptiveNegativeDeterministic proves the seeded reproducibility
// guarantee: the same (seed, count, opts) yields deep-equal Specs.
func TestDescriptiveNegativeDeterministic(t *testing.T) {
	a := Generate(2024, 16, descriptiveNegativeOpts())
	b := Generate(2024, 16, descriptiveNegativeOpts())
	if !reflect.DeepEqual(a, b) {
		t.Fatal("descriptive_negative controls are not deterministic for seed 2024")
	}
}

// TestDescriptiveNegativeEmptyLiftSerializes is THE load-bearing test: the
// descriptive half's gold MUST marshal to "constraints":[] (empty array), NEVER
// "constraints":null and never an omitted field. This pins the empty-lift target
// the flavor exercises.
func TestDescriptiveNegativeEmptyLiftSerializes(t *testing.T) {
	specs := Generate(2024, 1, descriptiveNegativeOpts())
	s := specs[0]
	checked := 0
	for _, pair := range descriptiveNegativePairs {
		p := findParaByText(s, pair.descriptiveProse)
		if p == nil {
			t.Fatalf("descriptive paragraph %q not planted", pair.descriptiveProse)
		}
		checked++

		// Gold lift is the EMPTY (non-nil) slice — never nil.
		if p.Constraints == nil {
			t.Errorf("descriptive paragraph %q: Constraints is nil; must be empty non-nil slice", pair.descriptiveProse)
		}
		if len(p.Constraints) != 0 {
			t.Errorf("descriptive paragraph %q: gold must be empty, got %+v", pair.descriptiveProse, p.Constraints)
		}

		// The serialized lift target the row path (specToLiftRows json.Marshal)
		// produces must contain "constraints":[] and NOT "constraints":null.
		bs, err := json.Marshal(*p)
		if err != nil {
			t.Fatalf("marshal descriptive paragraph: %v", err)
		}
		js := string(bs)
		if !strings.Contains(js, `"constraints":[]`) {
			t.Errorf("descriptive paragraph %q: serialized target lacks \"constraints\":[]: %s", pair.descriptiveProse, js)
		}
		if strings.Contains(js, `"constraints":null`) {
			t.Errorf("descriptive paragraph %q: serialized target has \"constraints\":null (must be []): %s", pair.descriptiveProse, js)
		}
	}
	if checked == 0 {
		t.Fatal("no descriptive paragraphs checked; test vacuous")
	}
}

// TestDescriptiveNegativeTwinLifts proves the normative twin carries its single
// constraint gold on the SHARED subject/action, so the pair's only varying
// feature is the modal.
func TestDescriptiveNegativeTwinLifts(t *testing.T) {
	s := Generate(2024, 1, descriptiveNegativeOpts())[0]
	for _, pair := range descriptiveNegativePairs {
		p := findParaByText(s, pair.twinProse)
		if p == nil {
			t.Fatalf("normative twin %q not planted", pair.twinProse)
		}
		if len(p.Constraints) != 1 {
			t.Fatalf("twin %q: want exactly one constraint, got %d", pair.twinProse, len(p.Constraints))
		}
		got := p.Constraints[0]
		if got.Kind != pair.twin.Kind || got.Actor != pair.twin.Actor || got.Action != pair.twin.Action {
			t.Errorf("twin %q: constraint mismatch: got kind=%s actor=%q action=%q",
				pair.twinProse, got.Kind, got.Actor, got.Action)
		}
	}
}

// TestDescriptiveNegativeTwinModalKindMatchesModal pins assertion 2 at the
// modal->Kind contract directly: the twin lifts to EXACTLY ONE constraint whose
// Kind is DERIVED FROM the modal token in its prose — prohibition for "MUST NOT",
// obligation for "MUST". The expected kind is computed from the twin prose, not
// read from pair.twin.Kind, so a future edit that mislabels a MUST twin as a
// prohibition (or vice versa) fails here even though pair.twin.Kind would still
// "match itself" in TestDescriptiveNegativeTwinLifts.
func TestDescriptiveNegativeTwinModalKindMatchesModal(t *testing.T) {
	s := Generate(2024, 1, descriptiveNegativeOpts())[0]
	for _, pair := range descriptiveNegativePairs {
		var wantKind dsl.Kind
		switch {
		case strings.Contains(pair.twinProse, "MUST NOT"), strings.Contains(pair.twinProse, "SHALL NOT"):
			wantKind = dsl.KindProhibition
		case strings.Contains(pair.twinProse, "MUST"), strings.Contains(pair.twinProse, "SHALL"):
			wantKind = dsl.KindObligation
		default:
			t.Fatalf("twin %q carries no MUST/MUST NOT modal to derive a kind from", pair.twinProse)
		}
		p := findParaByText(s, pair.twinProse)
		if p == nil {
			t.Fatalf("normative twin %q not planted", pair.twinProse)
		}
		if len(p.Constraints) != 1 {
			t.Fatalf("twin %q: want exactly one constraint, got %d", pair.twinProse, len(p.Constraints))
		}
		if got := p.Constraints[0].Kind; got != wantKind {
			t.Errorf("twin %q: modal implies kind %q, but gold lift is %q", pair.twinProse, wantKind, got)
		}
	}
}

// TestDescriptiveNegativeCrux pins the boundary pair: the descriptive and
// normative halves of pair 0 share the SAME subject (client) and SAME action,
// differing ONLY in modal force ("can not" capability -> EMPTY, "MUST NOT"
// prohibition -> constraint). This is the proof the class teaches modal force,
// not surface.
func TestDescriptiveNegativeCrux(t *testing.T) {
	crux := descriptiveNegativePairs[0]
	if crux.twin.Kind != dsl.KindProhibition {
		t.Fatalf("crux twin must be a prohibition, got %s", crux.twin.Kind)
	}
	if crux.twin.Actor != "client" {
		t.Fatalf("crux subject must be client, got %q", crux.twin.Actor)
	}
	// Same action phrase appears in both halves; the only delta is the modal.
	if !strings.Contains(crux.descriptiveProse, crux.twin.Action) {
		t.Errorf("crux descriptive prose must contain the shared action %q", crux.twin.Action)
	}
	if !strings.Contains(crux.twinProse, crux.twin.Action) {
		t.Errorf("crux twin prose must contain the shared action %q", crux.twin.Action)
	}
	if !strings.Contains(crux.descriptiveProse, "can not") {
		t.Errorf("crux descriptive prose must use the capability modal \"can not\"")
	}
	if !strings.Contains(crux.twinProse, "MUST NOT") {
		t.Errorf("crux twin prose must use the prohibition modal \"MUST NOT\"")
	}
}

// TestDescriptiveNegativeNoModalInEmptyBucket is the recall-safety boundary:
// NO descriptive (empty-target) paragraph may carry an RFC-2119
// requirement modal token (MUST/SHALL/SHOULD/MAY/REQUIRED) nor the banned
// near-obligation connectives. If this fails the class risks teaching the model
// to DROP genuinely-normative prose.
func TestDescriptiveNegativeNoModalInEmptyBucket(t *testing.T) {
	banned := []string{
		"MUST", "SHALL", "SHOULD", "MAY", "REQUIRED",
		"needs to", "has to", "is required to",
	}
	for _, pair := range descriptiveNegativePairs {
		upper := strings.ToUpper(pair.descriptiveProse)
		for _, tok := range banned {
			// Whole RFC-2119 tokens are uppercase; the connectives are matched
			// case-insensitively via the upper-cased prose.
			if strings.Contains(upper, strings.ToUpper(tok)) {
				t.Errorf("descriptive prose %q contains banned modal/connective %q (recall-safety boundary)", pair.descriptiveProse, tok)
			}
		}
	}
}

// TestDescriptiveNegativeCruxIsByteIdenticalExceptModal pins the crux pair
// at its STRONGEST: the descriptive and normative halves of pair 0 are identical
// token-for-token except for the modal ("can not" -> "MUST NOT"). Replacing the
// capability modal in the descriptive prose with the prohibition modal must yield
// the twin prose exactly. This is the literal "same subject, same action, only
// the modal differs" recall-safety proof the spec mandates verbatim for the crux,
// drawn from the imap residual. A drift of the crux's subject or action between
// its halves fails here loudly.
func TestDescriptiveNegativeCruxIsByteIdenticalExceptModal(t *testing.T) {
	crux := descriptiveNegativePairs[0]
	// "can not" (capability, empty gold) is the ONLY token that differs from
	// "MUST NOT" (prohibition, constraint gold). Swap it and the two halves must
	// coincide — proving subject and action are held byte-for-byte constant.
	rewritten := strings.Replace(crux.descriptiveProse, "can not", "MUST NOT", 1)
	if rewritten != crux.twinProse {
		t.Fatalf("crux halves differ by more than the modal:\n  descriptive (modal->MUST NOT): %q\n  twin:                          %q",
			rewritten, crux.twinProse)
	}
}

// TestDescriptiveNegativeWithinPairInvariant pins the RECALL-SAFETY property
// for EVERY pair at the level the four genres actually realize it. The crux
// (genre 1) holds subject AND action byte-identical across both halves (pinned
// strictly by TestDescriptiveNegativeCruxIsByteIdenticalExceptModal); genres 2-4
// (consequence/rationale/plain-description) are DELIBERATELY agentless on the
// descriptive side ("no actor is required to do anything") and introduce the
// actor only in the normative twin — that agentlessness is what makes the
// descriptive half non-normative. So the invariant pinned for every pair is the
// one that actually holds and is load-bearing for recall safety:
//
//   - the twin's gold Actor/Action is non-empty and surfaces in the twin's OWN
//     prose (the twin lifts to a constraint genuinely grounded in its sentence);
//   - within the pair ONLY the modal force differs: the descriptive half carries
//     NO RFC-2119 requirement modal, the twin carries exactly one.
//
// A future edit that drifts a twin's gold off its own prose, drops the twin's
// modal, or leaks a requirement modal into the descriptive half breaks the
// modal-force-is-the-sole-discriminator property and fails here loudly.
func TestDescriptiveNegativeWithinPairInvariant(t *testing.T) {
	if len(descriptiveNegativePairs) == 0 {
		t.Fatal("no descriptive_negative pairs defined; invariant is vacuous")
	}
	for i, pair := range descriptiveNegativePairs {
		// The twin's gold subject/action must be non-empty and grounded in the
		// twin's OWN prose — the normative half genuinely names what it lifts.
		if pair.twin.Actor == "" {
			t.Errorf("pair %d: twin gold has empty Actor; the subject is undefined", i)
		}
		if pair.twin.Action == "" {
			t.Errorf("pair %d: twin gold has empty Action; the action is undefined", i)
		}
		if !strings.Contains(pair.twinProse, pair.twin.Action) {
			t.Errorf("pair %d: twin prose %q does not carry its own gold action %q",
				i, pair.twinProse, pair.twin.Action)
		}
		if !strings.Contains(strings.ToLower(pair.twinProse), strings.ToLower(pair.twin.Actor)) {
			t.Errorf("pair %d: twin prose %q does not name its own gold subject %q",
				i, pair.twinProse, pair.twin.Actor)
		}

		// ONLY the modal force differs: the twin carries exactly one RFC-2119
		// requirement modal; the descriptive partner carries none. (The full
		// word-boundary boundary check on the planted paragraphs is
		// TestDescriptiveNegativeEmptyBucketNoNormativeModal; here it anchors the
		// "only the modal differs" half of the invariant on the source surfaces.)
		if rfc2119RequirementModal.MatchString(pair.descriptiveProse) {
			t.Errorf("pair %d: descriptive prose %q carries an RFC-2119 requirement modal; only the twin may",
				i, pair.descriptiveProse)
		}
		if !rfc2119RequirementModal.MatchString(pair.twinProse) {
			t.Errorf("pair %d: twin prose %q carries no RFC-2119 requirement modal; the modal force is what makes it the twin",
				i, pair.twinProse)
		}
	}
}

// TestDescriptiveNegativeEmptyBucketNoNormativeModal is the EMPTY-BUCKET
// BOUNDARY pinned on the ACTUAL PLANTED PARAGRAPHS (not the source constants) with
// WORD-BOUNDARY, CASE-INSENSITIVE matching: no descriptive (empty-target)
// paragraph in a generated spec may contain any of MUST/SHALL/SHOULD/MAY/REQUIRED.
// This guards against a future pair leaking a normative token into an empty target
// — which would teach the model to DROP genuinely-normative prose (a recall
// regression). It binds the modal check to the empty gold: a paragraph counts as a
// descriptive (empty-target) paragraph iff its Constraints are empty, so the guard
// is exactly "empty-target ⇒ no requirement modal."
func TestDescriptiveNegativeEmptyBucketNoNormativeModal(t *testing.T) {
	specs := Generate(2024, 4, descriptiveNegativeOpts())

	descriptiveProse := map[string]bool{}
	for _, pair := range descriptiveNegativePairs {
		descriptiveProse[strings.Join(strings.Fields(pair.descriptiveProse), " ")] = true
	}

	checked := 0
	for _, s := range specs {
		for i := range s.Doc.Paragraphs {
			p := &s.Doc.Paragraphs[i]
			// Only the descriptive (empty-target) halves of the contrast pairs are
			// under test. A planted descriptive paragraph is identified by its prose
			// AND must carry empty gold; the twin (which legitimately carries a modal)
			// and any clean filler are excluded.
			if !descriptiveProse[p.Text] {
				continue
			}
			if len(p.Constraints) != 0 {
				t.Errorf("descriptive paragraph %q has non-empty gold %+v; it is not an empty-target paragraph",
					p.Text, p.Constraints)
				continue
			}
			checked++
			if m := rfc2119RequirementModal.FindString(p.Text); m != "" {
				t.Errorf("empty-target paragraph %q leaks RFC-2119 requirement modal %q (word-boundary); recall-safety boundary breached",
					p.Text, m)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no descriptive empty-target paragraphs found in generated specs; boundary check is vacuous")
	}
	// The boundary must cover every distinct descriptive surface the class defines,
	// not just whichever happened to plant — else a leaking pair could hide behind a
	// pair that never instantiated.
	if checked < len(descriptiveNegativePairs) {
		t.Errorf("checked %d empty-target paragraphs but the class defines %d distinct descriptive surfaces; not every surface was exercised",
			checked, len(descriptiveNegativePairs))
	}
}
