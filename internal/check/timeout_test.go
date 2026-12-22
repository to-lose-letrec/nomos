package check

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// hangingLLM never answers: every lift waits for its context to end, the way a
// request to an unresponsive model does.
type hangingLLM struct{}

func (hangingLLM) Lift(ctx context.Context, _ parse.Chunk, _ canon.Vocab, _ string) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}

const oneRequirement = "The service shall log every request.\n"

func TestDefaultTimeoutIsFiveMinutesUntilSet(t *testing.T) {
	t.Cleanup(func() { SetDefaultTimeout(0) })
	if got := DefaultTimeout(); got != 5*time.Minute {
		t.Fatalf("DefaultTimeout() = %s, want 5m0s", got)
	}
	SetDefaultTimeout(20 * time.Minute)
	if got := DefaultTimeout(); got != 20*time.Minute {
		t.Errorf("after SetDefaultTimeout(20m): DefaultTimeout() = %s", got)
	}
	// Neither zero nor a negative value may leave a check unbounded.
	for _, d := range []time.Duration{0, -time.Second} {
		SetDefaultTimeout(d)
		if got := DefaultTimeout(); got != 5*time.Minute {
			t.Errorf("after SetDefaultTimeout(%s): DefaultTimeout() = %s, want 5m0s", d, got)
		}
	}
}

func TestCheckStopsAtTheDefaultTimeoutAndNamesIt(t *testing.T) {
	t.Cleanup(func() { SetDefaultTimeout(0) })
	SetDefaultTimeout(150 * time.Millisecond)

	var diag bytes.Buffer
	start := time.Now()
	res, err := Check(context.Background(), "spec.md", []byte(oneRequirement),
		Options{NoCache: true, CacheDir: t.TempDir()}, hangingLLM{}, &diag)
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("Check took %s; the 150ms limit did not stop it", elapsed)
	}
	if err == nil || !strings.Contains(err.Error(), "reached the 150ms time limit before the check finished") {
		t.Errorf("err = %v; want an error naming the limit that stopped the run", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v; want it to wrap context.DeadlineExceeded", err)
	}
	if res.AllDecided {
		t.Error("AllDecided is true for a run the time limit cut short; it must never read as fully verified")
	}
}

func TestCallerDeadlineWinsOverTheDefaultTimeout(t *testing.T) {
	t.Cleanup(func() { SetDefaultTimeout(0) })
	SetDefaultTimeout(time.Hour)

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	var diag bytes.Buffer
	start := time.Now()
	res, err := Check(ctx, "spec.md", []byte(oneRequirement),
		Options{NoCache: true, CacheDir: t.TempDir()}, hangingLLM{}, &diag)
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("Check took %s; the caller's 150ms deadline did not stop it", elapsed)
	}
	// The limit that stopped this run was the caller's, so Check does not
	// claim it as its own, but the run is still an error and never a verdict.
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v; want an error wrapping context.DeadlineExceeded", err)
	}
	if strings.Contains(err.Error(), "time limit") {
		t.Errorf("Check named a limit it did not apply: %v", err)
	}
	if res.AllDecided {
		t.Error("AllDecided is true for a run the caller's deadline cut short")
	}
}
