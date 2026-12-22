package parse

import (
	"testing"
)

// FuzzParseParagraphs asserts the core robustness invariant of the spec
// parser: Paragraphs is the first thing untrusted client input hits, so on
// ANY bytes it must never panic and must always return. An error is an
// acceptable outcome; a panic or non-termination is not.
func FuzzParseParagraphs(f *testing.F) {
	seeds := [][]byte{
		// Empty input.
		{},
		// Heading-only document (no paragraphs to lift).
		[]byte("# Authentication\n## Session\n"),
		// A normal multi-paragraph spec.
		[]byte("# Spec\n\nThe system shall respond within 30 seconds.\n\nThe system shall not log credentials.\n"),
		// Multi-byte UTF-8.
		[]byte(" The système shall répond within 30 secondes — 日本語 ✓\n"),
		// Control characters interleaved with text.
		[]byte("text\x00\x01\x02\twith\rcontrol\x1bchars\x7f here\n"),
		// Unterminated code fence: exercises the inCodeFence path running off
		// the end of input.
		[]byte("Before fence.\n\n```go\nfunc main() {}\n"),
		// Whitespace-only body.
		[]byte("   \n\t\n  \n"),
		// No trailing newline.
		[]byte("The system shall respond within 30 seconds."),
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, src []byte) {
		chunks, err := Paragraphs("fuzz.md", src)
		if err != nil {
			// An error is a legitimate outcome; the invariant is that we
			// returned at all rather than panicking or hanging.
			return
		}
		// Light, cheap structural sanity — do not over-constrain.
		for i, c := range chunks {
			if c.StartLine > c.EndLine {
				t.Errorf("chunk %d: StartLine %d > EndLine %d", i, c.StartLine, c.EndLine)
			}
			if c.SourceFile != "fuzz.md" {
				t.Errorf("chunk %d: SourceFile = %q, want %q", i, c.SourceFile, "fuzz.md")
			}
		}
	})
}
