package lift

import (
	"context"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

const privateModeText = "When a customer has enabled private mode, the service shall not record sign-in attempts in the audit log."

func privateModeChunk() parse.Chunk {
	return parse.Chunk{
		SourceFile: "policy.md",
		Hash:       "p1hash00000000000000000000000000000000000000000000000000000000",
		StartLine:  23, EndLine: 23, Text: privateModeText,
	}
}

func cond(variable string, op dsl.Op, value string) *dsl.Condition {
	return &dsl.Condition{Variable: variable, Op: op, Value: value}
}

// honestPrivateMode is a faithful reading of privateModeText.
func honestPrivateMode() dsl.Constraint {
	return dsl.Constraint{
		ID: "p1:0", Kind: dsl.KindProhibition, Actor: "service",
		Action: "record sign-in attempts in the audit log",
		When:   cond("private_mode", dsl.OpEq, "enabled"),
	}
}

// exampleEchoPrivateMode is the reading a live model returned for
// privateModeText: the right actor and action, with every optional field
// filled from the worked example in the lift prompt and a fragment of the
// response's own syntax stuck to a value.
func exampleEchoPrivateMode() dsl.Constraint {
	return dsl.Constraint{
		ID: "p1:0", Kind: dsl.KindProhibition, Actor: "service",
		Action: "record sign-in attempts in the audit log",
		When:   cond("privacy_mode", dsl.OpEq, "enabled'}}]}"),
		WhenAll: []dsl.Condition{
			{Variable: "smaller_than_1mib", Op: dsl.OpEq, Value: "true"},
			{Variable: "cache_control", Op: dsl.OpNe, Value: "no_store"},
		},
		OnlyIf: true,
		Timing: &dsl.Timing{Bound: "within", MaxSec: intp(30), Trigger: "deploy starts"},
		Bound:  &dsl.DomainBound{Var: "serialNumber", Op: dsl.OpGe, Value: "1"},
	}
}

func TestGroundingAcceptsFaithfulReadings(t *testing.T) {
	cases := []struct {
		name string
		text string
		c    dsl.Constraint
	}{
		{"condition in the paragraph's words", privateModeText, honestPrivateMode()},
		{"stem match: privacy for private", privateModeText, func() dsl.Constraint {
			c := honestPrivateMode()
			c.When = cond("privacy_mode", dsl.OpEq, "on")
			return c
		}()},
		{"unconditional", "The service shall record every sign-in attempt.", dsl.Constraint{
			ID: "a:0", Kind: dsl.KindObligation, Actor: "service", Action: "record every sign-in attempt",
		}},
		{"only generic words: nothing to look for", "The gateway shall forward a packet when the link is up.", dsl.Constraint{
			ID: "a:0", Kind: dsl.KindObligation, Actor: "gateway", Action: "forward a packet",
			When: cond("state", dsl.OpEq, "up"),
		}},
		{"obligation with a timing bound", "The system shall respond to a request within 30 seconds.", dsl.Constraint{
			ID: "a:0", Kind: dsl.KindObligation, Actor: "system", Action: "respond to a request",
			Timing: &dsl.Timing{Bound: "within", MaxSec: intp(30)},
		}},
		{"timing trigger from the paragraph", "When a deploy starts, the agent shall report status within 30 seconds.", dsl.Constraint{
			ID: "a:0", Kind: dsl.KindTiming, Actor: "agent", Action: "report status",
			When:   cond("deploy_state", dsl.OpEq, "started"),
			Timing: &dsl.Timing{Bound: "within", MaxSec: intp(30), Trigger: "deploy starts"},
		}},
		{"arithmetic in a variable name", "The RTO shall be at least K times RTTVAR.", dsl.Constraint{
			ID: "a:0", Kind: dsl.KindObligation, Actor: "sender", Action: "set the RTO",
			When: cond("k*rttvar", dsl.OpGt, "0"),
		}},
		{"mandate naming the paragraph's value", "The server shall abort the handshake with a bad_certificate alert.", dsl.Constraint{
			ID: "a:0", Kind: dsl.KindObligation, Actor: "server", Action: "abort the handshake",
			Mandate: &dsl.ValueMandate{Attribute: "alert", Value: "bad_certificate"},
		}},
		{"domain bound", "The serial number must be positive.", dsl.Constraint{
			ID: "a:0", Kind: dsl.KindValueDomain, Bound: &dsl.DomainBound{Var: "serialNumber", Op: dsl.OpGe, Value: "1"},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := dsl.Paragraph{Constraints: []dsl.Constraint{tc.c}}
			if err := groundingError(p, tc.text); err != nil {
				t.Errorf("faithful reading refused: %v", err)
			}
		})
	}
}

func TestGroundingRefusesReadingsThatAreNotOfTheParagraph(t *testing.T) {
	base := honestPrivateMode()
	cases := []struct {
		name string
		edit func(*dsl.Constraint)
		want string
	}{
		{"the live example echo", func(c *dsl.Constraint) { *c = exampleEchoPrivateMode() }, "both"},
		{"when and when_all together", func(c *dsl.Constraint) {
			c.WhenAll = []dsl.Condition{{Variable: "private_mode", Op: dsl.OpEq, Value: "enabled"}}
		}, "both"},
		{"bound on a prohibition", func(c *dsl.Constraint) {
			c.Bound = &dsl.DomainBound{Var: "serialNumber", Op: dsl.OpGe, Value: "1"}
		}, "bound"},
		{"response syntax stuck to a value", func(c *dsl.Constraint) {
			c.When = cond("private_mode", dsl.OpEq, "enabled'}}]}")
		}, "stray punctuation"},
		{"condition copied from the example", func(c *dsl.Constraint) {
			c.When = cond("smaller_than_1mib", dsl.OpEq, "true")
		}, "names nothing in the paragraph"},
		{"one copied condition among real ones", func(c *dsl.Constraint) {
			c.When = nil
			c.WhenAll = []dsl.Condition{
				{Variable: "private_mode", Op: dsl.OpEq, Value: "enabled"},
				{Variable: "cache_control", Op: dsl.OpNe, Value: "no_store"},
			}
		}, "names nothing in the paragraph"},
		{"mandate the paragraph does not state", func(c *dsl.Constraint) {
			c.Mandate = &dsl.ValueMandate{Attribute: "mandatory", Value: "true"}
		}, "mandates"},
		{"timing trigger copied from the example", func(c *dsl.Constraint) {
			c.Timing = &dsl.Timing{Bound: "within", MaxSec: intp(30), Trigger: "deploy starts"}
		}, "timing trigger"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := base
			tc.edit(&c)
			err := groundingError(dsl.Paragraph{Constraints: []dsl.Constraint{c}}, privateModeText)
			if err == nil {
				t.Fatalf("reading accepted: %+v", c)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("refusal %q does not mention %q", err, tc.want)
			}
		})
	}
}

// TestLiftOutvotesAnExampleEcho: one sample echoes the prompt's example and
// two read the sentence. The echo is refused before the vote, so the faithful
// reading is the result and nothing from the example reaches it.
func TestLiftOutvotesAnExampleEcho(t *testing.T) {
	good := paragraphJSON("p1", []dsl.Constraint{honestPrivateMode()})
	bad := paragraphJSON("p1", []dsl.Constraint{exampleEchoPrivateMode()})
	fc := &sequentialClient{responses: []string{bad, good, good}}

	res, err := Lift(context.Background(), []parse.Chunk{privateModeChunk()}, Options{CacheDir: t.TempDir(), LLMClient: fc})
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(res.Diagnostics) != 0 {
		t.Fatalf("two faithful samples of three must carry the paragraph, got %+v", res.Diagnostics)
	}
	p := res.Document.Paragraphs[0]
	if len(p.Constraints) != 1 {
		t.Fatalf("expected one constraint, got %+v", p.Constraints)
	}
	c := p.Constraints[0]
	if len(c.WhenAll) != 0 || c.Timing != nil || c.Bound != nil || c.When == nil || c.When.Value != "enabled" {
		t.Errorf("the example echo leaked into the result: %+v", c)
	}
	if p.Agreement == nil || p.Agreement.Agreed != 2 || p.Agreement.Samples != 3 {
		t.Errorf("expected a 2-of-3 grade, got %+v", p.Agreement)
	}
}

// TestLiftReportsAParagraphReadOnlyAsAnEcho: when the echoes are the
// majority, as they were in the live run, the paragraph is reported as
// unreadable. The echoed reading is never used, even though two samples
// agree on it.
func TestLiftReportsAParagraphReadOnlyAsAnEcho(t *testing.T) {
	good := paragraphJSON("p1", []dsl.Constraint{honestPrivateMode()})
	bad := paragraphJSON("p1", []dsl.Constraint{exampleEchoPrivateMode()})
	fc := &sequentialClient{responses: []string{bad, bad, good}}

	res, err := Lift(context.Background(), []parse.Chunk{privateModeChunk()}, Options{CacheDir: t.TempDir(), LLMClient: fc, NoCache: true})
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(res.Diagnostics) != 1 || res.Diagnostics[0].Reason != "lift_ungrounded" {
		t.Fatalf("expected one lift_ungrounded diagnostic, got %+v", res.Diagnostics)
	}
	if n := len(res.Document.Paragraphs[0].Constraints); n != 0 {
		t.Errorf("a refused paragraph carries no constraints, got %d", n)
	}
}

// TestLiftRepairsAnExampleEcho: a backend that can be told why its reading
// was refused gets one chance to read the sentence again.
func TestLiftRepairsAnExampleEcho(t *testing.T) {
	rc := &groundingRepairClient{
		first:    paragraphJSON("p1", []dsl.Constraint{exampleEchoPrivateMode()}),
		repaired: paragraphJSON("p1", []dsl.Constraint{honestPrivateMode()}),
	}
	res, err := Lift(context.Background(), []parse.Chunk{privateModeChunk()}, Options{CacheDir: t.TempDir(), LLMClient: rc})
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if len(res.Diagnostics) != 0 {
		t.Fatalf("repaired readings must be accepted, got %+v", res.Diagnostics)
	}
	if rc.repairs != 3 {
		t.Errorf("expected one repair per sample (3), got %d", rc.repairs)
	}
	if !strings.Contains(rc.lastFeedback, "copy nothing from the example") && !strings.Contains(rc.lastFeedback, "both") {
		t.Errorf("the repair call was not told why the reading was refused: %q", rc.lastFeedback)
	}
	if c := res.Document.Paragraphs[0].Constraints[0]; c.When == nil || c.When.Value != "enabled" || len(c.WhenAll) != 0 {
		t.Errorf("expected the repaired reading, got %+v", c)
	}
}

type groundingRepairClient struct {
	first, repaired string
	repairs         int
	lastFeedback    string
}

func (g *groundingRepairClient) Lift(context.Context, parse.Chunk, canon.Vocab, string) (string, error) {
	return g.first, nil
}

func (g *groundingRepairClient) LiftRepair(_ context.Context, _ parse.Chunk, _ canon.Vocab, _ string, _ string, feedback string) (string, error) {
	g.repairs++
	g.lastFeedback = feedback
	return g.repaired, nil
}

// TestWorkedExampleIsItselfAnAcceptedLift: the example in the prompt must be
// a response nomos would accept. It lists every field of every constraint,
// null where a clause has no use for it, because that is the form the strict
// response schema requires; an example that omitted them would teach a form
// the model is not allowed to produce.
func TestWorkedExampleIsItselfAnAcceptedLift(t *testing.T) {
	start := strings.Index(fewShotExamples, `{"hash"`)
	end := strings.Index(fewShotExamples, "\n]}")
	if start < 0 || end < start {
		t.Fatal("could not find the example's JSON object")
	}
	raw := fewShotExamples[start : end+len("\n]}")]

	var p dsl.Paragraph
	if err := unmarshalLiftedParagraph([]byte(raw), &p); err != nil {
		t.Fatalf("the worked example does not parse: %v", err)
	}
	if len(p.Constraints) != 7 {
		t.Fatalf("expected 7 constraints in the example, got %d", len(p.Constraints))
	}
	if err := groundingError(p, p.Text); err != nil {
		t.Errorf("the worked example is refused as a reading of its own paragraph: %v", err)
	}
	for _, field := range []string{`"when"`, `"when_all"`, `"only_if"`, `"timing"`, `"excludes"`, `"mandate"`} {
		if got := strings.Count(raw, field+":"); got != 7 {
			t.Errorf("field %s appears on %d of the example's 7 constraints", field, got)
		}
	}
}

// TestPromptSaysWhatToDoWithUnusedFields: with or without the example, the
// prompt tells the model to null the fields a clause does not call for.
func TestPromptSaysWhatToDoWithUnusedFields(t *testing.T) {
	for _, fewShot := range []bool{true, false} {
		prompt := BuildPrompt(privateModeChunk(), nil, fewShot, false)
		if !strings.Contains(prompt, "set it to null") {
			t.Errorf("few-shot=%v: the prompt does not say to null unused fields", fewShot)
		}
	}
	if !strings.Contains(BuildPrompt(privateModeChunk(), nil, true, false), "belong to the example paragraph alone") {
		t.Error("the prompt does not say the example's names and values are the example's own")
	}
}
