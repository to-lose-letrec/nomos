# Using nomos

## Install

nomos is a single Go binary. It needs the `z3` solver on `PATH` at run time
(version 4.8 or later; `apt install z3`, `brew install z3`).

Download a binary for Linux or macOS from the
[releases page](https://github.com/to-lose-letrec/nomos/releases). Each release
carries a `checksums.txt` with the SHA-256 of every archive. Or build it with Go
1.26 or later:

```
go install github.com/to-lose-letrec/nomos/cmd/nomos@latest
```

From a checkout, `make nomos` builds `./nomos`, and `make docker` builds a
container image, `nomos:local`, that bundles z3. `nomos version` prints the
version of the binary you are running.

## Commands

| command | what it does |
|---|---|
| `nomos check [paths...]` | Check one or more Markdown or plain-text specs. The main command. |
| `nomos review <path>` | Check one spec, then settle each proven contradiction and each open question interactively. See [below](#reviewing-interactively). |
| `nomos converge <path>` | Check, then walk the verified repair menu until the spec is consistent or the round budget runs out. |
| `nomos serve` | Serve checks, repairs and sessions over HTTP. |
| `nomos mcp` | Serve the same operations as MCP tools over stdio. |
| `nomos demo` | Run the offline four-act demo ([demo.md](demo.md)). |
| `nomos corpus matrix` | Score detection on generated specs with planted defects; `--gate` turns the result into an exit code. |
| `nomos corpus generate` | Write that generated corpus to disk as spec and expected-result pairs. |
| `nomos lift-fidelity` | Compare one set of lifts against a reference set ([lift-fidelity.md](lift-fidelity.md)). |
| `nomos real-score` | Score captured `check` reports against the labelled real-spec fixtures in `testdata/real/`. |

Every command prints its flags with `-h`.

## Model backends

The lift, turning each paragraph into constraints, is the one step that needs a
model. `--llm-backend` selects where it runs.

| backend | what it uses | needs |
|---|---|---|
| `anthropic` | Claude models through the Anthropic API | `ANTHROPIC_API_KEY` |
| `fireworks` | Open-weight models hosted on Fireworks, or any [OpenAI-compatible endpoint](#openai-compatible-endpoints) | `FIREWORKS_API_KEY` |
| `client` | The calling agent is the lifter (`nomos mcp` only) | an MCP client |
| `stub` | Lifts read from files; no model at all (the default) | `--stub-dir` |

```
nomos check --llm-backend anthropic spec.md
nomos check --llm-backend fireworks --model accounts/fireworks/models/<name> spec.md
```

`--model` overrides the backend's default model. Fireworks model ids are
account-relative: `accounts/<owner>/models/<name>` for catalog models and
`accounts/<owner>/deployments/<id>` for your own deployments.
The Fireworks catalog changes and differs by account. If the default model is not
available to yours, the run stops with the backend's message; choose one with
`--model`.

### OpenAI-compatible endpoints

The `fireworks` backend speaks the OpenAI chat-completions API, so `--base-url`
points it at any other provider or local server that speaks the same API:

```
export FIREWORKS_API_KEY=<that endpoint's key>
nomos check --llm-backend fireworks \
  --base-url https://inference.example.com/v1 --model <model id> spec.md
```

- `--base-url` is the API root: nomos appends `/chat/completions` to it. It must
  be an `http` or `https` URL with no credentials, query string or fragment.
- `--model` is required with it. The default model id belongs to Fireworks.
- The key is still read from `FIREWORKS_API_KEY` and is sent only to the URL you
  name. A local server that needs no key still needs the variable set to any
  value.
- The endpoint must return structured output. By default nomos asks for a strict
  JSON schema through `response_format`; if the endpoint or model does not
  support that, try `--lift-interface tool-call`.
- The flag is refused on every other backend, so it is never silently ignored.
- The lift cache is keyed by endpoint as well as model, so one endpoint's
  readings are never served for another.

`check`, `review`, `converge`, `mcp` and `serve` all take the flag. How well a spec is read
depends on the model: see [limits](limits.md).

The `stub` backend is how the tests, the demos and CI run without a model. It
reads one JSON file per paragraph, named by the paragraph's hash, from
`--stub-dir`. `demo/lifts/` is an example, and `go run ./cmd/hash-paras spec.md`
prints each paragraph of a spec with its hash, so you can name the files.

### Cost and caching

A first run makes one vocabulary call per spec, then one call per unique
paragraph per sample (three samples by default). Lifts are cached under
`.nomos/lifts/`, keyed by a hash of the paragraph text, so:

- a re-run on unchanged text calls no model and produces the same report;
- editing a spec re-lifts only the paragraphs that changed;
- committing `.nomos/` next to the spec makes CI runs deterministic and free.

`--no-cache` bypasses the cache for one run. `--cache-dir` moves it.

### Concurrency

Paragraphs are read independently of each other, so nomos sends their requests
side by side: up to 8 in flight at once by default. A run then takes a
fraction of the time it would with one request at a time. The vocabulary call
and the document-level census call also run side by side, before the
paragraphs.

`--concurrency N` changes the limit. Lower it if your provider rate-limits the
key or reports that it is overloaded; `--concurrency 1` sends one request at a
time, in document order. The report is the same at any value: results are
assembled in document order, not in the order the answers arrive.

```
nomos check --llm-backend fireworks --concurrency 2 spec.md
```

`check`, `review`, `converge`, `mcp` and `serve` all take the flag. The limit
applies to each check, so a server handling several requests at once can have
more than that many requests in flight in total.

### Time limits

A check reads every paragraph several times, so its running time grows with the
length of the spec and the speed of the model. As a rough guide from single
runs, a first check of a seven-requirement policy took about ten seconds with
Claude Sonnet and about two minutes with a hosted open-weight reasoning model;
an unchanged spec re-checks from the cache in well under a second. A reasoning
model can take a minute or more over one paragraph. Two flags bound the wait:

| flag | default | bounds |
|---|---|---|
| `--timeout` | `5m` | One check of one file: reading it and proving the result |
| `--request-timeout` | `1m` | One request to the model |

Both take a duration such as `90s`, `15m` or `1h`. `0` keeps the default, and
there is no value that removes a limit.

```
nomos check --llm-backend fireworks --timeout 20m --request-timeout 3m spec.md
```

When `--timeout` is reached, that check fails with
`reached the 20m0s time limit before the check finished`. `nomos check` prints
the message, moves on to any remaining files, and exits 3; `serve` and `mcp`
return it as the error for that check. A check cut short is never reported as
consistent, wherever in the run the limit fell.

Suggested fixes for an open question are worked out after the check, outside
`--timeout`; each solver call there has its own 30-second limit.

A request that reaches `--request-timeout` is retried once. If the retry also
times out, that sample has failed, and a paragraph left with too few samples is
reported as unread.

`check`, `review`, `converge`, `mcp` and `serve` all take both flags. The limit
applies to each check: `review` and `converge` run several in one session, and
a server runs one or more for each request it handles.

## `nomos check` flags

**Input and output**

| flag | default | meaning |
|---|---|---|
| `--format` | `text` | `text` for people, `json` for the versioned report ([contract.md](contract.md)) |
| `--color` | `auto` | Colour the text report and wrap long lines to the window: `auto` (only on a terminal; honours `NO_COLOR`), `always`, or `never`. JSON is never coloured |
| `--triage` | off | Print a document-level summary instead: how much was checkable, proven defects with their verified repair menus, what could not be verified, and open questions |
| `--min-confidence` | `low` | Hide findings below this tier (`high`, `medium`, `low`); see [confidence.md](confidence.md) |

**The lift**

| flag | default | meaning |
|---|---|---|
| `--llm-backend` | `stub` | See [Model backends](#model-backends) |
| `--model` | per backend | Model id |
| `--base-url` | Fireworks | API root of an [OpenAI-compatible endpoint](#openai-compatible-endpoints) for the `fireworks` backend. Needs `--model` |
| `--timeout` | `5m` | Time limit for checking one file. See [Time limits](#time-limits) |
| `--request-timeout` | `1m` | Time limit for one model request |
| `--concurrency` | 8 | Most model requests in flight at once. See [Concurrency](#concurrency) |
| `--lift-samples` | 3 | How many times each paragraph is lifted. Samples that differ lower the confidence of findings there; `1` turns this off |
| `--lift-agreement` | `majority` | `majority`: a paragraph is kept while most of its samples succeed; a failed sample lowers its confidence. `strict`: one failed sample drops the paragraph |
| `--lift-temperature` | 0 | Sampling temperature (Fireworks). Must be above 0 for samples to differ |
| `--lift-interface` | `response_format` | Fireworks structured-output mode: `response_format` or `tool-call`. Some models read better through one than the other |
| `--few-shot` | on | Include a worked example in the lift prompt. Turn off for models that are fluent in tool calls and do better without it |
| `--lift-mandate-outcome` | off | Ask the model to lift a named result code (an alert, status or error code) as a value the requirement mandates, so two requirements that mandate different codes for the same outcome collide |
| `--normalize-actors` | on | When a document names exactly one actor, fill in blank actors with it |
| `--lift-dump` | off | Directory to write each paragraph's lift at every stage, for debugging |
| `--cache-dir`, `--no-cache`, `--stub-dir` | | See above |

**Questions.** These probers never add or change a finding. They add entries to
`questions[]` when nomos sees something it cannot prove and should not guess.

| flag | default | asks when |
|---|---|---|
| `--action-identity` | on | Two opposing requirements for the same actor would collide if their differently worded actions are the same act |
| `--interpret` | off | Reading a plain "if" as "only if" would create a contradiction |
| `--ambiguity` | off | Repeated lifts of one paragraph settle into two or more distinct readings. Needs `--lift-samples` above 1 and `--lift-temperature` above 0 |
| `--completeness` | off | The spec names a value of some condition but no requirement says what happens for it |
| `--fail-on-questions` | on | Exit 5 while any question is unanswered |
| `--answers` | | A JSON file mapping question ids to `confirm`, `distinguish` or `reword` |

**Grading and filters**

| flag | default | meaning |
|---|---|---|
| `--resample-rounds` | 0 | Grade each finding by how often it survives when the document is rebuilt from different lift samples ([confidence.md](confidence.md)) |
| `--resample-seed` | 1 | Seed for that resampling, so a run is reproducible |
| `--conflation-check` | on | Mark a contradiction whose two source paragraphs look unrelated, a sign the lift merged two different requirements ([conflation.md](conflation.md)) |
| `--normative-gate` | off | Suppress a contradiction when the lift attributed one side to an actor that does not appear in that side's source text. Each suppression is logged |

## Exit codes

| code | meaning |
|---|---|
| 0 | Consistent as lifted: no findings, and every solver check was decided |
| 1 | Findings |
| 2 | Usage error |
| 3 | Pipeline error, or an otherwise clean run that could not be verified because z3 was missing or a solver check was undecided |
| 4 | No findings, but more than half the paragraphs could not be lifted, or nothing reached a verdict at all |
| 5 | Open questions, under `--fail-on-questions` |

Exit 4 with `high coverage loss` means too much of the spec could not be read.
Each unread paragraph is listed with a reason:

| reason | meaning |
|---|---|
| `llm_error` | The model could not be reached, or timed out, for most samples |
| `llm_response_unparseable` | The model's answer was not a lift |
| `lift_ungrounded` | The model's answer was a lift, but not of this paragraph: it names conditions or values the paragraph does not contain, usually copied from the example in the prompt. nomos refuses such a reading, never repairs it, because a wrong condition can make the solver prove a contradiction the text does not have |

A model that produces many of the last two is a poor fit for the lift; try
another with `--model`. A wrong API key or model name stops the run at once with
exit 3 and one message.

## Answering questions in CI

A question carries a stable id (`q_<hash>`) and three possible answers:

```json
{ "q_986392441f81f488": "distinguish" }
```

- `confirm`: yes, that reading is intended. The proven contradiction becomes a
  finding and the run exits 1.
- `distinguish`: no, the two things are different. The question is cleared.
- `reword`: the text needs to change. The question stays open.

Pass the file with `--answers`. Keep it next to the spec so the decisions are
reviewed like any other change.

## Reviewing interactively

```
nomos review [--llm-backend ...] [--model ...] [--base-url ...] [--timeout ...] [--request-timeout ...] [--concurrency N] [--answers file] spec.md
```

`nomos review` checks one spec and then walks you through what it found, proven
contradictions first, then open questions, each in document order.

- **A contradiction** is shown with the lines involved, how each was read, and a
  menu of fixes. Every fix on the menu has already been re-checked: it removes
  this conflict and creates no other. You can also reword a line yourself.
- **A question** is something the text leaves open and only its author can
  settle: whether a condition was meant to be exclusive, or whether two
  differently worded actions are the same act. "No" is recorded as a decision.
  "Yes" is handed to z3; if the conflict is proven it becomes a contradiction
  with its own menu, and if it cannot be proven nothing is recorded.

After each answer the working copy is checked again, and an edited line is read
again by the model, so the final verdict is a check of the text about to be
written. Nothing touches the disk until you confirm at the end. Then the revised
spec is written in place and the decisions go to `<spec>.answers.json` (or the
`--answers` path), in the format the previous section describes. An existing
decisions file is read at the start, so earlier answers are not asked again.

The exit code follows `nomos check`: 0 when nothing is left, 1 when a
contradiction was skipped, 5 when a question was.

Review turns the only-if question on. To get the same result from `nomos check`
in CI, pass `--interpret=on` along with `--answers`.

## MCP server

```json
{ "mcpServers": { "nomos": {
    "command": "nomos", "args": ["mcp", "--llm-backend", "client"] } } }
```

With `--llm-backend client` the agent lifts the prose itself:
`open_lift_session` returns the paragraphs and the constraint schema,
`submit_lifts` runs the check, `apply_move` answers a question or applies a
repair, and `get_session` shows the revision history. With any other backend the
server owns the model, and `check`, `repair`, `apply`, `open_session` and
`revise_session` take spec text directly.

[mcp-walkthrough.md](mcp-walkthrough.md) is a worked session, and
[`skills/nomos-consistency-byom/SKILL.md`](../skills/nomos-consistency-byom/SKILL.md)
is the instruction file to give an agent.

## HTTP server

```
nomos serve --addr :8080 --llm-backend anthropic
```

| route | purpose |
|---|---|
| `POST /check` | Check a spec; returns the JSON report |
| `POST /repairs` | The verified repair menu for a finding |
| `POST /apply` | Apply one repair and re-check |
| `POST /sessions`, `/sessions/{id}/...` | Multi-turn sessions: revise, apply, inspect |
| `GET /health` | Liveness |
| `GET /metrics` | Prometheus metrics |

The server owns the model, so backend and model are set when it starts and are
not request options. Logs are structured JSON on stderr, one line per request,
with an `X-Request-Id`. Authentication, TLS and rate limiting are left to a
reverse proxy. Request limits and shutdown behaviour are in
[contract.md](contract.md).

## Make targets

| target | what it runs |
|---|---|
| `make verify` | The soundness gate, the whole-document precision corpus and the demo, offline |
| `make test` | The fast test suite (`go test -short ./...`) |
| `make integration` | The full test suite |
| `make race` | The fast suite under the race detector |
| `make fuzz` | A bounded fuzzing run over the parser, lift ingestion and the check pipeline |
| `make lint` | `golangci-lint` |
| `make demo` | `nomos demo` |
