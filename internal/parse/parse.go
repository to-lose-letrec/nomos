// Package parse extracts paragraph-shaped chunks from Markdown and plain-text
// spec files, with the file:line provenance Nomos needs to cite defects back
// to source.
//
// A "paragraph" here is a run of non-blank lines separated from neighbouring
// runs by one or more blank lines. Markdown structure markers — heading lines
// (#, ##, …) and fenced code blocks (```) — are not lifted as paragraphs;
// they would never carry constraints. The splitter is conservative on
// purpose: it would rather over-split than fuse two unrelated requirements
// into one Chunk and have the LLM confuse them.
//
// Each chunk carries a content hash computed over the normalised text
// (whitespace collapsed; leading and trailing whitespace trimmed). Whitespace-
// only edits therefore do not invalidate the lift cache, but any substantive
// change does.
package parse

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// Chunk is the parser's output: a paragraph of source text with the
// provenance Nomos needs to cite it.
type Chunk struct {
	SourceFile string `json:"source_file"`
	Hash       string `json:"hash"`
	StartLine  int    `json:"start_line"`
	EndLine    int    `json:"end_line"`
	Text       string `json:"text"`
}

// Paragraphs splits src into Chunks. The path is recorded verbatim on each
// chunk as SourceFile; the caller is expected to normalise it first if
// needed.
func Paragraphs(path string, src []byte) ([]Chunk, error) {
	var chunks []Chunk
	scanner := bufio.NewScanner(bytes.NewReader(src))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var current []string
	var startLine int
	lineNum := 0
	inCodeFence := false

	flush := func(endLine int) {
		if len(current) == 0 {
			return
		}
		raw := strings.Join(current, "\n")
		normalized := normalize(raw)
		if normalized == "" {
			current = nil
			return
		}
		chunks = append(chunks, Chunk{
			SourceFile: path,
			Hash:       hash(normalized),
			StartLine:  startLine,
			EndLine:    endLine,
			Text:       raw,
		})
		current = nil
	}

	for scanner.Scan() {
		lineNum++
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)

		// Code-fence handling: a line that is exactly ``` (with optional
		// language tag) toggles fence state. Lines inside a fence are
		// skipped entirely; they cannot start or end a paragraph.
		if strings.HasPrefix(trimmed, "```") {
			if len(current) > 0 {
				flush(lineNum - 1)
			}
			inCodeFence = !inCodeFence
			continue
		}
		if inCodeFence {
			continue
		}

		// Blank line: close the current paragraph if any.
		if trimmed == "" {
			if len(current) > 0 {
				flush(lineNum - 1)
			}
			continue
		}

		// Markdown heading: never part of a paragraph. Close any pending
		// paragraph and skip the heading itself.
		if isHeading(trimmed) {
			if len(current) > 0 {
				flush(lineNum - 1)
			}
			continue
		}

		// Otherwise: append to the current paragraph.
		if len(current) == 0 {
			startLine = lineNum
		}
		current = append(current, line)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	flush(lineNum)

	return chunks, nil
}

// normalize collapses internal whitespace runs to a single space and trims
// outer whitespace. It is used only for hashing; the original Text on the
// Chunk preserves the source's formatting.
func normalize(s string) string {
	fields := strings.Fields(s)
	return strings.Join(fields, " ")
}

// hash returns a hex-encoded SHA-256 of the normalised text. The hash is the
// stable cache key for the lift step.
func hash(normalized string) string {
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

// isHeading reports whether a (trimmed) line is a Markdown ATX heading. We
// also treat Setext underlines (=== or ---) as structural and skip them via
// blank-line handling — they aren't trimmed-empty so they'd otherwise glue
// onto an adjacent paragraph; the caller-side handling for Setext is
// approximated by the heading detector picking up the heading text in a
// later pass. For now we accept that Setext-style headings will be lifted as
// paragraphs along with their content, since real engineering specs almost
// always use ATX.
func isHeading(trimmed string) bool {
	return strings.HasPrefix(trimmed, "#")
}
