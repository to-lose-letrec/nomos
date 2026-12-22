package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/parse"
	"github.com/to-lose-letrec/nomos/internal/session"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// normalizingRecordingClient wraps a StubClient so the session layer's pin is
// NON-NIL (the bare StubClient implements no canon.Normalizer, so a create check
// builds a nil vocab and pinFromVocab(nil) yields a nil pin — which is why the
// stub-backed TestSessionRepin can exercise the repin plumbing but never the
// pin-content REFRESH). This client adds a content-dependent Normalize: it echoes
// each antecedent phrase as its own (variable=v, value=<phrase>) entry, so a
// revision that introduces a NEW antecedent grows the freshly-built vocab. That
// is exactly the "drifted pin" repin exists to refresh. Lift still resolves every
// paragraph from the stub fixtures (so the pipeline runs end-to-end) while
// recording the vocab fed to each Lift call, so a test can prove the post-repin
// revise feeds the REFRESHED pin.
type normalizingRecordingClient struct {
	stub *lift.StubClient

	mu       sync.Mutex
	gotVocab []canon.Vocab
}

func (c *normalizingRecordingClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	c.mu.Lock()
	c.gotVocab = append(c.gotVocab, vocab)
	c.mu.Unlock()
	return c.stub.Lift(ctx, chunk, vocab, schema)
}

func (c *normalizingRecordingClient) Normalize(ctx context.Context, phrases []string, schema string) (string, error) {
	type alias struct {
		Phrase   string `json:"phrase"`
		Variable string `json:"variable"`
		Value    string `json:"value"`
	}
	out := struct {
		Aliases []alias `json:"aliases"`
	}{}
	for _, p := range phrases {
		out.Aliases = append(out.Aliases, alias{Phrase: p, Variable: "v", Value: p})
	}
	bs, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(bs), nil
}

// reset clears the recorded vocab so a test can isolate the Lift calls of one
// request (e.g. only the post-repin revise).
func (c *normalizingRecordingClient) reset() {
	c.mu.Lock()
	c.gotVocab = nil
	c.mu.Unlock()
}

// snapshot returns a copy of the vocab recorded so far.
func (c *normalizingRecordingClient) snapshot() []canon.Vocab {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp := make([]canon.Vocab, len(c.gotVocab))
	copy(cp, c.gotVocab)
	return cp
}

// newPinObservableServer mirrors newSessionTestServer but returns the concrete
// *checkServer alongside the httptest.Server so a white-box test can read
// s.configs[id].pinnedVocab — the pin repin must refresh — and wires a
// Normalizer-capable client so the pin is non-nil and content-bearing.
func newPinObservableServer(t *testing.T, client lift.LLMClient, cacheDir string) (*checkServer, *httptest.Server) {
	t.Helper()
	srv := &checkServer{
		llm:      client,
		cacheDir: cacheDir,
		backend:  "stub",
		model:    "",
		sessions: session.NewStore(),
		configs:  make(map[string]sessionConfig),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /sessions", srv.handleSessionCreate)
	mux.HandleFunc("POST /sessions/{id}/revisions", srv.handleSessionRevise)
	mux.HandleFunc("POST /sessions/{id}/repin", srv.handleSessionRepin)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return srv, ts
}

// repinBaseSpec / repinDriftedSpec: the drifted revision introduces a SECOND,
// brand-new antecedent ("when the user is admin") that the create-time vocab does
// not normalize. So the create pin holds ONE entry and a fresh build of the
// drifted content holds TWO — letting the test prove repin rebuilt the pin from
// the CURRENT (drifted) revision, not the stale create-time one.
const (
	repinBaseSpec = "When the queue is full, the system shall reject the request.\n"

	repinDriftedSpec = "When the queue is full, the system shall reject the request.\n\n" +
		"When the user is admin, the system shall grant access.\n"

	// repinPostEditSpec keeps BOTH antecedents (so the refreshed 2-entry pin stays
	// in sync — no further drift) but edits ONE paragraph's consequent. That edit
	// forces a re-lift of the changed paragraph, which RECORDS the vocab fed to it
	// — letting the test observe that the post-repin revise feeds the REFRESHED pin.
	repinPostEditSpec = "When the queue is full, the system shall reject the request.\n\n" +
		"When the user is admin, the system shall immediately grant access.\n"
)

// repinRefreshStubs seeds every paragraph across all specs as a shell lift (no
// constraints) so the end-to-end pipeline resolves each chunk without
// manufacturing a contradiction — the test is about the PIN, not detection.
var repinRefreshStubs = map[string]liftFixture{
	"When the queue is full, the system shall reject the request.":       {},
	"When the user is admin, the system shall grant access.":             {},
	"When the user is admin, the system shall immediately grant access.": {},
}

// TestSessionRepinRefreshesPinAndRevisesUseIt closes the contract-point-6 gap that
// the stub-backed TestSessionRepin cannot: it proves repin REBUILDS the pin from
// the CURRENT revision's content (so the pin CONTENT changes, not just the
// rebuilt_from number) AND that a subsequent revise FEEDS the refreshed pin to the
// lift. The stub backend alone yields a nil pin (no Normalizer), so this test
// wraps the stub with a content-dependent Normalize and inspects the server's
// frozen config directly.
func TestSessionRepinRefreshesPinAndRevisesUseIt(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; end-to-end pipeline requires it")
	}
	stubDir := t.TempDir()
	seedStubsFromContent(t, defaultServeSourceFile, []byte(repinBaseSpec), stubDir, repinRefreshStubs)
	seedStubsFromContent(t, defaultServeSourceFile, []byte(repinDriftedSpec), stubDir, repinRefreshStubs)
	seedStubsFromContent(t, defaultServeSourceFile, []byte(repinPostEditSpec), stubDir, repinRefreshStubs)

	client := &normalizingRecordingClient{stub: &lift.StubClient{StubDir: stubDir}}
	srv, ts := newPinObservableServer(t, client, t.TempDir())

	// Create over the single-antecedent base spec. The create pin must capture the
	// ONE antecedent the create check normalized.
	body, _ := json.Marshal(sessionCreateRequest{Content: repinBaseSpec})
	status, raw := doJSON(t, ts, http.MethodPost, "/sessions", string(body))
	if status != http.StatusCreated {
		t.Fatalf("create: status = %d, want 201\nbody: %s", status, raw)
	}
	var created sessionRevisionResponse
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("create: bad response: %v\n%s", err, raw)
	}
	id := created.SessionID

	createPin := pinOf(t, srv, id)
	if createPin == nil {
		t.Fatalf("create pin must be non-nil with a Normalizer-capable backend")
	}
	if len(*createPin) != 1 {
		t.Fatalf("create pin should hold the one base antecedent, got %d entries: %v", len(*createPin), *createPin)
	}

	// Revise to the DRIFTED spec (adds a new antecedent). Because the pin is still
	// the stale create-time vocab, the new antecedent is NOT normalized this
	// revision — the staleness under test. (We do not assert lift_stats here;
	// the point under test is the pin lifecycle.)
	revBody, _ := json.Marshal(sessionReviseRequest{Content: repinDriftedSpec})
	status, raw = doJSON(t, ts, http.MethodPost, "/sessions/"+id+"/revisions", string(revBody))
	if status != http.StatusOK {
		t.Fatalf("revise to drifted: status = %d, want 200\nbody: %s", status, raw)
	}

	// The stale pin is UNCHANGED by a revise — revise never repins (auto-repin is
	// the forbidden anti-pattern). It must still be the one-entry create pin.
	stillStale := pinOf(t, srv, id)
	if len(*stillStale) != 1 {
		t.Errorf("a revise must NOT refresh the pin (auto-repin is forbidden): pin has %d entries, want 1", len(*stillStale))
	}

	// REPIN: rebuild from the current (drifted) revision under the frozen opts.
	status, raw = doJSON(t, ts, http.MethodPost, "/sessions/"+id+"/repin", "")
	if status != http.StatusOK {
		t.Fatalf("repin: status = %d, want 200\nbody: %s", status, raw)
	}
	var repin sessionRepinResponse
	if err := json.Unmarshal(raw, &repin); err != nil {
		t.Fatalf("repin: bad response: %v\n%s", err, raw)
	}
	if repin.VocabEntries != 2 {
		t.Errorf("repin must rebuild from the current (drifted, 2-antecedent) revision: vocab_entries = %d, want 2", repin.VocabEntries)
	}

	// The pin CONTENT must have refreshed: it now normalizes BOTH antecedents.
	refreshed := pinOf(t, srv, id)
	if refreshed == nil {
		t.Fatalf("refreshed pin is nil")
	}
	if len(*refreshed) != 2 {
		t.Fatalf("repin must refresh the pin to the drifted vocab (2 antecedents): pin has %d entries: %v", len(*refreshed), *refreshed)
	}
	if _, ok := (*refreshed)["the user is admin"]; !ok {
		t.Errorf("refreshed pin must include the NEW antecedent introduced before repin; got %v", *refreshed)
	}
	// And it is a DIFFERENT pin than create captured (the headline: repin replaced it).
	if vocabsEqual(*createPin, *refreshed) {
		t.Errorf("repin must REPLACE the pin, not leave the create-time one in place")
	}

	// A subsequent revise must FEED the REFRESHED pin to the lift (not the stale
	// create-time pin). Edit ONE paragraph's consequent so that paragraph re-lifts
	// (the others hit cache under the refreshed pin's stable fingerprint) — the
	// re-lift RECORDS the vocab the revise fed. Isolate this revise's Lift calls and
	// assert each saw the 2-entry refreshed vocab, never the 1-entry create pin.
	client.reset()
	editBody, _ := json.Marshal(sessionReviseRequest{Content: repinPostEditSpec})
	status, raw = doJSON(t, ts, http.MethodPost, "/sessions/"+id+"/revisions", string(editBody))
	if status != http.StatusOK {
		t.Fatalf("post-repin revise: status = %d, want 200\nbody: %s", status, raw)
	}
	fed := client.snapshot()
	if len(fed) == 0 {
		t.Fatalf("post-repin revise (one paragraph edited) made no Lift calls — the edited paragraph should re-lift")
	}
	for i, v := range fed {
		if !vocabsEqual(v, *refreshed) {
			t.Errorf("post-repin revise Lift call %d fed vocab %v, want the refreshed pin %v", i, v, *refreshed)
		}
		if vocabsEqual(v, *createPin) {
			t.Errorf("post-repin revise Lift call %d fed the STALE create-time pin %v; the refreshed pin must be used", i, *createPin)
		}
	}
}

// pinOf reads the session's frozen pinned vocab from the server's config side map.
func pinOf(t *testing.T, s *checkServer, id string) *canon.Vocab {
	t.Helper()
	cfg, ok := s.getConfig(id)
	if !ok {
		t.Fatalf("no config for session %q", id)
	}
	return cfg.pinnedVocab
}

func vocabsEqual(a, b canon.Vocab) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || va != vb {
			return false
		}
	}
	return true
}

// Compile-time guards: the wrapper must satisfy both the lift client and the
// Normalizer contract Check type-asserts for the vocab build.
var (
	_ lift.LLMClient   = (*normalizingRecordingClient)(nil)
	_ canon.Normalizer = (*normalizingRecordingClient)(nil)
)
