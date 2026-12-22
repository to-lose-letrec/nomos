// Package answers is the pure answers-file layer for the CI gate: it loads and
// looks up offline adjudications of escalation-contract questions, keyed by the
// SAME content-addressed question id the envelope emits.
//
// The key is exactly the id produced by internal/report.stableQuestionID — the
// "q_<hash>" tag over (kind + sorted side anchors + condition). Because that id
// is content-addressed, an answer is bound to the precise spec shape that raised
// the question: reword a requirement and its question hashes to a NEW id, so the
// stale answer no longer matches any emitted question and SELF-RETIRES (it is
// silently unused rather than silently approving the changed prose). A fresh
// question with no recorded answer reads as unanswered.
//
// This package is data + lookup ONLY. It deliberately imports nothing from dsl,
// interrogate, actionidentity, solve, or report, and performs no materialization —
// so the CI gate can consult recorded decisions without dragging in the lift,
// solve, or rendering stacks. Its only dependencies are stdlib.
package answers

import (
	"encoding/json"
	"fmt"
	"os"
)

// Answers maps a content-addressed question id ("q_<hash>", as emitted by
// internal/report.stableQuestionID) to the author's recorded decision. The
// decision is one of the fixed escalation-contract option ids: "confirm",
// "distinguish", or "reword".
type Answers map[string]string

// validDecisions is the closed set of allowed decision values, matching the
// LOCKED escalation-contract option vocabulary (confirm / distinguish / reword).
var validDecisions = map[string]bool{
	"confirm":     true,
	"distinguish": true,
	"reword":      true,
}

// Load reads the answers file at path and parses it as a flat JSON object of
// {id: decision}. Every decision is validated against the fixed vocabulary
// ("confirm" | "distinguish" | "reword"); the first offending entry is rejected
// with an error naming its id and value. IO and parse errors are wrapped with
// context. A successful Load returns a ready-to-query Answers.
func Load(path string) (Answers, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("answers: reading %q: %w", path, err)
	}

	var a Answers
	if err := json.Unmarshal(data, &a); err != nil {
		return nil, fmt.Errorf("answers: parsing %q: %w", path, err)
	}

	for id, decision := range a {
		if !validDecisions[decision] {
			return nil, fmt.Errorf("answers: invalid decision %q for question %q (want confirm|distinguish|reword)", decision, id)
		}
	}
	return a, nil
}

// Decision returns the recorded decision for the question id qID, or "" when the
// id is absent — the unanswered case. The id must be the content-addressed
// "q_<hash>" form from internal/report.stableQuestionID; a reworded spec yields a
// new id, so a stale answer simply will not match here.
func (a Answers) Decision(qID string) string {
	return a[qID]
}
