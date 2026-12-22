package lift

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/to-lose-letrec/nomos/internal/canon"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// StubClient is an LLMClient that replays canned responses keyed by
// paragraph hash. It is the default for local development and tests:
// no API key, no network call, deterministic. Drop a JSON file at
// `<StubDir>/<hash>.json` with the structured-output payload that a
// real LLM would have produced, and StubClient returns it verbatim
// when Lift is invoked with that hash.
//
// The on-disk shape per stub file is the dsl.Paragraph JSON. Authors
// hand-write these for fixtures.
type StubClient struct {
	// StubDir is the directory holding canned per-hash responses. If
	// empty, DefaultStubDir is used.
	StubDir string
}

// DefaultStubDir is the relative directory checked when StubClient.StubDir
// is empty. Lives alongside the spec in the working directory so a
// project can ship fixtures with its source.
const DefaultStubDir = ".nomos/stub-lifts"

// ErrStubMiss is returned by StubClient.Lift when no canned response
// exists for the requested hash. The error wraps the path checked so
// authors can spot a typo or missing fixture.
var ErrStubMiss = errors.New("lift: stub fixture not found")

// Lift looks up <StubDir>/<chunk.Hash>.json and returns its contents
// verbatim. The vocab and schema arguments are ignored — fixtures are
// pre-formed and indexed only by content hash.
func (s *StubClient) Lift(ctx context.Context, chunk parse.Chunk, vocab canon.Vocab, schema string) (string, error) {
	_ = vocab
	dir := s.StubDir
	if dir == "" {
		dir = DefaultStubDir
	}
	path := filepath.Join(dir, chunk.Hash+".json")
	bs, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("%w: %s", ErrStubMiss, path)
		}
		return "", err
	}
	return string(bs), nil
}
