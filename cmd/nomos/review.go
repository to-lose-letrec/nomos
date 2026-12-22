// `nomos review` is the interactive front end to the checker: it checks one
// spec, then walks its author through every proven contradiction and every
// open question, one at a time, re-checking after each answer.
//
// The spec text is the source of truth. A chosen fix is applied to a working
// copy of the prose and the edited paragraph is read again by the same lift
// backend, so what review reports at the end is the result of checking the text
// it is about to write, not of bookkeeping on the side. Decisions that are not
// edits ("no, these are different acts") are kept as an answers map in the
// format `nomos check --answers` reads, so the same decisions hold in CI.
//
// review adds no analysis of its own. Each round is two in-process runs of
// `nomos check` over the working copy (the JSON report for paragraphs and
// questions, the triage report for defects with their verified repair menus),
// so a finding shown here is exactly the finding `nomos check` would report.
// Nothing is written to disk until the author says so at the end.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// reviewEnvelope is the subset of the `nomos check --format=json` report that
// review reads.
type reviewEnvelope struct {
	Paragraphs []reviewParagraph `json:"paragraphs"`
	Questions  []reviewQuestion  `json:"questions"`
}

type reviewParagraph struct {
	Hash      string `json:"paragraph_hash"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Verdict   string `json:"verdict"`
	Reason    string `json:"reason"`
}

type reviewSpan struct {
	StartLine int `json:"start_line"`
	EndLine   int `json:"end_line"`
}

type reviewQuestion struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Text  string `json:"text"`
	Sides []struct {
		Action string     `json:"action"`
		Span   reviewSpan `json:"source_span"`
	} `json:"sides"`
	Options []struct {
		ID          string `json:"id"`
		Label       string `json:"label"`
		Consequence string `json:"consequence"`
	} `json:"options"`
}

// reviewTriage is the subset of the `nomos check --triage --format=json`
// report that review reads: each proven defect with its verified repairs.
type reviewTriage struct {
	Defects []reviewDefect `json:"defects"`
}

type reviewDefect struct {
	Defect struct {
		Kind        string             `json:"kind"`
		Hashes      []string           `json:"paragraph_hashes"`
		Spans       []reviewSpan       `json:"source_spans"`
		Lifted      []reviewConstraint `json:"lifted_dsl"`
		Explanation string             `json:"explanation"`
		ID          string             `json:"defect_id"`
	} `json:"defect"`
	Repairs []reviewRepair `json:"repairs"`
}

type reviewCondition struct {
	Variable string `json:"variable"`
	Op       string `json:"op"`
	Value    string `json:"value"`
}

type reviewConstraint struct {
	ID      string            `json:"id"`
	Kind    string            `json:"kind"`
	Actor   string            `json:"actor"`
	Action  string            `json:"action"`
	When    *reviewCondition  `json:"when"`
	WhenAll []reviewCondition `json:"when_all"`
	OnlyIf  bool              `json:"only_if"`
	Mandate *struct {
		Attribute string `json:"attribute"`
		Value     string `json:"value"`
	} `json:"mandate"`
}

type reviewRepair struct {
	Kind      string `json:"kind"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Preview   *struct {
		Changes []struct {
			StartLine  int    `json:"start_line"`
			EndLine    int    `json:"end_line"`
			ChangeKind string `json:"change_kind"`
			After      string `json:"after"`
		} `json:"changes"`
	} `json:"preview"`
}

// reviewState is one check of the working copy.
type reviewState struct {
	env    reviewEnvelope
	triage reviewTriage
}

// reviewChange is one edit made to the working copy during a session.
type reviewChange struct {
	before, after []string
}

// reviewer holds one interactive session.
type reviewer struct {
	in      *bufio.Reader
	out     io.Writer
	echo    bool // stdin is not a terminal: print each answer so a transcript reads naturally
	color   bool
	check   []string // lift flags passed through to `nomos check`
	noCache bool     // bypass the lift cache on the first check only
	workDir string
	work    string // path of the working copy
	lines   []string
	answers map[string]string
	skipped map[string]bool // defect ids and question ids the author deferred
	changes []reviewChange
	closed  bool // stdin ended
}

func runReview(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("review", flag.ContinueOnError)
	fs.SetOutput(stderr)
	llmBackend := fs.String("llm-backend", "stub", "LLM backend: stub, anthropic, or fireworks")
	model := fs.String("model", "", "model identifier (backend-specific; empty = default per backend)")
	baseURL := fs.String("base-url", "", "API root of an OpenAI-compatible endpoint for the fireworks backend, e.g. https://host/v1 (needs --model; empty = Fireworks)")
	timeout := fs.Duration("timeout", 0, "time limit for checking one file, e.g. 15m (0 = the default, 5m)")
	requestTimeout := fs.Duration("request-timeout", 0, "time limit for one model request, e.g. 3m (0 = the default, 1m)")
	concurrency := fs.Int("concurrency", 0, "most model requests in flight at once (0 = the default, 8; 1 = one at a time)")
	stubDir := fs.String("stub-dir", "", "stub LLM fixture directory (stub backend)")
	cacheDir := fs.String("cache-dir", "", "lift cache directory (default: the check default)")
	noCache := fs.Bool("no-cache", false, "bypass the lift cache for the first check of the session")
	answersPath := fs.String("answers", "", "decisions file to read and write (default: <spec>.answers.json next to the spec)")
	colorFlag := fs.String("color", "auto", "auto, always, or never")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: nomos review [flags] <spec.md>")
		fmt.Fprintln(stderr, "")
		fmt.Fprintln(stderr, "Check one spec, then settle each proven contradiction and each open question")
		fmt.Fprintln(stderr, "interactively. Nothing is written until you confirm at the end.")
		fmt.Fprintln(stderr, "")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return exitUsage
	}
	spec := fs.Arg(0)
	raw, err := os.ReadFile(spec)
	if err != nil {
		fmt.Fprintf(stderr, "nomos review: %v\n", err)
		return exitError
	}
	if *answersPath == "" {
		*answersPath = strings.TrimSuffix(spec, filepath.Ext(spec)) + ".answers.json"
	}

	r := &reviewer{
		in:      bufio.NewReader(stdin),
		out:     stdout,
		echo:    !isTerminal(stdin),
		answers: map[string]string{},
		skipped: map[string]bool{},
		noCache: *noCache,
	}
	var ok bool
	if r.color, ok = useColor(*colorFlag, stdout); !ok {
		fmt.Fprintf(stderr, "unknown --color %q; want auto, always, or never\n", *colorFlag)
		return exitUsage
	}
	r.check = []string{"--llm-backend", *llmBackend}
	if *baseURL != "" {
		r.check = append(r.check, "--base-url", *baseURL)
	}
	if *timeout != 0 {
		r.check = append(r.check, "--timeout", timeout.String())
	}
	if *requestTimeout != 0 {
		r.check = append(r.check, "--request-timeout", requestTimeout.String())
	}
	if *concurrency != 0 {
		r.check = append(r.check, "--concurrency", strconv.Itoa(*concurrency))
	}
	if *model != "" {
		r.check = append(r.check, "--model", *model)
	}
	if *stubDir != "" {
		r.check = append(r.check, "--stub-dir", *stubDir)
	}
	if *cacheDir != "" {
		r.check = append(r.check, "--cache-dir", *cacheDir)
	}
	if prior, err := os.ReadFile(*answersPath); err == nil {
		if err := json.Unmarshal(prior, &r.answers); err != nil {
			fmt.Fprintf(stderr, "nomos review: %s: %v\n", *answersPath, err)
			return exitUsage
		}
	}

	r.workDir, err = os.MkdirTemp("", "nomos-review-")
	if err != nil {
		fmt.Fprintf(stderr, "nomos review: %v\n", err)
		return exitError
	}
	defer func() { _ = os.RemoveAll(r.workDir) }()
	r.work = filepath.Join(r.workDir, filepath.Base(spec))
	original := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	r.lines = append([]string(nil), original...)

	r.say("")
	r.say("  %s  %s", r.bold("nomos review"), spec)
	st, code, msg := r.recheck()
	if msg != "" {
		fmt.Fprintf(stderr, "nomos review: %s\n", msg)
		return code
	}
	r.say("  %s", r.dim(r.summary(st)))

	for !r.closed {
		d, q := r.next(st)
		if d == nil && q == nil {
			break
		}
		var changed bool
		if d != nil {
			changed = r.settleDefect(st, d)
		} else {
			changed = r.settleQuestion(st, q)
		}
		if !changed {
			continue
		}
		before := len(st.triage.Defects)
		st, code, msg = r.recheck()
		if msg != "" {
			fmt.Fprintf(stderr, "nomos review: %s\n", msg)
			return code
		}
		r.reportRecheck(st, before, q)
	}

	return r.finish(st, spec, *answersPath, original)
}

// recheck writes the working copy and the current decisions, runs the checker
// twice in-process, and returns what it found. A run that produced no report
// (z3 missing, an unreadable file) is returned as an exit code and a message.
func (r *reviewer) recheck() (reviewState, int, string) {
	var st reviewState
	if err := os.WriteFile(r.work, []byte(strings.Join(r.lines, "\n")+"\n"), 0o600); err != nil {
		return st, exitError, err.Error()
	}
	ansPath := filepath.Join(r.workDir, "answers.json")
	ans, _ := json.Marshal(r.answers)
	if err := os.WriteFile(ansPath, ans, 0o600); err != nil {
		return st, exitError, err.Error()
	}
	base := append([]string{"--format=json", "--color=never", "--interpret=on", "--fail-on-questions=false", "--answers", ansPath}, r.check...)
	run := func(extra ...string) ([]byte, int, string) {
		var out, errb bytes.Buffer
		args := append(append(append([]string(nil), base...), extra...), r.work)
		code := runCheck(args, &out, &errb)
		return out.Bytes(), code, strings.TrimSpace(errb.String())
	}
	var first []string
	if r.noCache {
		first = []string{"--no-cache"}
		r.noCache = false
	}
	// A check that could not verify (z3 missing, an undecided solve) or that
	// read too little of the document to stand behind a verdict ends the
	// session: review must never present such a run as a clean result.
	out, code, errText := run(first...)
	if code == exitError || code == exitCoverageLoss || code == exitUsage {
		return st, code, lastLine(errText, "the check could not produce a verdict")
	}
	if err := json.Unmarshal(out, &st.env); err != nil || len(out) == 0 {
		return st, nonZero(code), lastLine(errText, "the check produced no report")
	}
	out, code, errText = run("--triage")
	if code == exitError || code == exitCoverageLoss || code == exitUsage {
		return st, code, lastLine(errText, "the check could not produce a verdict")
	}
	if err := json.Unmarshal(out, &st.triage); err != nil || len(out) == 0 {
		return st, nonZero(code), lastLine(errText, "the check produced no report")
	}
	return st, exitOK, ""
}

func nonZero(code int) int {
	if code == exitOK {
		return exitError
	}
	return code
}

// lastLine returns the final line of the checker's stderr, which is where it
// states why it stopped; earlier lines are per-paragraph notes.
func lastLine(s, fallback string) string {
	if s == "" {
		return fallback
	}
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimPrefix(s, "nomos check: ")
}

// next picks the next item to settle: proven contradictions first, then open
// questions, each in document order, skipping what the author deferred.
func (r *reviewer) next(st reviewState) (*reviewDefect, *reviewQuestion) {
	for i := range st.triage.Defects {
		if !r.skipped[st.triage.Defects[i].Defect.ID] {
			return &st.triage.Defects[i], nil
		}
	}
	for _, q := range r.openQuestions(st) {
		if !r.skipped[q.ID] {
			q := q
			return nil, &q
		}
	}
	return nil, nil
}

func (r *reviewer) openQuestions(st reviewState) []reviewQuestion {
	var open []reviewQuestion
	for _, q := range st.env.Questions {
		if d := r.answers[q.ID]; d == "confirm" || d == "distinguish" {
			continue
		}
		open = append(open, q)
	}
	sort.SliceStable(open, func(i, j int) bool { return questionLine(open[i]) < questionLine(open[j]) })
	return open
}

func questionLine(q reviewQuestion) int {
	if len(q.Sides) == 0 {
		return 0
	}
	return q.Sides[0].Span.StartLine
}

func (r *reviewer) summary(st reviewState) string {
	checked, unread := 0, 0
	for _, p := range st.env.Paragraphs {
		if p.Verdict == "unverifiable" {
			unread++
		} else {
			checked++
		}
	}
	s := fmt.Sprintf("%s read · %s proven · %s",
		plural(checked, "requirement"), plural(len(st.triage.Defects), "contradiction"), plural(len(r.openQuestions(st)), "open question"))
	if unread > 0 {
		s += fmt.Sprintf(" · %d could not be read", unread)
	}
	return s
}

// settleDefect shows one proven contradiction with its verified fixes and
// applies the author's choice to the working copy. It reports whether the text
// changed.
func (r *reviewer) settleDefect(st reviewState, d *reviewDefect) bool {
	r.rule("contradiction, proven by z3")
	r.say("  These requirements cannot both hold:")
	r.say("")
	r.quote(d.Defect.Spans)
	r.say("")
	for _, l := range r.explain(st, d) {
		r.sayWrapped("  ", l, r.dim)
	}
	r.say("")

	repairs := orderRepairs(d.Repairs)
	if len(repairs) > 0 {
		r.say("  Fixes, each re-checked to remove this conflict without creating another:")
		r.say("")
		for i, rep := range repairs {
			head, after := r.describeRepair(rep)
			r.say("    %s  %s", r.key(fmt.Sprint(i+1)), head)
			if after != "" {
				r.sayWrapped("         ", after, r.dim)
			}
		}
	}
	r.say("    %s  reword a line yourself", r.key("r"))
	r.say("    %s  skip for now    %s  quit", r.key("s"), r.key("q"))
	for {
		a := r.ask("choose")
		switch a {
		case "s", "":
			r.skipped[d.Defect.ID] = true
			return false
		case "q":
			r.closed = true
			return false
		case "r":
			return r.reword(d.Defect.Spans)
		}
		var n int
		if _, err := fmt.Sscanf(a, "%d", &n); err == nil && n >= 1 && n <= len(repairs) {
			return r.applyRepair(repairs[n-1])
		}
		r.say("  %s", r.dim("not one of the choices above"))
	}
}

// orderRepairs lists the narrowest fix first: scope one side, then soften a
// side to "may", then remove a side.
func orderRepairs(rs []reviewRepair) []reviewRepair {
	rank := map[string]int{"scope_antecedent": 0, "weaken_modal": 1, "retract": 2}
	out := make([]reviewRepair, 0, len(rs))
	for _, rep := range rs {
		if rep.Preview != nil && len(rep.Preview.Changes) == 1 {
			out = append(out, rep)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri, iok := rank[out[i].Kind]
		rj, jok := rank[out[j].Kind]
		if !iok {
			ri = len(rank)
		}
		if !jok {
			rj = len(rank)
		}
		return ri < rj
	})
	return out
}

// describeRepair returns a one-line label for a repair and, when the repair
// rewrites a line, the new wording.
func (r *reviewer) describeRepair(rep reviewRepair) (head, after string) {
	c := rep.Preview.Changes[0]
	switch rep.Kind {
	case "retract":
		return fmt.Sprintf("remove line %d", c.StartLine), ""
	case "weaken_modal":
		return fmt.Sprintf("soften line %d to:", c.StartLine), c.After
	case "scope_antecedent":
		return fmt.Sprintf("narrow line %d to:", c.StartLine), c.After
	}
	return fmt.Sprintf("%s, line %d:", strings.ReplaceAll(rep.Kind, "_", " "), c.StartLine), c.After
}

func (r *reviewer) applyRepair(rep reviewRepair) bool {
	c := rep.Preview.Changes[0]
	if c.ChangeKind == "delete" || c.After == "" {
		r.replace(c.StartLine, c.EndLine, nil)
	} else {
		r.replace(c.StartLine, c.EndLine, []string{c.After})
	}
	return true
}

// reword asks for new wording for one of the cited lines.
func (r *reviewer) reword(spans []reviewSpan) bool {
	spans = append([]reviewSpan(nil), spans...)
	sort.Slice(spans, func(i, j int) bool { return spans[i].StartLine < spans[j].StartLine })
	span := spans[0]
	if len(spans) > 1 {
		var nums []string
		for _, s := range spans {
			nums = append(nums, fmt.Sprint(s.StartLine))
		}
		a := r.ask("which line (" + strings.Join(nums, " or ") + ")")
		found := false
		for _, s := range spans {
			if a == fmt.Sprint(s.StartLine) {
				span, found = s, true
			}
		}
		if !found {
			r.say("  %s", r.dim("no change made"))
			return false
		}
	}
	text := r.ask("new wording")
	if text == "" {
		r.say("  %s", r.dim("no change made"))
		return false
	}
	r.replace(span.StartLine, span.EndLine, []string{text})
	return true
}

// replace swaps lines start..end (1-based, inclusive) of the working copy for
// with. Removing a paragraph also removes one blank line next to it.
func (r *reviewer) replace(start, end int, with []string) {
	if start < 1 || end > len(r.lines) || start > end {
		return
	}
	head := append([]string(nil), r.lines[:start-1]...)
	tail := r.lines[end:]
	if len(with) == 0 && len(tail) > 0 && strings.TrimSpace(tail[0]) == "" {
		tail = tail[1:]
	}
	r.changes = append(r.changes, reviewChange{
		before: append([]string(nil), r.lines[start-1:end]...),
		after:  append([]string(nil), with...),
	})
	r.lines = append(append(head, with...), tail...)
}

// settleQuestion shows one open question and records the author's answer. It
// reports whether anything changed (a decision or an edit).
func (r *reviewer) settleQuestion(st reviewState, q *reviewQuestion) bool {
	r.rule("question")
	var spans []reviewSpan
	for _, s := range q.Sides {
		spans = append(spans, s.Span)
	}
	r.quote(spans)
	r.say("")
	yes, no := "yes", "no"
	switch {
	case q.Kind == "interpret_only_if" && len(q.Sides) >= 2:
		r.say("  Line %d says when this must happen. Is that the %s case in which it may?", q.Sides[0].Span.StartLine, r.bold("only"))
		r.say("  %s", r.dim(fmt.Sprintf("If so, %s contradicts it by requiring the same thing in another case.", lineList(spans[1:]))))
		yes, no = "yes, only then", "no, the other case is allowed too"
	case q.Kind == "action_identity" && len(q.Sides) == 2:
		r.say("  Are %q and %q the same act?", asWords(q.Sides[0].Action), asWords(q.Sides[1].Action))
		r.say("  %s", r.dim(fmt.Sprintf("If they are, %s contradict each other.", lineList(spans))))
		yes, no = "yes, the same act", "no, different acts"
	default:
		r.say("  %s", q.Text)
		for _, o := range q.Options {
			switch o.ID {
			case "confirm":
				yes = o.Label
			case "distinguish":
				no = o.Label
			}
		}
	}
	r.say("")
	r.say("    %s  %s", r.key("y"), yes)
	r.say("    %s  %s", r.key("n"), no)
	r.say("    %s  reword a line yourself", r.key("r"))
	r.say("    %s  skip for now    %s  quit", r.key("s"), r.key("q"))
	for {
		switch r.ask("choose") {
		case "y":
			r.answers[q.ID] = "confirm"
			return true
		case "n":
			r.answers[q.ID] = "distinguish"
			r.say("  %s recorded: %s", r.ok("✓"), no)
			return true
		case "r":
			return r.reword(spans)
		case "s", "":
			r.skipped[q.ID] = true
			return false
		case "q":
			r.closed = true
			return false
		default:
			r.say("  %s", r.dim("not one of the choices above"))
		}
	}
}

// reportRecheck says what the last answer did.
func (r *reviewer) reportRecheck(st reviewState, defectsBefore int, q *reviewQuestion) {
	now := len(st.triage.Defects)
	wasQuestion := q != nil
	switch {
	case wasQuestion && r.answers[q.ID] == "confirm" && now <= defectsBefore:
		// The answer is not the authority; the proof is. A "yes" that z3 cannot
		// turn into a contradiction is not recorded, and the question stays open.
		delete(r.answers, q.ID)
		r.skipped[q.ID] = true
		r.say("  %s z3 could not prove a conflict under that reading; the question stays open", r.bad("?"))
	case wasQuestion && now > defectsBefore:
		r.say("  %s under that reading z3 proves a contradiction", r.bad("✗"))
	case !wasQuestion && now < defectsBefore:
		r.say("  %s re-checked: that conflict is gone", r.ok("✓"))
	case !wasQuestion && now >= defectsBefore:
		r.say("  %s re-checked: still contradictory", r.bad("✗"))
	}
	r.say("  %s", r.dim(r.summary(st)))
}

// explain renders each side of a contradiction as the checker read it.
func (r *reviewer) explain(st reviewState, d *reviewDefect) []string {
	lineOf := map[string]int{}
	for _, p := range st.env.Paragraphs {
		lineOf[p.Hash] = p.StartLine
	}
	type side struct {
		line int
		text string
	}
	var sides []side
	for _, c := range d.Defect.Lifted {
		line := 0
		for h, l := range lineOf {
			if constraintInParagraph(c.ID, h) {
				line = l
			}
		}
		verb := map[string]string{"obligation": "requires", "prohibition": "forbids", "permission": "permits"}[c.Kind]
		if verb == "" {
			verb = c.Kind
		}
		what := asWords(c.Action)
		if c.Mandate != nil {
			what = fmt.Sprintf("%s (%s = %s)", what, asWords(c.Mandate.Attribute), asWords(c.Mandate.Value))
		}
		sides = append(sides, side{line, fmt.Sprintf("line %d %s: %s, %s", line, verb, what, conditionText(c))})
	}
	sort.SliceStable(sides, func(i, j int) bool { return sides[i].line < sides[j].line })
	var out []string
	for _, s := range sides {
		out = append(out, s.text)
	}
	return out
}

// constraintInParagraph reports whether a constraint id belongs to the
// paragraph with the given hash. Ids are "<hash>:<n>", or "affirmed:<prefix>:<side>"
// for a constraint materialized from a confirmed question.
func constraintInParagraph(id, hash string) bool {
	if strings.HasPrefix(id, hash+":") {
		return true
	}
	parts := strings.Split(id, ":")
	return len(parts) == 3 && parts[0] == "affirmed" && parts[1] != "" && strings.HasPrefix(hash, parts[1])
}

func conditionText(c reviewConstraint) string {
	conds := append([]reviewCondition(nil), c.WhenAll...)
	if c.When != nil {
		conds = append(conds, *c.When)
	}
	if len(conds) == 0 {
		return "always"
	}
	var parts []string
	for _, w := range conds {
		op := map[string]string{"==": "is", "!=": "is not"}[w.Op]
		if op == "" {
			op = w.Op
		}
		parts = append(parts, fmt.Sprintf("%s %s %s", asWords(w.Variable), op, asWords(w.Value)))
	}
	lead := "when "
	if c.OnlyIf {
		lead = "only when "
	}
	return lead + strings.Join(parts, " and ")
}

// asWords spells a lifted name as the words it is made of, so that
// private_mode reads "private mode" in what the reviewer is shown.
func asWords(name string) string {
	return strings.Join(strings.FieldsFunc(name, func(r rune) bool { return r == '_' }), " ")
}

// finish prints the result and, if anything was decided, offers to write it.
func (r *reviewer) finish(st reviewState, spec, answersPath string, original []string) int {
	r.rule("result")
	defects, open := len(st.triage.Defects), len(r.openQuestions(st))
	code := exitOK
	switch {
	case defects > 0:
		r.say("  %s %s left unresolved", r.bad("✗"), plural(defects, "contradiction"))
		code = exitDefects
	case open > 0:
		r.say("  %s no contradictions, %s still open", r.bad("?"), plural(open, "question"))
		code = exitQuestions
	default:
		r.say("  %s consistent as lifted: no contradictions, no open questions", r.ok("✓"))
	}
	r.say("  %s", r.dim(r.summary(st)))
	for _, p := range st.env.Paragraphs {
		if p.Verdict == "unverifiable" {
			r.say("  %s line %d could not be read (%s), so it is not covered by this result", r.bad("!"), p.StartLine, p.Reason)
		}
	}

	// Keep only decisions that still match a question in the final text; an
	// answer about a line that has since been reworded no longer applies.
	live := map[string]bool{}
	for _, q := range st.env.Questions {
		live[q.ID] = true
	}
	decisions := map[string]string{}
	for id, d := range r.answers {
		if live[id] && d == "distinguish" {
			decisions[id] = d
		}
	}
	changed := strings.Join(original, "\n") != strings.Join(r.lines, "\n")
	if !changed && len(decisions) == 0 {
		r.say("")
		return code
	}
	if changed {
		r.say("")
		r.say("  Changes to %s:", filepath.Base(spec))
		r.diff()
	}
	if len(decisions) > 0 {
		r.say("")
		r.say("  Decisions:")
		for _, q := range st.env.Questions {
			if decisions[q.ID] == "" {
				continue
			}
			var spans []reviewSpan
			for _, s := range q.Sides {
				spans = append(spans, s.Span)
			}
			r.say("    %s  %s", r.dim(q.ID), decisionText(q, spans))
		}
	}
	if r.closed {
		r.say("")
		r.say("  %s", r.dim("nothing written"))
		r.say("")
		return code
	}
	if a := r.ask("write these to disk? (y/n)"); a != "y" {
		r.say("  %s", r.dim("nothing written"))
		r.say("")
		return code
	}
	if changed {
		if err := os.WriteFile(spec, []byte(strings.Join(r.lines, "\n")+"\n"), 0o644); err != nil {
			r.say("  %s %v", r.bad("!"), err)
			return exitError
		}
		r.say("  wrote %s", spec)
	}
	if len(decisions) > 0 {
		b, _ := json.MarshalIndent(decisions, "", "  ")
		if err := os.WriteFile(answersPath, append(b, '\n'), 0o644); err != nil {
			r.say("  %s %v", r.bad("!"), err)
			return exitError
		}
		r.say("  wrote %s", answersPath)
		r.say("")
		r.say("  %s", r.dim("To hold the same decisions in CI:"))
		r.say("  %s", r.dim(fmt.Sprintf("nomos check --interpret=on --answers %s %s", answersPath, spec)))
	}
	r.say("")
	return code
}

func decisionText(q reviewQuestion, spans []reviewSpan) string {
	switch {
	case q.Kind == "interpret_only_if":
		return fmt.Sprintf("line %d: the condition is not exclusive", spans[0].StartLine)
	case q.Kind == "action_identity" && len(q.Sides) == 2:
		return fmt.Sprintf("%s: %q and %q are different acts", lineList(spans), q.Sides[0].Action, q.Sides[1].Action)
	}
	return lineList(spans) + ": no conflict"
}

// diff prints each edit made during the session, old wording then new.
func (r *reviewer) diff() {
	for i, c := range r.changes {
		if i > 0 {
			r.say("")
		}
		for _, l := range c.before {
			r.sayHanging("    - ", l, r.bad)
		}
		for _, l := range c.after {
			r.sayHanging("    + ", l, r.ok)
		}
	}
}

// sayHanging prints s wrapped, with lead on the first line and matching
// indentation on the rest.
func (r *reviewer) sayHanging(lead, s string, paint func(string) string) {
	for i, part := range wrap(s, reviewWidth-len(lead)) {
		if i > 0 {
			lead = strings.Repeat(" ", len(lead))
		}
		r.say("%s", paint(lead+part))
	}
}

// quote prints the cited lines of the working copy with their line numbers.
func (r *reviewer) quote(spans []reviewSpan) {
	spans = append([]reviewSpan(nil), spans...)
	sort.Slice(spans, func(i, j int) bool { return spans[i].StartLine < spans[j].StartLine })
	for _, s := range spans {
		for n := s.StartLine; n <= s.EndLine && n >= 1 && n <= len(r.lines); n++ {
			for i, part := range wrap(r.lines[n-1], reviewWidth-9) {
				gutter := "     │"
				if i == 0 {
					gutter = fmt.Sprintf("%4d │", n)
				}
				r.say("  %s %s", r.dim(gutter), part)
			}
		}
	}
}

// reviewWidth is the column the session's text is wrapped to.
const reviewWidth = 96

// wrap breaks s into lines of at most width columns at spaces.
func wrap(s string, width int) []string {
	var out []string
	line := ""
	for _, w := range strings.Fields(s) {
		if line != "" && len([]rune(line))+1+len([]rune(w)) > width {
			out = append(out, line)
			line = w
			continue
		}
		if line != "" {
			line += " "
		}
		line += w
	}
	return append(out, line)
}

// sayWrapped prints s wrapped, every line indented by indent.
func (r *reviewer) sayWrapped(indent, s string, paint func(string) string) {
	for _, part := range wrap(s, reviewWidth-len(indent)) {
		r.say("%s%s", indent, paint(part))
	}
}

func lineList(spans []reviewSpan) string {
	var nums []string
	for _, s := range spans {
		nums = append(nums, fmt.Sprint(s.StartLine))
	}
	if len(nums) == 1 {
		return "line " + nums[0]
	}
	return "lines " + strings.Join(nums[:len(nums)-1], ", ") + " and " + nums[len(nums)-1]
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// ask prints a prompt and reads one line. At end of input it marks the session
// closed and returns "", which every menu treats as "skip".
func (r *reviewer) ask(prompt string) string {
	fmt.Fprintf(r.out, "\n  %s %s ", prompt, r.bold("▸"))
	line, err := r.in.ReadString('\n')
	if err != nil && line == "" {
		r.closed = true
		fmt.Fprintln(r.out)
		return ""
	}
	line = strings.TrimSpace(line)
	if r.echo {
		fmt.Fprintln(r.out, line)
	}
	return line
}

func (r *reviewer) say(format string, a ...any) {
	fmt.Fprintf(r.out, format+"\n", a...)
}

func (r *reviewer) rule(title string) {
	r.say("")
	r.say("  %s", r.paint("36", "── "+title+" "+strings.Repeat("─", max(4, 60-len(title)))))
	r.say("")
}

func (r *reviewer) paint(code, s string) string {
	if !r.color {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (r *reviewer) bold(s string) string { return r.paint("1", s) }
func (r *reviewer) dim(s string) string  { return r.paint("2", s) }
func (r *reviewer) ok(s string) string   { return r.paint("32", s) }
func (r *reviewer) bad(s string) string  { return r.paint("31", s) }
func (r *reviewer) key(s string) string  { return r.paint("1;33", s) }

// isTerminal reports whether f is an interactive terminal.
func isTerminal(f any) bool {
	file, ok := f.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
