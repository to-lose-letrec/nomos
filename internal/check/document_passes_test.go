package check

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// twoPassClient fails both document-level passes after a pause, and records
// whether they were ever in flight together.
type twoPassClient struct {
	mu       sync.Mutex
	inFlight int
	peak     int
	passes   []string
}

func (c *twoPassClient) pass(name string) error {
	c.mu.Lock()
	c.inFlight++
	if c.inFlight > c.peak {
		c.peak = c.inFlight
	}
	c.passes = append(c.passes, name)
	c.mu.Unlock()
	time.Sleep(60 * time.Millisecond)
	c.mu.Lock()
	c.inFlight--
	c.mu.Unlock()
	return errors.New(name + " unavailable")
}

func (c *twoPassClient) Normalize(context.Context, []string, string) (string, error) {
	return "", c.pass("vocabulary")
}

func (c *twoPassClient) BuildCensus(context.Context, []string, string) (string, error) {
	return "", c.pass("census")
}

func (c *twoPassClient) Lift(_ context.Context, chunk parse.Chunk, _ canon.Vocab, _ string) (string, error) {
	return `{"hash":"` + chunk.Hash + `","constraints":[]}`, nil
}

const twoConditionals = "When the door is open, the system shall sound the alarm.\n\n" +
	"When the door is closed, the system shall silence the alarm.\n"

func runTwoPasses(t *testing.T) (*twoPassClient, string) {
	t.Helper()
	c := &twoPassClient{}
	var diag bytes.Buffer
	_, _ = Check(context.Background(), "spec.md", []byte(twoConditionals),
		Options{NoCache: true, CacheDir: t.TempDir()}, c, &diag)
	if len(c.passes) != 2 {
		t.Fatalf("passes run: %v; want the vocabulary pass and the census pass", c.passes)
	}
	return c, diag.String()
}

// The vocabulary pass and the census pass do not use each other's output, so
// they are in flight together, and their diagnostics still come out in the
// order a sequential run prints them.
func TestDocumentPassesRunSideBySide(t *testing.T) {
	c, diag := runTwoPasses(t)
	if c.peak != 2 {
		t.Errorf("at most %d document-level pass in flight; want both at once", c.peak)
	}
	vocab := strings.Index(diag, "continuing without cross-paragraph vocabulary")
	census := strings.Index(diag, "continuing without document-level census")
	if vocab < 0 || census < 0 || vocab > census {
		t.Errorf("diagnostics are not vocabulary first, then census:\n%s", diag)
	}
}

func TestDocumentPassesRunInOrderAtConcurrencyOne(t *testing.T) {
	t.Cleanup(func() { lift.SetDefaultConcurrency(0) })
	lift.SetDefaultConcurrency(1)
	c, serialDiag := runTwoPasses(t)
	if c.peak != 1 {
		t.Errorf("%d document-level passes in flight at concurrency 1", c.peak)
	}
	if c.passes[0] != "vocabulary" || c.passes[1] != "census" {
		t.Errorf("passes ran in the order %v; want vocabulary, then census", c.passes)
	}
	lift.SetDefaultConcurrency(0)
	_, defaultDiag := runTwoPasses(t)
	if serialDiag != defaultDiag {
		t.Errorf("diagnostics differ between concurrency 1 and the default\nat 1:\n%s\nat default:\n%s", serialDiag, defaultDiag)
	}
}
