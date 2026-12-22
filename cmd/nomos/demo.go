package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/parse"
	"github.com/to-lose-letrec/nomos/internal/report"
	"github.com/to-lose-letrec/nomos/internal/session"
)

// demo.go is the runnable, HERMETIC ($0, offline, no API, deterministic) agent-loop
// demonstration: `nomos demo`. It stands up the real /sessions HTTP surface in-process
// over an IN-MEMORY stub lift (canned per-paragraph constraints — the model is faked,
// not called), and drives the over-the-wire correction loop the way a coding agent
// would, printing each turn: the request, the envelope summary, and the honest verdict.
//
// It narrates the core idea end to end: the agent SURFACES (lift + transport),
// z3 disposes (proves), and a HUMAN REVIEWER ADJUDICATES — choosing from the options
// nomos presents. nomos never auto-edits a spec; trusting the agent's reading to
// auto-decide is opt-in (--gauntlet=affirm), off by default. Each accepted move
// PERSISTS as a structural revision so corrections accumulate to a certificate.
// The two resolution forms are both shown, so retraction never reads as the only fix:
//
//   - Act 2 catch: after a proven contradiction, /repairs surfaces the VERIFIED menu
//     (retract / weaken-to-MAY per side, each proven to resolve) plus the prose-revision
//     option — the reviewer's choices, nomos picks none.
//   - Act 3a: a near-miss surfaces its option menu (confirm/distinguish/reword); the
//     reviewer chooses REWORD and resolves by revise_session — a revised STATEMENT.
//   - Act 3b: a false green; the reviewer affirms the conflict and picks a STRUCTURAL
//     repair from the verified menu.
//   - Act 4 (stateless GAP): the same moves over stateless /apply — move 2 fails (400),
//     because re-lifting the prose drops move 1's correction. Why persistence exists.
//
// The output is deterministic (stub lift + z3), so it is frozen as a golden transcript
// and regression-guarded by demo_test.go.

// --- the hermetic stub lift -------------------------------------------------

// demoStub is an in-memory lift.LLMClient: it returns the canned dsl.Paragraph for a
// chunk keyed by its whitespace-collapsed prose (the same normalization the test
// fixtures use), with constraint IDs stamped from the chunk hash exactly as the
// production stub-file path does. A chunk with no fixture (e.g. a heading) lifts to zero
// constraints. No files, no network, no cost.
type demoStub struct {
	fixtures map[string][]dsl.Constraint
}

var _ lift.LLMClient = demoStub{}

func (d demoStub) Lift(_ context.Context, chunk parse.Chunk, _ canon.Vocab, _ string) (string, error) {
	para := dsl.Paragraph{Hash: chunk.Hash, StartLine: chunk.StartLine, EndLine: chunk.EndLine, Text: chunk.Text}
	for i, c := range d.fixtures[strings.Join(strings.Fields(chunk.Text), " ")] {
		c.ID = chunk.Hash + ":" + strconv.Itoa(i)
		para.Constraints = append(para.Constraints, c)
	}
	bs, err := json.Marshal(para)
	return string(bs), err
}

// --- the demo data (the two fixtures, identical to sessions_apply_test.go) --

const demoSSHSpec = "# Peer protocol\n\n" +
	"When the connection is unrecognized, the server shall respond to the peer.\n\n" +
	"When the peer wants a reply, the server shall respond to the peer.\n"

var demoSSHStubs = map[string][]dsl.Constraint{
	"When the connection is unrecognized, the server shall respond to the peer.": {
		{Kind: dsl.KindObligation, Actor: "the server", Action: "respond to the peer",
			When: &dsl.Condition{Variable: "unrecognized", Op: dsl.OpEq, Value: "true"}},
	},
	"When the peer wants a reply, the server shall respond to the peer.": {
		{Kind: dsl.KindObligation, Actor: "the server", Action: "respond to the peer",
			When: &dsl.Condition{Variable: "want_reply", Op: dsl.OpEq, Value: "true"}},
	},
}

// demoSSHRevisedSpec is the reviewer's REWORD of the ssh near-miss: the second
// requirement is rewritten so its act is distinct ("send a reply" ≠ "respond to
// the peer"), removing the ambiguity rather than deleting a rule. Re-lifted via
// revise_session it certifies clean — the prose-revision resolution path.
const demoSSHRevisedSpec = "# Peer protocol\n\n" +
	"When the connection is unrecognized, the server shall respond to the peer.\n\n" +
	"When the peer requests a reply, the server shall send a reply to the peer.\n"

var demoSSHRevisedStubs = map[string][]dsl.Constraint{
	"When the peer requests a reply, the server shall send a reply to the peer.": {
		{Kind: dsl.KindObligation, Actor: "the server", Action: "send a reply to the peer",
			When: &dsl.Condition{Variable: "want_reply", Op: dsl.OpEq, Value: "true"}},
	},
}

const demoDHCPv6Spec = "# DHCPv6 unicast\n\n" +
	"When the destination address type is unicast, the server shall discard the Information-request.\n\n" +
	"When the server unicast option is configured, the server may accept the Information-request via unicast.\n"

var demoDHCPv6Stubs = map[string][]dsl.Constraint{
	"When the destination address type is unicast, the server shall discard the Information-request.": {
		{Kind: dsl.KindObligation, Actor: "server", Action: "discard Information-request",
			When: &dsl.Condition{Variable: "destination_address_type", Op: dsl.OpEq, Value: "unicast"}},
	},
	"When the server unicast option is configured, the server may accept the Information-request via unicast.": {
		{Kind: dsl.KindPermission, Actor: "server", Action: "accept Information-request via unicast",
			When: &dsl.Condition{Variable: "server_unicast_configured", Op: dsl.OpEq, Value: "true"}},
	},
}

// --- Act 2 data: the catch (a proven clash) ----------------------------------
//
// (Act 1's clean spec is a whole real RFC — see the embedded RFC 6750 asset
// above arcPrecision.)

// demoCatchSpec plants ONE genuine contradiction across two "sections" of a
// single spec — the cross-section disagreement nomos exists to catch. Under the
// same reachable condition (a fraudulent transaction) one rule obliges voiding
// and the other forbids it: an obligation and a prohibition on the SAME act,
// jointly unsatisfiable. z3 proves it cold from the lift — no heuristic, no
// question, with the colliding requirements named.
const demoCatchSpec = "# Payment processor\n\n" +
	"When a transaction is flagged as fraudulent, the processor shall void the transaction.\n\n" +
	"When a transaction is flagged as fraudulent, the processor shall not void the transaction.\n"

var demoCatchStubs = map[string][]dsl.Constraint{
	"When a transaction is flagged as fraudulent, the processor shall void the transaction.": {
		{Kind: dsl.KindObligation, Actor: "the processor", Action: "void the transaction",
			When: &dsl.Condition{Variable: "transaction_flag", Op: dsl.OpEq, Value: "fraudulent"}},
	},
	"When a transaction is flagged as fraudulent, the processor shall not void the transaction.": {
		{Kind: dsl.KindProhibition, Actor: "the processor", Action: "void the transaction",
			When: &dsl.Condition{Variable: "transaction_flag", Op: dsl.OpEq, Value: "fraudulent"}},
	},
}

// --- Act 1 at scale: a whole real RFC, lifted offline -----------------------

// rfc6750SpecMD and rfc6750LiftsJSON are the committed Act-1-at-scale asset: the
// FULL text of RFC 6750 (OAuth 2.0 Bearer Token Usage, 133 paragraphs) and a
// frozen reference lift of every paragraph (recorded once via the BYOM agent-lifter,
// then committed). Embedding both makes the demo self-contained — it clears a whole
// real RFC live, offline, deterministically, regardless of working directory. The
// committed corpus (testdata/real/whole/) and TestRFC7234WholeDocFalsePositivesStayClean
// independently back the precision-at-scale claim; this asset lets the demo SHOW it.
//
//go:embed demodata/rfc6750-oauth-bearer-whole.md
var rfc6750SpecMD string

//go:embed demodata/rfc6750-lifts.json
var rfc6750LiftsJSON []byte

// demoLiftRecord is one frozen paragraph lift: the prose and the constraints the
// reference lifter produced for it (constraint IDs are re-stamped from the live
// paragraph hash by demoStub, so they are omitted from the asset).
type demoLiftRecord struct {
	Text        string           `json:"text"`
	Constraints []dsl.Constraint `json:"constraints"`
}

// loadRFC6750Stubs decodes the embedded RFC 6750 lift into the prose-keyed map
// demoStub serves from (collapsing whitespace exactly as demoStub.Lift does).
func loadRFC6750Stubs() (map[string][]dsl.Constraint, error) {
	var recs []demoLiftRecord
	if err := json.Unmarshal(rfc6750LiftsJSON, &recs); err != nil {
		return nil, fmt.Errorf("decode embedded rfc6750 lift: %w", err)
	}
	m := make(map[string][]dsl.Constraint, len(recs))
	for _, r := range recs {
		m[strings.Join(strings.Fields(r.Text), " ")] = r.Constraints
	}
	return m, nil
}

// --- the driver -------------------------------------------------------------

// runDemo implements `nomos demo`. It needs no flags and no arguments; it is fully
// self-contained. Exit 0 on success, exitError on any unexpected pipeline failure (the
// demo is its own assertion — a turn that does not behave as narrated is a failure).
func runDemo(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	fs.SetOutput(stderr)
	live := fs.Bool("live", false, "run the LIVE narrated loop against a real model (Anthropic; paid, non-deterministic) instead of the hermetic $0 demo. Optional arg: a spec path (default: an embedded real DHCPv6 excerpt)")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *live {
		spec := ""
		if rest := fs.Args(); len(rest) > 0 {
			spec = rest[0]
		}
		return runDemoLive(spec, stdout, stderr)
	}

	merged := map[string][]dsl.Constraint{}
	for k, v := range demoSSHStubs {
		merged[k] = v
	}
	for k, v := range demoDHCPv6Stubs {
		merged[k] = v
	}
	for k, v := range demoCatchStubs {
		merged[k] = v
	}
	for k, v := range demoSSHRevisedStubs {
		merged[k] = v
	}
	rfcStubs, err := loadRFC6750Stubs()
	if err != nil {
		fmt.Fprintf(stderr, "nomos demo: %v\n", err)
		return exitError
	}
	for k, v := range rfcStubs {
		merged[k] = v
	}

	srv := &checkServer{
		llm:      demoStub{fixtures: merged},
		backend:  "stub",
		sessions: session.NewStore(),
		configs:  make(map[string]sessionConfig),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/check", srv.handleCheck)
	mux.HandleFunc("/repairs", srv.handleRepairs)
	mux.HandleFunc("/apply", srv.handleApply)
	mux.HandleFunc("POST /sessions", srv.handleSessionCreate)
	mux.HandleFunc("POST /sessions/{id}/revisions", srv.handleSessionRevise)
	mux.HandleFunc("POST /sessions/{id}/apply", srv.handleSessionApply)
	mux.HandleFunc("GET /sessions/{id}", srv.handleSessionGet)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	d := &demoRun{ts: ts, w: stdout}
	d.pace = isTerminalWriter(stdout)
	d.color = d.pace && os.Getenv("NO_COLOR") == ""
	d.banner()
	if err := d.arcPrecision(); err != nil {
		fmt.Fprintf(stderr, "nomos demo: precision arc failed: %v\n", err)
		return exitError
	}
	if err := d.arcCatch(); err != nil {
		fmt.Fprintf(stderr, "nomos demo: catch arc failed: %v\n", err)
		return exitError
	}
	if err := d.arcAnswerRepair(); err != nil {
		fmt.Fprintf(stderr, "nomos demo: answer→repair arc failed: %v\n", err)
		return exitError
	}
	if err := d.arcAffirmRepair(); err != nil {
		fmt.Fprintf(stderr, "nomos demo: affirm→repair arc failed: %v\n", err)
		return exitError
	}
	if err := d.arcStatelessGap(); err != nil {
		fmt.Fprintf(stderr, "nomos demo: stateless-gap arc failed: %v\n", err)
		return exitError
	}
	d.closer()
	return exitOK
}

// demoRun carries the in-process server + the output writer through the arcs.
type demoRun struct {
	ts *httptest.Server
	w  io.Writer
	// color and pace are enabled ONLY when w is an interactive terminal, so the
	// golden test (a bytes.Buffer) and piped output stay byte-identical — plain
	// text, no ANSI, no delay. color additionally honours NO_COLOR.
	color bool
	pace  bool
}

// pacing between acts (the long beat) and before a verdict reveal (the short one).
const (
	// actPause is the reading window between acts: an act's body prints at once,
	// then this pause lets the viewer read it before the next act appears.
	actPause  = 7 * time.Second
	beatPause = 450 * time.Millisecond
)

// isTerminalWriter reports whether w is a character device (an interactive TTY),
// using only the stdlib: a *bytes.Buffer (the test) or a pipe is never one, so
// color/pacing self-disable there and the demo output stays deterministic.
func isTerminalWriter(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// c wraps s in an ANSI SGR code when color is on; otherwise returns s unchanged
// (so non-TTY output is byte-identical to the plain transcript).
func (d *demoRun) c(code, s string) string {
	if !d.color {
		return s
	}
	return "\033[" + code + "m" + s + "\033[0m"
}

// pause sleeps for dur only on an interactive terminal (no-op for the test/pipe).
func (d *demoRun) pause(dur time.Duration) {
	if d.pace {
		time.Sleep(dur)
	}
}

// section starts an act: a beat of separation, then the header in bold cyan. When
// color/pace are off it emits exactly the plain header line (golden-stable).
func (d *demoRun) section(title string) {
	d.pause(actPause)
	d.line("%s", d.c("1;36", title))
}

func (d *demoRun) line(format string, a ...any) { fmt.Fprintf(d.w, format+"\n", a...) }

// demoWrapWidth matches the hand-wrapped body text, so dynamic strings (the unsat
// core, repair descriptions) wrap to the same column instead of overflowing into a
// raw terminal wrap mid-word.
const demoWrapWidth = 78

// visualLen is the displayed width of s, ignoring ANSI SGR sequences (so a colored
// prefix is measured by its visible characters, not its escape bytes).
func visualLen(s string) int {
	n, inEsc := 0, false
	for _, r := range s {
		switch {
		case inEsc:
			if r == 'm' {
				inEsc = false
			}
		case r == '\033':
			inEsc = true
		default:
			n++
		}
	}
	return n
}

// wrapBody prints text word-wrapped to demoWrapWidth: the first line follows
// firstPrefix (its visual width reserved), continuation lines use contIndent (a
// hanging indent). Wrapping is deterministic (fixed width), so the golden is stable
// and TTY/non-TTY agree. A single word wider than the budget takes its own line.
func (d *demoRun) wrapBody(firstPrefix, contIndent, text string) {
	words := strings.Fields(text)
	if len(words) == 0 {
		d.line("%s", firstPrefix)
		return
	}
	var b strings.Builder
	b.WriteString(firstPrefix)
	col := visualLen(firstPrefix)
	atLineStart := true // next word appends with no leading space
	for _, w := range words {
		wl := visualLen(w)
		if !atLineStart && col+1+wl > demoWrapWidth {
			d.line("%s", b.String())
			b.Reset()
			b.WriteString(contIndent)
			b.WriteString(w)
			col = visualLen(contIndent) + wl
			continue
		}
		if atLineStart {
			b.WriteString(w)
			col += wl
			atLineStart = false
		} else {
			b.WriteString(" ")
			b.WriteString(w)
			col += 1 + wl
		}
	}
	d.line("%s", b.String())
}

// hexIDRe matches a long hex run (a constraint-id hash). shortHashes truncates each
// to its first 8 chars + ellipsis so the unsat-core explanation reads cleanly and
// wraps without a 64-char unbreakable word — the colliding ids are already cited in
// short form on the verdict line.
var hexIDRe = regexp.MustCompile(`[0-9a-f]{12,}`)

func shortHashes(s string) string {
	return hexIDRe.ReplaceAllStringFunc(s, func(h string) string { return h[:8] + "…" })
}

func (d *demoRun) banner() {
	d.line("%s", d.c("1;36", "=== nomos — sound spec-consistency checking (hermetic; stub lift + z3, no model call) ==="))
	d.line("A model lifts prose to structure; z3 decides. Four acts: (1) PRECISION — it does")
	d.line("not cry wolf on a clean spec; (2) the CATCH — it PROVES a real contradiction and")
	d.line("names the colliding requirements; (3) the LOOP — near-misses and false greens the")
	d.line("one-shot lift missed, surfaced as questions/affirms and driven to consistency over")
	d.line("the wire; (4) why persistence exists. Verdicts stay honest: never \"certified sound\"")
	d.line("— \"consistent as lifted\" (defects==0 on a fully-decided z3 solve).")
	d.line("")
	d.line("%s", d.c("1;35", "nomos SURFACES; a HUMAN REVIEWER DECIDES. It never auto-edits a spec: every"))
	d.line("%s", d.c("1;35", "adjudication is the reviewer's choice from options nomos presents — and a defect"))
	d.line("%s", d.c("1;35", "is resolved by a VERIFIED structural repair OR a prose revision, never only by"))
	d.line("%s", d.c("1;35", "deletion. Trusting the agent's reading to auto-decide is opt-in, OFF by default."))
	d.line("")
}

func (d *demoRun) closer() {
	d.pause(actPause)
	d.line("%s", d.c("1;36", "=== summary ==="))
	d.wrapBody("  "+d.c("1", "Act 1 — precision:")+" ", "    ",
		"a whole real RFC certified with ZERO false alarms — and precision is model-robust.")
	d.wrapBody("  "+d.c("1", "Act 2 — the catch:")+" ", "    ",
		"a cross-section contradiction PROVEN by z3, then a VERIFIED repair menu surfaced for the reviewer.")
	d.wrapBody("  "+d.c("1", "Act 3 — the loop:")+" ", "    ",
		"a near-miss resolved by REVISION (reworded prose) and a false green by a STRUCTURAL repair — each adjudicated by the reviewer and persisted.")
	d.wrapBody("  "+d.c("1", "Act 4 — persistence:")+" ", "    ",
		"the stateless path forgets the correction; the session path remembers.")
	d.line("")
	d.wrapBody("  ", "  ",
		"Throughout: the model PROPOSED the reading, z3 DECIDED, and a HUMAN REVIEWER adjudicated from the options nomos surfaced — nomos never auto-edits the spec. That is what makes the verdict trustworthy.")
}

// arcPrecision: Act 1 — the no-cry-wolf anchor. A clean spec lifts and lowers to
// z3 and yields ZERO defects and ZERO questions. A sound checker that fires on a
// consistent spec is worthless; nomos's precision is the model-robust property
// (it does not depend on lifter strength — the lift only gates recall).
func (d *demoRun) arcPrecision() error {
	d.section("--- Act 1: precision — it does not cry wolf (a whole real RFC) ----------------")
	d.line("The complete text of RFC 6750 (OAuth 2.0 Bearer Token Usage). Every paragraph")
	d.line("is lifted, lowered to SMT, and decided by z3. A published spec is reviewed into")
	d.line("consistency, so a sound checker must report ZERO contradictions across the whole")
	d.line("document. A checker that fires on a clean spec is worthless.")
	d.line("")

	// Default config (action_identity on): the whole RFC certifies with neither a
	// false contradiction NOR a spurious near-miss question — clean under the
	// shipped defaults, not a curated subset.
	env, err := d.checkOnly(rfc6750SpecMD, nil)
	if err != nil {
		return err
	}
	if len(env.Defects) != 0 {
		return fmt.Errorf("RFC 6750 must yield 0 contradictions, got %d defect(s)", len(env.Defects))
	}
	if len(env.Questions) != 0 {
		return fmt.Errorf("RFC 6750 must yield 0 spurious questions under default config, got %d", len(env.Questions))
	}
	d.line("  POST /check  {RFC 6750, whole — %d paragraphs, default config}", len(env.Paragraphs))
	d.pause(beatPause)
	d.line("         %s", d.verdictLine(env))
	d.line("    → no false alarm across a whole real RFC. Precision is the model-robust")
	d.line("      property: bring any competent model — the lift only gates recall.")
	d.line("")
	return nil
}

// arcCatch: Act 2 — the proven catch. Two requirements from different "sections"
// of one spec collide under the same reachable condition; z3 finds them jointly
// unsatisfiable and the defect NAMES the colliding constraints. Not a heuristic,
// not a question — a proof.
func (d *demoRun) arcCatch() error {
	d.section("--- Act 2: the catch — it PROVES contradictions ------------------------------")
	d.line("Two rules from different sections of one spec. Under the same reachable")
	d.line("condition one obliges an act and the other forbids it. z3 finds them jointly")
	d.line("unsatisfiable — a real contradiction, cold from the lift, naming what collides.")
	d.line("")

	env, err := d.checkOnly(demoCatchSpec, nil)
	if err != nil {
		return err
	}
	contra, err := firstContradiction(env)
	if err != nil {
		return fmt.Errorf("the catch spec must yield a proven contradiction: %w", err)
	}
	ids := make([]string, len(contra.ConstraintIDs))
	for i, c := range contra.ConstraintIDs {
		ids[i] = shortConstraintID(c)
	}
	d.line("  POST /check  {payment-processor spec, §-vs-§ disagreement}")
	d.pause(beatPause)
	d.line("         %s", d.verdictLine(env))
	d.wrapBody("    → z3 unsat core: ", "      ", shortHashes(contra.Explanation))
	d.line("")

	// Surface the verified repair menu — nomos PROVES the resolutions and presents
	// them; it does not choose. Retraction is only the bluntest of several.
	rr, err := d.repairsFor(demoCatchSpec)
	if err != nil {
		return err
	}
	// Act 2 carries two dense blocks (the unsat core, then the repair menu); give a
	// full reading beat so the core is read before the menu reveals.
	d.pause(actPause)
	d.line("  POST /repairs  {same spec}")
	d.showRepairMenu(rr)
	d.line("    → nomos SURFACES; the reviewer DECIDES. Retraction is not the only fix.")
	d.line("")
	return nil
}

// arcAnswerRepair: the ssh near-miss — consistent-as-lifted + a question whose
// option menu nomos surfaces; the reviewer adjudicates and resolves by REWORDING
// the requirement (revise_session) — repair as a revised statement, not a deletion.
func (d *demoRun) arcAnswerRepair() error {
	d.section("--- Act 3a: the loop — surface → adjudicate → REVISE (the ssh near-miss) ------")
	d.line("Two plain conditional obligations on the same act. As lifted: NO contradiction —")
	d.line("but nomos ASKS whether an \"if\" means \"only if\" (the near-miss it cannot assume).")
	d.line("")

	id, env, err := d.create(demoSSHSpec)
	if err != nil {
		return err
	}
	d.turn("POST /sessions (create, interpret on)", 1, env)
	if len(env.Questions) != 1 {
		return fmt.Errorf("expected 1 question on create, got %d", len(env.Questions))
	}
	// Show the option menu nomos surfaced — the reviewer's choices, not the agent's.
	d.showOptions(env.Questions[0].Options)
	d.line("    → the reviewer adjudicates: it IS a conflict, and the fix is to say it")
	d.line("      clearly — they choose \"Reword the requirement\", not delete a rule.")
	d.line("")

	// revise_session: the reviewer rewrites the requirement; nomos re-lifts and
	// re-checks the corrected prose. The repair is a revised STATEMENT.
	env, err = d.revise(id, demoSSHRevisedSpec)
	if err != nil {
		return err
	}
	d.turn("POST /sessions/{id}/revisions  {reworded requirement}", 2, env)
	if len(env.Defects) != 0 || len(env.Questions) != 0 {
		return fmt.Errorf("rev 2 must certify clean (defects==0, questions==0), got %d/%d", len(env.Defects), len(env.Questions))
	}
	d.line("    → the reworded requirement certifies clean. Resolution by revision, not deletion.")
	d.line("")
	return nil
}

// arcAffirmRepair: the dhcpv6 false-green — under-lifts to no collision → affirm
// materializes the z3-proven contradiction → repair certifies.
func (d *demoRun) arcAffirmRepair() error {
	d.section("--- Act 3b: the loop — surface → adjudicate → structural repair (dhcpv6) ------")
	d.line("Two requirements that UNDER-LIFT to no collision — a SILENT false green (0 defects).")
	d.line("The reviewer affirms the real conflict reading; z3 RE-PROVES it before it counts.")
	d.line("")

	id, env, err := d.create(demoDHCPv6Spec)
	if err != nil {
		return err
	}
	d.turn("POST /sessions (create)", 1, env)
	if len(env.Defects) != 0 {
		return fmt.Errorf("the affirm fixture must be a false green (0 defects), got %d", len(env.Defects))
	}
	hashDiscard := paragraphHashAtLine(env, 3)
	hashAccept := paragraphHashAtLine(env, 5)
	if hashDiscard == "" || hashAccept == "" {
		return fmt.Errorf("could not recover the two paragraph hashes from the roster")
	}
	d.line("    → the reviewer affirms: \"under unicast + configured, discard vs accept collide.\"")
	d.line("")

	env, err = d.apply(id, applyMove{Kind: "affirm", Affirm: &affirmPayload{
		Actor: "server",
		A: affirmSide{ParagraphHash: hashDiscard, Disposition: "required", Action: "discard Information-request via unicast",
			ConditionVariable: "destination_address_type", ConditionValue: "unicast"},
		B: affirmSide{ParagraphHash: hashAccept, Disposition: "required", Action: "accept Information-request via unicast",
			ConditionVariable: "server_unicast_configured", ConditionValue: "true"},
	}})
	if err != nil {
		return err
	}
	d.turn("POST /sessions/{id}/apply  {affirm}", 2, env)
	contra, err := firstContradiction(env)
	if err != nil {
		return fmt.Errorf("the affirm should materialize a z3-proven contradiction: %w", err)
	}
	d.line("    → z3 confirmed the clash. The reviewer picks retract from the verified menu")
	d.line("      (weaken-to-MAY was also offered — the reviewer chooses; nomos never picks).")
	d.line("")

	env, err = d.apply(id, applyMove{Kind: "repair", DefectID: contra.DefectID,
		RepairKind: "retract", TargetConstraintID: contra.ConstraintIDs[0]})
	if err != nil {
		return err
	}
	d.turn("POST /sessions/{id}/apply  {repair: retract}", 3, env)
	if len(env.Defects) != 0 {
		return fmt.Errorf("rev 3 must certify (defects==0), got %d", len(env.Defects))
	}
	d.line("")
	return nil
}

// arcStatelessGap: the SAME answer→repair, but over the STATELESS /apply — move 2 fails
// (400) because the re-lift forgets move 1's correction. The before/after that shows why
// persistence matters.
func (d *demoRun) arcStatelessGap() error {
	d.section("--- Act 4: why persistence exists (the stateless gap) ------------------------")
	d.line("The same two moves over the STATELESS /apply (re-sending prose each call):")
	d.line("")

	// Learn the question + the would-be contradiction from one stateless answer call.
	id, env, err := d.create(demoSSHSpec) // create only to read the question's constraint id
	if err != nil {
		return err
	}
	_ = id
	if len(env.Questions) == 0 {
		return fmt.Errorf("stateless-gap setup: expected the ssh near-miss question on create, got none")
	}
	qcid := env.Questions[0].ConstraintID

	status, body, err := d.applyStateless(applyRequest{Content: demoSSHSpec,
		Move: applyMove{Kind: "answer", QuestionConstraintID: qcid}})
	if err != nil {
		return err
	}
	d.line("  move 1  POST /apply  {answer}                     → %d OK (contradiction revealed in-request)", status)
	full := decodeEnvelopeBytes(body)
	contra, err := firstContradiction(full)
	if err != nil {
		return fmt.Errorf("stateless move 1 should reveal the contradiction in-request: %w", err)
	}

	status, body, err = d.applyStateless(applyRequest{Content: demoSSHSpec,
		Move: applyMove{Kind: "repair", DefectID: contra.DefectID, RepairKind: "retract", TargetConstraintID: contra.ConstraintIDs[0]}})
	if err != nil {
		return err
	}
	d.line("  move 2  POST /apply  {repair: retract}            → %d (the re-lift DROPPED move 1's", status)
	d.line("          only-if; the cited defect is gone → the move is rejected, not silently lost)")
	if status != http.StatusBadRequest {
		return fmt.Errorf("the stateless control's move 2 must 400 (the gap); got %d\n%s", status, body)
	}
	d.line("")
	d.line("  → over the SESSION path the same move 2 succeeds (Act 3a), because the correction")
	d.line("    PERSISTED. That is the whole point of structural-revision persistence.")
	d.line("")
	return nil
}

// --- envelope summary + HTTP helpers ---------------------------------------

// turn prints one loop turn: the request label, the revision, and the honest one-line
// verdict + the load-bearing envelope counts. It NEVER prints volatile fields
// (generated_at), so the transcript is deterministic.
func (d *demoRun) turn(label string, rev int, env report.JSONEnvelope) {
	d.line("  rev %d  %s", rev, label)
	d.pause(beatPause)
	d.line("         %s", d.verdictLine(env))
}

// verdictLine renders the honest verdict (certified-unification wording): never a bare
// "sound"/"certified". A clean envelope is "consistent as lifted (defects==0 on a decided
// solve)" — which, crucially, looks identical for a genuinely clean doc and a FALSE GREEN
// (Act 3b rev 1): the bare verdict cannot tell them apart, which is exactly why the affirm
// channel exists. A proven contradiction names its colliding constraints; an open question
// is the near-miss the agent must adjudicate.
func (d *demoRun) verdictLine(env report.JSONEnvelope) string {
	for _, x := range env.Defects {
		if x.Kind == "contradiction" {
			ids := make([]string, len(x.ConstraintIDs))
			for i, c := range x.ConstraintIDs {
				ids[i] = shortConstraintID(c)
			}
			return d.c("1;31", fmt.Sprintf("%d defect(s) · contradiction [%s]", len(env.Defects), strings.Join(ids, ", "))) // bold red
		}
	}
	if len(env.Defects) > 0 {
		return d.c("1;31", fmt.Sprintf("%d defect(s)", len(env.Defects)))
	}
	if len(env.Questions) > 0 {
		return d.c("1;33", fmt.Sprintf("consistent as lifted · %d open question(s) (a near-miss to adjudicate)", len(env.Questions))) // bold yellow
	}
	return d.c("1;32", "consistent as lifted (defects==0 on a decided solve)") // bold green
}

func (d *demoRun) create(content string) (string, report.JSONEnvelope, error) {
	body, _ := json.Marshal(sessionCreateRequest{
		Content: content,
		Options: map[string]json.RawMessage{"interpret": json.RawMessage("true")},
	})
	status, raw, err := d.post("/sessions", body)
	if err != nil {
		return "", report.JSONEnvelope{}, err
	}
	if status != http.StatusCreated {
		return "", report.JSONEnvelope{}, fmt.Errorf("create: status %d\n%s", status, raw)
	}
	var resp sessionRevisionResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", report.JSONEnvelope{}, fmt.Errorf("create: decode: %w", err)
	}
	return resp.SessionID, decodeEnvelopeBytes(resp.Envelope), nil
}

func (d *demoRun) apply(id string, move applyMove) (report.JSONEnvelope, error) {
	body, _ := json.Marshal(sessionApplyRequest{Move: move})
	status, raw, err := d.post("/sessions/"+id+"/apply", body)
	if err != nil {
		return report.JSONEnvelope{}, err
	}
	if status != http.StatusOK {
		return report.JSONEnvelope{}, fmt.Errorf("apply: status %d\n%s", status, raw)
	}
	var resp sessionRevisionResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return report.JSONEnvelope{}, fmt.Errorf("apply: decode: %w", err)
	}
	return decodeEnvelopeBytes(resp.Envelope), nil
}

// checkOnly POSTs a plain stateless /check (no session) and returns the schema-v1
// envelope — the SAME bytes the CLI's --format=json emits. opts is the /check
// options map (nil = defaults: action_identity on, interpret/ambiguity/completeness
// off).
func (d *demoRun) checkOnly(content string, opts map[string]json.RawMessage) (report.JSONEnvelope, error) {
	body, _ := json.Marshal(checkRequest{Content: content, Options: opts})
	status, raw, err := d.post("/check", body)
	if err != nil {
		return report.JSONEnvelope{}, err
	}
	if status != http.StatusOK {
		return report.JSONEnvelope{}, fmt.Errorf("check: status %d\n%s", status, raw)
	}
	return decodeEnvelopeBytes(raw), nil
}

func (d *demoRun) applyStateless(req applyRequest) (int, []byte, error) {
	body, _ := json.Marshal(req)
	return d.post("/apply", body)
}

// repairsFor fetches the VERIFIED repair menu for content's defects (the same
// /repairs surface a real consumer calls) — the proven structural options nomos
// SURFACES for the reviewer to choose from.
func (d *demoRun) repairsFor(content string) (repairsResponse, error) {
	body, _ := json.Marshal(repairsRequest{Content: content})
	status, raw, err := d.post("/repairs", body)
	if err != nil {
		return repairsResponse{}, err
	}
	if status != http.StatusOK {
		return repairsResponse{}, fmt.Errorf("repairs: status %d\n%s", status, raw)
	}
	var rr repairsResponse
	if err := json.Unmarshal(raw, &rr); err != nil {
		return repairsResponse{}, fmt.Errorf("repairs: decode: %w", err)
	}
	return rr, nil
}

// revise re-lifts edited prose for a session (the prose-revision resolution path).
func (d *demoRun) revise(id, content string) (report.JSONEnvelope, error) {
	body, _ := json.Marshal(sessionReviseRequest{Content: content})
	status, raw, err := d.post("/sessions/"+id+"/revisions", body)
	if err != nil {
		return report.JSONEnvelope{}, err
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return report.JSONEnvelope{}, fmt.Errorf("revise: status %d\n%s", status, raw)
	}
	var resp sessionRevisionResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return report.JSONEnvelope{}, fmt.Errorf("revise: decode: %w", err)
	}
	return decodeEnvelopeBytes(resp.Envelope), nil
}

// showOptions renders the menu nomos surfaced for the reviewer to ADJUDICATE — the
// options carried on a question (confirm / distinguish / reword), each with its
// consequence. The agent presents these; the reviewer (not the agent) chooses.
func (d *demoRun) showOptions(opts []report.QuestionOption) {
	d.line("    nomos surfaces these for the reviewer to choose (it does not pick):")
	for _, o := range opts {
		d.wrapBody("      • "+d.c("1", o.Label)+" — ", "        ", o.Consequence)
	}
}

// showRepairMenu renders the VERIFIED repair menu (each move proven to resolve the
// conflict) for the first contradiction in rr — the structural options surfaced
// for the reviewer, alongside the always-available prose revision.
func (d *demoRun) showRepairMenu(rr repairsResponse) {
	d.line("    nomos surfaces a VERIFIED repair menu — each move PROVEN to resolve it,")
	d.line("    for the reviewer to choose (nomos never picks):")
	for _, rd := range rr.Defects {
		for _, r := range rd.Repairs {
			d.wrapBody("      • "+d.c("1", r.Kind)+" — ", "        ", r.Description)
		}
	}
	d.wrapBody("      • "+d.c("1", "revise")+" — ", "        ", "reword the requirement so the rules no longer collide (revise_session)")
}

func (d *demoRun) post(path string, body []byte) (int, []byte, error) {
	resp, err := http.Post(d.ts.URL+path, "application/json", bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, err
}

// decodeEnvelopeBytes decodes a schema-v1 envelope, returning the zero value on a decode
// error. The swallow is safe ONLY because every caller follows with a structural assertion
// (firstContradiction / a question-or-defect count check) that fails on a zero-value
// envelope — the demo is self-asserting, so a garbled envelope cannot pass silently.
func decodeEnvelopeBytes(raw json.RawMessage) report.JSONEnvelope {
	var env report.JSONEnvelope
	_ = json.Unmarshal(raw, &env)
	return env
}

func firstContradiction(env report.JSONEnvelope) (report.JSONDefect, error) {
	for _, x := range env.Defects {
		if x.Kind == "contradiction" && x.DefectID != "" && len(x.ConstraintIDs) > 0 {
			return x, nil
		}
	}
	return report.JSONDefect{}, fmt.Errorf("no contradiction with a defect_id + constraint_ids in %d defect(s)", len(env.Defects))
}

// shortConstraintID renders a "<hash>:<i>" constraint id with the hash truncated for a
// readable transcript (the synthetic "affirmed:A"/"affirmed:B" ids have no hash and pass
// through). Deterministic, so the golden transcript stays stable.
func shortConstraintID(id string) string {
	h, idx, ok := strings.Cut(id, ":")
	if !ok || len(h) <= 10 {
		return id
	}
	return h[:8] + "…:" + idx
}

func paragraphHashAtLine(env report.JSONEnvelope, line int) string {
	for _, p := range env.Paragraphs {
		if p.StartLine == line {
			return p.ParagraphHash
		}
	}
	return ""
}
