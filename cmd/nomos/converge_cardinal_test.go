package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/solve"
)

// TestConvergeNothingCheckableExits4 locks the cardinal-sin guard: `nomos converge` on a
// spec that lifts NO requirement (an empty stub dir → every paragraph unverifiable, 0%
// checkable) must NEVER exit 0 "consistent as lifted" — nomos verified nothing. It exits
// exitCoverageLoss (4, matching `nomos check`'s coverage-loss exit) and says NOTHING
// CHECKABLE, so a CI gate on the exit code is not fooled into treating an unreadable spec
// as a pass.
func TestConvergeNothingCheckableExits4(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; converge needs the solver")
	}
	dir := t.TempDir()
	spec := filepath.Join(dir, "spec.md")
	if err := os.WriteFile(spec, []byte("# Spec\n\nThe server MUST respond.\n\nThe client MUST wait.\n"), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	emptyStubs := t.TempDir() // no fixtures → every lift misses → 0% checkable

	var out, errBuf bytes.Buffer
	code := run([]string{"converge", "--no-cache", "--stub-dir", emptyStubs, spec}, &out, &errBuf)

	if code != exitCoverageLoss {
		t.Fatalf("converge on a 0-checkable spec: exit = %d, want %d (the cardinal-sin guard — must NOT be exitOK)\n%s", code, exitCoverageLoss, out.String())
	}
	if code == exitOK {
		t.Fatal("THE CARDINAL SIN: converge exited 0 on a spec it could not lift")
	}
	if !strings.Contains(out.String(), "NOTHING CHECKABLE") {
		t.Errorf("status must read NOTHING CHECKABLE, not a consistency claim:\n%s", out.String())
	}
	if strings.Contains(out.String(), "[consistent as lifted]") || strings.Contains(out.String(), "[CERTIFIED") {
		t.Errorf("must NOT claim consistency/certification about prose it could not lift:\n%s", out.String())
	}
}
