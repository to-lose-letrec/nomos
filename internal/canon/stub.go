package canon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// DefaultStubDir is the directory StubNormalizer checks when Dir is
// empty. Lives alongside the lift stub directory.
const DefaultStubDir = ".nomos/stub-vocab"

// ErrStubMiss is returned when no canned response exists for the
// requested phrase set.
var ErrStubMiss = errors.New("canon: stub fixture not found")

// StubNormalizer is a Normalizer that replays canned responses from a
// fixture directory, keyed by the SHA-256 of the sorted-joined phrase
// list. Drop a JSON file at `<Dir>/<sha256>.json` with the
// NormalizerSchema-shaped payload and the stub returns it verbatim.
type StubNormalizer struct {
	Dir string
}

// Normalize looks up <Dir>/<hash(phrases)>.json and returns its
// contents. The schema argument is ignored.
func (s *StubNormalizer) Normalize(ctx context.Context, phrases []string, schema string) (string, error) {
	dir := s.Dir
	if dir == "" {
		dir = DefaultStubDir
	}
	key := PhrasesKey(phrases)
	path := filepath.Join(dir, key+".json")
	bs, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("%w: %s", ErrStubMiss, path)
		}
		return "", err
	}
	return string(bs), nil
}

// PhrasesKey returns the cache-style key for a phrase list: SHA-256
// over the sorted, newline-joined phrases. Exported so test authors can
// compute the expected filename when seeding fixtures.
func PhrasesKey(phrases []string) string {
	sorted := append([]string(nil), phrases...)
	sort.Strings(sorted)
	sum := sha256.Sum256([]byte(joined(sorted)))
	return hex.EncodeToString(sum[:])
}
