# Architecture

## Where nomos sits

```
spec text  →  nomos check  →  (if clean)  →  whatever consumes the spec
```

Any tool that reads a natural-language specification, whether a code generator,
a fact extractor or a person, assumes the spec does not contradict itself. For
engineering and product specs, where deadlines, modes and conditional
obligations are everywhere, that assumption fails often enough to matter. nomos
checks it first. Its only output is a report.

## The pipeline

```mermaid
graph LR
  A[Markdown / text] --> B[parse<br/>paragraphs + hashes]
  B --> C[canon<br/>shared vocabulary]
  C --> D[lift<br/>model → constraints]
  D --> E[lower<br/>SMT-LIB]
  E --> F[solve<br/>z3]
  F --> G[defect<br/>classify]
  G --> H[probers<br/>questions]
  H --> I[report<br/>text / JSON]
  D -. cache by hash .-> D
```

1. **Parse** (`internal/parse`). Markdown or plain text becomes a stream of
   paragraphs. Headings and fenced code blocks are skipped. Each paragraph
   carries its file, line range and a SHA-256 of its normalized text.

2. **Shared vocabulary** (`internal/ears`, `internal/canon`). Two paragraphs
   that say "in production mode" and "if the deployment is in production" must
   end up testing the same variable, or no conflict between them can be seen.
   Each paragraph is matched against the EARS requirement patterns to pull out
   its condition phrase; the distinct phrases go to the model in one call, which
   maps synonymous phrases onto one `(variable, value)` pair. The vocabulary is
   cached per document and given to every lift.

3. **Lift** (`internal/lift`). The model turns one paragraph into a list of
   constraints, as JSON that conforms to the constraint schema. Lifts are cached
   under `.nomos/lifts/<hash>.json`, so unchanged text is never lifted twice and
   a re-run is byte-identical. Two gates run on every fresh lift:
   - *Agreement.* The paragraph is lifted N times (three by default). If the
     samples differ, the reading most of them share is kept and marked with its
     agreement ratio, which lowers the confidence of any finding that rests on
     it. A sample that fails to parse drops the paragraph in `strict` mode.
   - *Isolation.* The paragraph's constraints are checked alone. A paragraph
     that contradicts itself is almost always a misreading, and is dropped.

4. **Lower** (`internal/lower`). Constraints compile to an SMT-LIB v2 script in
   quantifier-free linear integer arithmetic with uninterpreted functions.
   Condition variables are real `Int` or symbolic terms and comparisons are real
   predicates, so the solver knows natively that `x > 30` and `x <= 30` cannot
   hold together. Names and values supplied by a model or a caller are
   sanitized so they cannot inject solver syntax.

5. **Solve** (`internal/solve`). z3 runs as a subprocess. The script contains
   one unconditional check, then one `push / assert / check-sat /
   get-unsat-core / pop` block per distinct condition, so each proof is about a
   specific reachable situation. A result that is undecided or cut short is
   recorded as undecided, never as SAT or UNSAT.

6. **Classify** (`internal/defect`). Unsatisfiable cores become
   `contradiction` findings, grouped by the condition under which they collide.
   A structural pass adds `gap` findings. Each finding is graded
   (`internal/stability`, `internal/conflation`).

7. **Probers** (`internal/actionidentity`, `internal/interpret`,
   `internal/ambiguity`, `internal/completeness`). Read-only passes that add
   questions. They never add, remove or change a finding.

8. **Report** (`internal/report`). Text with `file:line` citations and the
   lifted reading of each sentence, or a versioned JSON envelope
   ([contract.md](contract.md)).

`internal/check` is this whole chain as one library call. The CLI, the HTTP
server and the MCP server all go through it.

## The constraint language

The lift's output is data, not a controlled natural language: Go structs with a
JSON schema (`internal/dsl`). A constraint is one normative clause.

```json
{ "id": "cache:0", "kind": "obligation",
  "actor": "the gateway", "action": "cache the object",
  "when_all": [ {"variable": "object_size", "op": "<",  "value": "1MiB"},
                {"variable": "cache_control", "op": "!=", "value": "no_store"} ] }
```

| kind | meaning |
|---|---|
| `obligation` | the actor must do the action |
| `prohibition` | the actor must not |
| `permission` | the actor may. A permission never conflicts with a prohibition under a different condition; the actor can simply not use it |
| `timing` | a deadline or interval: `within`, `after`, `before`, `between`, in seconds, from a trigger |
| `mutual_exclusion` | the action excludes the listed other actions |
| `domain` | a bound on a variable's value |

| field | meaning |
|---|---|
| `when` | one condition `(variable, op, value)` under which the constraint applies |
| `when_all` | several conditions that must all hold. Each stays a separate term, so it can be related to conditions in other constraints |
| `only_if` | on a conditional obligation: the condition is also necessary, so when it does not hold the actor must not do the action |
| `mandate` | on an obligation: the action must produce this value for this attribute. Two obligations that mandate different values for one attribute collide |

`dsl.Pretty` renders a constraint back into a sentence ("When object size <
1MiB and cache_control != no_store, the gateway must cache the object."), which
is what reports print next to the source text. The structs and the JSON schema
are kept in step by a reflection test.

## Findings and questions

**Contradiction.** A set of constraints that z3 proves unsatisfiable under some
condition. The kinds the detector covers are listed in
[soundness.md](soundness.md).

**Gap.** A condition variable that is tested for only one value, where the spec
defines that variable's states, leaving the other branch unaddressed. Boolean
conditions are excluded, since their other value is implicit.

**Questions.** When something could be a contradiction but the evidence is a
matter of intent, nomos asks. Every question has the same shape: an id, the
sentences involved, and three answers (`confirm`, `distinguish`, `reword`).
Confirming turns the proven consequence into a finding.

## Repairs and sessions

For a contradiction, the unsatisfiable core names exactly the constraints in
conflict. `internal/repair` enumerates candidate fixes (retract one side, or
weaken it to a permission) and verifies each: apply it, solve again, and keep it
only if the target finding is gone and no new one appears. Only verified
candidates are offered, and nomos never applies one on its own.

`internal/session` holds an ordered list of revisions of one spec, and
`internal/loop` drives the cycle: check, show findings with their repair menus,
apply an answer or a repair, re-check. `nomos converge`, the HTTP `/sessions`
routes and the MCP session tools are three front ends to it.

`internal/interrogate` is an optional adversarial pass for sessions: after a
clean result, the model proposes pairs of requirements that might still
conflict, and z3 must prove a proposal before it is shown. With
`--gauntlet=affirm` a proven proposal becomes a finding; otherwise it is a
question.

## Model backends

All backends implement one interface, `lift.LLMClient`.

- **`anthropic`**: the Messages API with a tool whose input schema is the
  constraint schema. The prompt asks the model to call it, and a reply
  without the call counts as a failed request.
- **`fireworks`**: the OpenAI-compatible chat completions API, with strict
  `json_schema` output by default or a forced tool call
  (`--lift-interface`).
- **`client`**: no model call. The MCP client submits lifts, which are validated
  strictly before use.
- **`stub`**: reads lifts from files. Used by tests, demos and CI.

API backends retry once on a server error, cap response size, and time out
after 60 seconds.

## Packages

| package | role |
|---|---|
| `cmd/nomos` | CLI, HTTP server, MCP server, demos |
| `internal/parse` | Paragraphs and source positions |
| `internal/ears` | EARS pattern matching |
| `internal/canon` | Shared condition vocabulary |
| `internal/dsl` | Constraint structs, schema, pretty-printer |
| `internal/lift` | Model clients, cache, agreement and isolation gates |
| `internal/lower` | Constraints to SMT-LIB |
| `internal/solve` | z3 subprocess |
| `internal/defect` | Classification and confidence tiers |
| `internal/stability`, `internal/conflation`, `internal/normative` | Grading and advisory filters |
| `internal/actionidentity`, `internal/interpret`, `internal/ambiguity`, `internal/completeness`, `internal/answers` | Questions and their answers |
| `internal/repair`, `internal/loop`, `internal/session`, `internal/interrogate` | Verified repairs and the interactive loop |
| `internal/check` | The pipeline as a library |
| `internal/report` | Text and JSON output |
| `internal/mcp` | A small MCP server over stdio, with no SDK dependency |
| `internal/corpusgen` | Generated specs with planted defects, for the soundness gate |
| `internal/fidelity`, `internal/realscore` | Scoring lifts and reports against references |

The detection core uses only the Go standard library. The one third-party
dependency, the Prometheus client, is confined to `cmd/nomos`.

## Design decisions

- **The constraint language is data.** The model fills in a schema; it does not
  write a controlled English that a parser must then accept or reject.
- **Caching by content hash is what makes runs repeatable.** The same paragraph
  text gives the same hash, the same cached lift and the same report. The model
  is called once per distinct paragraph, not once per run.
- **Doubt is resolved toward silence.** A paragraph whose lift fails or
  contradicts itself is dropped and counted, and a contested lift is graded
  down. A checker that can be switched off cannot afford false alarms.
- **Conditions are real predicates.** The solver reasons about them; they are
  not opaque labels.
- **Text and JSON are equal.** Other tools and agents consume the report as
  often as people do.
- **Nothing leaves the machine by default.** The cache is local, the solver is
  local, and the only network calls go to the model backend you configured.

## Not in scope

- Realizability checking and unbounded temporal or liveness properties.
- Vacuity (requirements that permit everything). The finding kind is reserved
  and not emitted.
- Consistency across several documents.
- Generating specs or code.
