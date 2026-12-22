package check

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// boundsClient is a minimal lift.LLMClient stub for the resource-bound tests.
// It records whether Lift was ever invoked and the context it was handed, so a
// test can assert (a) a rejected oversized/over-count input did NO pipeline work
// (Lift never ran) and (b) the deadline the pipeline propagated to the lift.
type boundsClient struct {
	mu     sync.Mutex // Lift is called from several goroutines at once
	called bool
	gotCtx context.Context
}

func (c *boundsClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	c.mu.Lock()
	c.called = true
	c.gotCtx = ctx
	c.mu.Unlock()
	// A single bare obligation keeps any reachable pipeline run cheap and
	// deterministic; the deadline test only inspects the captured context.
	return `{"hash":"` + chunk.Hash + `","constraints":[{"id":"c0","kind":"obligation","actor":"system","action":"respond"}]}`, nil
}

// TestCheckRejectsOversizedInput asserts an input over maxInputBytes returns a
// non-nil error AND does no pipeline work (the LLM client is never called).
func TestCheckRejectsOversizedInput(t *testing.T) {
	client := &boundsClient{}
	// One byte over the cap, all plain text so it would otherwise parse.
	content := []byte(strings.Repeat("a", maxInputBytes+1))

	_, err := Check(context.Background(), "big.md", content, Options{}, client, nil)
	if err == nil {
		t.Fatal("Check accepted input over maxInputBytes; want a non-nil error")
	}
	if !strings.Contains(err.Error(), "input too large") {
		t.Errorf("error = %q, want it to mention %q", err.Error(), "input too large")
	}
	if client.called {
		t.Error("Check did pipeline work (Lift called) on an oversized input; want rejection before any work")
	}
}

// TestCheckAcceptsInputAtLimit guards the boundary: content exactly at the cap
// (not over) must NOT be rejected by the byte guard — the cap never bites a real
// spec. We only assert the byte guard did not fire (no "input too large"); the
// run itself may surface other diagnostics, which is fine.
func TestCheckAcceptsInputAtLimit(t *testing.T) {
	client := &boundsClient{}
	content := []byte(strings.Repeat("a", maxInputBytes))

	_, err := Check(context.Background(), "atlimit.md", content, Options{}, client, nil)
	if err != nil && strings.Contains(err.Error(), "input too large") {
		t.Errorf("Check rejected input exactly at maxInputBytes; cap must be inclusive: %v", err)
	}
}

// TestCheckRejectsTooManyParagraphs asserts an input that parses to more than
// maxParagraphs paragraphs returns a non-nil error AND does no pipeline work.
// The content stays well under maxInputBytes so the paragraph cap is what fires.
func TestCheckRejectsTooManyParagraphs(t *testing.T) {
	client := &boundsClient{}
	// Blank-line-separated single-word paragraphs: each "x\n\n" is one chunk.
	// maxParagraphs+1 of them, ~4 bytes each, stays far under maxInputBytes.
	content := []byte(strings.Repeat("x\n\n", maxParagraphs+1))
	if len(content) >= maxInputBytes {
		t.Fatalf("test content (%d bytes) must stay under maxInputBytes (%d) so the paragraph cap is what fires", len(content), maxInputBytes)
	}

	// Sanity-check the fixture actually parses to over the cap, so a parser
	// change can't silently make this test vacuous.
	chunks, perr := parse.Paragraphs("many.md", content)
	if perr != nil {
		t.Fatalf("fixture failed to parse: %v", perr)
	}
	if len(chunks) <= maxParagraphs {
		t.Fatalf("fixture parsed to %d paragraphs, need > %d to exercise the cap", len(chunks), maxParagraphs)
	}

	_, err := Check(context.Background(), "many.md", content, Options{}, client, nil)
	if err == nil {
		t.Fatal("Check accepted input over maxParagraphs; want a non-nil error")
	}
	if !strings.Contains(err.Error(), "too many paragraphs") {
		t.Errorf("error = %q, want it to mention %q", err.Error(), "too many paragraphs")
	}
	if client.called {
		t.Error("Check did pipeline work (Lift called) on an over-count input; want rejection before any work")
	}
}

// TestCheckAppliesDefaultDeadline asserts Check installs the default pipeline
// deadline when the caller's context carries none: the context handed to the
// lift has a deadline landing in the now+defaultPipelineTimeout window.
func TestCheckAppliesDefaultDeadline(t *testing.T) {
	client := &boundsClient{}
	before := time.Now()
	content := []byte("The system shall respond within 30 seconds.\n")

	if _, err := Check(context.Background(), "spec.md", content, Options{NoCache: true}, client, nil); err != nil {
		// A solver-absent or lift detail error is irrelevant here; the deadline
		// is installed before any of that and the client still captured the ctx.
		_ = err
	}
	after := time.Now()

	if !client.called {
		t.Fatal("Lift was never called; cannot observe the propagated deadline")
	}
	dl, ok := client.gotCtx.Deadline()
	if !ok {
		t.Fatal("Check did not install a deadline for a deadline-less caller context")
	}
	// The installed deadline is now+defaultPipelineTimeout, where `now` was read
	// inside WithTimeout between `before` and `after`. So the deadline must land
	// in [before+budget, after+budget] — proving Check applied the default and
	// nothing wider.
	if lo, hi := before.Add(defaultPipelineTimeout), after.Add(defaultPipelineTimeout); dl.Before(lo) || dl.After(hi) {
		t.Errorf("installed deadline %v outside expected window [%v, %v] (now+defaultPipelineTimeout)", dl, lo, hi)
	}
}

// TestCheckPreservesCallerDeadline asserts that when the caller supplies its own
// (tighter) deadline, Check does NOT override it — the caller's bound wins.
func TestCheckPreservesCallerDeadline(t *testing.T) {
	client := &boundsClient{}
	// A caller deadline tighter than the default budget (90s << 5m), but still
	// generous enough that the run reaches the lift before it could expire — so
	// the test observes the PRESERVED caller deadline, not a deadline-exceeded
	// abort.
	callerDeadline := time.Now().Add(90 * time.Second)
	ctx, cancel := context.WithDeadline(context.Background(), callerDeadline)
	defer cancel()
	content := []byte("The system shall respond within 30 seconds.\n")

	if _, err := Check(ctx, "spec.md", content, Options{NoCache: true}, client, nil); err != nil {
		_ = err
	}

	if !client.called {
		t.Fatal("Lift was never called; cannot observe the propagated deadline")
	}
	dl, ok := client.gotCtx.Deadline()
	if !ok {
		t.Fatal("propagated context lost the caller's deadline")
	}
	// The caller's deadline must be preserved exactly — Check must not replace
	// it with the much-later default budget.
	if !dl.Equal(callerDeadline) {
		t.Errorf("deadline = %v, want the caller's %v (Check must not override a tighter caller deadline)", dl, callerDeadline)
	}
}
