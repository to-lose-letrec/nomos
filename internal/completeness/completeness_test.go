package completeness

import (
	"reflect"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// completeness_test.go locks the read-only completeness coverage-gap prober
// with PERMANENT, DETERMINISTIC unit tests.
// It NEVER relies on a live model: every fixture constructs the lifted document
// directly as a dsl.Document, so the SPEC-EVIDENCED trigger — fire one
// question per value in MENTIONED(X) \ COVERED(X), excluding binaries — is pinned
// independently of any LLM. The end-to-end read-only / inert / emit-path / CI-gate
// behaviour is locked separately in cmd/nomos and internal/report.
//
// The two crux properties under test:
//
//  1. FIRES on a spec-evidenced gap: a value the doc NAMES (guard, domain bound,
//     or mandate) but no requirement GATES on → exactly one question over (X, v),
//     with the covered sides reflecting {a,b}.
//  2. NO-FLOOD: a guard-only partition, a binary variable, a fully-covered
//     variable, and a single unpartitioned guard each raise ZERO questions — the
//     precision posture that keeps the prober from flooding clean partial specs.

// --- fixture builders: every value enters via a chosen surface ---

// guardedObligation builds an obligation GATED on X == value (a guard atom: both
// names AND governs the value). hash anchors the paragraph.
func guardedObligation(hash, id, variable, value, action string) dsl.Paragraph {
	return dsl.Paragraph{
		Hash: hash, StartLine: 1, EndLine: 1, Text: "guarded obligation",
		Constraints: []dsl.Constraint{{
			ID: id, Kind: dsl.KindObligation, Actor: "system", Action: action,
			When: &dsl.Condition{Variable: variable, Op: dsl.OpEq, Value: value},
		}},
	}
}

// domainBoundEq builds a KindValueDomain constraint asserting X == value as a
// standalone domain fact — it NAMES the value (MENTIONED surface 2) but governs
// no behavior, so it is the canonical evidenced-gap surface.
func domainBoundEq(hash, id, variable, value string) dsl.Paragraph {
	return dsl.Paragraph{
		Hash: hash, StartLine: 1, EndLine: 1, Text: "domain bound",
		Constraints: []dsl.Constraint{{
			ID: id, Kind: dsl.KindValueDomain,
			Bound: &dsl.DomainBound{Var: variable, Op: dsl.OpEq, Value: value},
		}},
	}
}

// mandateNaming builds a value-distinctness obligation whose Mandate NAMES
// attribute == value (MENTIONED surface 3) but, lacking a guard atom on the
// variable, governs nothing on it.
func mandateNaming(hash, id, attribute, value string) dsl.Paragraph {
	return dsl.Paragraph{
		Hash: hash, StartLine: 1, EndLine: 1, Text: "mandate",
		Constraints: []dsl.Constraint{{
			ID: id, Kind: dsl.KindObligation, Actor: "system", Action: "set",
			Mandate: &dsl.ValueMandate{Attribute: attribute, Value: value},
		}},
	}
}

// docOf assembles a one-or-more-paragraph document in the given order.
func docOf(ps ...dsl.Paragraph) dsl.Document {
	return dsl.Document{SchemaVersion: dsl.SchemaVersion, SourceFile: "spec.md", Paragraphs: ps}
}

// coveredValuesOf returns the canonical values of the Governed=true sides of q,
// in side order, so a test can assert the covered set without depending on side
// struct internals.
func coveredValuesOf(q Question) []string {
	var out []string
	for _, s := range q.Sides {
		if s.Governed {
			out = append(out, s.Value)
		}
	}
	return out
}

// --- 1. FIRES on a spec-evidenced gap ---

// TestProbeFiresOnDomainBoundEvidencedGap is the positive fixture: method is
// guarded at GET and POST, and a domain bound NAMES method == PUT, yet no
// requirement gates on PUT → exactly one question, UncoveredValue == put, covered
// sides {get, post}. The evidence (PUT is in-domain) comes from the spec, not the
// prober's imagination (LOAD-BEARING).
func TestProbeFiresOnDomainBoundEvidencedGap(t *testing.T) {
	doc := docOf(
		guardedObligation("p_get", "p_get:0", "method", "GET", "serve_get"),
		guardedObligation("p_post", "p_post:0", "method", "POST", "serve_post"),
		domainBoundEq("p_put", "p_put:0", "method", "PUT"),
	)

	qs := Probe(doc)

	if len(qs) != 1 {
		t.Fatalf("evidenced gap (domain bound): want exactly 1 question, got %d: %+v", len(qs), qs)
	}
	q := qs[0]
	if q.VariableCanonical != "method" {
		t.Errorf("VariableCanonical = %q, want %q", q.VariableCanonical, "method")
	}
	if q.UncoveredValue != "put" {
		t.Errorf("UncoveredValue = %q, want %q (canonical)", q.UncoveredValue, "put")
	}
	if got := coveredValuesOf(q); !reflect.DeepEqual(got, []string{"get", "post"}) {
		t.Errorf("covered sides = %v, want [get post]", got)
	}
	// The final side is the uncovered value (Governed=false), document order.
	last := q.Sides[len(q.Sides)-1]
	if last.Governed || last.Value != "put" {
		t.Errorf("last side must be the uncovered value put (Governed=false), got %+v", last)
	}
}

// TestProbeFiresOnMandateNamedValue proves the SAME gap fires when the uncovered
// value is named by a MANDATE rather than a domain bound (MENTIONED surface 3):
// alert is guarded at fatal/warning, and a mandate names alert == info, yet info
// is ungoverned → one question over (alert, info).
func TestProbeFiresOnMandateNamedValue(t *testing.T) {
	doc := docOf(
		guardedObligation("p_fatal", "p_fatal:0", "alert", "fatal", "page"),
		guardedObligation("p_warn", "p_warn:0", "alert", "warning", "email"),
		mandateNaming("p_info", "p_info:0", "alert", "info"),
	)

	qs := Probe(doc)

	if len(qs) != 1 {
		t.Fatalf("evidenced gap (mandate): want exactly 1 question, got %d: %+v", len(qs), qs)
	}
	q := qs[0]
	if q.VariableCanonical != "alert" {
		t.Errorf("VariableCanonical = %q, want %q", q.VariableCanonical, "alert")
	}
	if q.UncoveredValue != "info" {
		t.Errorf("UncoveredValue = %q, want %q", q.UncoveredValue, "info")
	}
	if got := coveredValuesOf(q); !reflect.DeepEqual(got, []string{"fatal", "warning"}) {
		t.Errorf("covered sides = %v, want [fatal warning]", got)
	}
}

// TestProbeJoinsSurfaceVariantsOfSameValue proves the canon join: a value
// guarded as "no_store" and named in a domain bound as "no-store" are the SAME
// canonical value, so the bound does NOT create a spurious gap (it is already
// covered). The separator-only canon joins variants WITHOUT folding distinct
// codes.
func TestProbeJoinsSurfaceVariantsOfSameValue(t *testing.T) {
	doc := docOf(
		guardedObligation("p_g", "p_g:0", "cache_control", "no_store", "drop"),
		domainBoundEq("p_b", "p_b:0", "cache control", "no-store"),
	)

	qs := Probe(doc)

	if len(qs) != 0 {
		t.Fatalf("separator variants of the same value must NOT fire (already covered), got %d: %+v", len(qs), qs)
	}
}

// --- 2. NO-FLOOD: the precision crux ---

// TestProbeGuardOnlyPartitionNoFlood is the load-bearing flood trap:
// method is guarded at GET and POST and NOTHING else names method (no PUT named).
// MENTIONED == COVERED == {get, post}, difference empty → 0 questions. An un-named
// value is never asked about.
func TestProbeGuardOnlyPartitionNoFlood(t *testing.T) {
	doc := docOf(
		guardedObligation("p_get", "p_get:0", "method", "GET", "serve_get"),
		guardedObligation("p_post", "p_post:0", "method", "POST", "serve_post"),
	)

	qs := Probe(doc)

	if len(qs) != 0 {
		t.Fatalf("guard-only partition (GET/POST, no PUT named) must raise 0, got %d: %+v", len(qs), qs)
	}
}

// TestProbeBinaryVariableExcluded proves the binary/boolean exclusion: a
// variable whose entire MENTIONED set is boolean literals partitions the space by
// construction, so even with only one pole guarded it raises 0. Here strict is
// guarded at true and a domain bound names strict == false — both poles named, no
// gap regardless.
func TestProbeBinaryVariableExcluded(t *testing.T) {
	doc := docOf(
		guardedObligation("p_t", "p_t:0", "strict", "true", "enforce"),
		domainBoundEq("p_f", "p_f:0", "strict", "false"),
	)

	qs := Probe(doc)

	if len(qs) != 0 {
		t.Fatalf("binary variable must be excluded (0 questions), got %d: %+v", len(qs), qs)
	}
}

// TestProbeBinarySinglePoleNamedExcluded proves the binary exclusion holds even
// when ONLY one boolean pole is named-but-ungoverned: a domain bound names
// enabled == false with no guard anywhere. The complement of a single boolean
// pole is implicit, so the variable is exhaustive and never fires.
func TestProbeBinarySinglePoleNamedExcluded(t *testing.T) {
	doc := docOf(
		domainBoundEq("p_f", "p_f:0", "feature", "false"),
	)

	qs := Probe(doc)

	if len(qs) != 0 {
		t.Fatalf("single boolean pole (false) must be excluded, got %d: %+v", len(qs), qs)
	}
}

// TestProbeFullyCoveredNoFlood proves a fully-covered variable raises 0: every
// named value (get, post) is also gated, so MENTIONED \ COVERED is empty. A
// domain bound that re-states an already-guarded value adds no gap.
func TestProbeFullyCoveredNoFlood(t *testing.T) {
	doc := docOf(
		guardedObligation("p_get", "p_get:0", "method", "GET", "serve_get"),
		guardedObligation("p_post", "p_post:0", "method", "POST", "serve_post"),
		domainBoundEq("p_get2", "p_get2:0", "method", "GET"), // re-states a covered value
	)

	qs := Probe(doc)

	if len(qs) != 0 {
		t.Fatalf("fully-covered variable must raise 0, got %d: %+v", len(qs), qs)
	}
}

// TestProbeSingleUnpartitionedGuardNoFlood proves a single == guard on a variable
// (no other value named) raises 0: a guard value is ALWAYS covered, so its
// MENTIONED entry is in COVERED and the difference is empty. There is no
// >=2-case-partition precondition, but a lone guarded value still cannot fire.
func TestProbeSingleUnpartitionedGuardNoFlood(t *testing.T) {
	doc := docOf(
		guardedObligation("p_one", "p_one:0", "region", "us_east", "route"),
	)

	qs := Probe(doc)

	if len(qs) != 0 {
		t.Fatalf("single unpartitioned guard must raise 0 (guard value is covered), got %d: %+v", len(qs), qs)
	}
}

// TestProbeNothingCategoricalNoFlood proves a spec with no categorical-equality
// guards on any variable (only obligations, timings, mutexes) raises 0:
// MENTIONED is empty everywhere, so there is nothing to ask about.
func TestProbeNothingCategoricalNoFlood(t *testing.T) {
	maxSec := 30
	doc := docOf(
		dsl.Paragraph{
			Hash: "p_obl", StartLine: 1, EndLine: 1, Text: "plain obligation",
			Constraints: []dsl.Constraint{{ID: "p_obl:0", Kind: dsl.KindObligation, Actor: "system", Action: "log"}},
		},
		dsl.Paragraph{
			Hash: "p_time", StartLine: 1, EndLine: 1, Text: "timing",
			Constraints: []dsl.Constraint{{ID: "p_time:0", Kind: dsl.KindTiming, Actor: "system", Action: "respond",
				Timing: &dsl.Timing{Bound: dsl.BoundWithin, MaxSec: &maxSec}}},
		},
		dsl.Paragraph{
			Hash: "p_mutex", StartLine: 1, EndLine: 1, Text: "mutex",
			Constraints: []dsl.Constraint{{ID: "p_mutex:0", Kind: dsl.KindMutualExclusion, Actor: "system", Action: "open",
				Excludes: []string{"close"}}},
		},
	)

	qs := Probe(doc)

	if len(qs) != 0 {
		t.Fatalf("no categorical-equality guard => MENTIONED empty => 0, got %d: %+v", len(qs), qs)
	}
}

// TestProbeNonEqOpsDoNotName proves the categorical-only contract: a !=
// guard and an ordinal domain bound (>=) do NOT name a discrete categorical value
// — they are the deferred numeric/ordinal sub-case — so they contribute nothing
// to MENTIONED and raise 0.
func TestProbeNonEqOpsDoNotName(t *testing.T) {
	doc := docOf(
		dsl.Paragraph{
			Hash: "p_ne", StartLine: 1, EndLine: 1, Text: "not-equal guard",
			Constraints: []dsl.Constraint{{ID: "p_ne:0", Kind: dsl.KindObligation, Actor: "system", Action: "allow",
				When: &dsl.Condition{Variable: "code", Op: dsl.OpNe, Value: "200"}}},
		},
		dsl.Paragraph{
			Hash: "p_ge", StartLine: 1, EndLine: 1, Text: "ordinal bound",
			Constraints: []dsl.Constraint{{ID: "p_ge:0", Kind: dsl.KindValueDomain,
				Bound: &dsl.DomainBound{Var: "serial", Op: dsl.OpGe, Value: "1"}}},
		},
	)

	qs := Probe(doc)

	if len(qs) != 0 {
		t.Fatalf("!= and ordinal ops must not name a categorical value => 0, got %d: %+v", len(qs), qs)
	}
}

// TestProbeWhenAllGovernsValue proves a WhenAll (conjunctive) requirement GOVERNS
// each of its == atoms' values: a value carried in a WhenAll atom is
// covered ALONGSIDE the other atoms, so it does not fire. Here method == DELETE is
// covered via a compound guard (method==DELETE ∧ auth==admin), and a separate
// domain bound names method == PUT as the genuine gap → exactly one question over
// PUT, with DELETE in the covered set.
func TestProbeWhenAllGovernsValue(t *testing.T) {
	doc := docOf(
		dsl.Paragraph{
			Hash: "p_del", StartLine: 1, EndLine: 1, Text: "compound guard",
			Constraints: []dsl.Constraint{{
				ID: "p_del:0", Kind: dsl.KindObligation, Actor: "system", Action: "purge",
				WhenAll: []dsl.Condition{
					{Variable: "method", Op: dsl.OpEq, Value: "DELETE"},
					{Variable: "auth", Op: dsl.OpEq, Value: "admin"},
				},
			}},
		},
		domainBoundEq("p_put", "p_put:0", "method", "PUT"),
	)

	qs := Probe(doc)

	// method has DELETE covered (via WhenAll) and PUT named-ungoverned → 1 question.
	// auth has only admin (single guarded value) → 0.
	var methodQs []Question
	for _, q := range qs {
		if q.VariableCanonical == "method" {
			methodQs = append(methodQs, q)
		}
		if q.VariableCanonical == "auth" {
			t.Errorf("auth (single guarded value) must not fire, got %+v", q)
		}
	}
	if len(methodQs) != 1 {
		t.Fatalf("want exactly 1 method question (PUT gap), got %d: %+v", len(methodQs), qs)
	}
	q := methodQs[0]
	if q.UncoveredValue != "put" {
		t.Errorf("UncoveredValue = %q, want put", q.UncoveredValue)
	}
	if got := coveredValuesOf(q); !reflect.DeepEqual(got, []string{"delete"}) {
		t.Errorf("covered sides = %v, want [delete] (the WhenAll atom governs DELETE)", got)
	}
}

// TestProbeDeterministicOrder proves the prober walks in document order: two
// distinct uncovered values on two variables emit in first-mention order, and a
// repeated Probe over the same doc returns an identical slice (the CI stability
// property the stable id depends on).
func TestProbeDeterministicOrder(t *testing.T) {
	doc := docOf(
		guardedObligation("p_a", "p_a:0", "method", "GET", "serve_get"),
		guardedObligation("p_b", "p_b:0", "method", "POST", "serve_post"),
		guardedObligation("p_c", "p_c:0", "tier", "gold", "premium"),
		guardedObligation("p_d", "p_d:0", "tier", "silver", "standard"),
		domainBoundEq("p_e", "p_e:0", "method", "PUT"),
		domainBoundEq("p_f", "p_f:0", "tier", "bronze"),
	)

	first := Probe(doc)
	second := Probe(doc)

	if !reflect.DeepEqual(first, second) {
		t.Fatalf("Probe is not deterministic:\nfirst=%+v\nsecond=%+v", first, second)
	}
	if len(first) != 2 {
		t.Fatalf("want 2 questions (method PUT, tier bronze), got %d: %+v", len(first), first)
	}
	// method is first-mentioned (paragraph p_a) so its question emits before tier's.
	if first[0].VariableCanonical != "method" || first[1].VariableCanonical != "tier" {
		t.Errorf("document-order: want [method, tier], got [%s, %s]", first[0].VariableCanonical, first[1].VariableCanonical)
	}
}
