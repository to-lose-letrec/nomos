package main

import (
	"bytes"
	"strings"
	"testing"
)

// TestVersionCommandPrintsTheLinkedVersion pins the contract a release relies
// on: the version set at link time is what "nomos version" prints.
func TestVersionCommandPrintsTheLinkedVersion(t *testing.T) {
	old := version
	t.Cleanup(func() { version = old })
	version = "v1.2.3"
	for _, arg := range []string{"version", "--version"} {
		var out, errb bytes.Buffer
		if code := run([]string{arg}, &out, &errb); code != exitOK {
			t.Fatalf("%s: exit %d, stderr %q", arg, code, errb.String())
		}
		if got := strings.TrimSpace(out.String()); got != "nomos v1.2.3" {
			t.Fatalf("%s printed %q, want %q", arg, got, "nomos v1.2.3")
		}
	}
}

// TestVersionCommandWithoutALinkedVersion checks an ordinary build still
// reports something, so the command never prints an empty version.
func TestVersionCommandWithoutALinkedVersion(t *testing.T) {
	old := version
	t.Cleanup(func() { version = old })
	version = ""
	var out, errb bytes.Buffer
	if code := run([]string{"version"}, &out, &errb); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	fields := strings.Fields(out.String())
	if len(fields) != 2 || fields[0] != "nomos" {
		t.Fatalf("printed %q, want \"nomos <version>\"", out.String())
	}
}
