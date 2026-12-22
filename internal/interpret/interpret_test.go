package interpret

import (
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// z3OrSkip skips a test when the live solver is absent: the prober is z3-gated by
// design (a hypothetical it cannot verify yields no question), so the firing tests
// need the binary. The z3-absent BEHAVIOUR is proven separately via SolveBinary.
func z3OrSkip(t *testing.T) {
	t.Helper()
	if !solve.Available() {
		t.Skip("z3 not on PATH; interpret firing tests need the live solver")
	}
}

const (
	actRespond = "respond to the peer"
	server     = "the server"
)

// obl builds a conditional obligation on (server, actRespond) gated on var==val,
// with the given OnlyIf. Both fixture halves share actor+action so a flip's
// contrapositive collides on the aligned act.
func obl(id, variable, val string, onlyIf bool) dsl.Constraint {
	return dsl.Constraint{
		ID:     id,
		Kind:   dsl.KindObligation,
		Actor:  server,
		Action: actRespond,
		When:   &dsl.Condition{Variable: variable, Op: dsl.OpEq, Value: val},
		OnlyIf: onlyIf,
	}
}

// para wraps constraints in a paragraph with a stable hash and line span.
func para(hash string, line int, cs ...dsl.Constraint) dsl.Paragraph {
	return dsl.Paragraph{Hash: hash, StartLine: line, EndLine: line, Constraints: cs}
}

func doc(paras ...dsl.Paragraph) dsl.Document {
	return dsl.Document{SchemaVersion: dsl.SchemaVersion, SourceFile: "fixture.md", Paragraphs: paras}
}

// sshDoc is the ssh-shaped stub: paragraph A obliges
// "respond" when unrecognized==true (plain), paragraph B obliges "respond" when
// want_reply==true (plain). Both PLAIN → no baseline contradiction. Reading B's
// "if" as "only if" derives ¬want_reply → ¬respond, colliding with A under the
// reachable unrecognized ∧ ¬want_reply; reading A's "if" as "only if" derives
// ¬unrecognized → ¬respond, colliding with B under want_reply ∧ ¬unrecognized.
//
// The contrapositive collision is detected (by the pair-probe) only when the
// PARTNER is ALSO a conditional obligation on the aligned act — so the ssh shape is
// inherently SYMMETRIC: either flip yields the SAME (contradiction, {hashA,hashB})
// identity. Per dedup, that collapses to ONE question listing BOTH candidate
// rewrites (A.1, B.1), with the canonical primary = the lexicographically smaller
// id (A.1). The partner cited is the OTHER paragraph of the conflict.
func sshDoc() dsl.Document {
	return doc(
		para("hashA", 1, obl("A.1", "unrecognized", "true", false)),
		para("hashB", 3, obl("B.1", "want_reply", "true", false)),
	)
}

// --- The headline firing test: the ssh shape fires ONE question citing B's
// paragraph and the right partner (A). ---

func TestProbeSSHShapeFiresPreciseQuestion(t *testing.T) {
	z3OrSkip(t)
	d := sshDoc()

	// Baseline: no contradiction under the plain reading.
	if got := detect(t, d); len(got) != 0 {
		t.Fatalf("ssh baseline must be clean, got %d defect(s): %+v", len(got), got)
	}

	qs := Probe(context.Background(), d, "")
	// The symmetric ssh dedups to ONE question for the {hashA,hashB} conflict
	// identity: a precise, single question, not a noisy pair.
	if len(qs) != 1 {
		t.Fatalf("want exactly one question (deduped), got %d: %+v", len(qs), qs)
	}
	q := qs[0]
	if q.Class != ClassOnlyIf {
		t.Errorf("class = %q, want %q", q.Class, ClassOnlyIf)
	}
	// The question's primary constraint is the canonical (lexicographically smaller)
	// of the two colliding flips: A.1. Its owning paragraph is hashA.
	if q.ConstraintID != "A.1" || q.ParagraphHash != "hashA" {
		t.Errorf("primary constraint/paragraph = %q/%q, want A.1/hashA (canonical)", q.ConstraintID, q.ParagraphHash)
	}
	// The would-yield partner is the OTHER paragraph of the conflict (hashB),
	// asserted MECHANICALLY from the new defect, the primary's own paragraph
	// excluded.
	if want := []string{"hashB"}; !equalStrings(q.WouldYieldHashes, want) {
		t.Errorf("would-yield hashes = %v, want %v (the partner, not the primary's own paragraph)", q.WouldYieldHashes, want)
	}
	if q.Rewrite.Kind != RewriteSetOnlyIf || q.Rewrite.ConstraintID != "A.1" {
		t.Errorf("rewrite = %+v, want set_only_if on A.1 (canonical primary)", q.Rewrite)
	}
	// Both candidate rewrites are named in the text (the author may set only_if on
	// either side to resolve the would-be conflict).
	if !strings.Contains(q.Text, "A.1") || !strings.Contains(q.Text, "B.1") {
		t.Errorf("question text must list both candidate rewrites A.1 and B.1, got %q", q.Text)
	}
	if !strings.Contains(q.Text, "only if") {
		t.Errorf("question text must mention the only-if reading, got %q", q.Text)
	}
}

// --- a flip that collides with an UNRELATED THIRD paragraph cites that
// third paragraph truthfully, never a presumed "intended" partner. ---

func TestProbeThirdParagraphCollisionCitesThird(t *testing.T) {
	z3OrSkip(t)
	// A (plain): respond when unrecognized. B (plain): respond when want_reply.
	// C (plain): respond when escalated. Flipping B to only_if derives ¬want_reply
	// → ¬respond, colliding with BOTH A and C under their reachable antecedents.
	// The question for B must cite the partner(s) the SOLVER names, truthfully.
	d := doc(
		para("hashA", 1, obl("A.1", "unrecognized", "true", false)),
		para("hashB", 3, obl("B.1", "want_reply", "true", false)),
		para("hashC", 5, obl("C.1", "escalated", "true", false)),
	)
	if got := detect(t, d); len(got) != 0 {
		t.Fatalf("baseline must be clean, got %+v", got)
	}

	qs := Probe(context.Background(), d, "")
	// Find the question whose flipped constraint is B.1.
	var bq *Question
	for i := range qs {
		if qs[i].ConstraintID == "B.1" {
			bq = &qs[i]
		}
	}
	if bq == nil {
		t.Fatalf("no question for the flip of B.1; got %+v", qs)
	}
	// The partners are A and/or C — and MUST be drawn from the solver's defect,
	// never B itself. Whatever set fired, it must be a subset of {hashA,hashC} and
	// non-empty, and it must NOT contain hashB.
	for _, h := range bq.WouldYieldHashes {
		if h == "hashB" {
			t.Errorf("would-yield must exclude the flipped paragraph, got %v", bq.WouldYieldHashes)
		}
		if h != "hashA" && h != "hashC" {
			t.Errorf("would-yield cites a non-partner paragraph %q; got %v", h, bq.WouldYieldHashes)
		}
	}
	if len(bq.WouldYieldHashes) == 0 {
		t.Errorf("a colliding flip must cite at least one partner, got none")
	}
}

// --- a paragraph that is ALREADY defective in the baseline yields NO
// question (asking about proven-contradictory prose is noise). ---

func TestProbeDefectiveParagraphNoQuestion(t *testing.T) {
	z3OrSkip(t)
	// A obliges respond when want_reply; B PROHIBITS respond when want_reply — a
	// genuine baseline contradiction on the SAME antecedent. A also carries a plain
	// conditional on a different var that WOULD be flippable, but its paragraph is
	// defective, so it is skipped.
	d := doc(
		para("hashA", 1,
			obl("A.1", "want_reply", "true", false),
			obl("A.2", "unrecognized", "true", false),
		),
		para("hashB", 3, dsl.Constraint{
			ID: "B.1", Kind: dsl.KindProhibition, Actor: server, Action: actRespond,
			When: &dsl.Condition{Variable: "want_reply", Op: dsl.OpEq, Value: "true"},
		}),
	)
	base := detect(t, d)
	if len(base) == 0 {
		t.Fatalf("fixture must carry a baseline contradiction; got none")
	}
	// hashA participates in the baseline contradiction → defective → no flip of A.2.
	qs := Probe(context.Background(), d, "")
	for _, q := range qs {
		if q.ParagraphHash == "hashA" {
			t.Errorf("must not ask about a defective paragraph; got question on hashA: %+v", q)
		}
	}
}

// --- an unverifiable paragraph (no lifted constraints / shell) yields NO
// question. The flippable constraint lives in a checked paragraph; a constraint-
// free shell paragraph is simply never iterated into a flip. ---

func TestProbeUnverifiableShellNoQuestion(t *testing.T) {
	z3OrSkip(t)
	// A shell paragraph (no constraints) plus the ssh shape. The shell can never be
	// flipped (no constraints), and its presence does not perturb the B question.
	d := doc(
		para("hashShell", 1), // unverifiable shell: zero constraints
		para("hashA", 3, obl("A.1", "unrecognized", "true", false)),
		para("hashB", 5, obl("B.1", "want_reply", "true", false)),
	)
	qs := Probe(context.Background(), d, "")
	for _, q := range qs {
		if q.ParagraphHash == "hashShell" {
			t.Errorf("must not ask about a constraint-free shell paragraph: %+v", q)
		}
	}
	// The genuine ssh question still fires past the shell — deduped to one, primary
	// = canonical A.1.
	if len(qs) != 1 || qs[0].ConstraintID != "A.1" {
		t.Fatalf("ssh question must still fire past the shell; got %+v", qs)
	}
}

// --- a conflict ALREADY provable under the plain reading yields NO question
// (NEW is a strict set-difference vs the AllDecided baseline). ---

func TestProbeConflictAlreadyInBaseNoQuestion(t *testing.T) {
	z3OrSkip(t)
	// A obliges respond when want_reply; B PROHIBITS respond when want_reply — a
	// baseline contradiction (same antecedent). A ALSO has a plain conditional on a
	// different var (escalated). Flipping that does not REMOVE the baseline conflict;
	// but the baseline conflict already exists, so it is not NEW and must not be
	// re-surfaced as a question. The only candidate NEW defects must be absent.
	d := doc(
		para("hashA", 1, obl("A.1", "want_reply", "true", false)),
		para("hashB", 3, dsl.Constraint{
			ID: "B.1", Kind: dsl.KindProhibition, Actor: server, Action: actRespond,
			When: &dsl.Condition{Variable: "want_reply", Op: dsl.OpEq, Value: "true"},
		}),
	)
	// Sanity: baseline already contradictory.
	if len(detect(t, d)) == 0 {
		t.Fatalf("fixture must carry a baseline contradiction")
	}
	// Both A and B are defective (they participate in the baseline conflict), so by
	// the verdict gate NO question fires at all — and crucially none re-states the
	// existing conflict.
	qs := Probe(context.Background(), d, "")
	if len(qs) != 0 {
		t.Errorf("an already-provable conflict must not surface as a question; got %+v", qs)
	}
}

// --- dedup: two constraints that flip to the SAME new-defect identity emit
// ONE question listing both candidate rewrites. ---

func TestProbeDedupTwoConstraintsOneQuestion(t *testing.T) {
	z3OrSkip(t)
	// Paragraph B carries TWO plain conditional obligations on the SAME act, gated
	// on the SAME variable want_reply but different... no: to collide to the SAME
	// identity, both flips must yield the identical (Kind, {hashA,hashB}) defect.
	// Two constraints in B that each, when flipped, derive ¬want_reply→¬respond
	// colliding with A produce the same identity. Use two B-constraints that lower
	// to the same contrapositive (same var/op/value) — duplicate obligations.
	d := doc(
		para("hashA", 1, obl("A.1", "unrecognized", "true", false)),
		para("hashB", 3,
			obl("B.1", "want_reply", "true", false),
			obl("B.2", "want_reply", "true", false),
		),
	)
	if got := detect(t, d); len(got) != 0 {
		t.Fatalf("baseline must be clean, got %+v", got)
	}
	qs := Probe(context.Background(), d, "")
	// Both flips collide with A on the SAME (contradiction, {hashA,hashB}) identity
	// → exactly ONE question.
	if len(qs) != 1 {
		t.Fatalf("dedup: want one question for the shared identity, got %d: %+v", len(qs), qs)
	}
	// The single question's text must name BOTH candidate rewrites.
	if !strings.Contains(qs[0].Text, "B.1") || !strings.Contains(qs[0].Text, "B.2") {
		t.Errorf("deduped question must list both candidate rewrites B.1 and B.2, got %q", qs[0].Text)
	}
}

// --- z3 absent → no questions. Forcing a bogus solver binary makes every
// solve fail, so the baseline is non-decided → the whole probe refuses. ---

func TestProbeZ3AbsentNoQuestions(t *testing.T) {
	d := sshDoc()
	qs := Probe(context.Background(), d, "/nonexistent/z3-binary-xyzzy")
	if len(qs) != 0 {
		t.Errorf("z3-absent must yield no questions, got %+v", qs)
	}
}

// --- a non-AllDecided baseline → no questions. A domain constraint with an
// unconstrained symbolic value leaves the solve under-decided; the prober refuses
// the whole probe rather than guess. ---

func TestProbeNonDecidedBaselineNoQuestions(t *testing.T) {
	z3OrSkip(t)
	// Build a doc whose solve is NOT AllDecided. An obligation gated on a Sym var
	// with no opposing branch and no full decision leaves an undecided block in many
	// shapes; the robust construction here is a doc the solver cannot fully decide.
	// We assert the contract directly: if the baseline is decided this test is
	// vacuous, so we guard on it.
	d := doc(para("hashA", 1, obl("A.1", "unrecognized", "true", false)),
		para("hashB", 3, obl("B.1", "want_reply", "true", false)))
	baseOK := baselineDecided(t, d)
	if !baseOK {
		// If the live solver reports this fixture non-decided, the prober must
		// return nothing.
		if qs := Probe(context.Background(), d, ""); len(qs) != 0 {
			t.Errorf("non-decided baseline must yield no questions, got %+v", qs)
		}
		return
	}
	t.Skip("fixture solves AllDecided on this z3; non-decided path covered by the z3-absent test")
}

// --- read-only / 0-FP: Probe must not mutate the input document. ---

func TestProbeReadOnly(t *testing.T) {
	z3OrSkip(t)
	d := sshDoc()
	before := snapshot(d)
	_ = Probe(context.Background(), d, "")
	after := snapshot(d)
	if before != after {
		t.Errorf("Probe mutated the input doc:\nbefore=%s\nafter =%s", before, after)
	}
	// Specifically: the flipped constraint's OnlyIf must remain false in the input.
	for _, p := range d.Paragraphs {
		for _, c := range p.Constraints {
			if c.OnlyIf {
				t.Errorf("Probe left OnlyIf=true on input constraint %q (must be read-only)", c.ID)
			}
		}
	}
}

// --- ApplyRewrite sets only_if and re-check produces the REAL defect. ---

func TestApplyRewriteThenRecheckProducesDefect(t *testing.T) {
	z3OrSkip(t)
	d := sshDoc()
	qs := Probe(context.Background(), d, "")
	if len(qs) != 1 {
		t.Fatalf("want one question to apply, got %d", len(qs))
	}
	rewritten := ApplyRewrite(d, qs[0].Rewrite)

	// Read-only: the original is untouched, only the copy carries OnlyIf=true.
	for _, p := range d.Paragraphs {
		for _, c := range p.Constraints {
			if c.OnlyIf {
				t.Errorf("ApplyRewrite mutated the input doc (OnlyIf=true on %q)", c.ID)
			}
		}
	}
	var flippedOnlyIf bool
	for _, p := range rewritten.Paragraphs {
		for _, c := range p.Constraints {
			if c.ID == qs[0].Rewrite.ConstraintID && c.OnlyIf {
				flippedOnlyIf = true
			}
		}
	}
	if !flippedOnlyIf {
		t.Fatalf("ApplyRewrite did not set OnlyIf on %q", qs[0].Rewrite.ConstraintID)
	}

	// Re-check through the production lower->solve->classify: the hypothetical is
	// now a REAL detector contradiction (propose-then-validate, no laundering).
	got := detect(t, rewritten)
	var sawContra bool
	for _, dd := range got {
		if dd.Kind == defect.KindContradiction {
			sawContra = true
		}
	}
	if !sawContra {
		t.Fatalf("applied rewrite must produce a real contradiction on re-check; got %+v", got)
	}
}

// --- Determinism: Probe is pure — same input, same output. ---

func TestProbeDeterministic(t *testing.T) {
	z3OrSkip(t)
	d := sshDoc()
	a := Probe(context.Background(), d, "")
	b := Probe(context.Background(), d, "")
	if len(a) != len(b) {
		t.Fatalf("non-deterministic question count: %d vs %d", len(a), len(b))
	}
	for i := range a {
		if a[i].ConstraintID != b[i].ConstraintID || !equalStrings(a[i].WouldYieldHashes, b[i].WouldYieldHashes) {
			t.Errorf("question %d differs across runs: %+v vs %+v", i, a[i], b[i])
		}
	}
}

// --- helpers ---

// detect lowers/solves/classifies a doc on the production pipeline and returns its
// defects — the same chain the shipped detector and the prober's baseline use.
func detect(t *testing.T, d dsl.Document) []defect.Defect {
	t.Helper()
	script := lower.Lower(d.Paragraphs)
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if err != nil {
		t.Fatalf("solve.Check: %v", err)
	}
	return defect.Classify(d, res, script)
}

// baselineDecided reports whether d's solve is AllDecided on the live solver.
func baselineDecided(t *testing.T, d dsl.Document) bool {
	t.Helper()
	script := lower.Lower(d.Paragraphs)
	res, err := solve.Check(context.Background(), script, solve.Options{})
	if err != nil {
		t.Fatalf("solve.Check: %v", err)
	}
	return res.AllDecided
}

// snapshot renders a doc's load-bearing structure (ids, kinds, OnlyIf, When) as a
// stable string so a mutation is detectable.
func snapshot(d dsl.Document) string {
	var b strings.Builder
	for _, p := range d.Paragraphs {
		b.WriteString(p.Hash)
		b.WriteString(":")
		for _, c := range p.Constraints {
			b.WriteString(c.ID)
			b.WriteString("/")
			b.WriteString(string(c.Kind))
			if c.OnlyIf {
				b.WriteString("/oi")
			}
			if c.When != nil {
				b.WriteString("/" + c.When.Variable + string(c.When.Op) + c.When.Value)
			}
			b.WriteString(";")
		}
		b.WriteString("|")
	}
	return b.String()
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x := append([]string(nil), a...)
	y := append([]string(nil), b...)
	sort.Strings(x)
	sort.Strings(y)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}
