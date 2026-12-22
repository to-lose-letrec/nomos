package conflation

import (
	"math"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// EMPIRICAL SEPARATION (the crux). The detector's whole value rests on the
// Jaccard threshold cleanly dividing the two canonical cases. Measured below
// with the package's own tokenizer (stopwords dropped: a/an/the/to/of/is/are/
// shall/must/will/when):
//
//	(a) conflation  "...token is valid, forward the request."
//	                "...token is expired, reject the request."
//	    content tokens {token,valid,gateway,forward,request} vs
//	                   {token,expired,gateway,reject,request}
//	    inter={token,gateway,request}=3, union=7 -> Jaccard = 3/7 ≈ 0.4286
//
//	(b) genuine     "...controller shall hold all signals red."
//	                "...controller shall not hold all signals red."
//	    differs only by "not": inter=8, union=9 -> Jaccard = 8/9 ≈ 0.8889
//
// 0.43 and 0.89 straddle the const threshold 0.5 with a wide margin, so 0.5
// separates them cleanly and needed no tuning. TestThresholdSeparates asserts
// these numbers so a future tokenizer/stopword change that erodes the margin
// fails loudly here rather than silently mis-flagging in production.

// makeContradiction builds a synthetic two-paragraph contradiction defect:
// each paragraph contributes one constraint, both lifted to the SAME action +
// antecedent (the collapse) with opposing deontics.
func makeContradiction(t *testing.T, p1Text, p2Text, action string, when *dsl.Condition) (dsl.Document, []defect.Defect) {
	t.Helper()
	doc := dsl.Document{
		SchemaVersion: dsl.SchemaVersion,
		Paragraphs: []dsl.Paragraph{
			{
				Hash: "h1", Text: p1Text,
				Constraints: []dsl.Constraint{{
					ID: "c1", Kind: dsl.KindObligation,
					Actor: "gateway", Action: action, When: when,
				}},
			},
			{
				Hash: "h2", Text: p2Text,
				Constraints: []dsl.Constraint{{
					ID: "c2", Kind: dsl.KindProhibition,
					Actor: "gateway", Action: action, When: when,
				}},
			},
		},
	}
	defects := []defect.Defect{{
		Kind:            defect.KindContradiction,
		ParagraphHashes: []string{"h1", "h2"},
		ConstraintIDs:   []string{"c1", "c2"},
		Explanation:     "synthetic",
	}}
	return doc, defects
}

func TestFlag_ConflationDivergentProse(t *testing.T) {
	// (a) Divergent prose collapsed onto one (action, when) -> suspected.
	doc, defects := makeContradiction(t,
		"When a token is valid, the gateway shall forward the request.",
		"When a token is expired, the gateway shall reject the request.",
		"handle request",
		&dsl.Condition{Variable: "token_state", Op: dsl.OpEq, Value: "present"},
	)
	out := Flag(doc, defects)
	if out[0].Conflation != defect.ConflationSuspected {
		t.Fatalf("expected ConflationSuspected, got %q (reason %q)", out[0].Conflation, out[0].ConflationReason)
	}
	if out[0].ConflationReason == "" {
		t.Fatal("expected a non-empty ConflationReason")
	}
}

func TestFlag_GenuineContradictionNearIdenticalProse(t *testing.T) {
	// (b) Near-identical prose, genuine "X" vs "not X" -> NOT suspected.
	doc, defects := makeContradiction(t,
		"When emergency mode is active, the controller shall hold all signals red.",
		"When emergency mode is active, the controller shall not hold all signals red.",
		"hold signals red",
		&dsl.Condition{Variable: "emergency_mode", Op: dsl.OpEq, Value: "active"},
	)
	out := Flag(doc, defects)
	if out[0].Conflation != "" {
		t.Fatalf("expected unflagged, got %q (reason %q)", out[0].Conflation, out[0].ConflationReason)
	}
}

func TestFlag_DifferentActionNoCollapse(t *testing.T) {
	// (c) Actions differ -> no identical-(action,when) collapse -> not suspected,
	// regardless of how divergent the prose is.
	doc := dsl.Document{
		Paragraphs: []dsl.Paragraph{
			{
				Hash: "h1", Text: "When the lock is held, the worker shall write the log.",
				Constraints: []dsl.Constraint{{
					ID: "c1", Kind: dsl.KindObligation, Actor: "worker", Action: "write log",
					When: &dsl.Condition{Variable: "lock", Op: dsl.OpEq, Value: "held"},
				}},
			},
			{
				Hash: "h2", Text: "When the queue is empty, the worker shall sleep until woken.",
				Constraints: []dsl.Constraint{{
					ID: "c2", Kind: dsl.KindMutualExclusion, Actor: "worker", Action: "enter critical section",
					When: &dsl.Condition{Variable: "lock", Op: dsl.OpEq, Value: "held"},
				}},
			},
		},
	}
	defects := []defect.Defect{{
		Kind:          defect.KindContradiction,
		ConstraintIDs: []string{"c1", "c2"},
	}}
	out := Flag(doc, defects)
	if out[0].Conflation != "" {
		t.Fatalf("different actions must not be flagged, got %q", out[0].Conflation)
	}
}

func TestFlag_LeavesNonContradictionsUntouched(t *testing.T) {
	defects := []defect.Defect{{Kind: defect.KindGap, ConstraintIDs: []string{"c1"}}}
	out := Flag(dsl.Document{}, defects)
	if out[0].Conflation != "" {
		t.Fatalf("gap defect must pass through unflagged, got %q", out[0].Conflation)
	}
}

func TestThresholdSeparates(t *testing.T) {
	const eps = 1e-9

	aDivergent := jaccard(
		tokenize("When a token is valid, the gateway shall forward the request."),
		tokenize("When a token is expired, the gateway shall reject the request."),
	)
	bGenuine := jaccard(
		tokenize("When emergency mode is active, the controller shall hold all signals red."),
		tokenize("When emergency mode is active, the controller shall not hold all signals red."),
	)

	if math.Abs(aDivergent-3.0/7.0) > eps {
		t.Errorf("case (a) Jaccard = %.4f, expected 3/7 ≈ 0.4286", aDivergent)
	}
	if math.Abs(bGenuine-8.0/9.0) > eps {
		t.Errorf("case (b) Jaccard = %.4f, expected 8/9 ≈ 0.8889", bGenuine)
	}
	if !(aDivergent < jaccardThreshold && bGenuine >= jaccardThreshold) {
		t.Fatalf("threshold %.2f does not separate: (a)=%.4f (b)=%.4f", jaccardThreshold, aDivergent, bGenuine)
	}
}

func TestJaccard(t *testing.T) {
	cases := []struct {
		name string
		a, b []string
		want float64
	}{
		{"identical", []string{"x", "y"}, []string{"x", "y"}, 1.0},
		{"disjoint", []string{"x", "y"}, []string{"p", "q"}, 0.0},
		{"half", []string{"x", "y"}, []string{"y", "z"}, 1.0 / 3.0}, // inter=1,union=3
		{"both empty", nil, nil, 1.0},
		{"one empty", []string{"x"}, nil, 0.0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := jaccard(set(tc.a), set(tc.b))
			if math.Abs(got-tc.want) > 1e-9 {
				t.Errorf("jaccard(%v,%v) = %.4f, want %.4f", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

func set(xs []string) map[string]bool {
	m := map[string]bool{}
	for _, x := range xs {
		m[x] = true
	}
	return m
}
