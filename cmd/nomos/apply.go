package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/to-lose-letrec/nomos/internal/check"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/interpret"
	"github.com/to-lose-letrec/nomos/internal/interrogate"
	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/loop"
	"github.com/to-lose-letrec/nomos/internal/lower"
	"github.com/to-lose-letrec/nomos/internal/mcp"
	"github.com/to-lose-letrec/nomos/internal/repair"
	"github.com/to-lose-letrec/nomos/internal/solve"
)

// applyMove is the wire shape of a convergence move. It is the
// snake_cased public contract — separate from internal/loop.Move so the API does
// not leak the internal struct. kind is "repair" or "answer".
//
//   - repair: defect_id (= the cited defect's defect_id from a prior /check or
//     /repairs envelope, report.DefectID), repair_kind, target_constraint_id, and
//     scoped_when? identify which VERIFIED menu member to apply. The server
//     RE-DERIVES the menu (repair.Enumerate) and matches BY VALUE; a bogus
//     scoped_when cannot launder an edit (the applied ¬C is Enumerate's).
//   - answer: question_constraint_id names the flippable constraint to set only_if
//     on. A non-flippable / non-existent constraint is an error, never a no-op.
//   - affirm: the author confirms a gauntlet conflict reading. The move carries the
//     ConflictClaim (actor + two sides). The server RE-PROVES it (interrogate.ProveClash)
//     and requires both sides' paragraphs to EXIST in the lifted doc, then writes the
//     grounded constraints (interrogate.Affirm) so the contradiction re-derives through
//     the production gate. The server owns the contradiction-PROOF (z3); the agent owns
//     the READING. Invariants held: a claim z3 cannot prove, or against a non-existent
//     paragraph, is rejected — so affirm can never emit an unproven defect or a false
//     certificate. (It does not "re-derive-and-match" like a repair move, because the
//     grounded claim is the agent's authored reading, not a server-enumerated menu item;
//     re-proof + paragraph-existence is the analogous no-laundering gate.)
type applyMove struct {
	Kind                 string         `json:"kind"`
	DefectID             string         `json:"defect_id"`
	RepairKind           string         `json:"repair_kind"`
	TargetConstraintID   string         `json:"target_constraint_id"`
	ScopedWhen           *dsl.Condition `json:"scoped_when"`
	QuestionConstraintID string         `json:"question_constraint_id"`
	Affirm               *affirmPayload `json:"affirm"`
}

// affirmPayload is the wire shape of a gauntlet conflict claim the author affirms: an actor
// and two sides, each a paragraph hash + disposition + action + an optional single
// condition (variable+value). It maps to interrogate.ConflictClaim.
type affirmPayload struct {
	Actor string     `json:"actor"`
	A     affirmSide `json:"side_a"`
	B     affirmSide `json:"side_b"`
}

type affirmSide struct {
	ParagraphHash     string `json:"paragraph_hash"`
	Disposition       string `json:"disposition"`
	Action            string `json:"action"`
	ConditionVariable string `json:"condition_variable"`
	ConditionValue    string `json:"condition_value"`
}

// toClaim maps the wire payload onto interrogate.ConflictClaim (an empty condition
// variable → nil When, unconditional).
func (p affirmPayload) toClaim() interrogate.ConflictClaim {
	side := func(s affirmSide) interrogate.ClaimSide {
		var when *dsl.Condition
		if s.ConditionVariable != "" {
			when = &dsl.Condition{Variable: s.ConditionVariable, Op: dsl.OpEq, Value: s.ConditionValue}
		}
		return interrogate.ClaimSide{
			ParagraphHash: s.ParagraphHash,
			Disposition:   interrogate.Disposition(s.Disposition),
			Action:        s.Action,
			When:          when,
		}
	}
	return interrogate.ConflictClaim{Actor: p.Actor, A: side(p.A), B: side(p.B)}
}

// applyRequest is the POST /apply (and MCP `apply`) request body: the SAME
// content/source_file/options contract as /check and /repairs, plus the move.
type applyRequest struct {
	Content    string                     `json:"content"`
	SourceFile string                     `json:"source_file"`
	Options    map[string]json.RawMessage `json:"options"`
	Move       applyMove                  `json:"move"`
}

// toLoopMove translates the wire move onto internal/loop.Move. An unknown kind is
// an error the caller maps to a client error (400 / isError).
func (m applyMove) toLoopMove() (loop.Move, error) {
	switch m.Kind {
	case "repair":
		return loop.Move{
			Kind:               loop.MoveRepair,
			DefectID:           m.DefectID,
			RepairKind:         repair.Kind(m.RepairKind),
			TargetConstraintID: m.TargetConstraintID,
			ScopedWhen:         m.ScopedWhen,
		}, nil
	case "answer":
		return loop.Move{
			Kind:         loop.MoveAnswer,
			ConstraintID: m.QuestionConstraintID,
		}, nil
	default:
		return loop.Move{}, fmt.Errorf("move.kind must be \"repair\" or \"answer\", got %q", m.Kind)
	}
}

// buildApplyResponse is the shared core of POST /apply and the `apply` MCP tool. It
// LIFTS content via the SAME check pipeline, applies ONE re-derived-and-matched
// move (loop.ApplyMove — the identical soundness gate the in-process loop uses),
// re-checks the modified document through the production lower→solve→classify gate,
// and returns the new schema-v1 envelope bytes.
//
// The re-check is structural (the move edits the lifted doc; it does not re-lift):
// the same paragraphs, drops, and coverage carry over from the lift, while the
// defect set, AllDecided, and questions are recomputed on the edited document. The
// envelope is built via the SHARED buildEnvelope so /apply emits a BYTE-IDENTICAL
// schema to /check for the same final defect set (the one-contract invariant).
//
// A move that matches no verified repair, or an answer on a non-flippable
// constraint, is a *loop.MoveError → a client error (400 / isError), never a silent
// no-op. opts are already mapped+validated by the caller.
//
// It returns the BASELINE check.Result (from the lift+first check) alongside the
// envelope so the HTTP handler can fold the run into the serve metrics: that
// Result carries the lift/solve timing of the one real pipeline pass (the trailing
// re-check is structural — it edits the lifted doc and re-solves, it does NOT
// re-lift, so the baseline timing is the right thing to record). On any error the
// baseline Result captured before the failure is returned so the handler can still
// attribute the error; an error before check.Check returns leaves it the zero value.
func buildApplyResponse(ctx context.Context, s *checkServer, llm lift.LLMClient, sourceFile, content string, move applyMove, opts check.Options, minTier defect.Tier) ([]byte, check.Result, error) {
	// LIFT + first check: the baseline the move is applied against.
	res, err := check.Check(ctx, sourceFile, []byte(content), opts, llm, io.Discard)
	if err != nil {
		return nil, check.Result{}, err
	}

	// Apply the move to the fresh-lift baseline and re-check the result. The error is
	// passed through verbatim so handleApply / the MCP tool keep their existing
	// 400-vs-500 mapping (a *applyClientError → 400/isError, anything else → 500).
	_, rechecked, err := applyMoveToDoc(ctx, res, move, opts.SolveBinary)
	if err != nil {
		return nil, res, err
	}

	envelope, err := s.buildEnvelope(ctx, rechecked, minTier, opts.SolveBinary)
	return envelope, res, err
}

// applyMoveToDoc applies one convergence move to base.Document and returns the
// post-move doc together with the structural re-check Result. It is the reusable
// move-apply core shared by both apply surfaces:
//
//   - the stateless /apply (and MCP `apply`), where base is a FRESH lift of the
//     submitted prose (see buildApplyResponse); and
//   - the session /apply, where base is the
//     FROZEN content lift with base.Document overridden by the persisted structural
//     doc, so the move accumulates across revisions without re-lifting prose.
//
// base carries the lift-derived fields (Drops/coverage/paragraphs) that the move
// does not change; only the defect set, AllDecided, and questions are recomputed on
// the edited document by the trailing recheckDocument. A repair/answer goes through
// loop.ApplyMove (re-derive-and-match against the verified menu / flippable
// constraint, keyed off base.Defects); an affirm goes through applyAffirm (re-prove
// + paragraph-existence — the analogous no-laundering gate for an author-confirmed
// conflict reading). The z3 path "" = default.
//
// The error is the move's authored-edit gate: a *loop.MoveError (a repair matching
// no verified menu member, or an answer on a non-flippable constraint) is wrapped as
// a *applyClientError, and a *applyClientError from applyAffirm is returned as-is —
// both so the caller's existing CLIENT-error detection maps them to 400 / isError
// rather than 500. A genuine pipeline error (e.g. a z3 fault inside ProveClash) is
// returned unwrapped. On success the move never yields a false certificate: it can
// only ADD a z3-proven defect or apply a verified repair.
func applyMoveToDoc(ctx context.Context, base check.Result, move applyMove, solveBinary string) (dsl.Document, check.Result, error) {
	var newDoc dsl.Document
	var err error
	switch move.Kind {
	case "affirm":
		newDoc, err = applyAffirm(ctx, base.Document, move.Affirm, solveBinary)
	default:
		var loopMove loop.Move
		loopMove, err = move.toLoopMove()
		if err != nil {
			// An unknown/empty move.kind is a CLIENT error (a malformed move), not a
			// pipeline failure: toLoopMove returns a plain error here, so wrap it as an
			// *applyClientError so the caller maps it to 400 / isError rather than 500.
			// loop.ApplyMove's own MoveErrors are
			// detected below.
			err = &applyClientError{err: err}
		} else {
			newDoc, _, err = loop.ApplyMove(base.Document, loopMove, base.Defects, solveBinary)
		}
	}
	if err != nil {
		// A MoveError / applyClientError is a client problem (bad move), not a pipeline
		// failure → 400 / isError.
		var me *loop.MoveError
		var ce *applyClientError
		if errors.As(err, &me) {
			return dsl.Document{}, check.Result{}, &applyClientError{err: err}
		}
		if errors.As(err, &ce) {
			return dsl.Document{}, check.Result{}, err
		}
		return dsl.Document{}, check.Result{}, err
	}

	// RE-CHECK the edited document through the production gate. The move edited the
	// lifted doc structurally, so we re-run lower→solve→classify on it rather than
	// re-lifting (the prose is unchanged; the constraints are not). AllDecided
	// rides this re-solve so a consumer can require a fully-decided 0-defect result
	// before treating the doc as certified.
	rechecked := recheckDocument(ctx, base, newDoc, solveBinary)

	return newDoc, rechecked, nil
}

// recheckDocument re-runs the production lower→solve→classify chain over the edited
// document and returns a check.Result carrying the new defects, AllDecided, and
// interpretation questions, while preserving the baseline's drops/coverage inputs
// (the move did not re-lift, so the per-paragraph drop family is unchanged). It is
// the structural re-check the /apply path needs — no second LLM round-trip.
func recheckDocument(ctx context.Context, base check.Result, doc dsl.Document, solveBinary string) check.Result {
	script := lower.Lower(doc.Paragraphs)
	result, err := solve.Check(ctx, script, solve.Options{Binary: solveBinary})
	allDecided := false
	if err == nil {
		allDecided = result.AllDecided
	} else {
		// z3 absent / under-decided: classify on an Unknown solve (gaps only), and
		// AllDecided stays false so the result can never read as certified.
		result = solve.Result{Status: solve.StatusUnknown}
	}
	defects := defect.Classify(doc, result, script)

	out := base
	out.Document = doc
	out.Defects = defects
	out.AllDecided = allDecided
	// Re-probe questions on the edited doc so the envelope's questions[] reflects the
	// post-move intent channel (answering a question removes it; a repair may reveal
	// or remove others). Off-by-default elsewhere, but the apply surface always
	// surfaces the current questions so the agent can drive the next round.
	out.Questions = interpret.Probe(ctx, doc, solveBinary)
	return out
}

// applyAffirm is the over-the-wire author-confirm step: it RE-PROVES the affirmed
// claim and requires its paragraphs to exist before writing the grounded constraints —
// the no-laundering gate analogous to a repair move's re-derive-and-match.
//
//   - The claim's two sides must cite paragraphs PRESENT in the lifted doc (no affirming
//     against a fabricated paragraph).
//   - interrogate.ProveClash must confirm the claim is a real contradiction on a fully-
//     decided solve (no affirming a reading the solver does not confirm — the agent owns
//     the READING; z3 owns the PROOF). A non-provable claim is a client error.
//
// On success it returns interrogate.Affirm(doc, claim) — the corrected doc carrying the
// affirmed grounded constraints, which the caller re-checks so the contradiction
// re-derives as a real defect through the production gate. A claim that proves can never
// yield a false certificate (it ADDS a defect) and can never emit an unproven one.
func applyAffirm(ctx context.Context, doc dsl.Document, p *affirmPayload, solveBinary string) (dsl.Document, error) {
	if p == nil {
		return doc, &applyClientError{err: errors.New("move.kind \"affirm\" requires an \"affirm\" claim payload")}
	}
	claim := p.toClaim()
	if !paragraphExists(doc, claim.A.ParagraphHash) || !paragraphExists(doc, claim.B.ParagraphHash) {
		return doc, &applyClientError{err: errors.New("affirm cites a paragraph_hash not present in the document")}
	}
	// The two sides must cite DISTINCT paragraphs (the gauntlet only enumerates
	// cross-paragraph pairs; the wire path must enforce the same contract). A self-pair
	// would prove yet not materialize coherently, so reject it as a client error.
	if claim.A.ParagraphHash == claim.B.ParagraphHash {
		return doc, &applyClientError{err: errors.New("affirm sides must cite two distinct paragraphs")}
	}
	proven, _, err := interrogate.ProveClash(ctx, claim, solveBinary)
	if err != nil {
		return doc, err
	}
	if !proven {
		return doc, &applyClientError{err: errors.New("affirm claim is not a z3-provable contradiction (rejected: the affirmed reading is not confirmed by the solver)")}
	}
	return interrogate.Affirm(doc, claim), nil
}

// paragraphExists reports whether the document has a paragraph with the given hash.
func paragraphExists(doc dsl.Document, hash string) bool {
	for _, p := range doc.Paragraphs {
		if p.Hash == hash {
			return true
		}
	}
	return false
}

// applyClientError marks an /apply failure as a CLIENT error (bad move / bad kind)
// so the transport maps it to 400 / isError rather than 500. It wraps the
// underlying error for the message.
type applyClientError struct{ err error }

func (e *applyClientError) Error() string { return e.err.Error() }

// handleApply is POST /apply: decode {content, source_file?, options?, move}, apply
// the re-derived-and-matched move, re-check, and respond 200 with the new schema-v1
// envelope. A missing content / bad option / bad move → 400; a pipeline failure →
// 500. It reuses mapCheckOptions and buildEnvelope (resolution 8) so /apply shares
// the option allowlist and the envelope contract with /check.
func (s *checkServer) handleApply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, fmt.Sprintf("method %s not allowed on /apply; use POST", r.Method))
		return
	}

	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var req applyRequest
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("malformed request body: %v", err))
		return
	}
	if req.Content == "" {
		writeError(w, http.StatusBadRequest, "missing required field \"content\"")
		return
	}

	sourceFile := req.SourceFile
	if sourceFile == "" {
		sourceFile = defaultServeSourceFile
	}

	opts, minTier, oerr := mapCheckOptions(req.Options, s.cacheDir)
	if oerr != nil {
		writeError(w, http.StatusBadRequest, oerr.Error())
		return
	}

	envelope, res, err := buildApplyResponse(r.Context(), s, s.llm, sourceFile, req.Content, req.Move, opts, minTier)
	if err != nil {
		if _, ok := err.(*applyClientError); ok {
			// A bad/unmatched move is a CLIENT error, but the lift+solve pipeline
			// itself SUCCEEDED (it produced the baseline res before the move was
			// rejected) — so record it as a successful check, not a pipeline error.
			s.recordCheck(res, nil)
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		// A genuine pipeline failure (the check.Check error path) → record an error.
		s.recordCheck(res, err)
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("pipeline error: %v", err))
		return
	}
	s.recordCheck(res, nil)

	w.Header().Set("Content-Type", "application/json")
	if _, err := w.Write(envelope); err != nil {
		return
	}
}

// applyToolDescription is the one-line description advertised for the `apply` tool.
const applyToolDescription = "Apply ONE convergence move (a verified repair, an only-if answer, or a gauntlet affirm) to a specification and re-check it, returning the new schema-v1 defect envelope. A repair is re-derived and matched against the verified menu by value; an affirm (the author confirming a gauntlet conflict reading) is re-proven by z3 and required to cite real paragraphs — an unverified edit, or a reading the solver does not confirm, is rejected."

// applyToolInputSchema is the JSON Schema advertised for the `apply` tool's
// arguments: content + move are required; source_file and options are optional.
var applyToolInputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "content": {
      "type": "string",
      "description": "The specification text to validate and apply the move to (Markdown or plain text)."
    },
    "source_file": {
      "type": "string",
      "description": "Citation file name for the source spans (default \"spec.md\")."
    },
    "options": {
      "type": "object",
      "description": "Allowlisted pipeline tunables (e.g. normalize_actors, normative_gate). Unknown keys are rejected."
    },
    "move": {
      "type": "object",
      "description": "The move to apply. kind=\"repair\" with {defect_id, repair_kind, target_constraint_id, scoped_when?} applies a VERIFIED repair re-derived from the menu by value; kind=\"answer\" with {question_constraint_id} sets only_if on a flippable constraint; kind=\"affirm\" with {affirm:{actor, side_a, side_b}} confirms a gauntlet conflict reading (re-proven by z3, paragraphs must exist) so the contradiction re-derives as a real defect.",
      "properties": {
        "kind": {"type": "string", "enum": ["repair", "answer", "affirm"]},
        "defect_id": {"type": "string"},
        "repair_kind": {"type": "string"},
        "target_constraint_id": {"type": "string"},
        "scoped_when": {"type": "object"},
        "question_constraint_id": {"type": "string"},
        "affirm": {
          "type": "object",
          "description": "The affirmed conflict claim. Each side: {paragraph_hash, disposition (required|forbidden|permitted), action, condition_variable?, condition_value?}.",
          "properties": {
            "actor": {"type": "string"},
            "side_a": {"type": "object"},
            "side_b": {"type": "object"}
          }
        }
      },
      "required": ["kind"]
    }
  },
  "required": ["content", "move"]
}`)

// applyTool builds the `apply` MCP tool bound to the server-owned LLMClient and
// cache directory. The handler runs the SAME buildApplyResponse the HTTP /apply
// handler uses (one contract across transports), returning the new schema-v1
// envelope as a single text Content block. isError:true is reserved for a
// tool-execution problem: missing content, a bad option, a bad/unmatched move, or a
// pipeline failure.
func applyTool(llm lift.LLMClient, cacheDir string) mcp.Tool {
	// applyTool needs only buildEnvelope, which hangs off checkServer; construct a
	// minimal server carrying the shared cache dir + llm so /apply and the tool share
	// buildApplyResponse verbatim. The session fields are unused on the apply path.
	srv := &checkServer{llm: llm, cacheDir: cacheDir}
	return mcp.Tool{
		Name:        "apply",
		Description: applyToolDescription,
		InputSchema: applyToolInputSchema,
		Handle: func(ctx context.Context, raw json.RawMessage) (mcp.ToolResult, error) {
			var args applyRequest
			if err := json.Unmarshal(raw, &args); err != nil {
				return toolError(fmt.Sprintf("invalid arguments: %v", err)), nil
			}
			if args.Content == "" {
				return toolError("content is required"), nil
			}

			sourceFile := args.SourceFile
			if sourceFile == "" {
				sourceFile = defaultServeSourceFile
			}

			opts, minTier, oerr := mapCheckOptions(args.Options, cacheDir)
			if oerr != nil {
				return toolError(oerr.Error()), nil
			}

			// The MCP `apply` tool is not behind the serve metrics (srv carries no
			// Metrics); discard the baseline Result the HTTP handler uses for RecordCheck.
			envelope, _, err := buildApplyResponse(ctx, srv, llm, sourceFile, args.Content, args.Move, opts, minTier)
			if err != nil {
				return toolError(err.Error()), nil
			}
			return mcp.ToolResult{
				Content: []mcp.Content{{Type: "text", Text: string(envelope)}},
				IsError: false,
			}, nil
		},
	}
}
