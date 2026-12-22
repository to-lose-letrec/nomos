package check

import (
	"context"
	"reflect"
	"sort"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/report"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// runFingerprint is the structured, run-to-run-stable identity of ONE check.Result.
// It captures EXACTLY the fields the determinism invariant pins — defect identity
// (kind + DefectID + the parallel ConstraintIDs/ParagraphHashes), and the
// per-paragraph verdict roster — and DELIBERATELY omits anything that is licensed
// to vary across runs (the envelope's generated_at timestamp is never read here;
// we compare the STRUCTURED check.Result, never the rendered envelope). Two runs of
// check.Check on the same input + same z3 must produce equal runFingerprints.
type runFingerprint struct {
	// defectKinds is the sorted multiset of defect kinds (e.g. "contradiction").
	defectKinds []string
	// defectIDs is the sorted list of report.DefectID values — the stable
	// kind+sorted-paragraph-hashes identity the agent-loop /apply move cites.
	defectIDs []string
	// perDefect carries, keyed by DefectID, the defect's sorted ConstraintIDs and
	// sorted ParagraphHashes — so two runs that agree on the ID set must ALSO agree
	// on each defect's exact constituent constraints and paragraphs.
	perDefect map[string]defectParts
	// verdicts is the per-paragraph verdict roster (paragraph_hash → verdict),
	// derived from the STRUCTURED Result (doc + defects), in stable hash order.
	verdicts []paragraphVerdict
}

type defectParts struct {
	constraintIDs   []string
	paragraphHashes []string
}

type paragraphVerdict struct {
	hash    string
	verdict string
}

// fingerprintOf distills a check.Result into its run-stable structured identity.
// It reads only structured Result fields (Defects, Document) — never the rendered
// report envelope and never generated_at.
func fingerprintOf(res Result) runFingerprint {
	fp := runFingerprint{perDefect: make(map[string]defectParts, len(res.Defects))}

	for _, d := range res.Defects {
		fp.defectKinds = append(fp.defectKinds, string(d.Kind))

		id := report.DefectID(d)
		fp.defectIDs = append(fp.defectIDs, id)

		cids := append([]string(nil), d.ConstraintIDs...)
		sort.Strings(cids)
		phs := append([]string(nil), d.ParagraphHashes...)
		sort.Strings(phs)
		// A duplicate DefectID across two defects in ONE run would itself be a
		// determinism hazard (the verifier's D-gone key would be ambiguous). Detect
		// it by refusing to silently overwrite: equal parts are fine, divergent
		// parts get distinguished so the cross-run compare flags the drift.
		if prev, ok := fp.perDefect[id]; ok {
			if !reflect.DeepEqual(prev, defectParts{cids, phs}) {
				id = id + "\x00#dup"
			}
		}
		fp.perDefect[id] = defectParts{constraintIDs: cids, paragraphHashes: phs}
	}
	sort.Strings(fp.defectKinds)
	sort.Strings(fp.defectIDs)

	// Per-paragraph verdict, derived from the structured Result: a paragraph is
	// "defective" if its hash participates in any defect, else "checked". This is
	// the defective-vs-clean axis of the three-verdict roster computed from
	// structured fields ONLY (no diagnostics rendering, no envelope). Built in the
	// document's stable paragraph order.
	defective := make(map[string]bool)
	for _, d := range res.Defects {
		for _, h := range d.ParagraphHashes {
			defective[h] = true
		}
	}
	for _, p := range res.Document.Paragraphs {
		v := "checked"
		if defective[p.Hash] {
			v = "defective"
		}
		fp.verdicts = append(fp.verdicts, paragraphVerdict{hash: p.Hash, verdict: v})
	}

	return fp
}

// determinismContradictionContent is a 2-rule contradiction: a MUST store and a
// MUST NOT store on the SAME act with no distinguishing guard — a real D ∧ ¬D
// clash that mustClashClient lifts as obligation + prohibition on the same folded
// act so it actually collides through the solver.
const determinismContradictionContent = `A cache MUST store the response.

A cache MUST NOT store the response.
`

// determinismCleanContent is a clean 2-rule spec: two ordinary obligations that
// fuzzStubClient lifts to PER-PARAGRAPH-UNIQUE acts (no shared act → no possible
// clash), so the run certifies with zero defects every time.
const determinismCleanContent = `A cache MUST revalidate the stored response before reuse.

The origin server MUST include a Date header in every response.
`

// TestDeterminismByteStableVerdict is the determinism invariant: for a FIXED input
// + the SAME z3, check.Check produces the SAME verdict and the SAME defect identity
// on EVERY run — nomos is deterministic, not flaky. It runs the pipeline N=5 times
// on each of two fixed specs (a real 2-rule contradiction and a clean 2-rule spec)
// and asserts, with run 0 as the reference, that all later runs are byte-stable on
// the STRUCTURED check.Result: identical len(Defects), identical sorted defect
// kinds, identical sorted DefectID list, identical per-defect ConstraintIDs and
// ParagraphHashes, and identical per-paragraph verdicts. It compares structured
// Result fields, NEVER the rendered envelope (generated_at is the only licensed
// run-to-run variation, and it is never read here). Needs the live z3 solver — the
// guarantee is "same input + same z3 ⇒ same answer", so it is vacuous without z3.
func TestDeterminismByteStableVerdict(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the determinism invariant is about same-input/same-z3 stability")
	}

	const runs = 5

	cases := []struct {
		name            string
		content         string
		wantContradicts bool // non-vacuity guard: assert the fixture's nature once
	}{
		{name: "contradiction", content: determinismContradictionContent, wantContradicts: true},
		{name: "clean", content: determinismCleanContent, wantContradicts: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := Options{SampleCount: 1, NoCache: true}

			var ref runFingerprint
			var refDefectCount int
			for i := 0; i < runs; i++ {
				var res Result
				var err error
				switch tc.name {
				case "contradiction":
					// mustClashClient: obligation + prohibition on the same act → collides.
					res, err = Check(context.Background(), "determinism-contradiction.md",
						[]byte(tc.content), opts, mustClashClient{}, nil)
				default:
					// fuzzStubClient: per-paragraph-unique lone obligations → never collide.
					res, err = Check(context.Background(), "determinism-clean.md",
						[]byte(tc.content), opts, fuzzStubClient{}, nil)
				}
				if err != nil {
					t.Fatalf("run %d: Check returned error: %v", i, err)
				}

				fp := fingerprintOf(res)

				if i == 0 {
					ref = fp
					refDefectCount = len(res.Defects)

					// Non-vacuity: confirm the fixture is what we claim before pinning
					// stability, or "5 identical empty results" would prove nothing for
					// the contradiction case and "5 identical defective results" would
					// be a false alarm for the clean case.
					var sawContradiction bool
					for _, d := range res.Defects {
						if d.Kind == defect.KindContradiction {
							sawContradiction = true
						}
					}
					if tc.wantContradicts && !sawContradiction {
						t.Fatalf("non-vacuity: contradiction fixture lifted ZERO contradictions; the stability assertion would be vacuous. Defects=%+v", res.Defects)
					}
					if !tc.wantContradicts && len(res.Defects) != 0 {
						t.Fatalf("non-vacuity: clean fixture produced %d defect(s); fixture is not clean: %+v", len(res.Defects), res.Defects)
					}
					continue
				}

				// THE INVARIANT: every later run is byte-stable against run 0.
				if got := len(res.Defects); got != refDefectCount {
					t.Fatalf("NON-DETERMINISM: run %d has %d defects, run 0 had %d (same input + same z3 must agree)", i, got, refDefectCount)
				}
				if !reflect.DeepEqual(fp.defectKinds, ref.defectKinds) {
					t.Fatalf("NON-DETERMINISM: run %d defect kinds %v != run 0 %v", i, fp.defectKinds, ref.defectKinds)
				}
				if !reflect.DeepEqual(fp.defectIDs, ref.defectIDs) {
					t.Fatalf("NON-DETERMINISM: run %d DefectID list %v != run 0 %v", i, fp.defectIDs, ref.defectIDs)
				}
				if !reflect.DeepEqual(fp.perDefect, ref.perDefect) {
					t.Fatalf("NON-DETERMINISM: run %d per-defect ConstraintIDs/ParagraphHashes %+v != run 0 %+v", i, fp.perDefect, ref.perDefect)
				}
				if !reflect.DeepEqual(fp.verdicts, ref.verdicts) {
					t.Fatalf("NON-DETERMINISM: run %d paragraph verdicts %+v != run 0 %+v", i, fp.verdicts, ref.verdicts)
				}
			}
		})
	}
}
