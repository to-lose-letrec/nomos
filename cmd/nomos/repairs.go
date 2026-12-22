package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/to-lose-letrec/nomos/internal/check"
	"github.com/to-lose-letrec/nomos/internal/defect"
	"github.com/to-lose-letrec/nomos/internal/dsl"
	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/mcp"
	"github.com/to-lose-letrec/nomos/internal/repair"
	"github.com/to-lose-letrec/nomos/internal/report"
)

// repairsRequest is the POST /repairs (and MCP `repair`) request body. It is
// IDENTICAL to checkRequest: content is REQUIRED; source_file defaults to
// "spec.md"; options is the SAME allowlisted tunable map mapCheckOptions
// enforces. The two surfaces share one request contract so a caller can pivot
// from /check to /repairs without reshaping the body.
type repairsRequest struct {
	Content    string                     `json:"content"`
	SourceFile string                     `json:"source_file"`
	Options    map[string]json.RawMessage `json:"options"`
}

// repairEntry is one verified structural move in the menu — the JSON shape the
// /repairs and `repair` surfaces emit per repair. It mirrors repair.Repair, but
// is a SEPARATE, snake_cased wire shape so the public API does not leak the
// internal struct's field names or evolve in lockstep with it.
type repairEntry struct {
	Kind               string `json:"kind"`
	TargetConstraintID string `json:"target_constraint_id"`
	ParagraphHash      string `json:"paragraph_hash"`
	StartLine          int    `json:"start_line"`
	EndLine            int    `json:"end_line"`
	Description        string `json:"description"`
	Verified           bool   `json:"verified"`
	// ScopedWhen is the structural payload of a scope_antecedent repair: the new
	// When condition (¬C) the repair sets on the target constraint, so a
	// programmatic consumer recovers the exact edit. nil (omitted) for
	// retract/weaken_modal, which carry no structural payload.
	ScopedWhen *dsl.Condition `json:"scoped_when,omitempty"`
	// Preview is the source-edit preview of this repair (repair.PreviewChange
	// against the lifted doc): the verbatim Before line(s) and the proposed After.
	// Currently a single-change preview. Non-preview consumers ignore the extra field.
	Preview *previewJSON `json:"preview,omitempty"`
}

// previewJSON is the wire shape of a repair's change preview — the LOCKED
// envelope shape. It wraps the per-file changes the repair would make; it currently always
// carries exactly one change (a single target paragraph), but the slice keeps
// the shape forward-compatible with multi-site edits.
type previewJSON struct {
	Changes []changeJSON `json:"changes"`
}

// changeJSON is one source edit in a preview — the snake_cased wire mirror of
// repair.Change. Before is the verbatim author prose; After is the proposed
// replacement (empty for a delete); after_rendered is true when After is a
// dsl.Pretty fallback rather than a minimal surface edit of the author's words.
type changeJSON struct {
	File          string `json:"file"`
	StartLine     int    `json:"start_line"`
	EndLine       int    `json:"end_line"`
	ChangeKind    string `json:"change_kind"`
	Before        string `json:"before"`
	After         string `json:"after"`
	AfterRendered bool   `json:"after_rendered"`
}

// newRepairEntry maps a verified repair.Repair into the public repairEntry wire
// shape AND attaches its change preview (repair.PreviewChange against doc). It is
// the single mapping point shared by every surface that emits the repair menu
// (/repairs, the `repair` tool, and triage) so the preview is never threaded
// inconsistently. Currently a single-change preview.
func newRepairEntry(r repair.Repair, doc dsl.Document) repairEntry {
	ch := repair.PreviewChange(r, doc)
	return repairEntry{
		Kind:               string(r.Kind),
		TargetConstraintID: r.TargetConstraintID,
		ParagraphHash:      r.ParagraphHash,
		StartLine:          r.StartLine,
		EndLine:            r.EndLine,
		Description:        r.Description,
		Verified:           r.Verified,
		ScopedWhen:         r.ScopedWhen,
		Preview: &previewJSON{Changes: []changeJSON{{
			File:          ch.File,
			StartLine:     ch.StartLine,
			EndLine:       ch.EndLine,
			ChangeKind:    ch.ChangeKind,
			Before:        ch.Before,
			After:         ch.After,
			AfterRendered: ch.AfterRendered,
		}}},
	}
}

// repairDefect pairs a defect (rendered EXACTLY as the schema-v1 envelope
// renders it, via report.RenderJSONDefect) with its verified repair menu. A
// non-contradiction defect carries an empty Repairs slice; a contradiction the
// solver could not decide (z3 absent / under-decided) also carries an empty
// menu — repair.Enumerate returns nil there, because no repair can be verified
// without a decided baseline.
type repairDefect struct {
	Defect  report.JSONDefect `json:"defect"`
	Repairs []repairEntry     `json:"repairs"`
}

// repairsResponse is the /repairs + `repair` response shape. It is DELIBERATELY
// separate from the schema-v1 check envelope: repairs do not enter the envelope
// (parity untouched). A clean spec yields an empty (but non-nil) Defects slice
// so it marshals as {"defects":[]}. Note is an optional advisory — set when the
// solver was absent so every menu came back empty, so a caller can distinguish
// "no repairs because verified-clean" from "no repairs because unverifiable".
type repairsResponse struct {
	Defects []repairDefect `json:"defects"`
	Note    string         `json:"note,omitempty"`
}

// buildRepairsResponse runs the SAME pipeline as /check, then for EACH
// contradiction defect enumerates the verified repair menu via repair.Enumerate
// (z3 path "" = the default lookup, matching the detector). Non-contradiction
// defects pass through with an empty menu. The defect itself is rendered with
// report.RenderJSONDefect so its shape is byte-identical to the envelope's.
//
// It is the shared core of both the HTTP handler and the MCP tool: one Check,
// one enumeration loop, one response shape. diag is io.Discard for both
// transports (no operational lines leak — matching /check and the `check`
// tool). Options are already mapped+validated by the caller (so a bad option is
// a 400 / isError BEFORE the pipeline runs, mirroring /check); a pipeline error
// is returned so each transport maps it to its own failure (HTTP 500 /
// isError:true).
//
// It returns the underlying check.Result alongside the response so the HTTP
// handler can fold the run into the serve metrics (RecordCheck reads the timing
// off the Result). On a pipeline error the Result is the zero value and the error
// is non-nil; the caller records an error outcome in that case.
func buildRepairsResponse(ctx context.Context, llm lift.LLMClient, sourceFile, content string, opts check.Options) (repairsResponse, check.Result, error) {
	res, err := check.Check(ctx, sourceFile, []byte(content), opts, llm, io.Discard)
	if err != nil {
		return repairsResponse{}, check.Result{}, err
	}

	// Non-nil empty slice so a clean spec marshals as {"defects":[]} rather
	// than {"defects":null}.
	out := repairsResponse{Defects: []repairDefect{}}
	anyContradiction := false
	anyMenu := false
	for _, d := range res.Defects {
		entry := repairDefect{
			Defect:  report.RenderJSONDefect(d, res.Document),
			Repairs: []repairEntry{},
		}
		if d.Kind == defect.KindContradiction {
			anyContradiction = true
			// z3 path "" = default PATH lookup, exactly as the detector's
			// solve uses. Enumerate returns nil when z3 is absent or the
			// original solve is under-decided — there is no verified menu to
			// offer, so Repairs stays empty for that defect.
			for _, r := range repair.Enumerate(res.Document, d, "") {
				anyMenu = true
				entry.Repairs = append(entry.Repairs, newRepairEntry(r, res.Document))
			}
		}
		out.Defects = append(out.Defects, entry)
	}

	// Advisory: there was at least one contradiction but NO repair could be
	// verified for any of them. The likeliest cause is an absent/under-decided
	// solver (repair.Enumerate refuses to offer an unverified repair), so the
	// caller is told the empty menus are an unverifiability signal, not a
	// "verified-clean" one.
	if anyContradiction && !anyMenu {
		out.Note = "no verified repairs available; the solver was unavailable or could not decide the original specification"
	}
	return out, res, nil
}

// handleRepairs is POST /repairs: decode {content, source_file?, options?}, run
// the shared pipeline, and respond 200 with the repairsResponse — the verified
// repair menu per contradiction defect. It does NOT touch the schema-v1 check
// envelope (repairs are a separate shape; /check parity is unaffected).
//
// Missing content / a bad option → 400 (a client error, BEFORE or during option
// mapping). A pipeline failure → 500. Defects are DATA, so a spec WITH
// contradictions is still 200 — the menu is the payload.
func (s *checkServer) handleRepairs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, fmt.Sprintf("method %s not allowed on /repairs; use POST", r.Method))
		return
	}

	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var req repairsRequest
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

	// Map options through the SHARED allowlist BEFORE the pipeline, so an
	// unknown key or bad value is a 400 (not a 500), exactly like /check. The
	// min-confidence tier is intentionally discarded: the repair menu is keyed
	// off the contradiction defects the pipeline produces, and confidence
	// filtering is a presentation policy /repairs does not apply (every
	// contradiction the detector found gets its verified menu).
	opts, _, oerr := mapCheckOptions(req.Options, s.cacheDir)
	if oerr != nil {
		writeError(w, http.StatusBadRequest, oerr.Error())
		return
	}

	resp, res, err := buildRepairsResponse(r.Context(), s.llm, sourceFile, req.Content, opts)
	if err != nil {
		s.recordCheck(res, err)
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("pipeline error: %v", err))
		return
	}
	s.recordCheck(res, nil)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// repairToolDescription is the one-line description advertised for the `repair`
// tool in tools/list.
const repairToolDescription = "Validate a specification and, for each contradiction, return the VERIFIED structural repair menu (retract / weaken-modal / scope-antecedent) proven to resolve the conflict."

// repairToolInputSchema is the JSON Schema advertised for the `repair` tool's
// arguments. It is identical to the `check` tool's schema (one request
// contract): content is required; source_file and options are optional.
var repairToolInputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "content": {
      "type": "string",
      "description": "The specification text to validate and repair (Markdown or plain text)."
    },
    "source_file": {
      "type": "string",
      "description": "Citation file name for the source spans (default \"spec.md\"); the lift keys on content hash, so this only labels the report."
    },
    "options": {
      "type": "object",
      "description": "Allowlisted pipeline tunables (e.g. normalize_actors, normative_gate, lift_samples). Unknown keys are rejected."
    }
  },
  "required": ["content"]
}`)

// repairTool builds the `repair` MCP tool bound to the server-owned LLMClient
// and cache directory. The handler runs the SAME pipeline as `check`, then
// enumerates the verified repair menu per contradiction, and returns the
// {defects:[{defect,repairs}]} structure as a single text Content block — the
// SAME JSON shape as POST /repairs (one contract across transports).
//
// A spec WITH defects+repairs is isError:FALSE — defects and their repair menus
// are DATA, mirroring HTTP 200. isError:true is reserved for a tool-execution
// problem: missing content, a bad option, or a pipeline failure.
func repairTool(llm lift.LLMClient, cacheDir string) mcp.Tool {
	return mcp.Tool{
		Name:        "repair",
		Description: repairToolDescription,
		InputSchema: repairToolInputSchema,
		Handle: func(ctx context.Context, raw json.RawMessage) (mcp.ToolResult, error) {
			var args repairsRequest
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

			// Map options through the SHARED allowlist BEFORE the pipeline — an
			// unknown key or bad value is a tool-execution problem, exactly like
			// the `check` tool. The min-confidence tier is discarded (see the
			// HTTP handler's note: /repairs does not confidence-filter).
			opts, _, oerr := mapCheckOptions(args.Options, cacheDir)
			if oerr != nil {
				return toolError(oerr.Error()), nil
			}

			// The MCP `repair` tool is not behind the serve metrics (it has no
			// checkServer); discard the Result the HTTP handler uses for RecordCheck.
			resp, _, err := buildRepairsResponse(ctx, llm, sourceFile, args.Content, opts)
			if err != nil {
				return toolError(fmt.Sprintf("pipeline error: %v", err)), nil
			}

			// Marshal the SAME repairsResponse shape /repairs emits into a
			// buffer (NEVER os.Stdout — that is the protocol channel) and return
			// it as one text block. isError:false: defects+repairs are data.
			body, err := json.Marshal(resp)
			if err != nil {
				return toolError(fmt.Sprintf("encode repairs: %v", err)), nil
			}
			return mcp.ToolResult{
				Content: []mcp.Content{{Type: "text", Text: string(body)}},
				IsError: false,
			}, nil
		},
	}
}
