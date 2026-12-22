package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A file that cannot be processed is a pipeline failure, and the report must
// say so: it is not an undecided solver check, and it is never a clean verdict.
func TestCheckReportsAFailedFileAsAFailedFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read any file; the unreadable-file case cannot be staged")
	}
	path := filepath.Join(t.TempDir(), "spec.md")
	if err := os.WriteFile(path, []byte("The service shall log every request.\n"), 0o000); err != nil {
		t.Fatal(err)
	}

	var out, errb bytes.Buffer
	code := runCheck([]string{"--no-cache", "--color=never", path}, &out, &errb)

	if code != exitError {
		t.Errorf("exit code = %d, want %d", code, exitError)
	}
	if !strings.Contains(out.String(), "cannot verify: a file could not be processed") {
		t.Errorf("stdout does not name the failure:\n%s", out.String())
	}
	for _, wrong := range []string{"solver checks undecided", "consistent"} {
		if strings.Contains(out.String(), wrong) {
			t.Errorf("stdout says %q for a file that was never read:\n%s", wrong, out.String())
		}
	}
	if !strings.Contains(errb.String(), "spec.md") {
		t.Errorf("stderr does not name the file:\n%s", errb.String())
	}
}
