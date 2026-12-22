# The contract

What an integrator depends on: the **exit codes**, the **JSON envelope schema**,
and the **soundness guarantee**. These are stable surfaces; changes are versioned
and CI-enforced (see "Enforcement").

## 1. Exit codes (CLI)

`nomos check` and `nomos converge` return:

| Code | Name | Meaning |
|------|------|---------|
| `0` | OK | Consistent as lifted — 0 defects on a fully-decided solve. |
| `1` | defects | One or more defects (e.g. a proven `contradiction`). |
| `2` | usage | Bad flags/arguments. |
| `3` | error | Pipeline/IO/solver-invocation error — and a would-be clean run where z3 was absent or any solver check was undecided (stderr: `cannot verify`). A clean verdict is never issued unverified. |
| `4` | coverage loss / nothing checkable | No defects, but either more than half the paragraphs contributed a drop diagnostic (`high coverage loss`), or no paragraph reached a checked/defective verdict at all (`nothing checkable`) — nomos refuses to report "consistent" when it verified nothing or saw too little (never a false green). |
| `5` | open questions | A clean run with unresolved escalation questions, under `--fail-on-questions` (default on). Resolve with `--answers`. |

`--triage` shares this exit contract: a z3-absent triage exits `3`, it does not
certify by exit code (its report body still leads with its own z3-absent banner).

`nomos corpus matrix --gate` returns `0` when detection is perfectly sound and
`1` on any false positive / false negative / unscored batch (see §3).

## 2. JSON envelope (schema v1)

`nomos check --format json`, the HTTP `/check` and `/sessions` endpoints, and the
MCP `check` tool all emit the **byte-identical** schema-v1 envelope (one contract,
every transport). Top-level fields, all ALWAYS present:

| Field | Type | Notes |
|-------|------|-------|
| `schema_version` | string | `"v1"`. |
| `generated_at` | string | RFC 3339 timestamp (the one non-deterministic field). |
| `defects[]` | array | Proven defects. Empty ⇒ consistent as lifted. Each carries `kind`, `defect_id`, `constraint_ids[]`, `paragraph_hashes[]`, `source_spans[]`, `lifted_dsl[]`, `explanation` (the z3 unsat core in prose), `confidence`, `agreement_ratio`, conflation fields. |
| `diagnostics[]` | array | Per-paragraph advisories (e.g. `lift_incomplete`), never defects. |
| `coverage_loss` | object | `{total_paragraphs, distinct_dropped, threshold, high}` — the honesty surface for what could not be lifted. |
| `paragraphs[]` | array | Three-verdict roster (one per paragraph occurrence): `checked` / `defective` / `unverifiable`. |
| `questions[]` | array | Escalation questions (interpret / action_identity / ambiguity / completeness). **A `questions[]` entry NEVER implies a defect** — `defects[]` and `paragraphs[]` are byte-identical whether or not a prober ran (the read-only/0-FP invariant). |
| `z3_present` | bool | The z3 solver binary was available to this run. `false` ⇒ no contradiction checking happened — never read an empty `defects[]` as "consistent" then. Additive in v1. |
| `all_decided` | bool | Every solver check returned a definitive verdict (`check.Result.AllDecided`; the AND across files on a multi-file CLI run). `false` when z3 was absent or any check was undecided — a 0-defect envelope with `all_decided:false` is under-decided, not a certification. Additive in v1. |

The complete field tree (87 paths) is frozen by `TestEnvelopeSchemaContract`
(`internal/report/schema_contract_test.go`) — that test IS the machine-readable
contract.

### Stability policy

- **Additive within v1**: a new field (a new ALWAYS-present field, or an
  `omitempty` addition) does not break consumers; it is added to the frozen path
  list with a note here. Parse defensively — ignore unknown fields.
- **Breaking change** (rename, remove, retype, restructure): bump
  `schema_version` and document the migration here BEFORE changing the frozen
  list. The contract test fails first, forcing the decision.

## 3. The soundness guarantee

nomos is a **sound** contradiction detector: a reported `contradiction` is a
z3-proven joint-unsatisfiability over the lifted structure — not a heuristic.
Two consequences integrators can rely on:

- **No cry-wolf**: precision is model-robust. nomos does not fabricate defects on
  a clean spec, regardless of which model does the lift. The lift gates *recall*
  (what gets caught), never *precision* (whether a catch is real). This holds on
  undecided solves too: a contradiction classifies only on a definitively-observed
  z3 verdict — an undecided or truncated solve is skipped (a recall cost, never a
  false positive). Zero false positives on decided AND undecided solves.
- **No silent false green**: if nothing is checkable, the verdict is exit `4`, not
  `0`; if z3 was absent or any solver check was undecided, a would-be clean run
  exits `3` (`cannot verify`) — a clean verdict is never issued unverified.

What nomos does NOT claim: completeness (recall is bounded by lift fidelity), and
it is silent by design on properties outside internal consistency (desire,
faithfulness, fidelity) and on completeness gaps (it asks, never asserts).

### Enforcement (CI gates)

- `TestCorpusMatrixTextSound` — detection is precision 1.0 / recall 1.0 across all
  contradiction flavors on the synthesized corpus (the soundness invariant).
- `nomos corpus matrix --gate` — the same invariant as a standalone exit code, for
  release scripts; fails closed if the solver is absent.
- Whole-doc precision regression — `TestRFC7234WholeDocFalsePositivesStayClean`
  pins the real-spec false-positive fixes; `testdata/real/whole/` is the
  precision-at-scale corpus.
- `TestEnvelopeSchemaContract` — the wire contract above.

### Robustness

The three client-facing input boundaries are continuously fuzzed with Go native
fuzz targets: `FuzzParseParagraphs` (spec parser, `internal/parse`),
`FuzzLowerIngest` (BYOM lift ingestion, `internal/lower`), and
`FuzzCheckPipeline` (full check pipeline, `internal/check`). The invariant is
no-panic / termination: an arbitrary input either returns a verdict or a typed
error, never a crash. Committed seed corpora — including a regression seed for a
fixed nil-diag-writer panic in `check.Check` — gate in the normal suite
(`go test -run Fuzz`); `make fuzz` runs a bounded campaign over all three. This
is bounded fuzzing, not a proof.

The transports add a second line of defence: a panicking MCP tool handler is
recovered into a JSON-RPC internal error (`-32603`) and a panicking HTTP handler
into a clean `500`, so a single bad request never takes the long-running server
down. The session store is exercised under concurrent access, and CI gates
`go test -race -short ./...`. These are robustness measures against crashes and
data races, not proofs of correctness.

Resource bounds cap what a single process or request can consume so a
long-running `serve`/`mcp` degrades cleanly instead of exhausting memory or
hanging. These are ceilings, not proofs:

- **Session store** — capped at `maxSessions = 1024` with FIFO eviction; an
  unbounded interactive workload can't grow the store without limit.
- **HTTP transport** — request bodies are capped at 8 MiB via
  `http.MaxBytesReader` (over-limit → clean `400`); the explicit `http.Server`
  sets `ReadHeaderTimeout` 10s, `ReadTimeout` 30s, and `MaxHeaderBytes` 1 MiB.
- **Pipeline input** — `check.Check` rejects input over `maxInputBytes` 8 MiB or
  `maxParagraphs` 5000 with a typed error before any work.
- **Time budget** — a whole-pipeline 5-minute default deadline applies only when
  the caller set none, so a caller-supplied deadline always wins.

The SMT-injection defence — synthetic identifiers via `sanitizeName` and
`mval_`-prefixed value constants, so caller-controlled names and values can never
forge solver structure — is regression-locked by
`internal/lower/injection_test.go`. This is a regression lock, not a proof.

The z3 solver is treated as a versioned dependency. The minimum tested version
is `minTestedZ3 = "4.8.0"`; the container pins z3, and at runtime nomos records
the detected version and emits a warning below the minimum — it never refuses to
run. The verdict is version-independent: z3 is a decision procedure for nomos's
fragment, and each contradiction is proven over an isolated per-pair block
(`push`/`assert`/`check`), so defect identity does not ride on z3's core
minimization. Output is therefore deterministic for a fixed input and z3 — a
byte-stable verdict and defect identity, locked by the determinism invariant
test. Operators can verify across solver builds with
`make z3-crossversion NOMOS_Z3_BINARIES=/path/a:/path/b` (it skips with fewer
than two binaries). This is a warning plus an operator-runnable harness, not a
multi-version proof we ran.

The lift cache treats a corrupt or unreadable on-disk entry as a miss, not a
fatal error. In `readCache` a `json.Unmarshal` failure (truncated, garbage, or
empty file) or any non-`NotExist` read error (permission denied, is-a-directory)
falls through to the normal no-cache path, so the paragraph is re-lifted;
`skipCorruptEntry` logs one stderr warning
(`nomos: cache: skipping corrupt entry <path>: <reason>; re-lifting`) and
best-effort removes the bad file to self-heal. The load-bearing property is that
a corrupt entry can neither crash a run nor yield a wrong verdict — the fallback
is a full re-lift. Healthy warm entries still hit unchanged, and the hash-verify,
schema-version, and atomic temp-plus-rename write guarantees are untouched.

Both long-running surfaces shut down gracefully on a signal rather than dropping
in-flight work. In `runServe` (`cmd/nomos/serve.go`) `ListenAndServe` runs in a
goroutine while a `signal.NotifyContext` cancels on the first `SIGINT`/`SIGTERM`;
the server then drains in-flight requests via `server.Shutdown` bounded by
`serveShutdownTO` (10s). `http.ErrServerClosed` is the expected outcome of a
clean drain and is never an error, while a real listen error or a drain that
exceeds `serveShutdownTO` maps to a non-zero exit. In `runMCP`
(`cmd/nomos/mcp.go`) the same `signal.NotifyContext` is passed to `mcp.Serve`,
whose loop checks `ctx.Err()` between lines, so a signal tears the read loop down
cleanly and a clean EOF (parent closes stdin) still exits normally. The
load-bearing property is a clean exit on signal; this is orthogonal to detection
and has no soundness or precision impact.

The HTTP `serve` surface is observable without touching the detection core.
Structured logging uses the stdlib `log/slog` JSON handler over stderr: a
`requestIDMiddleware` mints an `X-Request-Id` (threaded on the request context
and echoed on the response header) and emits one structured access line per
request (`id`, `method`, `path`, `status`, `latency_ms`); the ad-hoc
`fmt.Fprintf(stderr)` lines are replaced by `slog`. Prometheus metrics are
exposed at `GET /metrics` (`github.com/prometheus/client_golang`): the key series
are `nomos_check_requests_total{status,backend}`, the `nomos_lift_seconds` /
`nomos_solve_seconds` phase histograms, `nomos_cache_hits_total` /
`nomos_cache_misses_total`, `nomos_defects_total` / `nomos_questions_total`,
`nomos_coverage_loss_total`, and `nomos_check_errors_total{backend}`. The
load-bearing property is that all of this is observed at the serve layer from
data already on `check.Result` (plus dependency-free `LiftElapsed`/`SolveElapsed`
timing fields): `prometheus` and `slog` are confined to `cmd/nomos` and are NEVER
imported by any `internal/` package, so the detection core stays pure stdlib
(`prometheus` is nomos's first third-party dependency, and it does not reach the
core). Auth, TLS, and rate limiting are deliberately out of scope — they are edge
concerns handled by a reverse proxy / load balancer.

## 4. BYOM input contract (`submit_lifts`)

When the caller is the lifter (`--llm-backend client`, MCP `submit_lifts`), the
caller-supplied lifts are validated BEFORE the check — engine soundness proofs
cover engine inputs, not caller inputs, so the boundary rejects anything it cannot
faithfully represent (a silently-dropped constraint would certify the spec clean:
a caller-input false green). `submit_lifts` returns a `400` (and leaves the pending
session intact for resubmission) when a lift:

- carries an **unrecognized field** (strict decode — a typo'd `actn`/`kindd` is
  rejected, not dropped);
- uses an **unknown `kind`** (outside obligation/prohibition/permission/timing/
  mutual_exclusion/domain);
- is **vacuous for its kind** (an obligation with neither action nor mandate; an
  action-less prohibition/permission; a timing with no bound; a mutual_exclusion
  with no action or empty excludes; a domain with no bound var);
- has an **uninterpretable guard** (an empty variable or an operator outside
  `==,!=,<,<=,>,>=`, including a domain bound's op);
- repeats a **constraint id within one paragraph**, or a **`para_id`** within the
  payload.

Cross-paragraph duplicate constraint ids ARE allowed (the engine namespaces every
id to `<paragraph-hash>:<index>`). See `cmd/nomos/sessions_client.go`
`validateClientConstraint`.

## 5. Options (HTTP `/check`)

Options are a free-form map validated against an allowlist; an unknown key or bad
value is a `400`. The server OWNS the model (backend/model are not options). Keys
include: `interpret`, `action_identity` (default on), `completeness`,
`normalize_actors`, `normative_gate`, `conflation_check`, `lift_samples`, `resample_rounds`, `lift_agreement`,
`min_confidence`. The CLI exposes the same surface as flags (`nomos check -h`);
`cmd/nomos/serve.go` `mapCheckOptions` is the source of truth.
