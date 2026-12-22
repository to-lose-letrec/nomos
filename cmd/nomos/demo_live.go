package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/to-lose-letrec/nomos/internal/check"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interrogate"
	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/loop"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// demo_live.go is the LIVE companion to the hermetic demo: `nomos demo --live [spec]`.
// It runs the adversarial loop against a REAL model (provider auto-detected from whichever
// single <PROVIDER>_API_KEY is set — Anthropic or Fireworks), narrating EACH step as
// it happens — the one-shot check, the model's cross-examination proposal, z3's verdict,
// the independence re-read, the affirm, and the repair — so an audience watches the model
// think, z3 rule, and the spec converge, one line at a time (the API latency paces it).
//
// Unlike the hermetic `nomos demo`, this is PAID and NON-DETERMINISTIC (a real model
// proposes). It is the "before your eyes" showpiece; the hermetic demo is the reproducible
// golden artifact. Both narrate the same thesis: the model proposes, z3 disposes.

// liveDefaultSpec is a real DHCPv6 (RFC 8415) excerpt: two requirements that the one-shot
// lift reads as consistent — a silent false green — yet which an erratum-confirmed
// contradiction hides inside. The default subject so `nomos demo --live` needs no args.
const liveDefaultSpec = "# DHCPv6 (RFC 8415 §16 vs §18.4) — a real published spec\n\n" +
	"A server MUST discard any Solicit, Confirm, Rebind, or Information-request messages it receives with a Layer 3 unicast destination address.\n\n" +
	"For Request, Renew, Information-request, Release, and Decline messages, it is allowed only if the Server Unicast option is configured.\n"

// runDemoLive drives the live narrated loop. spec is a path to a spec file, or "" to use
// the embedded liveDefaultSpec. The model is real: the provider is auto-detected from
// whichever single <PROVIDER>_API_KEY is set (see resolveLiveProvider).
func runDemoLive(spec string, stdout, stderr io.Writer) int {
	llm, prov, err := resolveLiveProvider()
	if err != nil {
		fmt.Fprintf(stderr, "nomos demo --live: %v\n", err)
		fmt.Fprintln(stderr, "  Tip: set one, e.g. `FIREWORKS_API_KEY=… nomos demo --live`; or run the $0 hermetic `nomos demo`.")
		return exitUsage
	}

	content := []byte(liveDefaultSpec)
	sourceFile := "spec.md"
	if spec != "" {
		bs, err := os.ReadFile(spec)
		if err != nil {
			fmt.Fprintf(stderr, "nomos demo --live: read %s: %v\n", spec, err)
			return exitError
		}
		content, sourceFile = bs, spec
	}

	d := &liveRun{w: stdout, llm: llm, ctx: context.Background(), p: newPalette(colorEnabled(stdout))}
	d.banner("=== nomos — LIVE adversarial loop (real model in the loop; z3 the authority) ===")
	d.line("%s", d.col(d.p.dim, fmt.Sprintf("in the loop: %s · %s", prov.name, prov.model)))
	d.line("")
	d.line(d.col(d.p.bold, "THE SPEC under test:"))
	for _, ln := range strings.Split(strings.TrimRight(string(content), "\n"), "\n") {
		d.line("   %s", d.col(d.p.dim, "│ "+ln))
	}

	// STEP 1 — the one-shot check (what a normal linter does).
	d.step("Lifting + checking the spec one-shot (the way a normal linter would)…")
	res, err := check.Check(d.ctx, sourceFile, content, check.Options{NoCache: true, Interpret: true}, d.llm, io.Discard)
	if err != nil {
		fmt.Fprintf(stderr, "nomos demo --live: lift failed: %v\n", err)
		return exitError
	}
	if len(res.Defects) > 0 {
		d.result("%d defect(s) found one-shot — already not clean; the live gauntlet targets the SILENT case.", len(res.Defects))
		return exitOK
	}
	d.warn("consistent as lifted — 0 defects. A linter SHIPS this. (Watch.)")

	// STEP 2 — the gauntlet, narrated turn by turn.
	chunks, err := parse.Paragraphs(sourceFile, content)
	if err != nil {
		fmt.Fprintf(stderr, "nomos demo --live: parse: %v\n", err)
		return exitError
	}
	flagged := false
	for i := 0; i < len(chunks) && !flagged; i++ {
		for j := i + 1; j < len(chunks) && !flagged; j++ {
			flagged = d.examinePair(res.Document, chunks[i], chunks[j])
		}
	}

	d.line("")
	if !flagged {
		d.line(d.col(d.p.yellow, "=== No provable contradiction surfaced this pass. The model is non-deterministic and"))
		d.line(d.col(d.p.yellow, "    the detector only expresses certain shapes — an honest miss, not a false green. ==="))
		return exitOK
	}
	d.line(d.col(d.p.green+d.p.bold, "=== The model only PROPOSED the reading. z3 PROVED the contradiction. The loop drove a"))
	d.line(d.col(d.p.green+d.p.bold, "    silent false-green spec to a certificate — live, with nothing pre-scripted. ==="))
	return exitOK
}

// liveLLM is the capability the live gauntlet needs of a provider: the lift surface (for
// the one-shot check.Check) plus the interrogator surface (CrossExamine / Disposition /
// Paraphrase). Both *lift.AnthropicClient and *lift.FireworksClient satisfy it, so the demo
// is provider-agnostic.
type liveLLM interface {
	lift.LLMClient
	interrogate.Interrogator
}

var (
	_ liveLLM = (*lift.AnthropicClient)(nil)
	_ liveLLM = (*lift.FireworksClient)(nil)
)

// liveProvider names a model provider the live demo can drive: the env var whose presence
// selects it, a display model id, and a builder for the configured client.
type liveProvider struct {
	name   string
	keyEnv string
	model  string
	build  func() liveLLM
}

// liveFireworksModel is the Fireworks-hosted model the live demo uses for the fireworks
// provider — DeepSeek v4 Pro, a reasoning model strong enough to nail the
// cross-examine reliably. ForceToolCall is set on the client because the nested
// cross-examine/disposition schemas don't declare additionalProperties:false, which strict
// response_format would require; the forced-tool path passes the schema as-is.
const liveFireworksModel = "accounts/fireworks/models/kimi-k3"

// liveProviders is the registry, in display order. Adding a provider (e.g. another
// inference endpoint) is one entry: its <PROVIDER>_API_KEY, its model, and a builder
// returning a client that satisfies liveLLM.
func liveProviders() []liveProvider {
	return []liveProvider{
		{
			name: "anthropic", keyEnv: "ANTHROPIC_API_KEY", model: lift.DefaultModel,
			build: func() liveLLM { return &lift.AnthropicClient{} },
		},
		{
			name: "fireworks", keyEnv: "FIREWORKS_API_KEY", model: "kimi-k3",
			build: func() liveLLM {
				return &lift.FireworksClient{
					Model:         liveFireworksModel,
					ForceToolCall: true,
					HTTPClient:    &http.Client{Timeout: 180 * time.Second}, // a reasoning model is slow
				}
			},
		},
	}
}

// resolveLiveProvider selects the provider by which single <PROVIDER>_API_KEY is set in the
// environment. Zero keys → a usage error listing the choices; more than one → an
// ambiguity error (the user unsets all but the one they want). This is the "keyed by
// provider only" auto-detection: no flag, the key name IS the selector.
func resolveLiveProvider() (liveLLM, liveProvider, error) {
	var present []liveProvider
	var allKeys []string
	for _, p := range liveProviders() {
		allKeys = append(allKeys, p.keyEnv)
		if os.Getenv(p.keyEnv) != "" {
			present = append(present, p)
		}
	}
	switch len(present) {
	case 1:
		return present[0].build(), present[0], nil
	case 0:
		return nil, liveProvider{}, fmt.Errorf("no provider key set — set exactly one of: %s", strings.Join(allKeys, ", "))
	default:
		var set []string
		for _, p := range present {
			set = append(set, p.keyEnv)
		}
		return nil, liveProvider{}, fmt.Errorf("multiple provider keys set (%s) — unset all but the one you want", strings.Join(set, ", "))
	}
}

// liveRun carries the writer, the resolved provider client, the context, and the color
// palette through the narration.
type liveRun struct {
	w   io.Writer
	llm liveLLM
	ctx context.Context
	p   palette
}

// palette is the ANSI color set for the narration. Every field is the empty string when
// color is off (newPalette(false)), so col() degrades to plain text with no branching at
// the call sites.
type palette struct {
	reset, bold, dim, cyan, green, yellow, red, magenta string
}

func newPalette(on bool) palette {
	if !on {
		return palette{}
	}
	return palette{
		reset:   "\x1b[0m",
		bold:    "\x1b[1m",
		dim:     "\x1b[2m",
		cyan:    "\x1b[36m",
		green:   "\x1b[32m",
		yellow:  "\x1b[33m",
		red:     "\x1b[31m",
		magenta: "\x1b[35m",
	}
}

// colorEnabled decides whether to emit ANSI color: honor the NO_COLOR convention
// (https://no-color.org) and TERM=dumb, and only colorize a real terminal (a char device),
// so piped/redirected output (and the hermetic golden) stays clean.
func colorEnabled(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// col wraps s in an ANSI code (a no-op when color is off — code and reset are both "").
func (d *liveRun) col(code, s string) string {
	if code == "" {
		return s
	}
	return code + s + d.p.reset
}

func (d *liveRun) line(format string, a ...any) { fmt.Fprintf(d.w, format+"\n", a...) }

// banner prints a bold header band.
func (d *liveRun) banner(format string, a ...any) {
	fmt.Fprintln(d.w, d.col(d.p.bold, fmt.Sprintf(format, a...)))
}

// step prints a blank separator, then a cyan "working…" line, and flushes — so the next
// (latency-bearing) call's result lands AFTER it. The leading blank gives each phase its
// own visual block (the spacing the live demo reads better with).
func (d *liveRun) step(format string, a ...any) {
	fmt.Fprintln(d.w)
	fmt.Fprintln(d.w, d.col(d.p.cyan, "▸ "+fmt.Sprintf(format, a...)))
	if f, ok := d.w.(interface{ Sync() error }); ok {
		_ = f.Sync()
	}
}

// say prints an indented "→ result" line tinted by sentiment; the semantic wrappers below
// name the sentiment at the call site.
func (d *liveRun) say(code, format string, a ...any) {
	fmt.Fprintln(d.w, d.col(d.p.dim, "    → ")+d.col(code, fmt.Sprintf(format, a...)))
}

func (d *liveRun) result(format string, a ...any) { d.say("", format, a...) }                 // neutral info
func (d *liveRun) model(format string, a ...any)  { d.say(d.p.magenta, format, a...) }        // the model's proposal
func (d *liveRun) ok(format string, a ...any)     { d.say(d.p.green, format, a...) }          // a good outcome
func (d *liveRun) win(format string, a ...any)    { d.say(d.p.green+d.p.bold, format, a...) } // the certificate
func (d *liveRun) warn(format string, a ...any)   { d.say(d.p.yellow, format, a...) }         // a drop / re-draw
func (d *liveRun) bad(format string, a ...any)    { d.say(d.p.red, format, a...) }            // a contradiction / error

// maxExamineTries bounds the resample loop per pair. The model is generative and
// non-deterministic: on a real contradiction it occasionally words the two sides' action
// over DIFFERENT objects (e.g. "…via Layer 3 unicast" vs bare "…unicast"), which the
// production detector reads as two distinct acts → z3 honestly refuses to prove a clash.
// Re-drawing gives another independent reading of the SAME real contradiction. We resample
// the UNCHANGED prompt deliberately — we do NOT nudge the model toward a shared-object
// phrasing, because biasing the proposer toward a collision is how an INVENTED clash would
// slip past z3. Resampling raises recall on a genuine contradiction without touching the
// error asymmetry (model proposes; z3 stays the sole authority).
const maxExamineTries = 4

// examinePair runs the narrated gauntlet on a requirement pair: cross-examine (the model
// proposes), z3 prove, paraphrase-independence, then affirm + repair on a survivor. If the
// model proposes a conflict that z3 cannot prove (a phrasing miss), it RESAMPLES up to
// maxExamineTries times before giving up. Returns true if it surfaced and resolved a
// proven contradiction.
func (d *liveRun) examinePair(doc dsl.Document, a, b parse.Chunk) bool {
	for try := 1; try <= maxExamineTries; try++ {
		if try == 1 {
			d.step("Cross-examining the model — does «%s» conflict with «%s» ?", short(a.Text), short(b.Text))
		} else {
			d.step("Re-cross-examining (draw %d/%d) — same prose, a fresh independent reading…", try, maxExamineTries)
		}
		if d.examineOnce(doc, a, b) {
			return true
		}
	}
	d.warn("exhausted %d draws without a z3-provable reading this pass — an honest miss, not a false green.", maxExamineTries)
	return false
}

// examineOnce is one draw of the gauntlet on a pair. Returns true iff it proved AND
// resolved a contradiction; false on a no-conflict reading, an unprovable proposal, or an
// independence/repair drop (all of which the caller may resample).
func (d *liveRun) examineOnce(doc dsl.Document, a, b parse.Chunk) bool {
	prop, err := d.llm.CrossExamine(d.ctx, a.Text, b.Text)
	if err != nil {
		d.bad("model error (fail-closed): %v", err)
		return false
	}
	if !prop.Conflict {
		d.result("model: no conflict on this reading.")
		return false
	}
	d.model("model PROPOSES: under %s, \"%s\" is %s to «%s» yet %s to «%s».",
		scenarioOf(prop), prop.Actor, prop.A.Disposition, prop.A.Action, prop.B.Disposition, prop.B.Action)

	claim := interrogate.ConflictClaim{
		Actor: prop.Actor,
		A:     interrogate.ClaimSide{ParagraphHash: a.Hash, Disposition: prop.A.Disposition, Action: prop.A.Action, When: prop.A.When},
		B:     interrogate.ClaimSide{ParagraphHash: b.Hash, Disposition: prop.B.Disposition, Action: prop.B.Action, When: prop.B.When},
	}

	d.step("Handing the model's claim to z3 (the model does NOT get the last word)…")
	proven, _, err := interrogate.ProveClash(d.ctx, claim, "")
	if err != nil {
		d.bad("z3 error: %v", err)
		return false
	}
	if !proven {
		d.warn("z3: NOT provable as worded (the two sides' actions don't collide) — discarded, re-drawing.")
		return false
	}
	d.bad("z3: PROVEN ✗ — a genuine contradiction under that scenario.")

	d.step("Independence check — re-reading each side from a paraphrase (a wrong reading wobbles)…")
	if !d.independence(a.Text, claim.Actor, claim.A) || !d.independence(b.Text, claim.Actor, claim.B) {
		d.warn("the reading did not survive the paraphrase — dropped (precision over recall).")
		return false
	}
	d.ok("the reading held. Surfacing it for the author.")

	d.step("Agent confirms the reading; materializing the grounded constraints into the spec…")
	corrected := interrogate.Affirm(doc, claim)
	d.bad("the false green is now a REAL, z3-detected contradiction in the document.")

	d.step("Driving the repair loop to a certificate…")
	conv, err := loop.Converge(d.ctx, corrected, loop.GoldPicker{}, "", 16)
	if err != nil {
		d.bad("repair error: %v", err)
		return false
	}
	if conv.Status == loop.StatusCertified {
		d.win("repaired → CERTIFIED (defects==0 on a fully-decided z3 solve) in %d round(s). ✓", conv.Rounds)
	} else {
		d.warn("loop status: %s (final defects=%d)", conv.Status, len(conv.FinalDefects))
	}
	return true
}

// independence re-derives a side's disposition from a PARAPHRASE of its prose and requires
// agreement — the different-reading-basis check the gauntlet uses (a reading that hinges on
// one surface wording wobbles under a reword).
func (d *liveRun) independence(prose, actor string, side interrogate.ClaimSide) bool {
	para, err := d.llm.Paraphrase(d.ctx, prose)
	if err != nil {
		return false
	}
	got, err := d.llm.Disposition(d.ctx, para, actor, side.Action, side.When)
	if err != nil {
		return false
	}
	return got == side.Disposition
}

// scenarioOf renders the proposal's conditions for the narration line.
func scenarioOf(p interrogate.Proposal) string {
	var parts []string
	if p.A.When != nil {
		parts = append(parts, p.A.When.Variable+"="+p.A.When.Value)
	}
	if p.B.When != nil {
		parts = append(parts, p.B.When.Variable+"="+p.B.When.Value)
	}
	if len(parts) == 0 {
		return "the shared scenario"
	}
	return strings.Join(parts, " and ")
}

// short truncates a requirement for a one-line narration.
func short(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= 64 {
		return s
	}
	return s[:61] + "…"
}
