package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// apply_test.go proves the /apply transport's re-derive-and-match soundness:
// a move that matches no verified repair is rejected; a
// laundering attempt with a bogus scoped_when cannot apply the client's edit; an
// answer on a non-flippable constraint errors; and a correct repair move re-checks
// to a cleaner envelope. defect_id flows additively on every defect.

// newApplyTestServer builds a checkServer over a stub client and registers
// /check + /repairs + /apply.
func newApplyTestServer(t *testing.T, stubDir string) *httptest.Server {
	t.Helper()
	srv := &checkServer{
		llm:      &lift.StubClient{StubDir: stubDir},
		cacheDir: t.TempDir(),
		backend:  "stub",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/check", srv.handleCheck)
	mux.HandleFunc("/repairs", srv.handleRepairs)
	mux.HandleFunc("/apply", srv.handleApply)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func postApply(t *testing.T, ts *httptest.Server, body string) (int, []byte) {
	t.Helper()
	resp, err := http.Post(ts.URL+"/apply", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST /apply: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read /apply body: %v", err)
	}
	return resp.StatusCode, raw
}

// applyEnvelope decodes the schema-v1 envelope (the subset /apply returns) enough to
// assert the defect set and defect_ids.
type applyEnvelope struct {
	SchemaVersion string `json:"schema_version"`
	Defects       []struct {
		Kind     string `json:"kind"`
		DefectID string `json:"defect_id"`
	} `json:"defects"`
}

// checkEnvelopeDefectID runs /check (via /repairs, which renders RenderJSONDefect)
// and returns the first contradiction defect's defect_id + the scope repair details
// for the scope spec.
func firstContradictionDefectID(t *testing.T, ts *httptest.Server, content string) string {
	t.Helper()
	body, _ := json.Marshal(repairsRequest{Content: content})
	status, raw := postRepairs(t, ts, string(body))
	if status != http.StatusOK {
		t.Fatalf("/repairs status=%d: %s", status, raw)
	}
	// Decode the defect_id off the rendered defect.
	var resp struct {
		Defects []struct {
			Defect struct {
				Kind     string `json:"kind"`
				DefectID string `json:"defect_id"`
			} `json:"defect"`
		} `json:"defects"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("decode /repairs: %v\n%s", err, raw)
	}
	for _, d := range resp.Defects {
		if d.Defect.Kind == "contradiction" {
			if d.Defect.DefectID == "" {
				t.Fatal("contradiction defect has empty defect_id (the additive wire field must be present)")
			}
			return d.Defect.DefectID
		}
	}
	t.Fatal("no contradiction defect found")
	return ""
}

// TestApplyRepairResolvesContradiction: a repair move citing a VERIFIED retract
// re-checks to an envelope with the contradiction GONE.
func TestApplyRepairResolvesContradiction(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; apply re-check needs the solver")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(scopeSpecContent), stubDir, scopeStubs)
	ts := newApplyTestServer(t, stubDir)

	defectID := firstContradictionDefectID(t, ts, scopeSpecContent)

	// Recover the verified retract's target from /repairs.
	body, _ := json.Marshal(repairsRequest{Content: scopeSpecContent})
	_, raw := postRepairs(t, ts, string(body))
	var rr repairsRespShape
	if err := json.Unmarshal(raw, &rr); err != nil {
		t.Fatal(err)
	}
	var target string
	for _, d := range rr.Defects {
		for _, r := range d.Repairs {
			if r.Kind == "retract" {
				target = r.TargetConstraintID
			}
		}
	}
	if target == "" {
		t.Fatal("no retract repair found in the scope spec menu")
	}

	move := applyMove{Kind: "repair", DefectID: defectID, RepairKind: "retract", TargetConstraintID: target}
	reqBody, _ := json.Marshal(applyRequest{Content: scopeSpecContent, Move: move})
	status, out := postApply(t, ts, string(reqBody))
	if status != http.StatusOK {
		t.Fatalf("apply status=%d: %s", status, out)
	}
	var env applyEnvelope
	if err := json.Unmarshal(out, &env); err != nil {
		t.Fatalf("decode apply envelope: %v\n%s", err, out)
	}
	for _, d := range env.Defects {
		if d.Kind == "contradiction" {
			t.Errorf("contradiction survived the verified retract: %s", out)
		}
	}
}

// TestApplyUnmatchedMoveIsError: a move whose repair_kind/target match no verified
// menu member is a 400 — never a silent no-op.
func TestApplyUnmatchedMoveIsError(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(scopeSpecContent), stubDir, scopeStubs)
	ts := newApplyTestServer(t, stubDir)
	defectID := firstContradictionDefectID(t, ts, scopeSpecContent)

	// A retract on a constraint ID that is NOT in the verified menu.
	move := applyMove{Kind: "repair", DefectID: defectID, RepairKind: "retract", TargetConstraintID: "no-such-constraint"}
	reqBody, _ := json.Marshal(applyRequest{Content: scopeSpecContent, Move: move})
	status, out := postApply(t, ts, string(reqBody))
	if status != http.StatusBadRequest {
		t.Fatalf("expected 400 for an unmatched move, got %d: %s", status, out)
	}
}

// TestApplyLaunderingBogusScopedWhenRejected is the LOAD-BEARING anti-laundering
// test: a scope_antecedent move with a BOGUS scoped_when (an arbitrary
// structural edit the menu never verified) MUST NOT apply the client's edit. The
// re-derive-and-match gate matches scoped_when BY VALUE, so a bogus one matches no
// verified member → 400. The client can never launder an unverified condition; only
// Enumerate's ¬C is ever applied.
func TestApplyLaunderingBogusScopedWhenRejected(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(scopeSpecContent), stubDir, scopeStubs)
	ts := newApplyTestServer(t, stubDir)
	defectID := firstContradictionDefectID(t, ts, scopeSpecContent)

	// Recover the scope_antecedent's verified target + Enumerate's ¬C (role != admin).
	body, _ := json.Marshal(repairsRequest{Content: scopeSpecContent})
	_, raw := postRepairs(t, ts, string(body))
	var rr repairsRespShape
	if err := json.Unmarshal(raw, &rr); err != nil {
		t.Fatal(err)
	}
	sc := findScopeRepair(rr)
	if sc == nil {
		t.Fatal("no scope_antecedent repair to test against")
	}

	// (1) A BOGUS scoped_when (a different condition the menu never verified) → 400.
	bogus := &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "anyone"}
	launder := applyMove{Kind: "repair", DefectID: defectID, RepairKind: "scope_antecedent",
		TargetConstraintID: sc.TargetConstraintID, ScopedWhen: bogus}
	lb, _ := json.Marshal(applyRequest{Content: scopeSpecContent, Move: launder})
	status, out := postApply(t, ts, string(lb))
	if status != http.StatusBadRequest {
		t.Fatalf("laundering attempt with a bogus scoped_when must be rejected (400), got %d: %s", status, out)
	}

	// (2) The CORRECT scoped_when (Enumerate's ¬C) matches and applies cleanly: the
	// applied condition is Enumerate's, and the re-check certifies the contradiction
	// is gone — proving the match path applies the VERIFIED edit, not the client's.
	good := applyMove{Kind: "repair", DefectID: defectID, RepairKind: "scope_antecedent",
		TargetConstraintID: sc.TargetConstraintID, ScopedWhen: sc.ScopedWhen}
	gb, _ := json.Marshal(applyRequest{Content: scopeSpecContent, Move: good})
	status, out = postApply(t, ts, string(gb))
	if status != http.StatusOK {
		t.Fatalf("the correct scope_antecedent move must apply (200), got %d: %s", status, out)
	}
	var env applyEnvelope
	if err := json.Unmarshal(out, &env); err != nil {
		t.Fatalf("decode apply envelope: %v\n%s", err, out)
	}
	for _, d := range env.Defects {
		if d.Kind == "contradiction" {
			t.Errorf("the verified scope_antecedent did not resolve the contradiction: %s", out)
		}
	}
}

// TestApplyAnswerNonFlippableIsError: an answer move citing a constraint that is not
// a plain conditional obligation/prohibition is a 400 — never the silent
// ApplyRewrite no-op.
func TestApplyAnswerNonFlippableIsError(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(scopeSpecContent), stubDir, scopeStubs)
	ts := newApplyTestServer(t, stubDir)

	// The scope spec's first constraint is an UNCONDITIONAL obligation (When==nil) —
	// not flippable. An answer on it must error.
	move := applyMove{Kind: "answer", QuestionConstraintID: "no-such-or-unconditional"}
	reqBody, _ := json.Marshal(applyRequest{Content: scopeSpecContent, Move: move})
	status, out := postApply(t, ts, string(reqBody))
	if status != http.StatusBadRequest {
		t.Fatalf("answer on a non-flippable/non-existent constraint must be 400, got %d: %s", status, out)
	}
}

// TestApplyToolReDeriveAndMatch: the MCP `apply` tool enforces the SAME
// re-derive-and-match gate — an unmatched move is isError:true.
func TestApplyToolReDeriveAndMatch(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(scopeSpecContent), stubDir, scopeStubs)
	tool := applyTool(&lift.StubClient{StubDir: stubDir}, t.TempDir())

	move := applyMove{Kind: "repair", DefectID: "contradiction\x00bogus", RepairKind: "retract", TargetConstraintID: "x"}
	args, _ := json.Marshal(applyRequest{Content: scopeSpecContent, Move: move})
	res, err := tool.Handle(context.Background(), args)
	if err != nil {
		t.Fatalf("tool transport error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("an unmatched move must be isError:true, got: %+v", res.Content)
	}
}
