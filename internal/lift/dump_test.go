package lift

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/parse"
)

// captureStderr redirects the process's os.Stderr file descriptor to an OS
// pipe for the duration of fn, then restores it and returns everything fn
// wrote to stderr. The dump call sites in liftChunk warn directly to
// os.Stderr (not an injectable writer), so capturing the real descriptor is
// the only way to observe the non-fatal warning without a production change.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	orig := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stderr = w
	done := make(chan string, 1)
	go func() {
		bs, _ := io.ReadAll(r)
		done <- string(bs)
	}()
	fn()
	_ = w.Close()
	os.Stderr = orig
	return <-done
}

// readArtifact reads and decodes the dump artifact for a paragraph hash.
func readArtifact(t *testing.T, dir, hash string) dumpArtifact {
	t.Helper()
	bs, err := os.ReadFile(filepath.Join(dir, hash+".json"))
	if err != nil {
		t.Fatalf("read dump artifact for %s: %v", hash, err)
	}
	var art dumpArtifact
	if err := json.Unmarshal(bs, &art); err != nil {
		t.Fatalf("decode dump artifact for %s: %v", hash, err)
	}
	return art
}

// dumpChunk is a fixed paragraph used across the dump tests.
func dumpChunk() parse.Chunk {
	return parse.Chunk{
		SourceFile: "spec.md",
		Hash:       "d00000000000000000000000000000000000000000000000000000000000face",
		StartLine:  3,
		EndLine:    5,
		Text:       "The system shall log every request.",
	}
}

// oneConstraintResp is a stub response with a single obligation constraint.
func oneConstraintResp(chunk parse.Chunk) string {
	return mustJSON(dsl.Paragraph{
		Hash: chunk.Hash, StartLine: chunk.StartLine, EndLine: chunk.EndLine, Text: chunk.Text,
		Constraints: []dsl.Constraint{
			{ID: chunk.Hash + ":0", Kind: dsl.KindObligation, Actor: "system", Action: "log every request"},
		},
	})
}

// TestDumpWritesArtifactWithAllStages verifies a fresh lift produces one
// artifact carrying paragraph identity, every per-sample stage (count ==
// SampleCount), and the merge — none of it served from cache.
func TestDumpWritesArtifactWithAllStages(t *testing.T) {
	cacheDir := t.TempDir()
	dumpDir := t.TempDir()
	chunk := dumpChunk()
	fc := &fakeClient{responses: map[string]string{chunk.Hash: oneConstraintResp(chunk)}}

	opts := Options{CacheDir: cacheDir, LLMClient: fc, SampleCount: 3, DumpDir: dumpDir}
	if _, err := Lift(context.Background(), []parse.Chunk{chunk}, opts); err != nil {
		t.Fatalf("Lift: %v", err)
	}

	art := readArtifact(t, dumpDir, chunk.Hash)
	if art.Hash != chunk.Hash || art.SourceFile != chunk.SourceFile ||
		art.StartLine != chunk.StartLine || art.EndLine != chunk.EndLine || art.Text != chunk.Text {
		t.Errorf("artifact identity mismatch: got %+v", art)
	}
	if art.ServedFromCache {
		t.Error("fresh lift must not be served_from_cache")
	}
	if len(art.PerSample) != 3 {
		t.Errorf("expected per-sample count == SampleCount (3), got %d", len(art.PerSample))
	}
	for i, cs := range art.PerSample {
		if len(cs) != 1 {
			t.Errorf("sample %d: expected 1 constraint, got %d", i, len(cs))
		}
	}
	if len(art.Merge) != 1 {
		t.Errorf("expected 1 merge constraint, got %d", len(art.Merge))
	}
	// LiftIdentity is empty for fakeClient (no LiftIdentifier) — a meaningful
	// signal, not an error.
	if art.LiftIdentity != "" {
		t.Errorf("expected empty LiftIdentity for stub-like client, got %q", art.LiftIdentity)
	}
}

// TestDumpCacheServedArtifactSaysSo verifies that a cache-served paragraph is
// dumped with served_from_cache=true and NO fabricated per-sample stage.
func TestDumpCacheServedArtifactSaysSo(t *testing.T) {
	cacheDir := t.TempDir()
	dumpDir := t.TempDir()
	chunk := dumpChunk()
	fc := &fakeClient{responses: map[string]string{chunk.Hash: oneConstraintResp(chunk)}}

	// First run warms the cache (dump off so we observe only the cache-served
	// dump on the second run).
	warm := Options{CacheDir: cacheDir, LLMClient: fc, SampleCount: 1}
	if _, err := Lift(context.Background(), []parse.Chunk{chunk}, warm); err != nil {
		t.Fatalf("warm Lift: %v", err)
	}

	// Second run hits the cache AND dumps.
	served := Options{CacheDir: cacheDir, LLMClient: fc, SampleCount: 1, DumpDir: dumpDir}
	if _, err := Lift(context.Background(), []parse.Chunk{chunk}, served); err != nil {
		t.Fatalf("served Lift: %v", err)
	}
	if fc.calls != 1 {
		t.Fatalf("expected the second run to be a cache hit (1 total call), got %d", fc.calls)
	}

	art := readArtifact(t, dumpDir, chunk.Hash)
	if !art.ServedFromCache {
		t.Error("cache-served artifact must say served_from_cache=true")
	}
	if art.PerSample != nil {
		t.Errorf("cache-served artifact must not fabricate per-sample stages, got %d", len(art.PerSample))
	}
	if len(art.Merge) != 1 {
		t.Errorf("cache-served artifact must record the cached merge, got %d constraints", len(art.Merge))
	}
}

// TestDumpDoesNotAlterDocument verifies the returned Document/Diagnostics are
// byte-identical with and without DumpDir set — the stdout-identity guarantee
// at the lift-package boundary (stdout is a pure function of these).
func TestDumpDoesNotAlterDocument(t *testing.T) {
	chunk := dumpChunk()
	resp := oneConstraintResp(chunk)

	run := func(dumpDir string) (dsl.Document, []Diagnostic) {
		fc := &fakeClient{responses: map[string]string{chunk.Hash: resp}}
		opts := Options{CacheDir: t.TempDir(), LLMClient: fc, SampleCount: 3, DumpDir: dumpDir}
		res, err := Lift(context.Background(), []parse.Chunk{chunk}, opts)
		if err != nil {
			t.Fatalf("Lift: %v", err)
		}
		return res.Document, res.Diagnostics
	}

	docOff, diagOff := run("")
	docOn, diagOn := run(t.TempDir())

	bOff, _ := json.Marshal(struct {
		D dsl.Document
		G []Diagnostic
	}{docOff, diagOff})
	bOn, _ := json.Marshal(struct {
		D dsl.Document
		G []Diagnostic
	}{docOn, diagOn})
	if string(bOff) != string(bOn) {
		t.Errorf("Document/Diagnostics differ with dump on vs off:\noff=%s\non =%s", bOff, bOn)
	}
}

// TestDumpCoexistsWithNoCache verifies the dump writes even when NoCache is
// set — the dump is instrumentation, independent of caching.
func TestDumpCoexistsWithNoCache(t *testing.T) {
	dumpDir := t.TempDir()
	chunk := dumpChunk()
	fc := &fakeClient{responses: map[string]string{chunk.Hash: oneConstraintResp(chunk)}}

	opts := Options{
		CacheDir: t.TempDir(), LLMClient: fc, SampleCount: 3,
		NoCache: true, DumpDir: dumpDir,
	}
	if _, err := Lift(context.Background(), []parse.Chunk{chunk}, opts); err != nil {
		t.Fatalf("Lift: %v", err)
	}
	art := readArtifact(t, dumpDir, chunk.Hash)
	if art.ServedFromCache {
		t.Error("with --no-cache the lift is fresh; served_from_cache must be false")
	}
	if len(art.PerSample) != 3 {
		t.Errorf("expected 3 per-sample stages with --no-cache, got %d", len(art.PerSample))
	}
}

// TestDumpWriteFailureIsNonFatal pins the never-fatal invariant of the two
// dump call sites in liftChunk: a failed dump write must be swallowed to a
// stderr warning and the lift must complete unchanged. The failure is
// injected by placing a regular FILE at the DumpDir path — writeDumpArtifact
// then tries to write <file>/<hash>.json, which fails with ENOTDIR on Linux.
//
// Mutation guard: if either call site is changed from
//
//	fmt.Fprintf(os.Stderr, "nomos: lift-dump: %v\n", err)
//
// to `return err`, Lift would surface the write error and this test's
// "expected successful lift" assertion would fail.
func TestDumpWriteFailureIsNonFatal(t *testing.T) {
	chunk := dumpChunk()
	resp := oneConstraintResp(chunk)

	// First, capture the reference lift result with dumping OFF. The dump is
	// pure instrumentation, so the fresh-lift path's Document/Diagnostics must
	// be byte-identical whether the dump write succeeds, is off, or FAILS.
	refClient := &fakeClient{responses: map[string]string{chunk.Hash: resp}}
	refOpts := Options{CacheDir: t.TempDir(), LLMClient: refClient, SampleCount: 3}
	ref, err := Lift(context.Background(), []parse.Chunk{chunk}, refOpts)
	if err != nil {
		t.Fatalf("reference Lift (dump off): %v", err)
	}

	// Now place a FILE where the dump dir should be, so every dump write fails.
	badDumpPath := filepath.Join(t.TempDir(), "dump-is-a-file")
	if err := os.WriteFile(badDumpPath, []byte("not a directory"), 0o644); err != nil {
		t.Fatalf("seed blocking file at dump path: %v", err)
	}

	fc := &fakeClient{responses: map[string]string{chunk.Hash: resp}}
	opts := Options{CacheDir: t.TempDir(), LLMClient: fc, SampleCount: 3, DumpDir: badDumpPath}

	var (
		got     LiftResult
		liftErr error
	)
	stderr := captureStderr(t, func() {
		got, liftErr = Lift(context.Background(), []parse.Chunk{chunk}, opts)
	})

	// Invariant 1: the lift succeeded despite the dump-write failure.
	if liftErr != nil {
		t.Fatalf("expected successful lift despite dump-write failure, got error: %v", liftErr)
	}

	// Invariant 2: the result is unchanged — the dump did not perturb the
	// Document or Diagnostics that stdout is a pure function of.
	bRef, _ := json.Marshal(struct {
		D dsl.Document
		G []Diagnostic
	}{ref.Document, ref.Diagnostics})
	bGot, _ := json.Marshal(struct {
		D dsl.Document
		G []Diagnostic
	}{got.Document, got.Diagnostics})
	if string(bRef) != string(bGot) {
		t.Errorf("dump-write failure altered the lift result:\nref=%s\ngot=%s", bRef, bGot)
	}

	// Invariant 3: the warning reached the stderr writer. A regression to
	// `return err` would never emit this line (it would abort first).
	if !strings.Contains(stderr, "nomos: lift-dump:") {
		t.Errorf("expected a %q warning on stderr, got: %q", "nomos: lift-dump:", stderr)
	}

	// And the blocking file is untouched — no artifact was smuggled past it.
	if fi, err := os.Stat(badDumpPath); err != nil || fi.IsDir() {
		t.Errorf("blocking file should remain a regular file, stat err=%v isDir=%v", err, fi != nil && fi.IsDir())
	}
}
