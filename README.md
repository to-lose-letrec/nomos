<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
    <img src="docs/assets/logo-light.svg" alt="nomos" width="320">
  </picture>
</p>

<h3 align="center">Find where a spec contradicts itself. Prove it.</h3>

<p align="center">
  A language model reads your spec. <a href="https://github.com/Z3Prover/z3">Z3</a> proves which requirements cannot both hold.<br>
  You get the two sentences, their line numbers, and a proof. Never a model's opinion.
</p>

<p align="center">
  <a href="https://github.com/to-lose-letrec/nomos/actions/workflows/test.yml"><img src="https://github.com/to-lose-letrec/nomos/actions/workflows/test.yml/badge.svg?branch=main" alt="tests"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/go-1.26%2B-00ADD8?logo=go&logoColor=white" alt="Go 1.26+"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-6C5CE7" alt="Apache-2.0"></a>
  <img src="https://img.shields.io/badge/solver-Z3-6C5CE7" alt="solver: Z3">
  <img src="https://img.shields.io/badge/model-bring%20your%20own-6C5CE7" alt="model: bring your own">
</p>

<p align="center">
  <a href="#review-a-spec-interactively">Review interactively</a> ·
  <a href="#proven-on-published-standards">Proven on RFCs</a> ·
  <a href="#try-it">Try it</a> ·
  <a href="#check-your-own-spec">Check your own spec</a> ·
  <a href="#how-it-works">How it works</a> ·
  <a href="#documentation">Docs</a>
</p>

<p align="center">
  <img src="demo/review.gif" alt="a nomos review session: a proven contradiction fixed from a menu, one question answered no and recorded, one answered yes, proven by Z3, and fixed by rewording" width="860">
</p>

<table>
  <tr>
    <td width="33%" valign="top"><h4>A proof, not an opinion</h4>Every reported contradiction is a Z3 proof that names the exact sentences. The model only reads; it never judges.</td>
    <td width="33%" valign="top"><h4>Quiet on clean specs</h4>Six whole sections of published RFCs and one complete RFC, about 450 paragraphs, check with nothing reported.</td>
    <td width="33%" valign="top"><h4>Asks instead of guessing</h4>Where the text leaves something open, nomos asks you, then proves the consequence of your answer.</td>
  </tr>
  <tr>
    <td valign="top"><h4>Bring your own model</h4>Anthropic, open-weight models on Fireworks, or your own agent over MCP. nomos ships no model.</td>
    <td valign="top"><h4>Built for CI</h4>The exit code is the gate, and a missing solver or an unread spec is never reported as clean.</td>
    <td valign="top"><h4>Your spec stays put</h4>With an agent as the reader, the text never leaves the agent's environment. nomos only sees constraints.</td>
  </tr>
</table>

## Review a spec interactively

A proof tells you two sentences collide. It cannot tell you which one you meant.
`nomos review` puts that to you, one finding at a time, and re-checks after
every answer. The recording above is one session, on a short data-handling
policy:

1. **A proven contradiction.** One section logs every sign-in; another forbids
   logging in private mode. nomos offers fixes it has already re-checked, and
   the author picks one.
2. **A question answered "no".** Was identity verification meant to be the only
   route to a data export? No, so that is recorded as a decision.
3. **A question answered "yes".** Are "purge" and "delete" the same act? Yes, so
   Z3 proves the conflict that follows. The author rewords one line; nomos reads
   it again and the policy checks clean.

Nothing is written until the author confirms, and the decisions go into a file
that makes the same check pass in CI. Play it yourself, offline:

```
bash demo/review.sh
```

## Proven on published standards

<p align="center">
  <img src="demo/demo.gif" alt="nomos proving three contradictions in published RFCs, each confirmed by an IETF erratum, then checking a whole RFC clean" width="860">
</p>

Two sentences from RFC 6265 (HTTP cookies), one in section 3 and one in section 7.2:

> User agents MAY ignore Set-Cookie headers contained in responses with 100-level
> status codes but MUST process Set-Cookie headers contained in other responses.
>
> When cookies are disabled, the user agent MUST NOT include a Cookie header in
> outbound HTTP requests and the user agent MUST NOT process Set-Cookie headers in
> inbound HTTP responses.

```
$ nomos check rfc6265-setcookie.md
[CONTRADICTION] confidence: high · agreement: 1.00
  These requirements cannot both hold:
    (A) rfc6265-setcookie.md:3 — When response_status_class != 100_level, user agent
        shall process Set-Cookie headers in inbound HTTP responses.
    (B) rfc6265-setcookie.md:5 — When cookies_disabled == true, user agent shall not
        process Set-Cookie headers in inbound HTTP responses.
$ echo $?
1
```

(Trimmed: the full report also quotes each source sentence under its reading.)

The IETF confirmed this one in [erratum 7604](https://www.rfc-editor.org/errata/eid7604).
nomos re-derives it, and three more like it, from the published text:
see [docs/findings.md](docs/findings.md).

## Try it

You need [Go](https://go.dev/dl/) 1.26 or later and `z3` on your `PATH`
(`apt install z3`, `brew install z3`).

```
git clone https://github.com/to-lose-letrec/nomos
cd nomos
bash demo/review.sh   # the interactive session at the top: you answer
bash demo/run.sh      # the RFC recording, live: no model, no API key, no network
make verify           # re-run the claims this README makes, in about two minutes
```

Or with Docker, which bundles z3:

```
docker build -t nomos:local .
docker run --rm nomos:local corpus matrix --gate
```

To install only the binary, download it from the
[releases page](https://github.com/to-lose-letrec/nomos/releases), or run
`go install github.com/to-lose-letrec/nomos/cmd/nomos@latest`.

## Check your own spec

nomos needs a model for the reading step. You choose which one, and where it
runs.

**From the command line**, with an API key:

```
export ANTHROPIC_API_KEY=...
nomos check --llm-backend anthropic path/to/spec.md     # report and exit code
nomos review --llm-backend anthropic path/to/spec.md    # settle each finding as you go
```

`--model` selects the model. `--llm-backend fireworks` (with `FIREWORKS_API_KEY`)
runs open-weight models hosted on Fireworks instead, and `--base-url` points it at
any other [OpenAI-compatible endpoint](docs/usage.md#openai-compatible-endpoints). Results are cached by
paragraph under `.nomos/`, so a re-run on unchanged text calls no model and
prints the same report.

As a rough guide, a first check of a seven-requirement policy took about ten
seconds with Claude Sonnet and about two minutes with a hosted open-weight
reasoning model. The time grows with the number of paragraphs and depends mostly
on how fast the model answers.

**From your own agent**, over [MCP](https://modelcontextprotocol.io). The agent
does the reading and nomos does the proving, so the spec never leaves the
agent's environment:

```json
{ "mcpServers": { "nomos": {
    "command": "nomos", "args": ["mcp", "--llm-backend", "client"] } } }
```

The agent-facing instructions are in
[skills/nomos-consistency-byom/SKILL.md](skills/nomos-consistency-byom/SKILL.md),
and [docs/mcp-walkthrough.md](docs/mcp-walkthrough.md) walks through a full
session: a question, an answer, a proven defect, a verified fix.

**As a service**: `nomos serve` exposes the same checks over HTTP, with
sessions, Prometheus metrics and structured logs.

**In CI**, the exit code is the gate:

| exit | meaning |
|---|---|
| 0 | consistent, as far as nomos could read and prove |
| 1 | contradiction or gap found |
| 3 | could not verify (for example, `z3` is missing); never reported as clean |
| 4 | too little of the spec could be read to say anything |
| 5 | nomos has a question that needs a human answer |

The full set of flags, backends and exit codes is in
[docs/usage.md](docs/usage.md). The JSON report and exit codes are a versioned
contract: [docs/contract.md](docs/contract.md).

## How it works

<p align="center">
  <img src="docs/assets/how-it-works.svg" alt="Read: a model of your choosing turns two sentences of a policy into constraints. Prove: Z3 asks whether both can ever apply at once. Decide: the result is a contradiction with its proof and verified fixes, a question only the author can answer, or a consistent spec" width="860">
</p>

1. The spec is split into paragraphs, each identified by a hash of its text.
2. A model lifts each paragraph into constraints: who must, must not, or may do
   what, under which condition, by when. Each paragraph is lifted several times,
   and a finding is graded by how well the samples agreed.
3. The constraints are lowered to SMT-LIB and handed to Z3, which searches for a
   reachable situation in which two requirements cannot both be met.
4. Each proof is reported with the sentences it came from. When nomos sees a
   near-miss it cannot prove, it asks a question instead of guessing.

The pipeline, the constraint language and the package layout are in
[docs/architecture.md](docs/architecture.md).

## What you can rely on

- **A reported contradiction is a proof.** Detection scores precision 1.000 and
  recall 1.000 on 6,000 generated specs with planted defects across 15 kinds of
  contradiction. CI gates every release on it, and you can run it yourself:
  `nomos corpus matrix --gate --count=400`.
- **Clean specs stay clean.** Six whole sections of published RFCs and one
  complete RFC, about 450 paragraphs, check with no contradiction reported.
- **No false "all clear".** If the solver is missing, if a check was undecided,
  or if nothing in the document could be read, nomos exits non-zero and says so.
- **Your model, your data.** nomos ships no model and sends nothing anywhere
  except to the backend you configure.

## What it does not do

nomos is sound, not complete. It will miss contradictions that the model reads
into shapes that do not collide: two sentences that call the same act by
different names, for example. A stronger model catches more. A weaker one
mostly catches less rather than inventing findings: a reading its samples
disagree on is graded down, and one not grounded in the sentence is refused.
The proof is also about the constraints as the model read them, so a model that
misreads a requirement can produce a correct proof about the wrong thing. nomos
shows you its reading next to every finding for that reason.

It checks whether a spec agrees with itself. It does not tell you whether the
spec is right, complete, or implemented. [docs/limits.md](docs/limits.md) covers
all of this in detail.

## Documentation

| | |
|---|---|
| [docs/usage.md](docs/usage.md) | Commands, flags, model backends, caching, exit codes |
| [docs/findings.md](docs/findings.md) | Contradictions nomos re-derives in published RFCs, each confirmed by an IETF erratum |
| [docs/verify.md](docs/verify.md) | Every claim as a command you can run, plus ways to try to break it |
| [docs/limits.md](docs/limits.md) | What nomos does not check, and where it can be wrong |
| [docs/why.md](docs/why.md) | Why an open, bring-your-own-model checker, and the work it builds on |
| [docs/architecture.md](docs/architecture.md) | The pipeline, the constraint language, the packages |
| [docs/soundness.md](docs/soundness.md) | What is proven, what is measured, and how each is enforced |
| [docs/concepts.md](docs/concepts.md) | How to read a finding: kind, confidence, conflation |
| [docs/contract.md](docs/contract.md) | The stable surfaces: exit codes, JSON schema, input validation |
| [docs/demo.md](docs/demo.md) | The demos, and how to record them |
| [docs/mcp-walkthrough.md](docs/mcp-walkthrough.md) | An agent driving nomos over MCP, step by step |

## Contributing

Bug reports, specs that nomos gets wrong, and pull requests are welcome. See
[CONTRIBUTING.md](CONTRIBUTING.md). To report a security problem, see
[SECURITY.md](SECURITY.md).

## License

Apache License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
