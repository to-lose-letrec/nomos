package main

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/solve"
)

var updateReviewGolden = flag.Bool("update-review-golden", false, "rewrite testdata/review.golden from the current output")

// reviewSession runs `nomos review` over a private copy of the demo policy with
// the given answers typed on stdin, offline against the committed lift
// fixtures. It returns the transcript (with the temporary directory replaced by
// "<dir>"), the exit code, and the directory holding the copy.
func reviewSession(t *testing.T, answers string) (string, int, string) {
	t.Helper()
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	dir := t.TempDir()
	src, err := os.ReadFile(filepath.Join("..", "..", "demo", "review", "policy.md"))
	if err != nil {
		t.Fatal(err)
	}
	spec := filepath.Join(dir, "policy.md")
	if err := os.WriteFile(spec, src, 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code := runReview([]string{
		"--stub-dir", filepath.Join("..", "..", "demo", "review", "lifts"),
		"--cache-dir", filepath.Join(dir, ".cache"),
		"--color", "never",
		spec,
	}, strings.NewReader(answers), &out, &errb)
	if errb.Len() > 0 {
		t.Logf("stderr: %s", errb.String())
	}
	return strings.ReplaceAll(out.String(), dir, "<dir>"), code, dir
}

// reviewDemoAnswers is the session shown in the recording: narrow the logging
// rule, decline the only-if reading, confirm that purge and delete are the same
// act, reword the purge rule, and write the result.
const reviewDemoAnswers = "1\nn\ny\nr\n17\n" +
	"When the retention period has elapsed and no restore is in progress, the service shall purge backup copies.\n" +
	"y\n"

// TestReviewSessionMatchesGolden pins the whole interactive transcript, then
// checks what the session wrote: the revised policy, and a decisions file under
// which a plain `nomos check` of that policy passes.
func TestReviewSessionMatchesGolden(t *testing.T) {
	got, code, dir := reviewSession(t, reviewDemoAnswers)
	if code != exitOK {
		t.Fatalf("exit = %d, want %d\n%s", code, exitOK, got)
	}
	golden := filepath.Join("testdata", "review.golden")
	if *updateReviewGolden {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("transcript differs from %s (re-run with -update-review-golden if intended)\n--- got ---\n%s", golden, got)
	}

	revised, err := os.ReadFile(filepath.Join(dir, "policy.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"unless private mode is enabled.",
		"and no restore is in progress, the service shall purge backup copies.",
	} {
		if !strings.Contains(string(revised), want) {
			t.Errorf("revised policy is missing %q", want)
		}
	}
	answers := filepath.Join(dir, "policy.answers.json")
	if b, err := os.ReadFile(answers); err != nil || !strings.Contains(string(b), `"distinguish"`) {
		t.Fatalf("decisions file: %v\n%s", err, b)
	}

	var out, errb bytes.Buffer
	code = runCheck([]string{
		"--stub-dir", filepath.Join("..", "..", "demo", "review", "lifts"),
		"--cache-dir", filepath.Join(dir, ".cache"),
		"--interpret=on", "--answers", answers,
		filepath.Join(dir, "policy.md"),
	}, &out, &errb)
	if code != exitOK {
		t.Errorf("nomos check of the revised policy with the recorded decisions: exit %d, want %d\n%s\n%s", code, exitOK, out.String(), errb.String())
	}
}

// TestReviewSkippingLeavesDefectAndFile checks that deferring everything exits
// with the defect code and writes nothing.
func TestReviewSkippingLeavesDefectAndFile(t *testing.T) {
	got, code, dir := reviewSession(t, "s\ns\ns\n")
	if code != exitDefects {
		t.Fatalf("exit = %d, want %d\n%s", code, exitDefects, got)
	}
	if !strings.Contains(got, "1 contradiction left unresolved") {
		t.Errorf("result does not report the unresolved contradiction:\n%s", got)
	}
	assertReviewWroteNothing(t, dir)
}

// TestReviewConfirmedQuestionBecomesProvenDefect checks that answering "yes" to
// a question turns it into a z3-proven contradiction, and that quitting there
// leaves the spec untouched and exits with the defect code.
func TestReviewConfirmedQuestionBecomesProvenDefect(t *testing.T) {
	got, code, dir := reviewSession(t, "1\ny\nq\n")
	if code != exitDefects {
		t.Fatalf("exit = %d, want %d\n%s", code, exitDefects, got)
	}
	if !strings.Contains(got, "under that reading z3 proves a contradiction") {
		t.Errorf("a confirmed question did not materialize as a proven contradiction:\n%s", got)
	}
	if !strings.Contains(got, "nothing written") {
		t.Errorf("quitting did not report that nothing was written:\n%s", got)
	}
	assertReviewWroteNothing(t, dir)
}

// TestReviewEndOfInputWritesNothing checks that a session whose input ends
// before the final confirmation never writes, even after an accepted fix.
func TestReviewEndOfInputWritesNothing(t *testing.T) {
	got, _, dir := reviewSession(t, "1\n")
	if !strings.Contains(got, "nothing written") {
		t.Errorf("end of input did not report that nothing was written:\n%s", got)
	}
	assertReviewWroteNothing(t, dir)
}

func assertReviewWroteNothing(t *testing.T, dir string) {
	t.Helper()
	orig, err := os.ReadFile(filepath.Join("..", "..", "demo", "review", "policy.md"))
	if err != nil {
		t.Fatal(err)
	}
	now, err := os.ReadFile(filepath.Join(dir, "policy.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(orig, now) {
		t.Error("the spec was modified without confirmation")
	}
	if _, err := os.Stat(filepath.Join(dir, "policy.answers.json")); err == nil {
		t.Error("a decisions file was written without confirmation")
	}
}

// TestReviewRefusesWhenNothingCanBeRead checks that a session in which the lift
// backend can read nothing ends with an error and no verdict: review must never
// report "consistent" for a document it did not check.
func TestReviewRefusesWhenNothingCanBeRead(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH")
	}
	dir := t.TempDir()
	src, err := os.ReadFile(filepath.Join("..", "..", "demo", "review", "policy.md"))
	if err != nil {
		t.Fatal(err)
	}
	spec := filepath.Join(dir, "policy.md")
	if err := os.WriteFile(spec, src, 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code := runReview([]string{
		"--stub-dir", filepath.Join(dir, "no-such-fixtures"),
		"--cache-dir", filepath.Join(dir, ".cache"),
		"--color", "never",
		spec,
	}, strings.NewReader("y\n"), &out, &errb)
	if code == exitOK {
		t.Fatalf("exit = 0 for a document nothing could be read from\n%s", out.String())
	}
	if strings.Contains(out.String(), "consistent") {
		t.Errorf("reported a verdict for an unread document:\n%s", out.String())
	}
	if errb.Len() == 0 {
		t.Error("no explanation on stderr")
	}
}
