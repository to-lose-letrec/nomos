package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// countCorpusFiles returns the number of .md and .expected.json files directly
// under dir.
func countCorpusFiles(t *testing.T, dir string) (md, expected int) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read out-dir %s: %v", dir, err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		switch {
		case strings.HasSuffix(name, ".expected.json"):
			expected++
		case strings.HasSuffix(name, ".md"):
			md++
		}
	}
	return md, expected
}

// fileSet returns the sorted set of basenames directly under dir, for
// determinism comparison.
func fileSet(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read out-dir %s: %v", dir, err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		names = append(names, e.Name())
	}
	// os.ReadDir already returns entries sorted by name.
	return names
}

// TestCorpusGenerateEmitsPairsAndScores generates a small corpus to a temp dir
// and asserts: exactly --count .md files and --count .expected.json files are
// written, and a score report prints to stdout. z3 may be absent in CI — the
// test never requires non-zero detection scores, only that the files land and
// the report renders.
func TestCorpusGenerateEmitsPairsAndScores(t *testing.T) {
	outDir := t.TempDir()
	const count = 9

	var stdout, stderr bytes.Buffer
	code := run([]string{"corpus", "generate",
		"--count=" + itoa(count),
		"--seed=1",
		"--out-dir=" + outDir,
	}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("corpus generate exit = %d, want %d; stderr:\n%s", code, exitOK, stderr.String())
	}

	md, expected := countCorpusFiles(t, outDir)
	if md != count {
		t.Errorf(".md file count = %d, want %d", md, count)
	}
	if expected != count {
		t.Errorf(".expected.json file count = %d, want %d", expected, count)
	}

	out := stdout.String()
	if !strings.Contains(out, "emitted") {
		t.Errorf("stdout missing emit line; got:\n%s", out)
	}
	// The score-report table header is always printed regardless of z3.
	if !strings.Contains(out, "precision") || !strings.Contains(out, "recall") {
		t.Errorf("stdout missing score report table; got:\n%s", out)
	}
}

// TestCorpusGenerateMissingOutDir asserts the required --out-dir flag is
// enforced with a usage exit (2).
func TestCorpusGenerateMissingOutDir(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"corpus", "generate", "--count=3"}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("corpus generate without --out-dir exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "--out-dir is required") {
		t.Errorf("stderr missing required-flag message; got:\n%s", stderr.String())
	}
}

// TestCorpusUnknownSubcommand asserts an unknown `corpus <subcmd>` is a usage
// error (2).
func TestCorpusUnknownSubcommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"corpus", "frobnicate"}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("unknown corpus subcommand exit = %d, want %d", code, exitUsage)
	}
}

// TestCorpusNoSubcommand asserts a bare `corpus` prints usage and exits 2.
func TestCorpusNoSubcommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"corpus"}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("bare corpus exit = %d, want %d", code, exitUsage)
	}
}

// TestCorpusGenerateBadCount asserts a malformed --count value is a usage error
// (flag parse failure exits 2).
func TestCorpusGenerateBadCount(t *testing.T) {
	outDir := t.TempDir()
	var stdout, stderr bytes.Buffer
	code := run([]string{"corpus", "generate", "--count=notanint", "--out-dir=" + outDir}, &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("bad --count exit = %d, want %d", code, exitUsage)
	}
}

// TestCorpusGenerateCountParses confirms a valid --count is honoured (drives
// the number of emitted pairs).
func TestCorpusGenerateCountParses(t *testing.T) {
	outDir := t.TempDir()
	const count = 4
	var stdout, stderr bytes.Buffer
	code := run([]string{"corpus", "generate", "--count=" + itoa(count), "--out-dir=" + outDir}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("corpus generate exit = %d, want %d; stderr:\n%s", code, exitOK, stderr.String())
	}
	md, _ := countCorpusFiles(t, outDir)
	if md != count {
		t.Errorf("emitted .md count = %d, want %d (--count not honoured)", md, count)
	}
}

// TestCorpusGenerateDeterministic asserts the same seed+count yields the same
// file set across two independent runs into separate dirs.
func TestCorpusGenerateDeterministic(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	const count = 7

	for _, d := range []string{dirA, dirB} {
		var stdout, stderr bytes.Buffer
		code := run([]string{"corpus", "generate",
			"--count=" + itoa(count),
			"--seed=42",
			"--out-dir=" + d,
		}, &stdout, &stderr)
		if code != exitOK {
			t.Fatalf("corpus generate into %s exit = %d, want %d; stderr:\n%s", d, code, exitOK, stderr.String())
		}
	}

	setA := fileSet(t, dirA)
	setB := fileSet(t, dirB)
	if strings.Join(setA, "\n") != strings.Join(setB, "\n") {
		t.Errorf("file sets differ for same seed+count:\nA: %v\nB: %v", setA, setB)
	}

	// Byte-for-byte determinism of the .md bodies too: pick the first .md and
	// compare its contents across runs.
	for _, name := range setA {
		if !strings.HasSuffix(name, ".md") {
			continue
		}
		a, err := os.ReadFile(filepath.Join(dirA, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		b, err := os.ReadFile(filepath.Join(dirB, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if !bytes.Equal(a, b) {
			t.Errorf("%s differs across runs with the same seed", name)
		}
		break
	}
}
