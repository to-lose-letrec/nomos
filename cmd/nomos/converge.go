// `nomos converge` is the runnable agent-loop path: lift a real spec, then drive loop.Converge with
// the deterministic GoldPicker to certified-sound, reporting the headline
// **rounds-to-sound** metric, the per-step proof, and — load-bearing for honesty —
// the initial triage profile (checkable% · defects · questions) alongside the round
// count, so "certified in N rounds" can never be read as "fully sound" when the
// lift could not see every paragraph (rounds-to-sound is a contradiction-resolution
// metric; checkable% is the coverage metric; the benchmark reports BOTH).
//
// loop.Converge and its demo test run on a SYNTHESIZED Spec.Doc; this is the
// real-prose driver and the harness the
// rounds-to-sound benchmark is measured with. It is PURE ORCHESTRATION of existing
// verified primitives — check.Check (the lift), the triage aggregation, loop.Converge
// — and adds NO new analysis.
//
// Detection-chain consistency (load-bearing): the loop classifies through the bare
// lower→solve→classify chain (no normative gate), so this driver
// lifts with --normative-gate OFF — the triage it prints and
// the defects the loop converges are then the SAME analysis. Turning the gate on
// would make the printed triage disagree with what the loop acts on.
//
// Exit codes follow main.go's constants: certified → exitOK(0); stuck / max_rounds
// (did not reach a certified-sound solve) → exitDefects(1); a usage error →
// exitUsage(2); a lift/pipeline failure → exitError(3).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interpret"
	"github.com/to-lose-letrec/nomos/internal/interrogate"
	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/loop"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/parse"
	"github.com/to-lose-letrec/nomos/internal/repair"
	"github.com/to-lose-letrec/nomos/internal/report"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// runConverge implements `nomos converge <spec>`. See the file doc comment.
func runConverge(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("converge", flag.ContinueOnError)
	fs.SetOutput(stderr)
	format := fs.String("format", "text", "output format: text or json")
	noCache := fs.Bool("no-cache", false, "bypass the lift cache")
	cacheDir := fs.String("cache-dir", lift.DefaultCacheDir, "cache directory")
	stubDir := fs.String("stub-dir", lift.DefaultStubDir, "stub LLM fixture directory")
	llmBackend := fs.String("llm-backend", "stub", "LLM backend: stub, anthropic, or fireworks")
	model := fs.String("model", "", "model identifier (backend-specific; empty = default per backend; ignored by stub)")
	baseURL := fs.String("base-url", "", "API root of an OpenAI-compatible endpoint for the fireworks backend, e.g. https://host/v1 (needs --model; empty = Fireworks)")
	timeout := fs.Duration("timeout", 0, "time limit for checking one file, e.g. 15m (0 = the default, 5m)")
	requestTimeout := fs.Duration("request-timeout", 0, "time limit for one model request, e.g. 3m (0 = the default, 1m)")
	concurrency := fs.Int("concurrency", 0, "most model requests in flight at once (0 = the default, 8; 1 = one at a time)")
	maxRounds := fs.Int("max-rounds", 0, "round budget for the loop (0 = auto: |D0| + |constraints| + 16, a safe over-bound of the |D0| + |flippable0| requirement)")
	gauntlet := fs.String("gauntlet", "off", "adversarial consistency search: off (default), on, or affirm. When on AND the loop certifies (defects==0, AllDecided), cross-examine requirement pairs with the model and surface z3-PROVEN candidate contradictions as author-adjudicated questions (never defects). 'affirm' additionally simulates the author confirming every flag (the slice-1b bridge): it writes the affirmed grounded constraints into the doc, re-checks through the production gate so the contradiction becomes a REAL defect, and runs the repair loop to certified. Anthropic backend only; O(n^2) model calls")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	switch *format {
	case "text", "json":
	default:
		fmt.Fprintf(stderr, "unknown --format %q; want text or json\n", *format)
		return exitUsage
	}
	paths := fs.Args()
	if len(paths) != 1 {
		fmt.Fprintln(stderr, "nomos converge: exactly one spec path is required")
		return exitUsage
	}
	spec := paths[0]

	// Anthropic uses its own tool-use; the prompt flags are irrelevant here.
	// Few-shot on mirrors the production lift default (main.go).
	llm, code := buildLLMClient(*llmBackend, *stubDir, *model, 0, false, false, false, stderr)
	if llm != nil {
		if code := setBaseURL(llm, *baseURL, *model, stderr); code != 0 {
			return code
		}
	}
	if llm == nil {
		return code
	}
	if code := setTimeLimits(llm, *timeout, *requestTimeout, stderr); code != 0 {
		return code
	}
	if code := setConcurrency(*concurrency, stderr); code != 0 {
		return code
	}

	ctx := context.Background()

	// Lift with the bare detection chain (normative gate OFF)
	// so the printed triage and the loop's classification are the SAME analysis.
	// Interpret is forced ON: the loop's near-miss arc needs the questions.
	defects, doc, drops, questions, _, _, _, _, allDecided, err := processFile(
		ctx, spec, llm, *cacheDir, *noCache,
		0, "", 0, defaultResampleSeed,
		true,  // conflationCheck (advisory only; never changes defects)
		true,  // normalizeActors (production default)
		false, // normativeGate OFF — keep check defects == loop view
		true,  // interpretProbe ON
		false, // actionIdentityProbe OFF (the loop's arc uses interpret only)
		false, // ambiguityProbe OFF (the loop's arc uses interpret only)
		false, // completenessProbe OFF (the loop's arc uses interpret only)
		"",    // no lift dump
		stderr,
	)
	if err != nil {
		fmt.Fprintf(stderr, "nomos converge: lift/pipeline failed: %v\n", err)
		return exitError
	}

	z3Present := solve.Available()
	diagnostics := jsonDiagnostics(drops)

	budget := *maxRounds
	if budget <= 0 {
		budget = len(defects) + countConstraints(doc) + 16
	}

	conv, err := loop.Converge(ctx, doc, loop.GoldPicker{}, "", budget)
	if err != nil {
		fmt.Fprintf(stderr, "nomos converge: loop failed: %v\n", err)
		return exitError
	}

	rep := buildConvergenceReport(spec, defects, doc, diagnostics, questions, conv, z3Present, allDecided)

	// gauntlet: only attack a WOULD-BE CERTIFICATE (the loop certified on a
	// fully-decided solve). It NEVER touches defects[] — it adds gauntlet questions +
	// the warrant to the report only (the error-asymmetry invariant). Anthropic only;
	// other backends don't satisfy interrogate.Interrogator and the gauntlet is skipped.
	switch *gauntlet {
	case "off", "on", "affirm":
	default:
		fmt.Fprintf(stderr, "unknown --gauntlet %q; want off, on, or affirm\n", *gauntlet)
		return exitUsage
	}
	if *gauntlet != "off" && conv.Status == loop.StatusCertified && conv.FinalAllDecided {
		if interro, ok := llm.(interrogate.Interrogator); ok {
			g, err := runGauntlet(ctx, spec, doc, questions, interro, *gauntlet == "affirm")
			if err != nil {
				fmt.Fprintf(stderr, "nomos converge: gauntlet: %v\n", err)
				return exitError
			}
			rep.Gauntlet = g
		} else {
			fmt.Fprintln(stderr, "nomos converge: --gauntlet ignored (backend is not an interrogator; use --llm-backend=anthropic)")
		}
	}

	switch *format {
	case "json":
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			fmt.Fprintf(stderr, "nomos converge: render: %v\n", err)
			return exitError
		}
	default:
		writeConvergenceText(stdout, rep)
	}

	// THE CARDINAL SIN GUARD: never exit 0 when nomos verified NOTHING (0 checkable
	// paragraphs — all unverifiable or an empty spec). A clean loop on a doc with no
	// lifted requirements is not a pass; it is a coverage failure (exit 4, matching
	// `nomos check`'s coverage-loss exit), so a CI gate on the exit code is not fooled.
	if rep.InitialTriage.CheckableCount == 0 {
		return exitCoverageLoss
	}
	if conv.Status == loop.StatusCertified {
		return exitOK
	}
	return exitDefects
}

// convergenceReport is the machine surface of `nomos converge`: the initial triage
// profile (the coverage honesty), then the loop's terminal disposition and the
// headline rounds-to-sound, then the per-step proof. The triage and the convergence
// are reported TOGETHER by construction so the round count is never read without its
// coverage caveat.
type convergenceReport struct {
	Spec string `json:"spec"`

	// InitialTriage is the honest "what nomos could see": checkable% · defects ·
	// unverifiable · questions, the SAME aggregation `nomos check --triage` emits.
	InitialTriage JSONTriage `json:"initial_triage"`

	// Status is the loop's terminal disposition: certified | stuck | max_rounds.
	Status string `json:"status"`
	// ConsistentAsLifted ⇔ Status == certified ⇔ the final solve had 0 defects AND was
	// fully decided. NAMED honestly (certified-unification): this is
	// "consistent as lifted" — z3 found no contradiction in the constraints AS LIFTED —
	// NOT a soundness guarantee. The strong claim requires the gauntlet (see Gauntlet):
	// a machine consumer ships on `consistent_as_lifted && gauntlet.flagged==0 &&
	// gauntlet.pairs_skipped==0`, never on consistent_as_lifted alone (a false-green
	// sets it true). loop.Status's "certified" string likewise means consistent-as-lifted.
	ConsistentAsLifted bool `json:"consistent_as_lifted"`
	// RoundsToSound is the headline metric: applied moves to reach certified (0 when
	// the lift surfaced no contradiction or question — a trivially-clean solve, which
	// the paired CheckablePct qualifies). On a non-certified run it is the rounds
	// taken before giving up.
	RoundsToSound    int  `json:"rounds_to_sound"`
	FinalAllDecided  bool `json:"final_all_decided"`
	FinalDefectCount int  `json:"final_defect_count"`
	// OpenQuestions is the count of intent questions on a certified doc the
	// (declining) picker did not adjudicate. The GoldPicker answers every question,
	// so it is 0 on a GoldPicker-driven certified run; it is surfaced so a certified
	// doc with unadjudicated near-misses never reads as a bare green.
	OpenQuestions int `json:"open_questions"`

	Steps []convergenceStep `json:"steps"`

	// Gauntlet is the adversarial-search result on a would-be certificate (nil
	// when --gauntlet=off or the loop did not certify). It carries the warrant and
	// any z3-proven candidate contradictions surfaced as author-adjudicated questions.
	Gauntlet *gauntletReport `json:"gauntlet,omitempty"`
}

// gauntletReport is the gauntlet warrant + the z3-proven candidate conflicts. PairsProbed +
// PairsSkipped is the candidate total; Flagged == len(Questions). The warrant is the
// honest coverage proxy — "probed P pairs (S unprobed), Q flagged" — never an
// "earned/none broke it" claim (recall is bounded by sampling + the detector's
// expressible shapes; an unprobed pair is not certified-clean).
type gauntletReport struct {
	PairsProbed  int `json:"pairs_probed"`
	PairsSkipped int `json:"pairs_skipped"`
	Flagged      int `json:"flagged"`
	// Deduped counts proven conflicts suppressed because the interpret prober's only-if channel already
	// surfaced the same defect identity — real, but not double-counted.
	Deduped    int                 `json:"deduped"`
	Questions  []gauntletQuestion  `json:"questions"`
	Resolution *gauntletResolution `json:"resolution,omitempty"`
}

// p2DefectIdentities returns the set of defect identities (repair.IdentityOf) the interpret
// only-if questions already surface, so the gauntlet does not re-flag the same conflict
// . A interpret question's would-be defect spans its primary paragraph +
// WouldYieldHashes (the partners); IdentityOf is order-independent, matching the
// gauntlet's DefectID for the same paragraph set.
func p2DefectIdentities(questions []interpret.Question) map[string]bool {
	if len(questions) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(questions))
	for _, q := range questions {
		// DEDUP the hash set: repair.IdentityOf sorts but does NOT dedup, so a duplicate
		// hash would change the key and silently break the match. WouldYieldHashes
		// excludes the primary today (interpret.partnersOf), so {primary}∪partners has no
		// dup — but deduping here keeps the reconstruction correct regardless of that
		// cross-module behavior.
		set := map[string]bool{q.ParagraphHash: true}
		for _, h := range q.WouldYieldHashes {
			set[h] = true
		}
		hashes := make([]string, 0, len(set))
		for h := range set {
			hashes = append(hashes, h)
		}
		seen[repair.IdentityOf(defect.Defect{Kind: defect.KindContradiction, ParagraphHashes: hashes})] = true
	}
	return seen
}

type gauntletQuestion struct {
	Text     string `json:"text"`
	DefectID string `json:"defect_id"`
}

// gauntletResolution is the bridge outcome: the author affirmed the flagged
// questions, Affirm wrote the grounded constraints, and the repair loop drove the
// now-detected contradictions to a terminal status. Detected is how many contradictions
// the corrected doc actually fired through the PRODUCTION gate (z3 re-derived them;
// nothing trusted), Rounds the repair-loop rounds to Status.
type gauntletResolution struct {
	Affirmed        int    `json:"affirmed"`
	Detected        int    `json:"contradictions_detected"`
	Status          string `json:"status"`
	Rounds          int    `json:"rounds"`
	FinalAllDecided bool   `json:"final_all_decided"`
}

// runGauntlet parses the spec's prose, enumerates ALL cross-paragraph candidate pairs
// (the loose key the pre-flight proved necessary — the false-greens don't share a
// canonical act), and runs interrogate.Probe. It returns the warrant + the proven,
// independence-survived questions. It performs no analysis beyond the gauntlet itself;
// z3 (inside Probe) is the authority.
func runGauntlet(ctx context.Context, spec string, doc dsl.Document, p2Questions []interpret.Question, interro interrogate.Interrogator, affirm bool) (*gauntletReport, error) {
	src, err := os.ReadFile(spec)
	if err != nil {
		return nil, err
	}
	chunks, err := parse.Paragraphs(spec, src)
	if err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	var pairs []interrogate.Pair
	for i := 0; i < len(chunks); i++ {
		for j := i + 1; j < len(chunks); j++ {
			pairs = append(pairs, interrogate.Pair{
				HashA: chunks[i].Hash, ProseA: chunks[i].Text,
				HashB: chunks[j].Hash, ProseB: chunks[j].Text,
			})
		}
	}
	// Sample the cross-examination (the generative step is non-deterministic; a single
	// shot misses real conflicts intermittently). 3 attempts per pair, stop at the first
	// proven + independent flag. Dedup against the interpret prober's only-if questions: a
	// gauntlet conflict whose defect identity an interpret question already surfaced is not double-counted.
	qs, w := interrogate.Probe(ctx, pairs, interro, "", 3, p2DefectIdentities(p2Questions))
	g := &gauntletReport{PairsProbed: w.PairsProbed, PairsSkipped: w.PairsSkipped, Flagged: w.Flagged, Deduped: w.Deduped}
	for _, q := range qs {
		g.Questions = append(g.Questions, gauntletQuestion{Text: q.Text, DefectID: q.DefectID})
	}

	// Slice-1b bridge: simulate the author confirming every flag. Affirm writes each
	// flag's grounded constraints into the doc; the corrected doc re-enters the PRODUCTION
	// gate (inside loop.Converge), where z3 RE-DERIVES the contradiction as a real defect,
	// and the repair loop drives it to certified. Nothing trusted — detection + every
	// repair go through the production pipeline.
	if affirm && len(qs) > 0 {
		corrected := doc
		for _, q := range qs {
			corrected = interrogate.Affirm(corrected, q.Claim())
		}
		conv, err := loop.Converge(ctx, corrected, loop.GoldPicker{}, "", countConstraints(corrected)+16)
		if err != nil {
			return nil, fmt.Errorf("affirm/repair: %w", err)
		}
		script := lower.Lower(corrected.Paragraphs)
		res, _ := solve.Check(ctx, script, solve.Options{})
		detected := 0
		for _, d := range defect.Classify(corrected, res, script) {
			if d.Kind == defect.KindContradiction {
				detected++
			}
		}
		g.Resolution = &gauntletResolution{
			Affirmed:        len(qs),
			Detected:        detected,
			Status:          string(conv.Status),
			Rounds:          conv.Rounds,
			FinalAllDecided: conv.FinalAllDecided,
		}
	}
	return g, nil
}

// convergenceStep is one applied move and its before/after proof. For an answer the
// proof of interest is Revealed (the only-if reading exposed a hidden contradiction:
// after > before); for a repair it is RepairVerified AND StrictSubset (the monotone
// shrink: the defect is gone and no new defect appeared).
type convergenceStep struct {
	Move           string `json:"move"`
	BeforeDefects  int    `json:"before_defects"`
	AfterDefects   int    `json:"after_defects"`
	RepairVerified bool   `json:"repair_verified,omitempty"`
	Revealed       bool   `json:"revealed,omitempty"`
	StrictSubset   bool   `json:"strict_subset,omitempty"`
}

// buildConvergenceReport assembles the report from the initial lift (defects, doc,
// diagnostics, questions) and the loop's Convergence record. The initial triage
// reuses buildTriageJSON (the SAME aggregation as `nomos check --triage`), so the
// coverage numbers can never disagree with the triage surface. allDecided is the
// INITIAL lift's check.Result.AllDecided (it gates the initial triage's sound
// flag; the loop's final verdict carries its own FinalAllDecided).
func buildConvergenceReport(spec string, defects []defect.Defect, doc dsl.Document, diagnostics []report.JSONDiagnostic, questions []interpret.Question, conv loop.Convergence, z3Present bool, allDecided bool) convergenceReport {
	// Enumerate the verified repair menu per defect (same z3 "" path as
	// emitTriage / `nomos check --triage`) so the initial triage block is
	// byte-consistent with the triage surface — never a misleading empty menu.
	menus := make([][]repair.Repair, len(defects))
	for i, d := range defects {
		menus[i] = repair.Enumerate(doc, d, "")
	}
	triage := buildTriageJSON(defects, doc, diagnostics, menus, questions, z3Present, allDecided)

	rep := convergenceReport{
		Spec:               spec,
		InitialTriage:      triage,
		Status:             string(conv.Status),
		ConsistentAsLifted: conv.Status == loop.StatusCertified,
		RoundsToSound:      conv.Rounds,
		FinalAllDecided:    conv.FinalAllDecided,
		FinalDefectCount:   len(conv.FinalDefects),
		OpenQuestions:      len(conv.FinalQuestions),
		Steps:              make([]convergenceStep, 0, len(conv.Steps)),
	}
	for _, s := range conv.Steps {
		step := convergenceStep{
			BeforeDefects: s.BeforeDefectCount,
			AfterDefects:  s.AfterDefectCount,
		}
		switch s.Move.Kind {
		case loop.MoveAnswer:
			step.Move = "answer:" + s.Move.ConstraintID
			step.Revealed = s.AfterDefectCount > s.BeforeDefectCount
		case loop.MoveRepair:
			step.Move = "repair:" + string(s.Move.RepairKind) + ":" + s.Move.TargetConstraintID
			step.RepairVerified = s.RepairVerified
			step.StrictSubset = strictIdentitySubset(s.AfterIdentities, s.BeforeIdentities)
		default:
			step.Move = "unknown"
		}
		rep.Steps = append(rep.Steps, step)
	}
	return rep
}

// countConstraints sums the constraints across the document's paragraphs — a safe
// over-bound of the flippable-constraint count used for the auto round budget
// (flippable ⊆ all constraints). The loop's real bound is |D0| + |flippable0|; this
// over-bounds it so hitting max_rounds genuinely signals a bug, not a tight cap.
func countConstraints(doc dsl.Document) int {
	n := 0
	for _, p := range doc.Paragraphs {
		n += len(p.Constraints)
	}
	return n
}

// strictIdentitySubset reports whether a is a STRICT subset of b (every element of a
// is in b, and |a| < |b|) — the repair-step monotone-shrink proof (post ⊂ pre).
func strictIdentitySubset(a, b []string) bool {
	if len(a) >= len(b) {
		return false
	}
	inB := make(map[string]bool, len(b))
	for _, x := range b {
		inB[x] = true
	}
	for _, x := range a {
		if !inB[x] {
			return false
		}
	}
	return true
}

// convergeStatusWord is the honest headline status:
// it is a function of BOTH the loop's consistent-as-lifted verdict AND the
// gauntlet outcome, so the headline can never say "consistent" while flagged candidate
// conflicts are listed below. It never asserts soundness — the gauntlet is a WARRANT
// (effort), never a guarantee.
//
//   - loop did not certify           → the loop status (stuck | max_rounds).
//   - flagged, unadjudicated         → "M candidate conflict(s) flagged — adjudication required"
//     (NOT a certificate).
//   - flagged, affirmed→repaired     → "consistent as lifted (M flag(s) affirmed→<status>)".
//   - probed, 0 flagged              → "consistent as lifted · probed N pair(s), 0 flagged"
//     (+ "(S unprobed — partial)" when some pairs errored).
//   - not probed (no gauntlet)       → "consistent as lifted".
//
// An unadjudicated open-intent-question count is appended where it applies.
func convergeStatusWord(rep convergenceReport) string {
	// THE CARDINAL SIN GUARD: a result with ZERO checkable paragraphs (the lift saw
	// NOTHING — every paragraph unverifiable, or an empty spec) is NEVER "consistent as
	// lifted". nomos verified nothing; saying "consistent" about prose it could not lift
	// is the worst over-claim. (runConverge also exits non-zero in this case.)
	if rep.InitialTriage.CheckableCount == 0 {
		return fmt.Sprintf("NOTHING CHECKABLE — 0 of %d paragraph(s) lifted a requirement (nomos verified nothing)", rep.InitialTriage.TotalParagraphs)
	}
	if !rep.ConsistentAsLifted {
		return rep.Status // stuck | max_rounds — the loop did not resolve all defects
	}
	g := rep.Gauntlet
	if g != nil && g.Flagged > 0 && g.Resolution == nil {
		// Flagged candidates with no resolution (--gauntlet=on): NOT a certificate.
		return fmt.Sprintf("%d candidate conflict(s) flagged — adjudication required", g.Flagged)
	}
	base := "consistent as lifted"
	switch {
	case g != nil && g.Flagged > 0 && g.Resolution != nil:
		base = fmt.Sprintf("consistent as lifted (%d flag(s) affirmed→%s)", g.Flagged, g.Resolution.Status)
	case g != nil: // gauntlet ran, 0 flagged
		base = fmt.Sprintf("consistent as lifted · probed %d pair(s), 0 flagged", g.PairsProbed)
		if g.PairsSkipped > 0 {
			base += fmt.Sprintf(" (%d unprobed — partial)", g.PairsSkipped)
		}
	}
	if rep.OpenQuestions > 0 {
		base += fmt.Sprintf(" · %d open intent question(s) unadjudicated", rep.OpenQuestions)
	}
	return base
}

// writeConvergenceText renders the human-readable convergence report: the triage
// honesty line first (checkable% · defects · unverifiable · questions), then the
// headline rounds-to-sound with its status, then the per-step proof. The triage line
// leads so the round count is never read without its coverage caveat.
func writeConvergenceText(w io.Writer, rep convergenceReport) {
	fmt.Fprintf(w, "spec: %s\n", rep.Spec)

	t := rep.InitialTriage
	if !t.Z3Available {
		fmt.Fprintf(w, "  ⚠ %s\n", t.Banner)
	}
	pct := "n/a"
	if t.CheckablePct != nil {
		pct = fmt.Sprintf("%.0f%%", *t.CheckablePct)
	}
	fmt.Fprintf(w, "  initial: %s checkable · %d defect(s) · %d unverifiable · %d question(s)\n",
		pct, t.DefectCount, t.UnverifiableCount, t.QuestionCount)

	fmt.Fprintf(w, "  rounds-to-sound: %d  [%s]\n", rep.RoundsToSound, convergeStatusWord(rep))
	switch {
	case rep.InitialTriage.CheckableCount == 0:
		fmt.Fprintf(w, "  final: nothing verified — %d paragraph(s) unverifiable, %s checkable; NOT a pass (exit 4)\n",
			rep.InitialTriage.UnverifiableCount, pct)
	case rep.ConsistentAsLifted:
		fmt.Fprintf(w, "  final: 0 contradictions on a fully-decided solve (AllDecided=%v); coverage = %s checkable\n",
			rep.FinalAllDecided, pct)
	default:
		fmt.Fprintf(w, "  final: %d defect(s) remain (AllDecided=%v) — not consistent as lifted\n",
			rep.FinalDefectCount, rep.FinalAllDecided)
	}

	for i, s := range rep.Steps {
		switch {
		case s.Revealed:
			fmt.Fprintf(w, "    step %d  %s  %d→%d defects  (answer REVEALED a hidden contradiction)\n",
				i, s.Move, s.BeforeDefects, s.AfterDefects)
		case s.RepairVerified:
			fmt.Fprintf(w, "    step %d  %s  %d→%d defects  (verified repair, post⊂pre=%v)\n",
				i, s.Move, s.BeforeDefects, s.AfterDefects, s.StrictSubset)
		default:
			fmt.Fprintf(w, "    step %d  %s  %d→%d defects\n", i, s.Move, s.BeforeDefects, s.AfterDefects)
		}
	}

	if g := rep.Gauntlet; g != nil {
		dedup := ""
		if g.Deduped > 0 {
			dedup = fmt.Sprintf(" · %d already surfaced by an interpret question (deduped)", g.Deduped)
		}
		fmt.Fprintf(w, "  gauntlet: probed %d pair(s) (%d unprobed) · %d z3-proven candidate(s) flagged%s\n",
			g.PairsProbed, g.PairsSkipped, g.Flagged, dedup)
		switch {
		case g.Flagged == 0 && g.PairsSkipped == 0:
			// Honest warrant: the gauntlet found no contradiction OF A
			// PROVABLE SHAPE this pass — not "provably none." Recall is bounded by the
			// model's proposal (non-deterministic, sampled) and by the detector's
			// expressible shapes (same-act opposite-disposition); a multiplicity/relational
			// conflict it cannot express is an honest miss, not an earned clean.
			fmt.Fprintf(w, "    no provable contradiction surfaced (probed %d pair(s); recall bounded by sampling + expressible shapes)\n", g.PairsProbed)
		case g.Flagged == 0 && g.PairsSkipped > 0:
			// Fail-closed: a partly-probed pass is NOT clean by
			// omission — say so, never let the skipped pairs read as examined.
			fmt.Fprintf(w, "    NOT a clean pass: %d pair(s) unprobed (model error) — the certificate is partial\n", g.PairsSkipped)
		}
		for i, q := range g.Questions {
			fmt.Fprintf(w, "    flag %d  %s\n", i, q.Text)
		}
		if r := g.Resolution; r != nil {
			fmt.Fprintf(w, "    affirm→repair: author confirmed %d flag(s) → %d contradiction(s) detected through the production gate → repair loop %s in %d round(s) (AllDecided=%v)\n",
				r.Affirmed, r.Detected, r.Status, r.Rounds, r.FinalAllDecided)
		}
	}
}
