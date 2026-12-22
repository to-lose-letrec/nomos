package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/to-lose-letrec/nomos/internal/check"
	"github.com/to-lose-letrec/nomos/internal/lift"
	"github.com/to-lose-letrec/nomos/internal/mcp"
	"github.com/to-lose-letrec/nomos/internal/report"
	"github.com/to-lose-letrec/nomos/internal/session"
)

// mcpServerVersion is the version string the MCP server reports in its
// serverInfo on initialize. It tracks the nomos release line; bump it
// alongside a tagged release.
const mcpServerVersion = "v0"

// runMCP starts the MCP stdio server — a THIRD transport over the same
// check.Check core. Like `serve`, the server OWNS the
// model: backend, model, and stub directory are configured ONCE at startup via
// buildLLMClient and shared by every tool call. The single `check` tool maps
// allowlisted options via the SHARED mapCheckOptions (one contract with serve),
// runs the pipeline, and returns the SAME schema-v1 envelope the CLI and HTTP
// surfaces emit.
//
// STDOUT IS THE JSON-RPC CHANNEL. mcp.Serve writes the protocol stream to the
// real os.Stdout; NOTHING else in this path may write there. The `stdout` writer
// run() passes in is therefore ignored for protocol output — all startup
// logging (flag errors, buildLLMClient failures) goes to stderr ONLY, so a
// stray line can never corrupt the protocol stream.
func runMCP(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	llmBackend := fs.String("llm-backend", "stub", "LLM backend the server owns: stub, client (BYOM agent-as-lifter), anthropic, or fireworks")
	model := fs.String("model", "", "model identifier (backend-specific; empty = default per backend; ignored by stub)")
	baseURL := fs.String("base-url", "", "API root of an OpenAI-compatible endpoint for the fireworks backend, e.g. https://host/v1 (needs --model; empty = Fireworks)")
	timeout := fs.Duration("timeout", 0, "time limit for checking one file, e.g. 15m (0 = the default, 5m)")
	requestTimeout := fs.Duration("request-timeout", 0, "time limit for one model request, e.g. 3m (0 = the default, 1m)")
	concurrency := fs.Int("concurrency", 0, "most model requests in flight at once (0 = the default, 8; 1 = one at a time)")
	stubDir := fs.String("stub-dir", lift.DefaultStubDir, "stub LLM fixture directory (stub backend)")
	cacheDir := fs.String("cache-dir", lift.DefaultCacheDir, "lift cache directory shared across tool calls")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "nomos mcp: unexpected arguments %v; mcp takes flags only\n", fs.Args())
		return exitUsage
	}

	// Build the LLMClient ONCE at startup, exactly like serve. A construction
	// failure (e.g. a missing API key) returns the buildLLMClient exit code
	// BEFORE the protocol loop begins — and goes to stderr only, never stdout.
	// Knobs are server-default (greedy, response_format, few-shot on),
	// matching serve; they are NOT tool-call overridable.
	serverLLM, code := buildLLMClient(*llmBackend, *stubDir, *model, 0, false, false, false, stderr)
	if serverLLM != nil {
		if code := setBaseURL(serverLLM, *baseURL, *model, stderr); code != 0 {
			return code
		}
	}
	if serverLLM == nil {
		return code
	}
	if code := setTimeLimits(serverLLM, *timeout, *requestTimeout, stderr); code != 0 {
		return code
	}
	if code := setConcurrency(*concurrency, stderr); code != 0 {
		return code
	}

	// A checkServer holds the session store + frozen-config map that the stateful
	// session tools mutate (the same struct serve builds). The stateless check/repair/
	// apply tools take only the LLMClient + cache dir; the session tools take the whole
	// server so they share one in-memory store across the MCP connection's lifetime.
	srv := &checkServer{
		llm:      serverLLM,
		cacheDir: *cacheDir,
		backend:  *llmBackend,
		model:    *model,
		sessions: session.NewStore(),
		configs:  make(map[string]sessionConfig),
	}

	tools := []mcp.Tool{checkTool(serverLLM, *cacheDir), repairTool(serverLLM, *cacheDir), applyTool(serverLLM, *cacheDir)}
	tools = append(tools, sessionTools(srv)...)

	server := mcp.Server{
		Name:    "nomos",
		Version: mcpServerVersion,
		Tools:   tools,
	}

	// SIGINT/SIGTERM cancel ctx for a clean teardown. internal/mcp.Serve is
	// already ctx-aware — it checks ctx.Err() between scanned lines and returns
	// ctx.Err() on cancellation — so NotifyContext gives a clean signal-driven
	// shutdown without touching the protocol loop. A clean EOF (parent closes
	// stdin) still returns nil and exits normally.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// mcp.Serve writes the JSON-RPC stream to the REAL os.Stdout (the protocol
	// channel), reading requests from os.Stdin. The run()-supplied stdout writer
	// is intentionally unused here: the protocol owns the real stdout.
	if err := mcp.Serve(ctx, os.Stdin, os.Stdout, server); err != nil {
		fmt.Fprintf(stderr, "nomos mcp: server error: %v\n", err)
		return exitError
	}
	return exitOK
}

// checkToolDescription is the one-line description advertised for the `check`
// tool in tools/list.
const checkToolDescription = "Validate the internal consistency of a specification (Markdown or plain text) and return a schema-v1 defect envelope."

// checkToolInputSchema is the JSON Schema advertised for the `check` tool's
// arguments: content is required; source_file and options are optional. options
// is the same allowlisted tunable map mapCheckOptions enforces.
var checkToolInputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "content": {
      "type": "string",
      "description": "The specification text to validate (Markdown or plain text)."
    },
    "source_file": {
      "type": "string",
      "description": "Citation file name for the source spans (default \"spec.md\"); the lift keys on content hash, so this only labels the report."
    },
    "options": {
      "type": "object",
      "description": "Allowlisted pipeline tunables (e.g. normalize_actors, normative_gate, lift_samples, min_confidence). Unknown keys are rejected."
    }
  },
  "required": ["content"]
}`)

// checkToolArgs is the argument shape the `check` tool unmarshals. It mirrors
// the HTTP checkRequest so the two transports take an identical request body.
type checkToolArgs struct {
	Content    string                     `json:"content"`
	SourceFile string                     `json:"source_file"`
	Options    map[string]json.RawMessage `json:"options"`
}

// checkTool builds the `check` MCP tool bound to the server-owned LLMClient and
// cache directory. The handler runs the SAME pipeline and builds the SAME
// schema-v1 envelope as the CLI (`--format json`) and HTTP (`POST /check`)
// surfaces, returning it as a single text Content block.
//
// A spec WITH defects is isError:FALSE — defects are DATA, mirroring HTTP 200.
// isError:true is reserved for a tool-execution problem: missing content, a bad
// option, or a pipeline failure.
func checkTool(llm lift.LLMClient, cacheDir string) mcp.Tool {
	return mcp.Tool{
		Name:        "check",
		Description: checkToolDescription,
		InputSchema: checkToolInputSchema,
		Handle: func(ctx context.Context, raw json.RawMessage) (mcp.ToolResult, error) {
			var args checkToolArgs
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

			// Map options through the SHARED allowlist mapper — one contract with
			// serve. An unknown key or bad value is a tool-execution problem.
			opts, minTier, oerr := mapCheckOptions(args.Options, cacheDir)
			if oerr != nil {
				return toolError(oerr.Error()), nil
			}

			// diag is io.Discard: the MCP path emits NO operational lines to any
			// stream (stdout is the protocol channel). The per-paragraph
			// diagnostic family still reaches the envelope via Result.Drops.
			res, err := check.Check(ctx, sourceFile, []byte(args.Content), opts, llm, io.Discard)
			if err != nil {
				return toolError(fmt.Sprintf("pipeline error: %v", err)), nil
			}

			// Build the SAME schema-v1 envelope the CLI/serve emit, into a
			// buffer (NEVER os.Stdout — that is the protocol channel). Confidence
			// filtering and coverage-loss summary use the SAME predicates as
			// serve, at the same default tier.
			defects := filterByConfidence(res.Defects, minTier)
			drops := mapDrops(res.Drops)
			diagnostics := jsonDiagnostics(drops)
			totalParagraphs := len(res.Document.Paragraphs)
			distinctDropped := countDistinctDroppedParagraphs(drops)
			coverageLoss := coverageLossSummary(totalParagraphs, distinctDropped, len(defects), false)

			// Would-be confirm previews for each action-identity near-miss, computed
			// with the SAME solver the check used (opts.SolveBinary; "" = the default
			// `z3` lookup). Empty when the prober is off, so the envelope is
			// byte-identical to CLI/HTTP.
			previews := actionIdentityConfirmPreviews(ctx, res, opts.SolveBinary)

			var buf bytes.Buffer
			// res.Questions rides the same envelope (the FOURTH additive field),
			// []-nil-guarded in the report layer. It is a SEPARATE channel from
			// defects (the 0-FP invariant), so the MCP envelope stays byte-identical
			// to CLI/HTTP on the defect surface.
			// z3_present/all_decided flow through the SAME report.JSON seam as
			// CLI/HTTP: z3PresentFor(opts.SolveBinary) resolves the SAME solver
			// this check used, and res.AllDecided is the pipeline's own signal.
			if err := report.JSON(&buf, defects, res.Document, nil, diagnostics, coverageLoss, res.Questions, res.ActionIdentityQuestions, previews, res.AmbiguityQuestions, res.CompletenessQuestions, z3PresentFor(opts.SolveBinary), res.AllDecided); err != nil {
				return toolError(fmt.Sprintf("encode envelope: %v", err)), nil
			}

			return mcp.ToolResult{
				Content: []mcp.Content{{Type: "text", Text: buf.String()}},
				IsError: false,
			}, nil
		},
	}
}

// toolError builds an isError:true ToolResult carrying msg as its text — the MCP
// convention for a tool-execution problem reported as data, not a transport
// fault.
func toolError(msg string) mcp.ToolResult {
	return mcp.ToolResult{
		Content: []mcp.Content{{Type: "text", Text: msg}},
		IsError: true,
	}
}
