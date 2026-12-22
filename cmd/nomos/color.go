// Terminal colour for the text report of `nomos check`.
//
// The report renderers stay colour-free: their output is pinned by tests and
// read by other tools. When the report is going to an interactive terminal,
// colorWriter wraps the destination and paints each complete line by its role
// (a finding's tag, a side label, the quoted prose, the verdict). The text
// itself is never altered, so stripping the escape codes yields the plain
// report byte for byte. The one exception is an interactive terminal of known
// width: there, a line too long for the window is broken at a word boundary
// with a hanging indent, instead of being cut mid-word by the terminal.
package main

import (
	"bytes"
	"io"
	"os"
	"regexp"
	"strings"
)

const (
	ansiReset     = "\x1b[0m"
	ansiBold      = "\x1b[1m"
	ansiDim       = "\x1b[2m"
	ansiRedBold   = "\x1b[1;31m"
	ansiGreenBold = "\x1b[1;32m"
	ansiYellow    = "\x1b[1;33m"
	ansiCyan      = "\x1b[36m"
	ansiCyanBold  = "\x1b[1;36m"
)

// useColor resolves a --color value (auto, always, never) for the writer w.
// auto colours only an interactive terminal, and honours NO_COLOR.
func useColor(mode string, w io.Writer) (on, ok bool) {
	switch mode {
	case "always":
		return true, true
	case "never":
		return false, true
	case "auto":
		return isTerminal(w) && os.Getenv("NO_COLOR") == "", true
	}
	return false, false
}

// colorWriter paints the text report line by line. Write buffers a trailing
// partial line; Flush writes whatever remains.
type colorWriter struct {
	w     io.Writer
	width int // terminal columns; 0 = unknown, do not wrap
	buf   []byte
}

var (
	reFindingTag = regexp.MustCompile(`^(\[[A-Z][A-Z _-]*\])(.*)$`)
	reSide       = regexp.MustCompile(`^(\s+)(\([A-Z]\)) (\S+:\d+(?:-\d+)?)( — )(.*)$`)
	reQuote      = regexp.MustCompile(`^\s+\| `)
	reMenuItem   = regexp.MustCompile(`^(\s+- )(\[[a-z_]+\])(.*)$`)
	reHeading    = regexp.MustCompile(`^\s*(These requirements cannot both hold:|Repair menu:|questions:|defects:|unverifiable:)\s*$`)
	reMuted      = regexp.MustCompile(`^(\s*constraint ids:|summary:|note:)`)
)

func (c *colorWriter) Write(p []byte) (int, error) {
	c.buf = append(c.buf, p...)
	for {
		i := bytes.IndexByte(c.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		for _, piece := range c.render(string(c.buf[:i])) {
			if _, err := io.WriteString(c.w, piece+"\n"); err != nil {
				return 0, err
			}
		}
		c.buf = c.buf[i+1:]
	}
}

// Flush writes a trailing line that did not end in a newline.
func (c *colorWriter) Flush() error {
	if len(c.buf) == 0 {
		return nil
	}
	_, err := io.WriteString(c.w, paintReportLine(string(c.buf)))
	c.buf = nil
	return err
}

// render paints one report line, first breaking it to the terminal width when
// that is known. Continuation pieces get a hanging indent and, for quoted
// prose, the quote's own gutter and shade.
func (c *colorWriter) render(line string) []string {
	if c.width <= 0 || len([]rune(line)) <= c.width {
		return []string{paintReportLine(line)}
	}
	indent := line[:len(line)-len(strings.TrimLeft(line, " "))]
	hang, quote := indent+"  ", false
	switch {
	case reQuote.MatchString(line):
		hang, quote = indent+"| ", true
	case reSide.MatchString(line):
		hang = indent + "    "
	}
	var out []string
	cur := ""
	flush := func() {
		if len(out) == 0 {
			out = append(out, paintReportLine(cur))
		} else if quote {
			out = append(out, ansiDim+hang+cur+ansiReset)
		} else {
			out = append(out, hang+cur)
		}
	}
	for _, word := range strings.Fields(line) {
		lead := len([]rune(hang))
		if len(out) == 0 {
			lead = 0
		}
		if cur != "" && lead+len([]rune(cur))+1+len([]rune(word)) > c.width {
			flush()
			cur = word
			continue
		}
		switch {
		case cur != "":
			cur += " " + word
		case len(out) == 0:
			cur = indent + word
		default:
			cur = word
		}
	}
	flush()
	return out
}

func paintReportLine(line string) string {
	switch {
	case line == "":
		return line
	case reFindingTag.MatchString(line):
		m := reFindingTag.FindStringSubmatch(line)
		return ansiRedBold + m[1] + ansiReset + ansiDim + m[2] + ansiReset
	case reSide.MatchString(line):
		m := reSide.FindStringSubmatch(line)
		return m[1] + ansiYellow + m[2] + ansiReset + " " + ansiCyan + m[3] + ansiReset + ansiDim + m[4] + ansiReset + m[5]
	case reQuote.MatchString(line):
		return ansiDim + line + ansiReset
	case reMenuItem.MatchString(line):
		m := reMenuItem.FindStringSubmatch(line)
		return m[1] + ansiYellow + m[2] + ansiReset + m[3]
	case reHeading.MatchString(line):
		return ansiBold + line + ansiReset
	case reMuted.MatchString(line):
		return ansiDim + line + ansiReset
	case len(line) >= 20 && line[:20] == "consistent as lifted":
		return ansiGreenBold + line + ansiReset
	case len(line) >= 7 && line[:7] == "triage:":
		return ansiCyanBold + line + ansiReset
	}
	return line
}
