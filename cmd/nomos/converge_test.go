package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/to-lose-letrec/nomos/internal/corpusgen"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interpret"
	"github.com/to-lose-letrec/nomos/internal/loop"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// TestConvergeReportEndToEnd drives the SAME assembly `nomos converge` uses — the
// bare lower→solve→classify detection chain (no normative gate), interpret
// probe, loop.Converge with the GoldPicker, then buildConvergenceReport — on a
// corpusgen MESSY doc (lift is out of scope here, the doc is the structural fixture),
// and asserts the headline metric and the per-step proof the benchmark depends on.
// z3-gated: the loop needs a live solver to prove convergence.
func TestConvergeReportEndToEnd(t *testing.T) {
	if !solve.Available() {
		t.Skip("z3 not available; convergence needs a live solver")
	}
	ctx := context.Background()
	ms := corpusgen.SynthesizeMessyDoc(7)
	doc := ms.Doc

	// Initial detection through the bare chain — exactly what converge prints as the
	// triage profile and what the loop converges (same analysis, by construction).
	script := lower.Lower(doc.Paragraphs)
	result, err := solve.Check(ctx, script, solve.Options{})
	if err != nil {
		t.Fatalf("initial solve: %v", err)
	}
	initialDefects := defect.Classify(doc, result, script)
	questions := interpret.Probe(ctx, doc, "")

	budget := len(initialDefects) + countConstraints(doc) + 16
	conv, err := loop.Converge(ctx, doc, loop.GoldPicker{}, "", budget)
	if err != nil {
		t.Fatalf("Converge: %v", err)
	}

	rep := buildConvergenceReport("messy.md", initialDefects, doc, nil, questions, conv, true, true)

	if !rep.ConsistentAsLifted || rep.Status != string(loop.StatusCertified) {
		t.Fatalf("expected certified, got status=%q certified=%v (final defects=%d)",
			rep.Status, rep.ConsistentAsLifted, rep.FinalDefectCount)
	}
	if !rep.FinalAllDecided {
		t.Fatal("certified but FinalAllDecided is false — the gate must require a fully-decided solve")
	}
	// rounds-to-sound = one answer (revealing the near-miss conflict) + one retract per
	// contradiction (planted + revealed). This is the headline metric the benchmark records.
	wantRounds := ms.OnlyIfNearMisses + ms.PlantedContradictions + ms.OnlyIfNearMisses
	if rep.RoundsToSound != wantRounds {
		t.Fatalf("rounds-to-sound = %d, want %d", rep.RoundsToSound, wantRounds)
	}
	if len(rep.Steps) != rep.RoundsToSound {
		t.Fatalf("steps %d != rounds %d", len(rep.Steps), rep.RoundsToSound)
	}

	// Per-step proof: every repair step is verified AND a strict subset (post ⊂ pre);
	// the answer step reveals a hidden contradiction (after > before).
	answers, repairs := 0, 0
	for i, s := range rep.Steps {
		switch {
		case strings.HasPrefix(s.Move, "answer:"):
			answers++
			if !s.Revealed {
				t.Errorf("step %d (answer): expected Revealed (the only-if reading exposes a conflict)", i)
			}
		case strings.HasPrefix(s.Move, "repair:"):
			repairs++
			if !s.RepairVerified {
				t.Errorf("step %d (repair): RepairVerified must be true", i)
			}
			if !s.StrictSubset {
				t.Errorf("step %d (repair): post-step defect set must be a strict subset of the pre-step", i)
			}
		default:
			t.Errorf("step %d: unexpected move %q", i, s.Move)
		}
	}
	if answers != ms.OnlyIfNearMisses {
		t.Errorf("answers = %d, want %d", answers, ms.OnlyIfNearMisses)
	}
	if repairs != ms.PlantedContradictions+ms.OnlyIfNearMisses {
		t.Errorf("repairs = %d, want %d", repairs, ms.PlantedContradictions+ms.OnlyIfNearMisses)
	}

	// Both renderers must succeed and carry the headline. JSON round-trips.
	var buf bytes.Buffer
	writeConvergenceText(&buf, rep)
	if !strings.Contains(buf.String(), "rounds-to-sound:") || !strings.Contains(buf.String(), "consistent as lifted") {
		t.Errorf("text render missing headline:\n%s", buf.String())
	}
	jb, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("json marshal: %v", err)
	}
	var back convergenceReport
	if err := json.Unmarshal(jb, &back); err != nil {
		t.Fatalf("json unmarshal: %v", err)
	}
	if back.RoundsToSound != rep.RoundsToSound || back.Status != rep.Status {
		t.Errorf("json round-trip changed the headline: got rounds=%d status=%q", back.RoundsToSound, back.Status)
	}
}

// TestConvergeReportMapping is the z3-free unit: it fabricates a loop.Convergence
// and asserts buildConvergenceReport maps the Steps onto the proof fields correctly —
// an answer step's Revealed (after > before), a repair step's StrictSubset (post ⊂
// pre), and the certified headline — without needing a solver.
func TestConvergeReportMapping(t *testing.T) {
	conv := loop.Convergence{
		Status:          loop.StatusCertified,
		Rounds:          2,
		FinalAllDecided: true,
		Steps: []loop.Step{
			{
				Move:              loop.Move{Kind: loop.MoveAnswer, ConstraintID: "c-ssh-1"},
				BeforeDefectCount: 0,
				AfterDefectCount:  1, // the answer REVEALED a contradiction
				BeforeIdentities:  nil,
				AfterIdentities:   []string{"d1"},
			},
			{
				Move:              loop.Move{Kind: loop.MoveRepair, RepairKind: "retract", TargetConstraintID: "c-ssh-2"},
				BeforeDefectCount: 1,
				AfterDefectCount:  0,
				RepairVerified:    true,
				BeforeIdentities:  []string{"d1"},
				AfterIdentities:   nil, // post ⊂ pre
			},
		},
	}

	rep := buildConvergenceReport("ssh.md", nil, dsl.Document{}, nil, nil, conv, true, true)

	if !rep.ConsistentAsLifted || rep.RoundsToSound != 2 {
		t.Fatalf("expected certified in 2 rounds, got certified=%v rounds=%d", rep.ConsistentAsLifted, rep.RoundsToSound)
	}
	if len(rep.Steps) != 2 {
		t.Fatalf("steps = %d, want 2", len(rep.Steps))
	}
	if !rep.Steps[0].Revealed {
		t.Errorf("answer step: Revealed must be true (after %d > before %d)", rep.Steps[0].AfterDefects, rep.Steps[0].BeforeDefects)
	}
	if rep.Steps[0].Move != "answer:c-ssh-1" {
		t.Errorf("answer move label = %q, want answer:c-ssh-1", rep.Steps[0].Move)
	}
	if !rep.Steps[1].RepairVerified || !rep.Steps[1].StrictSubset {
		t.Errorf("repair step: want verified+strict-subset, got verified=%v strict=%v", rep.Steps[1].RepairVerified, rep.Steps[1].StrictSubset)
	}
	if rep.Steps[1].Move != "repair:retract:c-ssh-2" {
		t.Errorf("repair move label = %q, want repair:retract:c-ssh-2", rep.Steps[1].Move)
	}
}
