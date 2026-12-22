package canon

import (
	"reflect"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// actorDoc builds a one-paragraph document from the given constraints. Each
// constraint is given a stable ID so DeepEqual comparisons are meaningful.
func actorDoc(constraints ...dsl.Constraint) dsl.Document {
	return dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		SourceFile:    "spec.md",
		Paragraphs: []dsl.Paragraph{{
			Hash:        "h0",
			Constraints: constraints,
		}},
	}
}

// cond is a small helper for a shared antecedent.
func cond() *dsl.Condition {
	return &dsl.Condition{Variable: "state", Op: dsl.OpEq, Value: "ready"}
}

// actorsOf collects the constraint actors of a document in document order.
func actorsOf(doc dsl.Document) []string {
	var out []string
	for _, p := range doc.Paragraphs {
		for _, c := range p.Constraints {
			out = append(out, c.Actor)
		}
	}
	return out
}

// TestNormalizeActorsSingleActorDefaultsBlanks is the core recovery case: a
// document that names exactly ONE distinct actor must have its blank actors
// defaulted to that actor. This is the FN->TP flip actor defaulting slice (1) buys.
func TestNormalizeActorsSingleActorDefaultsBlanks(t *testing.T) {
	in := actorDoc(
		dsl.Constraint{ID: "c0", Kind: dsl.KindObligation, Actor: "", Action: "grant token", When: cond()},
		dsl.Constraint{ID: "c1", Kind: dsl.KindProhibition, Actor: "server", Action: "grant token", When: cond()},
	)
	out := NormalizeActors(in)
	got := actorsOf(out)
	want := []string{"server", "server"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("single-actor blanks not defaulted: got %v, want %v", got, want)
	}
}

// TestNormalizeActorsTwoActorsLeavesBlanks is the precision gate: a document
// that names TWO distinct actors must be left UNCHANGED — we never guess which
// actor a blank half meant when more than one is in play (the cross-actor /
// multi-actor-with-blank controls actor defaulting must never fire on).
func TestNormalizeActorsTwoActorsLeavesBlanks(t *testing.T) {
	in := actorDoc(
		dsl.Constraint{ID: "c0", Kind: dsl.KindObligation, Actor: "", Action: "grant token", When: cond()},
		dsl.Constraint{ID: "c1", Kind: dsl.KindProhibition, Actor: "server", Action: "grant token", When: cond()},
		dsl.Constraint{ID: "c2", Kind: dsl.KindObligation, Actor: "client", Action: "send request"},
	)
	out := NormalizeActors(in)
	got := actorsOf(out)
	want := []string{"", "server", "client"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("multi-actor document must keep blanks: got %v, want %v", got, want)
	}
}

// TestNormalizeActorsAllBlankUnchanged pins the zero-named-actor shape: an
// all-blank document (0 distinct named actors) has nothing to default to, so it
// is returned unchanged. This is the all-blank precision control.
func TestNormalizeActorsAllBlankUnchanged(t *testing.T) {
	in := actorDoc(
		dsl.Constraint{ID: "c0", Kind: dsl.KindObligation, Actor: "", Action: "close connection", When: cond()},
		dsl.Constraint{ID: "c1", Kind: dsl.KindProhibition, Actor: "", Action: "close connection"},
	)
	out := NormalizeActors(in)
	got := actorsOf(out)
	want := []string{"", ""}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("all-blank document must stay blank: got %v, want %v", got, want)
	}
}

// TestNormalizeActorsNeverOverwritesNamed pins that a non-blank actor is NEVER
// overwritten, even in the single-actor case where the anchor differs from a
// (here non-existent) other name — the transform only ever fills blanks.
func TestNormalizeActorsNeverOverwritesNamed(t *testing.T) {
	in := actorDoc(
		dsl.Constraint{ID: "c0", Kind: dsl.KindObligation, Actor: "server", Action: "grant token", When: cond()},
		dsl.Constraint{ID: "c1", Kind: dsl.KindProhibition, Actor: "server", Action: "grant token", When: cond()},
		dsl.Constraint{ID: "c2", Kind: dsl.KindObligation, Actor: "", Action: "revoke token"},
	)
	out := NormalizeActors(in)
	got := actorsOf(out)
	want := []string{"server", "server", "server"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("named actors must be preserved, blank defaulted: got %v, want %v", got, want)
	}
}

// TestNormalizeActorsDoesNotMutateInput pins the COPY contract: after
// NormalizeActors rewrites blanks in its returned document, the INPUT document's
// constraints must be untouched. This is what lets the caller keep the raw lift
// for cache / lift-fidelity while the lowered+displayed document carries the
// inferred actor.
func TestNormalizeActorsDoesNotMutateInput(t *testing.T) {
	in := actorDoc(
		dsl.Constraint{ID: "c0", Kind: dsl.KindObligation, Actor: "", Action: "grant token", When: cond()},
		dsl.Constraint{ID: "c1", Kind: dsl.KindProhibition, Actor: "server", Action: "grant token", When: cond()},
	)
	before := actorsOf(in)
	out := NormalizeActors(in)

	if after := actorsOf(in); !reflect.DeepEqual(after, before) {
		t.Fatalf("input document was mutated: before %v, after %v", before, after)
	}
	// And the output really did change (so the test isn't vacuously passing on a
	// no-op clone).
	if outActors := actorsOf(out); reflect.DeepEqual(outActors, before) {
		t.Fatalf("output document should have defaulted blanks but matches input: %v", outActors)
	}
	// The returned slices must not alias the input's, so a later mutation of the
	// output cannot leak back.
	if &in.Paragraphs[0].Constraints[0] == &out.Paragraphs[0].Constraints[0] {
		t.Fatal("output constraint slice aliases the input; copy is shallow")
	}
}
