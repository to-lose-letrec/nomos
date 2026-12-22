package corpusgen

// matrix.go promotes the throwaway scale probe into a thin, PURE orchestration
// helper: it runs Nomos's own detection (Generate + Score, no LLM) once per
// contradiction flavor and returns the per-flavor confusion matrix. The CLI
// subcommand (cmd/nomos/corpus.go "matrix") and the detection-soundness
// regression test (matrix_test.go) share this helper so the number they report
// and the number CI gates on are computed by the SAME code.
//
//

// AllScorableFlavors is the canonical 15-flavor list the matrix scores, in the
// stable order of generate.go's flavor* constants (the 3 default in allFlavors
// followed by the opt-in measurement flavors). It is the shared default
// for both the CLI subcommand and the regression test, so neither drifts from
// the other. Each entry is a value Options.ContradictionFlavors accepts.
//
// The two permission-collision flavors (flavorObligationVsPermission,
// flavorPermissionVsObligation) were REMOVED from this list by the
// permission-collision reversal: that class now certifies CLEAN, so there is no
// contradiction to score. Their prose survives as precision clean controls in
// plantPermissionVsProhibitionCleanControls.
var AllScorableFlavors = []string{
	flavorModal,
	flavorTiming,
	flavorMutex,
	flavorModalObfuscated,
	flavorAntonym,
	flavorActorDrift,
	flavorMutexScope,
	flavorMultiAntecedent,
	flavorNumericRangeClash,
	flavorModalStrength,
	flavorObjectDrift,
	flavorSignatureConsistency,
	flavorOnlyIfContrapositive,
	flavorValueDistinctness,
	flavorConjunctiveAntecedent,
}

// FlavorMatrix runs Nomos's pure detection path per contradiction flavor and
// returns the per-flavor ScoreReport, keyed by flavor name. For each flavor at
// index i it generates a count-sized batch restricted to that single flavor on
// a distinct deterministic stream (seed+i) and scores it with the real detector
// (lower -> solve -> classify), with NO LLM in the loop.
//
// The function is PURE and deterministic: identical (seed, count, flavors)
// always yields a deep-equal map (Generate is deterministic and Score is a pure
// function of the specs + the solver, which is itself deterministic on a fixed
// document). Generate and Score are reused wholesale and never modified.
//
// Methodology guardrail (load-bearing): the CLEAN specs in
// every batch use Generate's DEFAULT clean shapes only. We deliberately do NOT
// stack any of the *CleanControls families. Each clean-control family is a
// precision tripwire designed to be validated in ISOLATION; turning several on
// for the SAME clean document piles mutually-incompatible shapes into one spec
// and manufactures CROSS-CONTROL spurious contradictions (an observed harness
// artifact, NOT a detector FP). Stacking them here would inject false positives
// that the matrix would then misreport as a detector defect. The honest matrix
// is 0 FP on default clean specs, and this comment pins WHY it must stay that
// way.
func FlavorMatrix(seed int64, count int, flavors []string) map[string]ScoreReport {
	out := make(map[string]ScoreReport, len(flavors))
	for i, flavor := range flavors {
		specs := Generate(seed+int64(i), count, Options{
			ContradictionFlavors: []string{flavor},
			FilePrefix:           "matrix-" + flavor,
		})
		out[flavor] = Score(specs, "")
	}
	return out
}
