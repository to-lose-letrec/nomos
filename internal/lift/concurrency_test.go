package lift

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// Most fakes in this package script the model's answers by call order ("the
// second call fails"), which only means something when the calls are made one
// at a time. The package's tests therefore run sequentially by default; the
// tests of concurrent lifting below set Options.Concurrency themselves and use
// a fake whose answer depends on the paragraph, not on the call order.
func TestMain(m *testing.M) {
	SetDefaultConcurrency(1)
	os.Exit(m.Run())
}

var verbs = []string{"log", "retry", "encrypt", "archive", "notify", "validate", "compress", "replicate", "throttle", "rotate", "audit", "index"}

func verbChunks() []parse.Chunk {
	chunks := make([]parse.Chunk, len(verbs))
	for i, v := range verbs {
		chunks[i] = parse.Chunk{
			SourceFile: "spec.md",
			Hash:       fmt.Sprintf("%064d", i+1),
			StartLine:  2*i + 1, EndLine: 2*i + 1,
			Text: "The system shall " + v + ".",
		}
	}
	return chunks
}

// paragraphClient answers by paragraph, so it gives the same reading however
// the requests are scheduled. Later paragraphs answer sooner, so a concurrent
// run completes them out of document order. It records how many requests were
// in flight at once.
type paragraphClient struct {
	fail    map[string]error // paragraph text → every request for it fails
	garbage map[string]bool  // paragraph text → every answer is unparseable

	calls    atomic.Int64
	inFlight atomic.Int64
	mu       sync.Mutex
	peak     int64
}

func (c *paragraphClient) Lift(ctx context.Context, chunk parse.Chunk, _ canon.Vocab, _ string) (string, error) {
	c.calls.Add(1)
	now := c.inFlight.Add(1)
	c.mu.Lock()
	if now > c.peak {
		c.peak = now
	}
	c.mu.Unlock()
	defer c.inFlight.Add(-1)

	delay := time.Duration(len(verbs)-chunk.StartLine/2) * time.Millisecond
	select {
	case <-time.After(delay):
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if err := c.fail[chunk.Text]; err != nil {
		return "", err
	}
	if c.garbage[chunk.Text] {
		return "this is not JSON", nil
	}
	verb := strings.TrimSuffix(strings.TrimPrefix(chunk.Text, "The system shall "), ".")
	return paragraphJSON(chunk.Hash, []dsl.Constraint{{
		ID: chunk.Hash + ":0", Kind: dsl.KindObligation, Actor: "system", Action: verb,
	}}), nil
}

func (c *paragraphClient) peakInFlight() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.peak
}

func TestForEachInOrderWithOneWorkerIsALoopWithAnEarlyExit(t *testing.T) {
	var seen []int
	forEachInOrder(10, 1, func(i int) bool {
		seen = append(seen, i)
		return i == 3
	})
	if !reflect.DeepEqual(seen, []int{0, 1, 2, 3}) {
		t.Errorf("visited %v, want 0..3 in order and nothing after the stop", seen)
	}
}

func TestForEachInOrderVisitsEveryIndexOnce(t *testing.T) {
	const n = 200
	var counts [n]atomic.Int64
	forEachInOrder(n, 7, func(i int) bool {
		counts[i].Add(1)
		return false
	})
	for i := range counts {
		if got := counts[i].Load(); got != 1 {
			t.Errorf("index %d visited %d times", i, got)
		}
	}
}

func TestForEachInOrderHandsOutNothingAfterAStop(t *testing.T) {
	const n, workers = 1000, 4
	var visited atomic.Int64
	forEachInOrder(n, workers, func(i int) bool {
		visited.Add(1)
		time.Sleep(time.Millisecond)
		return i == 0
	})
	// Index 0 stops the hand-out; only the calls already running alongside it
	// may still complete.
	if got := visited.Load(); got > 2*workers {
		t.Errorf("%d indices visited after index 0 asked to stop; want at most a few already in flight", got)
	}
}

// The result of a concurrent lift is the result of a sequential one: same
// paragraphs, same diagnostics, same retained samples, all in document order,
// even though the requests finish in a different order.
func TestConcurrentLiftMatchesSequentialLift(t *testing.T) {
	run := func(concurrency int) (LiftResult, *paragraphClient, time.Duration) {
		c := &paragraphClient{
			fail:    map[string]error{"The system shall encrypt.": errors.New("connection reset")},
			garbage: map[string]bool{"The system shall throttle.": true},
		}
		start := time.Now()
		res, err := Lift(context.Background(), verbChunks(), Options{
			CacheDir: t.TempDir(), NoCache: true, LLMClient: c,
			RetainSamples: true, Concurrency: concurrency,
		})
		if err != nil {
			t.Fatalf("Lift (concurrency %d): %v", concurrency, err)
		}
		return res, c, time.Since(start)
	}
	sequential, _, sequentialTook := run(1)
	concurrent, client, concurrentTook := run(8)
	if concurrentTook > sequentialTook/2 {
		t.Errorf("concurrent run took %s against %s sequentially; want well under half", concurrentTook, sequentialTook)
	}

	if !reflect.DeepEqual(sequential, concurrent) {
		t.Errorf("concurrent result differs from sequential result\nsequential: %+v\nconcurrent: %+v", sequential, concurrent)
	}
	if len(sequential.Document.Paragraphs) != len(verbs) {
		t.Fatalf("got %d paragraphs, want %d", len(sequential.Document.Paragraphs), len(verbs))
	}
	if len(sequential.Diagnostics) != 2 {
		t.Errorf("got %d diagnostics, want one for the failing paragraph and one for the unparseable one: %+v", len(sequential.Diagnostics), sequential.Diagnostics)
	}
	if peak := client.peakInFlight(); peak < 2 {
		t.Errorf("at most %d request in flight; the lift did not run concurrently", peak)
	}
}

func TestLiftKeepsRequestsInFlightWithinConcurrency(t *testing.T) {
	for _, limit := range []int{1, 3} {
		t.Run(fmt.Sprintf("concurrency %d", limit), func(t *testing.T) {
			c := &paragraphClient{}
			if _, err := Lift(context.Background(), verbChunks(), Options{
				CacheDir: t.TempDir(), NoCache: true, LLMClient: c, Concurrency: limit,
			}); err != nil {
				t.Fatalf("Lift: %v", err)
			}
			if peak := c.peakInFlight(); peak > int64(limit) {
				t.Errorf("%d requests in flight at once, want at most %d", peak, limit)
			}
			if got, want := c.calls.Load(), int64(3*len(verbs)); got != want {
				t.Errorf("%d requests made, want %d (three samples per paragraph)", got, want)
			}
		})
	}
}

func TestDefaultConcurrencyIsEightUntilSet(t *testing.T) {
	t.Cleanup(func() { SetDefaultConcurrency(1) }) // the package default set in TestMain
	SetDefaultConcurrency(0)
	if got := DefaultConcurrency(); got != 8 {
		t.Errorf("DefaultConcurrency() = %d, want 8", got)
	}
	SetDefaultConcurrency(-3)
	if got := DefaultConcurrency(); got != 8 {
		t.Errorf("after a negative value: DefaultConcurrency() = %d, want 8", got)
	}
	SetDefaultConcurrency(2)
	c := &paragraphClient{}
	if _, err := Lift(context.Background(), verbChunks(), Options{CacheDir: t.TempDir(), NoCache: true, LLMClient: c}); err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if peak := c.peakInFlight(); peak != 2 {
		t.Errorf("%d requests in flight at once with the default set to 2", peak)
	}
}

// A refused key or model fails every request. A concurrent run stops after
// the handful of requests already in flight, reports the refusal once, and
// reports nothing about the paragraphs it cut short.
func TestConcurrentLiftStopsOnAPermanentRefusal(t *testing.T) {
	refusal := newBackendRefused("fireworks", 404, []byte(`{"error":{"message":"no"}}`))
	fail := map[string]error{}
	for _, c := range verbChunks() {
		fail[c.Text] = refusal
	}
	c := &paragraphClient{fail: fail}
	const limit = 4
	res, err := Lift(context.Background(), verbChunks(), Options{
		CacheDir: t.TempDir(), NoCache: true, LLMClient: c, Concurrency: limit,
	})
	var refused *BackendRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("expected the refusal as the run's error, got %v", err)
	}
	if strings.Contains(err.Error(), "lift chunk") {
		t.Errorf("a refusal is not about one paragraph: %q", err)
	}
	if got := c.calls.Load(); got > 3*limit {
		t.Errorf("%d requests made before the run stopped; want no more than the %d that can be in flight plus their replacements", got, limit)
	}
	if len(res.Diagnostics) != 0 || len(res.Document.Paragraphs) != 0 {
		t.Errorf("a run stopped by a refusal reported on paragraphs it never finished: %+v", res)
	}
}

// One paragraph refused among many that succeed: the run still reports the
// refusal and nothing else, whichever request the refusal came back on.
func TestConcurrentLiftReportsTheRefusalNotTheCancellations(t *testing.T) {
	refusal := newBackendRefused("fireworks", 401, []byte(`{"error":{"message":"bad key"}}`))
	c := &paragraphClient{fail: map[string]error{"The system shall index.": refusal}} // the last paragraph answers first
	res, err := Lift(context.Background(), verbChunks(), Options{
		CacheDir: t.TempDir(), NoCache: true, LLMClient: c, Concurrency: 8,
	})
	var refused *BackendRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("expected the refusal as the run's error, got %v", err)
	}
	for _, d := range res.Diagnostics {
		if strings.Contains(d.Detail, "context canceled") {
			t.Errorf("a paragraph cut short by the abort was reported as a failed paragraph: %+v", d)
		}
	}
}

// cutShortClient answers the first two samples of every paragraph at once and
// never answers the third, which waits for the run's context to end. A
// paragraph named in refuse is refused outright, after a pause long enough
// for the other paragraphs' first two samples to have come back.
type cutShortClient struct {
	refuse map[string]bool

	mu    sync.Mutex
	calls map[string]int
}

func (c *cutShortClient) Lift(ctx context.Context, chunk parse.Chunk, _ canon.Vocab, _ string) (string, error) {
	if c.refuse[chunk.Text] {
		time.Sleep(50 * time.Millisecond)
		return "", newBackendRefused("fireworks", 402, []byte(`{"error":{"message":"no credit"}}`))
	}
	c.mu.Lock()
	if c.calls == nil {
		c.calls = map[string]int{}
	}
	c.calls[chunk.Hash]++
	n := c.calls[chunk.Hash]
	c.mu.Unlock()
	if n > 2 {
		<-ctx.Done()
		return "", ctx.Err()
	}
	verb := strings.TrimSuffix(strings.TrimPrefix(chunk.Text, "The system shall "), ".")
	return paragraphJSON(chunk.Hash, []dsl.Constraint{{
		ID: chunk.Hash + ":0", Kind: dsl.KindObligation, Actor: "system", Action: verb,
	}}), nil
}

func cacheEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// A run stopped by a refusal cancels the paragraphs in flight. A paragraph
// that had two of its three samples when it was cancelled must not reach the
// cache: the next run would serve it as a reading the model gave in full.
// The solver is absent here so that nothing but the samples decides.
func TestAbortedRunCachesNothingItCutShort(t *testing.T) {
	chunks := verbChunks()[:4]
	c := &cutShortClient{refuse: map[string]bool{chunks[3].Text: true}}
	cacheDir := t.TempDir()
	_, err := Lift(context.Background(), chunks, Options{
		CacheDir: cacheDir, LLMClient: c, Concurrency: 16, Z3Binary: "/nonexistent/z3",
	})
	var refused *BackendRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("expected the refusal as the run's error, got %v", err)
	}
	if got := cacheEntries(t, cacheDir); len(got) != 0 {
		t.Errorf("an aborted run cached paragraphs it had cut short: %v", got)
	}
}

// The same when the context ends for any other reason, such as the time
// limit: a paragraph that lost a sample to the deadline is reported as unread
// and is not cached.
func TestRunPastItsDeadlineCachesNothingItCutShort(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	chunks := verbChunks()[:4]
	cacheDir := t.TempDir()
	res, err := Lift(ctx, chunks, Options{
		CacheDir: cacheDir, LLMClient: &cutShortClient{}, Concurrency: 16, Z3Binary: "/nonexistent/z3",
	})
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if got := cacheEntries(t, cacheDir); len(got) != 0 {
		t.Errorf("a run that hit its deadline cached paragraphs it had cut short: %v", got)
	}
	if len(res.Diagnostics) != len(chunks) {
		t.Errorf("got %d diagnostics, want one per paragraph: %+v", len(res.Diagnostics), res.Diagnostics)
	}
	for _, p := range res.Document.Paragraphs {
		if len(p.Constraints) != 0 {
			t.Errorf("paragraph at line %d was cut short but still contributed constraints", p.StartLine)
		}
	}
}

// A deadline that arrives while most requests are still waiting for a slot
// ends the run promptly, with every paragraph reported and nothing cached.
func TestDeadlineWhileWaitingForASlotEndsTheRun(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	block := &paragraphClient{}
	chunks := verbChunks()
	for i := range chunks {
		chunks[i].StartLine = -10000 * (i + 1) // paragraphClient's pause grows as the line falls: seconds each
	}
	cacheDir := t.TempDir()
	start := time.Now()
	res, err := Lift(ctx, chunks, Options{CacheDir: cacheDir, LLMClient: block, Concurrency: 2})
	if err != nil {
		t.Fatalf("Lift: %v", err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("Lift took %s to notice a 50ms deadline", took)
	}
	if len(res.Diagnostics) != len(chunks) {
		t.Errorf("got %d diagnostics, want one per paragraph", len(res.Diagnostics))
	}
	if got := cacheEntries(t, cacheDir); len(got) != 0 {
		t.Errorf("a run that hit its deadline cached something: %v", got)
	}
}

// A paragraph that repeats earlier text is read once, as in a sequential run:
// the copy is served from the first reading, and the model is not asked for
// the same paragraph twice.
func TestRepeatedParagraphIsReadOnceAtAnyConcurrency(t *testing.T) {
	chunks := verbChunks()[:3]
	repeat := chunks[0]
	repeat.StartLine, repeat.EndLine = 7, 7
	chunks = append(chunks, repeat)

	run := func(concurrency int) (LiftResult, int64) {
		c := &paragraphClient{}
		res, err := Lift(context.Background(), chunks, Options{
			CacheDir: t.TempDir(), LLMClient: c, Concurrency: concurrency,
		})
		if err != nil {
			t.Fatalf("Lift (concurrency %d): %v", concurrency, err)
		}
		return res, c.calls.Load()
	}
	sequential, sequentialCalls := run(1)
	concurrent, concurrentCalls := run(8)

	if sequentialCalls != 9 || concurrentCalls != 9 {
		t.Errorf("requests made: %d sequentially, %d concurrently; want 9 each (three distinct paragraphs, three samples)", sequentialCalls, concurrentCalls)
	}
	if sequential.CacheHits != 1 || concurrent.CacheHits != 1 {
		t.Errorf("cache hits: %d sequentially, %d concurrently; want 1 each (the repeated paragraph)", sequential.CacheHits, concurrent.CacheHits)
	}
	if !reflect.DeepEqual(sequential, concurrent) {
		t.Errorf("concurrent result differs from sequential result\nsequential: %+v\nconcurrent: %+v", sequential, concurrent)
	}
	if got := concurrent.Document.Paragraphs[3].StartLine; got != 7 {
		t.Errorf("the repeated paragraph is reported at line %d, want its own line 7", got)
	}
}
