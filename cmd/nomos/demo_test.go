package main

import (
	"bytes"
	"flag"
	"os"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/solve"
)

// updateDemoGolden regenerates testdata/demo.golden from the live demo output:
//
//	go test ./cmd/nomos/ -run TestDemoMatchesGolden -update-demo-golden
//
// Use it after an intentional change to the demo's narration or arcs.
var updateDemoGolden = flag.Bool("update-demo-golden", false, "regenerate cmd/nomos/testdata/demo.golden")

const demoGoldenPath = "testdata/demo.golden"

// TestDemoMatchesGolden is the reproducibility guard for `nomos demo`: the hermetic
// driver (in-memory stub lift + z3, no API) must produce BYTE-IDENTICAL output to the
// frozen golden transcript. This makes the demo a recorded, regression-guarded artifact
// — a third party gets the same transcript offline at $0 — and catches an accidental
// wording drift (e.g. a verdict re-acquiring a bare "sound"/"certified" over-claim).
func TestDemoMatchesGolden(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not on PATH; the demo arcs need the solver")
	}

	var out, errBuf bytes.Buffer
	if code := runDemo(nil, &out, &errBuf); code != exitOK {
		t.Fatalf("runDemo exit = %d, want %d\nstderr: %s\nstdout: %s", code, exitOK, errBuf.String(), out.String())
	}
	got := out.Bytes()

	if *updateDemoGolden {
		if err := os.WriteFile(demoGoldenPath, got, 0o644); err != nil {
			t.Fatalf("update golden: %v", err)
		}
		t.Logf("regenerated %s (%d bytes)", demoGoldenPath, len(got))
		return
	}

	want, err := os.ReadFile(demoGoldenPath)
	if err != nil {
		t.Fatalf("read golden (run -update-demo-golden to create): %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("demo output != golden (run -update-demo-golden if the change is intended).\n=== got ===\n%s\n=== want ===\n%s", got, want)
	}
}
