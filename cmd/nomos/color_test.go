package main

import (
	"bytes"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/solve"
)

var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// TestCheckColorIsPresentationOnly checks the colour contract of the text
// report: it is off when the output is not a terminal, on with --color=always,
// and removing the escape codes gives back the plain report byte for byte.
func TestCheckColorIsPresentationOnly(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	run := func(extra ...string) string {
		t.Helper()
		var out, errb bytes.Buffer
		args := append([]string{"--no-cache", "--cache-dir", t.TempDir(),
			"--stub-dir", filepath.Join("..", "..", "demo", "lifts")}, extra...)
		args = append(args, filepath.Join("..", "..", "demo", "rfc6265-setcookie.md"))
		if code := runCheck(args, &out, &errb); code != exitDefects {
			t.Fatalf("exit = %d, want %d\n%s", code, exitDefects, errb.String())
		}
		return out.String()
	}
	plain := run()
	if ansiEscape.MatchString(plain) {
		t.Fatalf("report written to a buffer contains colour codes:\n%q", plain)
	}
	if never := run("--color=never"); never != plain {
		t.Errorf("--color=never differs from the default buffered output")
	}
	colored := run("--color=always")
	if !ansiEscape.MatchString(colored) {
		t.Fatalf("--color=always produced no colour codes")
	}
	if got := ansiEscape.ReplaceAllString(colored, ""); got != plain {
		t.Errorf("stripping colour does not give the plain report\n--- stripped ---\n%s\n--- plain ---\n%s", got, plain)
	}
	if !strings.Contains(colored, ansiRedBold+"[CONTRADICTION]"+ansiReset) {
		t.Errorf("the finding tag is not highlighted:\n%q", colored)
	}

	var out, errb bytes.Buffer
	if code := runCheck([]string{"--color=sometimes", "x.md"}, &out, &errb); code != exitUsage {
		t.Errorf("unknown --color value: exit = %d, want %d", code, exitUsage)
	}
}

// TestColorWriterWrapsAtWordBoundaries checks the terminal-width behaviour: a
// line longer than the window is broken between words, continuation lines hang
// under the text, quoted prose keeps its gutter, and no word is lost.
func TestColorWriterWrapsAtWordBoundaries(t *testing.T) {
	var out bytes.Buffer
	cw := &colorWriter{w: &out, width: 60}
	side := "    (A) spec.md:3 — When cookies are disabled, the user agent shall not process Set-Cookie headers in inbound responses."
	quote := "        | When cookies are disabled, the user agent MUST NOT process Set-Cookie headers in inbound HTTP responses."
	short := "summary: 0 checked, 2 defective"
	if _, err := cw.Write([]byte(side + "\n" + quote + "\n" + short + "\n")); err != nil {
		t.Fatal(err)
	}
	plain := ansiEscape.ReplaceAllString(out.String(), "")
	lines := strings.Split(strings.TrimRight(plain, "\n"), "\n")
	for _, l := range lines {
		if n := len([]rune(l)); n > 60 {
			t.Errorf("line is %d columns, want at most 60: %q", n, l)
		}
	}
	if len(lines) < 5 {
		t.Fatalf("long lines were not wrapped:\n%s", plain)
	}
	if !strings.HasPrefix(lines[1], "        ") || strings.HasPrefix(lines[1], "        |") {
		t.Errorf("side continuation should hang under the text, got %q", lines[1])
	}
	sawQuoteContinuation := false
	for _, l := range lines[1:] {
		if strings.HasPrefix(l, "        | ") && !strings.Contains(l, "When cookies are disabled, the user agent MUST") {
			sawQuoteContinuation = true
		}
	}
	if !sawQuoteContinuation {
		t.Errorf("quoted prose continuation lost its gutter:\n%s", plain)
	}
	join := func(s string) string { return strings.Join(strings.Fields(strings.ReplaceAll(s, "| ", "")), " ") }
	if got, want := join(plain), join(side+" "+quote+" "+short); got != want {
		t.Errorf("wrapping changed the words\n got: %s\nwant: %s", got, want)
	}
}
