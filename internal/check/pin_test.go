package check

import (
	"context"
	"encoding/json"
	"io"
	"sync"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// recordingClient lifts every paragraph deterministically (like goldenClient)
// but ALSO records the vocab handed to each Lift call and counts Normalize
// invocations. It lets the pin tests assert two things:
//  1. with Options.PinnedVocab set, Lift receives the PIN verbatim and Normalize
//     is NEVER called (canon.BuildCached was skipped — the build-skip half of
//     the latency-cliff fix);
//  2. with a nil pin, the build runs fresh (Normalize is called) and Lift
//     receives the freshly-built vocab.
type recordingClient struct {
	mu           sync.Mutex // Lift is called from several goroutines at once
	gotVocab     []canon.Vocab
	normalizeHit int
	// aliases is the vocab BuildCached will materialize from the prose: the
	// Normalize step returns these aliases, which canon folds into a Vocab.
	aliases string
}

func (c *recordingClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	c.mu.Lock()
	c.gotVocab = append(c.gotVocab, vocab)
	c.mu.Unlock()
	p := dsl.Paragraph{
		Hash:       chunk.Hash,
		SourceFile: chunk.SourceFile,
		StartLine:  chunk.StartLine,
		EndLine:    chunk.EndLine,
		Text:       chunk.Text,
		Constraints: []dsl.Constraint{
			{ID: chunk.Hash + ":0", Kind: dsl.KindObligation, Actor: "system", Action: "act_" + chunk.Hash[:4]},
		},
	}
	bs, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return string(bs), nil
}

func (c *recordingClient) Normalize(ctx context.Context, phrases []string, schema string) (string, error) {
	c.normalizeHit++
	if c.aliases != "" {
		return c.aliases, nil
	}
	return `{"aliases":[]}`, nil
}

// pinContent is a two-paragraph spec whose second paragraph carries a
// conditional antecedent ("When the queue is full, ...") so canon.BuildCached
// has a phrase to normalize — giving us a non-empty fresh vocab to compare a
// pin against.
const pinContent = `The system shall persist the session.

When the queue is full, the system shall reject the request.
`

// TestPinnedVocabSkipsBuildAndIsFedToLift proves the load-bearing build-skip:
// when Options.PinnedVocab is non-nil, Check does NOT call canon.BuildCached
// (Normalize never fires) and hands the PIN verbatim to every Lift call.
func TestPinnedVocabSkipsBuildAndIsFedToLift(t *testing.T) {
	pin := canon.Vocab{
		"when the queue is full": {Variable: "queue_full", Value: "true"},
	}
	client := &recordingClient{}
	opts := Options{
		SampleCount: 1,
		NoCache:     true,
		PinnedVocab: &pin,
		SolveBinary: "/nonexistent/z3-force-absent",
	}
	res, err := Check(context.Background(), "spec.md", []byte(pinContent), opts, client, io.Discard)
	if err != nil {
		t.Fatalf("Check with pin: %v", err)
	}
	if client.normalizeHit != 0 {
		t.Errorf("pinned run must SKIP canon.BuildCached: Normalize called %d times, want 0", client.normalizeHit)
	}
	if len(client.gotVocab) == 0 {
		t.Fatalf("expected Lift to be called at least once")
	}
	for i, v := range client.gotVocab {
		if !vocabEqual(v, pin) {
			t.Errorf("Lift call %d received vocab %v, want the pin %v", i, v, pin)
		}
	}
	// Result.Vocab must expose the pin actually used (no rebuild).
	if !vocabEqual(res.Vocab, pin) {
		t.Errorf("Result.Vocab = %v, want the pin %v", res.Vocab, pin)
	}
}

// TestNilPinnedVocabBuildsAsToday proves nil-pin parity: with PinnedVocab nil,
// the vocab build runs (Normalize fires) exactly as on /check, and Result.Vocab
// is the freshly-built vocab. This is the unpinned path.
func TestNilPinnedVocabBuildsAsToday(t *testing.T) {
	client := &recordingClient{}
	opts := Options{
		SampleCount: 1,
		NoCache:     true,
		PinnedVocab: nil,
		SolveBinary: "/nonexistent/z3-force-absent",
	}
	_, err := Check(context.Background(), "spec.md", []byte(pinContent), opts, client, io.Discard)
	if err != nil {
		t.Fatalf("Check without pin: %v", err)
	}
	if client.normalizeHit == 0 {
		t.Errorf("nil-pin run must build the vocab fresh: Normalize was never called")
	}
}

// TestPinnedVocabResultParity proves the additive Result.Vocab field does not
// perturb the rest of the result: a nil-pin run and a pin-equal-to-the-fresh-
// build run produce identical defects and drops (the pin is the same value the
// fresh build would have produced, so the lift is identical). It also confirms
// Result.Vocab is populated on the non-pinned path (for the session to capture).
func TestPinnedVocabResultParity(t *testing.T) {
	// First, a nil-pin run to learn the fresh vocab and the baseline result.
	base := &recordingClient{}
	baseRes, err := Check(context.Background(), "spec.md", []byte(pinContent), Options{
		SampleCount: 1, NoCache: true, SolveBinary: "/nonexistent/z3-force-absent",
	}, base, io.Discard)
	if err != nil {
		t.Fatalf("baseline Check: %v", err)
	}
	if baseRes.Vocab == nil {
		t.Fatalf("expected Result.Vocab to be populated on the fresh-build path")
	}

	// Now pin the EXACT vocab the fresh build produced; the lift must be identical.
	pin := baseRes.Vocab.Clone()
	pinned := &recordingClient{}
	pinRes, err := Check(context.Background(), "spec.md", []byte(pinContent), Options{
		SampleCount: 1, NoCache: true, PinnedVocab: &pin, SolveBinary: "/nonexistent/z3-force-absent",
	}, pinned, io.Discard)
	if err != nil {
		t.Fatalf("pinned Check: %v", err)
	}
	if len(pinRes.Defects) != len(baseRes.Defects) {
		t.Errorf("pin==fresh must not change defects: pinned=%d baseline=%d", len(pinRes.Defects), len(baseRes.Defects))
	}
	if len(pinRes.Drops) != len(baseRes.Drops) {
		t.Errorf("pin==fresh must not change drops: pinned=%d baseline=%d", len(pinRes.Drops), len(baseRes.Drops))
	}
	if !vocabEqual(pinRes.Vocab, baseRes.Vocab) {
		t.Errorf("Result.Vocab differs: pinned=%v baseline=%v", pinRes.Vocab, baseRes.Vocab)
	}
}

// phraseEchoClient builds a vocab whose CONTENT depends on the antecedent
// phrase set: Normalize echoes each phrase as its own (variable, value), so a
// spec that introduces a new conditional antecedent yields a strictly larger
// (different) vocab. That is exactly the "vocab-perturbing edit" the latency
// cliff is about — without a pin it shifts the fingerprint for EVERY paragraph;
// with a pin the fingerprint holds, so only the edited paragraph re-lifts.
type phraseEchoClient struct{}

func (phraseEchoClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	p := dsl.Paragraph{
		Hash:       chunk.Hash,
		SourceFile: chunk.SourceFile,
		StartLine:  chunk.StartLine,
		EndLine:    chunk.EndLine,
		Text:       chunk.Text,
		Constraints: []dsl.Constraint{
			{ID: chunk.Hash + ":0", Kind: dsl.KindObligation, Actor: "system", Action: "act_" + chunk.Hash[:4]},
		},
	}
	bs, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return string(bs), nil
}

func (phraseEchoClient) Normalize(ctx context.Context, phrases []string, schema string) (string, error) {
	type alias struct {
		Phrase   string `json:"phrase"`
		Variable string `json:"variable"`
		Value    string `json:"value"`
	}
	out := struct {
		Aliases []alias `json:"aliases"`
	}{}
	for i, p := range phrases {
		out.Aliases = append(out.Aliases, alias{Phrase: p, Variable: "v", Value: p + "_" + string(rune('a'+i))})
	}
	bs, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(bs), nil
}

// Two specs: rev2Stable edits paragraph 1's prose but keeps the same antecedent
// set; rev2NewVocab adds a brand-new antecedent (so the fresh vocab grows).
const (
	incrBase = `When the queue is full, the system shall reject the request.

When the user is admin, the system shall grant access.
`
	// Edits ONLY paragraph 2's wording, NOT its antecedent — the phrase set is
	// unchanged, so a fresh vocab would be identical; the win is that paragraph 1
	// (untouched) keeps its hash and, under the pin, its fingerprint → cache hit.
	incrEditOneParagraph = `When the queue is full, the system shall reject the request.

When the user is admin, the system shall immediately grant access.
`
)

// TestPinIncrementalityEditOneParagraphCachesOthers is the headline proof:
// after a warm create-check, a revise that edits ONE paragraph re-lifts ONLY
// that paragraph while the untouched paragraph is served from cache — the
// incrementality win the pin exists to deliver. The pin holds the vocab stable
// across the revision, so the untouched paragraph keys identically and hits.
func TestPinIncrementalityEditOneParagraphCachesOthers(t *testing.T) {
	dir := t.TempDir()
	client := phraseEchoClient{}

	// Create check: builds the vocab fresh, warms the cache, and exposes the
	// vocab to pin.
	createOpts := Options{SampleCount: 1, CacheDir: dir, SolveBinary: "/nonexistent/z3-force-absent"}
	createRes, err := Check(context.Background(), "spec.md", []byte(incrBase), createOpts, client, io.Discard)
	if err != nil {
		t.Fatalf("create check: %v", err)
	}
	total := createRes.LiftStats.Total
	if total != 2 {
		t.Fatalf("expected 2 paragraphs, got %d", total)
	}

	// Revise WITH the pin: edit one paragraph; the other must be cache-served.
	pin := createRes.Vocab.Clone()
	reviseOpts := Options{SampleCount: 1, CacheDir: dir, PinnedVocab: &pin, SolveBinary: "/nonexistent/z3-force-absent"}
	reviseRes, err := Check(context.Background(), "spec.md", []byte(incrEditOneParagraph), reviseOpts, client, io.Discard)
	if err != nil {
		t.Fatalf("revise check with pin: %v", err)
	}
	if reviseRes.LiftStats.Lifted != 1 {
		t.Errorf("pinned revise must re-lift ONLY the edited paragraph: Lifted=%d, want 1", reviseRes.LiftStats.Lifted)
	}
	if reviseRes.LiftStats.Cached != total-1 {
		t.Errorf("pinned revise must serve the untouched paragraph from cache: Cached=%d, want %d", reviseRes.LiftStats.Cached, total-1)
	}
}

// TestNoPinEditOneParagraphReliftsAll is the negative control: WITHOUT a pin, a
// vocab-perturbing edit (a new antecedent) shifts the doc-level vocab, so the
// fingerprint changes for EVERY paragraph and ALL re-lift — even the untouched
// one. This is the latency cliff the pin removes. (The pinContent's second
// paragraph antecedent differs from the first; editing it to introduce a NEW
// antecedent grows the vocab.)
func TestNoPinEditOneParagraphReliftsAll(t *testing.T) {
	dir := t.TempDir()
	client := phraseEchoClient{}

	baseOpts := Options{SampleCount: 1, CacheDir: dir, SolveBinary: "/nonexistent/z3-force-absent"}
	if _, err := Check(context.Background(), "spec.md", []byte(incrBase), baseOpts, client, io.Discard); err != nil {
		t.Fatalf("base check: %v", err)
	}

	// A revision that adds a NEW antecedent to paragraph 2 — the fresh vocab
	// grows, so WITHOUT a pin every paragraph's fingerprint shifts and all re-lift.
	const addAntecedent = `When the queue is full, the system shall reject the request.

When the user is admin and the token is valid, the system shall grant access.
`
	res, err := Check(context.Background(), "spec.md", []byte(addAntecedent), baseOpts, client, io.Discard)
	if err != nil {
		t.Fatalf("no-pin revise check: %v", err)
	}
	if res.LiftStats.Cached != 0 {
		t.Errorf("without a pin, a vocab-perturbing edit must re-lift ALL paragraphs: Cached=%d, want 0", res.LiftStats.Cached)
	}
	if res.LiftStats.Lifted != res.LiftStats.Total {
		t.Errorf("without a pin, every paragraph must re-lift: Lifted=%d, Total=%d", res.LiftStats.Lifted, res.LiftStats.Total)
	}
}

func vocabEqual(a, b canon.Vocab) bool {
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
