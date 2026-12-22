package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// realGold is the on-disk shape of a testdata/real/*.expected.json fixture: the
// existing {defects:[{kind, source_spans:[{file,start_line,end_line}], note}]}
// gold plus the external-validity metadata (source citation, provenance, the
// dsl_expressible ledger flag, and the pending-verification note).
type realGold struct {
	Source         string          `json:"source"`
	Provenance     string          `json:"provenance"`
	DSLExpressible json.RawMessage `json:"dsl_expressible"`
	Verification   string          `json:"verification"`
	Defects        []struct {
		Kind        string `json:"kind"`
		SourceSpans []struct {
			File      string `json:"file"`
			StartLine int    `json:"start_line"`
			EndLine   int    `json:"end_line"`
		} `json:"source_spans"`
		Note string `json:"note"`
	} `json:"defects"`
}

// TestRealFixturesWellFormed guards the real-spec external-validity set's
// well-formedness in CI WITHOUT running a lift (the actual end-to-end scoring is
// a paid, operator-triggered step — see testdata/real/README.md). It checks that
// every fixture cites a source, carries a valid provenance, marks its gold as
// pending human verification, and that each gold span points at a real line of
// the matching .md.
func TestRealFixturesWellFormed(t *testing.T) {
	golds, err := filepath.Glob("../../testdata/real/*.expected.json")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	if len(golds) == 0 {
		t.Fatal("no real-spec fixtures found under testdata/real/*.expected.json")
	}

	byProvenance := map[string]int{}
	for _, gp := range golds {
		name := strings.TrimSuffix(filepath.Base(gp), ".expected.json")
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(gp)
			if err != nil {
				t.Fatalf("read gold: %v", err)
			}
			var g realGold
			if err := json.Unmarshal(raw, &g); err != nil {
				t.Fatalf("gold is not valid JSON: %v", err)
			}

			if strings.TrimSpace(g.Source) == "" {
				t.Errorf("missing source citation (real prose must be really sourced)")
			}
			switch g.Provenance {
			// "synthetic" is the hand-authored probe-fixture class (an
			// object-granularity drift probe): not drawn from a published
			// spec, gold derived from the plant by construction. Its soundness is
			// a deterministic drift proof (internal/lift/probe_drift_test.go), not
			// external-source verification — so it carries a gold defect like
			// mutant/natural but is provenance-distinct from them.
			case "precision", "mutant", "natural", "synthetic":
			default:
				t.Errorf("provenance = %q, want one of precision|mutant|natural|synthetic", g.Provenance)
			}
			if len(g.DSLExpressible) == 0 {
				t.Errorf("missing dsl_expressible flag (the expressiveness ledger)")
			}
			// Gold must declare a recognized verification status. An AI-authored
			// external check is not external validity until a human signs off:
			// "AI-PROPOSED" = pending sign-off, "HUMAN-VERIFIED" = a human has
			// confirmed provenance + classification (now the case for this set).
			v := strings.TrimSpace(g.Verification)
			if !strings.HasPrefix(v, "AI-PROPOSED") && !strings.HasPrefix(v, "HUMAN-VERIFIED") {
				t.Errorf("verification must start with AI-PROPOSED or HUMAN-VERIFIED, got %q", firstWords(g.Verification))
			}

			// Read the .md and count its lines so spans can be range-checked.
			mdPath := filepath.Join("../../testdata/real", name+".md")
			md, err := os.ReadFile(mdPath)
			if err != nil {
				t.Fatalf("read .md %q: %v", mdPath, err)
			}
			if len(strings.TrimSpace(string(md))) == 0 {
				t.Fatalf("%s.md is empty", name)
			}
			lineCount := len(strings.Split(strings.TrimRight(string(md), "\n"), "\n"))

			if g.Provenance == "precision" && len(g.Defects) != 0 {
				t.Errorf("precision fixture must have empty defects, got %d", len(g.Defects))
			}
			if (g.Provenance == "mutant" || g.Provenance == "natural" || g.Provenance == "synthetic") && len(g.Defects) == 0 {
				t.Errorf("%s fixture must carry at least one gold defect", g.Provenance)
			}

			for i, d := range g.Defects {
				if strings.TrimSpace(d.Kind) == "" {
					t.Errorf("defect %d: empty kind", i)
				}
				if len(d.SourceSpans) == 0 {
					t.Errorf("defect %d: no source_spans", i)
				}
				for _, s := range d.SourceSpans {
					if s.File != name+".md" {
						t.Errorf("defect %d span file = %q, want %q", i, s.File, name+".md")
					}
					if s.StartLine < 1 || s.StartLine > lineCount {
						t.Errorf("defect %d span start_line %d out of range [1,%d]", i, s.StartLine, lineCount)
					}
					if s.EndLine < s.StartLine {
						t.Errorf("defect %d span end_line %d < start_line %d", i, s.EndLine, s.StartLine)
					}
				}
			}
			byProvenance[g.Provenance]++
		})
	}
	t.Logf("real-spec external-validity set: %d fixtures (%v)", len(golds), byProvenance)
}

func firstWords(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 40 {
		return s[:40]
	}
	return s
}
