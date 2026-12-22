package parse

import (
	"testing"
)

func TestParagraphsBasic(t *testing.T) {
	src := []byte(`The system shall respond within 30 seconds.

The system shall not log credentials.
`)
	got, err := Paragraphs("spec.md", src)
	if err != nil {
		t.Fatalf("Paragraphs: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 chunks, got %d: %+v", len(got), got)
	}
	if got[0].StartLine != 1 || got[0].EndLine != 1 {
		t.Errorf("chunk 0 lines = (%d,%d), want (1,1)", got[0].StartLine, got[0].EndLine)
	}
	if got[1].StartLine != 3 || got[1].EndLine != 3 {
		t.Errorf("chunk 1 lines = (%d,%d), want (3,3)", got[1].StartLine, got[1].EndLine)
	}
}

func TestParagraphsHashStableAcrossWhitespace(t *testing.T) {
	a, _ := Paragraphs("a.md", []byte("The system shall respond within 30 seconds.\n"))
	b, _ := Paragraphs("b.md", []byte("  The system shall respond   within 30 seconds.   \n"))
	if a[0].Hash != b[0].Hash {
		t.Errorf("hashes differ for whitespace-only variation: %q vs %q", a[0].Hash, b[0].Hash)
	}
}

func TestParagraphsHashChangesOnSubstantiveEdit(t *testing.T) {
	a, _ := Paragraphs("spec.md", []byte("The system shall respond within 30 seconds.\n"))
	b, _ := Paragraphs("spec.md", []byte("The system shall respond within 60 seconds.\n"))
	if a[0].Hash == b[0].Hash {
		t.Errorf("hashes should differ between 30s and 60s spec, both = %q", a[0].Hash)
	}
}

func TestParagraphsSkipHeadings(t *testing.T) {
	src := []byte(`# Authentication

The system shall require a password.

## Session

The session shall expire after one hour.
`)
	got, err := Paragraphs("spec.md", src)
	if err != nil {
		t.Fatalf("Paragraphs: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 chunks (headings skipped), got %d: %+v", len(got), got)
	}
	if got[0].StartLine != 3 {
		t.Errorf("first chunk starts on line %d, want 3 (heading on line 1 should be skipped)", got[0].StartLine)
	}
}

func TestParagraphsSkipCodeFences(t *testing.T) {
	src := []byte("The system shall respond within 30 seconds.\n\n```\ncode here\nmore code\n```\n\nThe system shall not log credentials.\n")
	got, err := Paragraphs("spec.md", src)
	if err != nil {
		t.Fatalf("Paragraphs: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 chunks (code fence body skipped), got %d: %+v", len(got), got)
	}
	for i, c := range got {
		if c.Text == "code here\nmore code" {
			t.Errorf("chunk %d contains code fence body: %q", i, c.Text)
		}
	}
}

func TestParagraphsMultilineParagraph(t *testing.T) {
	src := []byte(`The system shall respond
within 30 seconds of receiving a request,
and shall return HTTP 200.

A second paragraph.
`)
	got, err := Paragraphs("spec.md", src)
	if err != nil {
		t.Fatalf("Paragraphs: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 chunks, got %d: %+v", len(got), got)
	}
	if got[0].StartLine != 1 || got[0].EndLine != 3 {
		t.Errorf("multiline chunk lines = (%d,%d), want (1,3)", got[0].StartLine, got[0].EndLine)
	}
}

func TestParagraphsEmpty(t *testing.T) {
	got, err := Paragraphs("empty.md", []byte(""))
	if err != nil {
		t.Fatalf("Paragraphs: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("expected no chunks from empty input, got %d", len(got))
	}
}

func TestParagraphsTrailingNoNewline(t *testing.T) {
	src := []byte("The system shall respond within 30 seconds.")
	got, err := Paragraphs("spec.md", src)
	if err != nil {
		t.Fatalf("Paragraphs: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 chunk, got %d", len(got))
	}
}
