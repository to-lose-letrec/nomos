// Package fidelity loads lifted paragraphs from disk for fidelity scoring.
//
// It is a dsl-only leaf: it deliberately does not import internal/lift, even
// though it must read both on-disk shapes that lift produces. Coupling fidelity
// to lift would drag the LLM-client and caching machinery into a package whose
// only job is to read JSON; instead we duplicate the small wrapped-entry shape
// here. The shape is pinned by dsl.SchemaVersion, so drift is caught by the
// schema tests rather than by an import edge.
package fidelity

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/to-lose-letrec/nomos/internal/dsl"
)

// wrappedEntry mirrors the cache-wrapped on-disk shape produced by
// internal/lift (see internal/lift/cache.go's cachedEntry): a schema-version
// stamp alongside the paragraph payload. Declared locally so fidelity stays a
// dsl-only leaf rather than importing lift.
type wrappedEntry struct {
	SchemaVersion string        `json:"schema_version"`
	Paragraph     dsl.Paragraph `json:"paragraph"`
}

// LoadDir reads every *.json file in dir and returns the lifted paragraphs
// keyed by paragraph hash (dsl.Paragraph.Hash).
//
// Two on-disk shapes are accepted per file:
//
//   - cache-wrapped: {"schema_version":"v0","paragraph":{...dsl.Paragraph...}}
//     as written by internal/lift into .nomos/lifts.
//   - bare: a top-level dsl.Paragraph, as in the stub-lift testdata.
//
// Detection tries the wrapped form first; a non-empty paragraph hash means the
// wrapped parse succeeded. Otherwise the bytes are parsed as a bare paragraph.
// A file that yields a non-empty hash under neither parse is an error (it is
// not silently skipped), as is any read or directory-listing failure.
func LoadDir(dir string) (map[string]dsl.Paragraph, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("fidelity: read dir %s: %w", dir, err)
	}

	out := make(map[string]dsl.Paragraph)
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		path := filepath.Join(dir, e.Name())
		para, err := loadFile(path)
		if err != nil {
			return nil, err
		}
		out[para.Hash] = para
	}
	return out, nil
}

// loadFile parses a single lift file, accepting either the cache-wrapped or the
// bare dsl.Paragraph shape. It returns a wrapped error when the bytes parse as
// neither (rather than silently skipping the file).
func loadFile(path string) (dsl.Paragraph, error) {
	bs, err := os.ReadFile(path)
	if err != nil {
		return dsl.Paragraph{}, fmt.Errorf("fidelity: read %s: %w", path, err)
	}

	var wrapped wrappedEntry
	if err := json.Unmarshal(bs, &wrapped); err == nil && wrapped.Paragraph.Hash != "" {
		return wrapped.Paragraph, nil
	}

	var bare dsl.Paragraph
	if err := json.Unmarshal(bs, &bare); err == nil && bare.Hash != "" {
		return bare, nil
	}

	return dsl.Paragraph{}, fmt.Errorf("fidelity: %s parses as neither a wrapped cache entry nor a bare paragraph (no non-empty hash)", path)
}
