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

// scopeSpecContent lifts to an UNCONDITIONAL obligation(accept) (para 1) and a
// CONDITIONAL prohibition(accept) when role==admin (para 2): the clean
// unconditional-vs-conditional split the scope_antecedent repair targets.
const scopeSpecContent = "# Access\n\nThe server shall accept the request.\n\nWhen the role is admin, the server shall not accept the request.\n"

var scopeStubs = map[string]liftFixture{
	"The server shall accept the request.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindObligation, Actor: "the server", Action: "accept the request"},
		},
	},
	"When the role is admin, the server shall not accept the request.": {
		Constraints: []dsl.Constraint{
			{Kind: dsl.KindProhibition, Actor: "the server", Action: "accept the request",
				When: &dsl.Condition{Variable: "role", Op: dsl.OpEq, Value: "admin"}},
		},
	},
}

// findScopeRepair returns the first scope_antecedent repair across all defect
// menus, or nil.
func findScopeRepair(resp repairsRespShape) *struct {
	Kind               string         `json:"kind"`
	TargetConstraintID string         `json:"target_constraint_id"`
	ParagraphHash      string         `json:"paragraph_hash"`
	StartLine          int            `json:"start_line"`
	EndLine            int            `json:"end_line"`
	Description        string         `json:"description"`
	Verified           bool           `json:"verified"`
	ScopedWhen         *dsl.Condition `json:"scoped_when"`
} {
	for di := range resp.Defects {
		for ri := range resp.Defects[di].Repairs {
			if resp.Defects[di].Repairs[ri].Kind == "scope_antecedent" {
				return &resp.Defects[di].Repairs[ri]
			}
		}
	}
	return nil
}

// TestRepairsScopeAntecedentRendersHTTP: the new scope_antecedent kind renders
// over POST /repairs with its scoped_when structural payload (¬C = role != admin)
// and verified:true — the string-threaded kind reaches the wire with no enum gate.
func TestRepairsScopeAntecedentRendersHTTP(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; repair verification requires the solver")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(scopeSpecContent), stubDir, scopeStubs)
	ts := newRepairsTestServer(t, stubDir)

	body, _ := json.Marshal(repairsRequest{Content: scopeSpecContent})
	status, raw := postRepairs(t, ts, string(body))
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200\nbody: %s", status, raw)
	}
	var resp repairsRespShape
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("response not valid repairs JSON: %v\nbody: %s", err, raw)
	}

	sc := findScopeRepair(resp)
	if sc == nil {
		t.Fatalf("scope_antecedent not rendered over /repairs: %s", raw)
	}
	if !sc.Verified {
		t.Errorf("rendered scope_antecedent must be verified:true: %+v", sc)
	}
	if sc.ScopedWhen == nil {
		t.Fatalf("scope_antecedent must carry the scoped_when payload over the wire: %s", raw)
	}
	want := dsl.Condition{Variable: "role", Op: dsl.OpNe, Value: "admin"}
	if *sc.ScopedWhen != want {
		t.Errorf("scoped_when = %+v, want %+v (¬C)", *sc.ScopedWhen, want)
	}
	// retract+weaken still rendered (no regression).
	if !hasRepairKind(resp, "retract") {
		t.Errorf("retract missing from the scope spec's menu: %s", raw)
	}
}

// TestMCPRepairToolScopeAntecedent: the `repair` MCP tool renders scope_antecedent
// with its scoped_when payload in the SAME shape as POST /repairs.
func TestMCPRepairToolScopeAntecedent(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; repair verification requires the solver")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(scopeSpecContent), stubDir, scopeStubs)
	tool := repairTool(&lift.StubClient{StubDir: stubDir}, t.TempDir())

	args, _ := json.Marshal(repairsRequest{Content: scopeSpecContent})
	res, err := tool.Handle(context.Background(), args)
	if err != nil {
		t.Fatalf("Handle transport error: %v", err)
	}
	if res.IsError {
		t.Fatalf("scope spec must be isError:false: %+v", res.Content)
	}
	var resp repairsRespShape
	if err := json.Unmarshal([]byte(res.Content[0].Text), &resp); err != nil {
		t.Fatalf("content not a valid repairs response: %v\ntext: %s", err, res.Content[0].Text)
	}
	sc := findScopeRepair(resp)
	if sc == nil {
		t.Fatalf("scope_antecedent not rendered by the repair tool: %s", res.Content[0].Text)
	}
	want := dsl.Condition{Variable: "role", Op: dsl.OpNe, Value: "admin"}
	if sc.ScopedWhen == nil || *sc.ScopedWhen != want {
		t.Errorf("scoped_when = %+v, want %+v", sc.ScopedWhen, want)
	}
}

// repairsRespShape decodes the /repairs (and `repair` tool) response body.
type repairsRespShape struct {
	Defects []struct {
		Defect struct {
			Kind          string   `json:"kind"`
			ParagraphHash []string `json:"paragraph_hashes"`
			Explanation   string   `json:"explanation"`
			Confidence    string   `json:"confidence"`
		} `json:"defect"`
		Repairs []struct {
			Kind               string         `json:"kind"`
			TargetConstraintID string         `json:"target_constraint_id"`
			ParagraphHash      string         `json:"paragraph_hash"`
			StartLine          int            `json:"start_line"`
			EndLine            int            `json:"end_line"`
			Description        string         `json:"description"`
			Verified           bool           `json:"verified"`
			ScopedWhen         *dsl.Condition `json:"scoped_when"`
		} `json:"repairs"`
	} `json:"defects"`
	Note string `json:"note"`
}

// newRepairsTestServer builds a checkServer backed by the stub client over
// stubDir and registers BOTH /check and /repairs, so a single server exercises
// the repairs route alongside the untouched check route.
func newRepairsTestServer(t *testing.T, stubDir string) *httptest.Server {
	t.Helper()
	srv := &checkServer{
		llm:      &lift.StubClient{StubDir: stubDir},
		cacheDir: t.TempDir(),
		backend:  "stub",
		model:    "",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/check", srv.handleCheck)
	mux.HandleFunc("/repairs", srv.handleRepairs)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

// postRepairs issues a POST /repairs with the given JSON body and returns the
// status code and raw response bytes.
func postRepairs(t *testing.T, ts *httptest.Server, body string) (int, []byte) {
	t.Helper()
	resp, err := http.Post(ts.URL+"/repairs", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST /repairs: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp.StatusCode, raw
}

// TestRepairsContradictionReturnsVerifiedMenu: a contradiction spec POSTed to
// /repairs returns 200 with a contradiction defect carrying a NON-EMPTY repair
// menu, and EVERY repair is verified:true (the load-bearing invariant — the
// menu never contains an unverified repair).
func TestRepairsContradictionReturnsVerifiedMenu(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; repair verification requires the solver")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(contradictionSpecContent), stubDir, contradictionDeadlineStubs)
	ts := newRepairsTestServer(t, stubDir)

	body, _ := json.Marshal(repairsRequest{Content: contradictionSpecContent})
	status, raw := postRepairs(t, ts, string(body))
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200\nbody: %s", status, raw)
	}

	var resp repairsRespShape
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("response not valid repairs JSON: %v\nbody: %s", err, raw)
	}
	if len(resp.Defects) == 0 {
		t.Fatalf("expected a contradiction defect with a repair menu, got none: %s", raw)
	}

	var contras, totalRepairs int
	for _, d := range resp.Defects {
		if d.Defect.Kind != "contradiction" {
			continue
		}
		contras++
		if len(d.Repairs) == 0 {
			t.Errorf("contradiction defect carried an EMPTY repair menu: %s", raw)
		}
		for _, r := range d.Repairs {
			totalRepairs++
			if !r.Verified {
				t.Errorf("repair %q is not verified:true — the menu must contain only verified repairs: %+v", r.Kind, r)
			}
			if r.TargetConstraintID == "" {
				t.Errorf("repair is missing target_constraint_id: %+v", r)
			}
			if r.Description == "" {
				t.Errorf("repair is missing description: %+v", r)
			}
		}
	}
	if contras == 0 {
		t.Fatalf("expected at least one contradiction defect: %s", raw)
	}
	if totalRepairs == 0 {
		t.Fatalf("expected at least one verified repair across the menu: %s", raw)
	}
	// retract is UNIVERSAL — it must always be offered for the timing-bound
	// contradiction.
	if !hasRepairKind(resp, "retract") {
		t.Errorf("expected a retract repair in the menu (universal move): %s", raw)
	}
}

// hasRepairKind reports whether any defect's menu contains a repair of kind k.
func hasRepairKind(resp repairsRespShape, k string) bool {
	for _, d := range resp.Defects {
		for _, r := range d.Repairs {
			if r.Kind == k {
				return true
			}
		}
	}
	return false
}

// TestRepairsCleanSpecReturnsEmptyDefects: a clean spec → 200 with
// {"defects":[]} (no contradictions → no repair menus).
func TestRepairsCleanSpecReturnsEmptyDefects(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(cleanSpecContent), stubDir, cleanStubs)
	ts := newRepairsTestServer(t, stubDir)

	body, _ := json.Marshal(repairsRequest{Content: cleanSpecContent})
	status, raw := postRepairs(t, ts, string(body))
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200\nbody: %s", status, raw)
	}
	var resp repairsRespShape
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("response not valid repairs JSON: %v\nbody: %s", err, raw)
	}
	if len(resp.Defects) != 0 {
		t.Errorf("clean spec: defects = %d, want 0: %s", len(resp.Defects), raw)
	}
}

// TestRepairsMissingContentReturns400: a body missing the required content
// field → 400.
func TestRepairsMissingContentReturns400(t *testing.T) {
	ts := newRepairsTestServer(t, t.TempDir())
	status, raw := postRepairs(t, ts, `{"source_file":"x.md"}`)
	if status != http.StatusBadRequest {
		t.Fatalf("missing content: status = %d, want 400\nbody: %s", status, raw)
	}
	assertErrorBody(t, raw)
}

// TestRepairsUnknownOptionReturns400: an unrecognised option key → 400, BEFORE
// the pipeline runs (the shared allowlist rejects it).
func TestRepairsUnknownOptionReturns400(t *testing.T) {
	ts := newRepairsTestServer(t, t.TempDir())
	status, raw := postRepairs(t, ts, `{"content":"x","options":{"no_such_option":true}}`)
	if status != http.StatusBadRequest {
		t.Fatalf("unknown option: status = %d, want 400\nbody: %s", status, raw)
	}
	assertErrorBody(t, raw)
	if !strings.Contains(string(raw), "no_such_option") {
		t.Errorf("error should name the offending key, got: %s", raw)
	}
}

// TestRepairsBadOptionValueReturns400: a known option with the wrong value type
// → 400, BEFORE the pipeline runs.
func TestRepairsBadOptionValueReturns400(t *testing.T) {
	ts := newRepairsTestServer(t, t.TempDir())
	status, raw := postRepairs(t, ts, `{"content":"x","options":{"normative_gate":"yes"}}`)
	if status != http.StatusBadRequest {
		t.Fatalf("bad option value: status = %d, want 400\nbody: %s", status, raw)
	}
	assertErrorBody(t, raw)
}

// --- MCP `repair` tool ---

// TestMCPRepairToolContradiction: the repair tool on a contradiction spec
// returns isError:FALSE (defects+repairs are DATA) with a non-empty, fully
// verified repair menu — the SAME data shape as POST /repairs.
func TestMCPRepairToolContradiction(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; repair verification requires the solver")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, "spec.md", []byte(contradictionSpecContent), stubDir, contradictionDeadlineStubs)
	tool := repairTool(&lift.StubClient{StubDir: stubDir}, t.TempDir())

	args, _ := json.Marshal(repairsRequest{Content: contradictionSpecContent})
	res, err := tool.Handle(context.Background(), args)
	if err != nil {
		t.Fatalf("Handle returned a transport error: %v", err)
	}
	if res.IsError {
		t.Fatalf("a contradiction spec must be isError:false (data), got true: %+v", res.Content)
	}
	if len(res.Content) != 1 || res.Content[0].Type != "text" {
		t.Fatalf("expected exactly one text content block, got: %+v", res.Content)
	}
	var resp repairsRespShape
	if err := json.Unmarshal([]byte(res.Content[0].Text), &resp); err != nil {
		t.Fatalf("content text is not a valid repairs response: %v\ntext: %s", err, res.Content[0].Text)
	}
	if len(resp.Defects) == 0 {
		t.Fatalf("expected a contradiction defect with repairs, got none: %s", res.Content[0].Text)
	}
	var verifiedRepairs int
	for _, d := range resp.Defects {
		if d.Defect.Kind != "contradiction" {
			continue
		}
		if len(d.Repairs) == 0 {
			t.Errorf("contradiction defect carried an empty repair menu")
		}
		for _, r := range d.Repairs {
			if !r.Verified {
				t.Errorf("repair %q is not verified:true", r.Kind)
			}
			verifiedRepairs++
		}
	}
	if verifiedRepairs == 0 {
		t.Fatalf("expected at least one verified repair: %s", res.Content[0].Text)
	}
}

// TestMCPRepairToolMissingContent: empty/missing content → isError:true with
// the "content is required" message.
func TestMCPRepairToolMissingContent(t *testing.T) {
	tool := repairTool(&lift.StubClient{StubDir: t.TempDir()}, t.TempDir())
	res, err := tool.Handle(context.Background(), json.RawMessage(`{"source_file":"x.md"}`))
	if err != nil {
		t.Fatalf("Handle returned a transport error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("missing content must be isError:true")
	}
	if len(res.Content) == 0 || !strings.Contains(res.Content[0].Text, "content is required") {
		t.Errorf("expected \"content is required\" message, got: %+v", res.Content)
	}
}

// TestMCPRepairToolBadOption: an unknown option key → isError:true (the shared
// allowlist rejects it) BEFORE the pipeline runs.
func TestMCPRepairToolBadOption(t *testing.T) {
	tool := repairTool(&lift.StubClient{StubDir: t.TempDir()}, t.TempDir())
	res, err := tool.Handle(context.Background(), json.RawMessage(`{"content":"x","options":{"no_such_option":true}}`))
	if err != nil {
		t.Fatalf("Handle returned a transport error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("unknown option must be isError:true")
	}
	if len(res.Content) == 0 || !strings.Contains(res.Content[0].Text, "no_such_option") {
		t.Errorf("error should name the offending key, got: %+v", res.Content)
	}
}
