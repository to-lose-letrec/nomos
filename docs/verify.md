# Verify it yourself

Each claim nomos makes, paired with a command you run on your own machine and
the result to expect. The last section lists ways to try to break it.

Two ways to follow along:

- **Container only** (Docker; no Go, no z3, no API key): steps 1, 3 and 4.
- **A checkout** (Go 1.26 or later, and z3 on `PATH`): everything.

`make verify` runs steps 1 and 3c and the offline demo in about two minutes.

## 1. Detection is sound and complete on constructed ground truth

**Claim.** Precision 1.000 and recall 1.000 across 6,000 generated specs with
planted defects: 15 kinds of contradiction, 400 specs each, with the expected
result known by construction.

```
docker build -t nomos:local .
docker run --rm nomos:local corpus matrix --gate --count=400 --seed=1
```

From a checkout: `go run ./cmd/nomos corpus matrix --gate --count=400 --seed=1`.

**Expect.** A table with one row per kind, every row `1.000 1.000`, then
`soundness gate PASSED (0 FP, 0 FN across all flavors)` and exit 0. Pick your
own `--seed`.

## 2. It finds contradictions in published standards

**Claim.** nomos re-derives four contradictions in IETF RFCs that the IETF later
confirmed through errata.

```
go test ./internal/check/ -run FindingsDetect -count=1
go test ./internal/lower/ -run TestDNSTTLSignedUnsignedSurfacesContradiction -count=1
```

**Expect.** Both `ok`. Then check the ground truth without us:

| Finding | Erratum |
|---|---|
| RFC 1035 (DNS): TTL signed vs unsigned | [eid2130](https://www.rfc-editor.org/errata/eid2130), Verified |
| RFC 7231 / 7230 (HTTP): Content-Length on a 204 | [eid5806](https://www.rfc-editor.org/errata/eid5806), Held for Document Update |
| RFC 6265 (cookies): process vs ignore Set-Cookie | [eid7604](https://www.rfc-editor.org/errata/eid7604), Verified |
| RFC 7519 / 7515 (JWT): reject vs ignore an unknown header | [eid8060](https://www.rfc-editor.org/errata/eid8060), Verified |

Compare the fixture text under `testdata/real/findings/` with the published
RFCs. [findings.md](findings.md) also lists the errata-confirmed conflicts nomos
does not catch, and why.

## 3. Try to break it

### 3a. A proof with no model in the loop

A two-sentence spec whose deadlines cannot both hold, with its lift committed as
a file so that only the symbolic half is under test:

```
docker run --rm -v "$PWD:/w" -w /w nomos:local \
  check --no-cache --stub-dir testdata/contradiction-deadline.stub-lifts \
  testdata/contradiction-deadline.md
```

From a checkout, use `./nomos` with the same arguments after `make nomos`.

**Expect.** Exit 1 and a `[CONTRADICTION]` that cites both sentences with
`file:line` and prints the lifted reading of each ("within 30 seconds" against
"no sooner than 1 minute").

### 3b. Remove the solver

```
docker run --rm -v "$PWD:/w" -w /w --entrypoint sh nomos:local -c \
  'rm /usr/bin/z3 && nomos check --no-cache \
   --stub-dir testdata/contradiction-deadline.stub-lifts \
   testdata/contradiction-deadline.md'
```

From a checkout: `PATH="" ./nomos check --no-cache --stub-dir
testdata/contradiction-deadline.stub-lifts testdata/contradiction-deadline.md`.

**Expect.** Exit 3 and `cannot verify`. The spec that produced a proof in 3a
produces a refusal, not a clean result, when the prover is gone. The harder
variant, z3 killed partway through a run, is pinned by the truncation tests in
`internal/solve` and `internal/defect`.

### 3c. Clean specs stay clean

```
go test ./internal/check/ -run WholeDocPrecision -count=1
```

**Expect.** `ok`. No contradiction across recorded lifts of six whole sections
of published RFCs. (A seventh, the whole of RFC 6750, is checked by the demo in
3d.) The test picks up every `*.cleanlifts.json` in
`testdata/real/whole/`, so you can add your own.

### 3d. The offline demo is byte-stable

```
docker run --rm nomos:local demo
go test ./cmd/nomos/ -run TestDemoMatchesGolden -count=1
```

**Expect.** The four-act transcript described in [demo.md](demo.md), identical
on every run, and the test `ok`.

### 3e. Hostile input

Lifts supplied by a caller are validated, not trusted. Duplicate constraint
ids, unknown kinds, unknown fields and malformed conditions are rejected with a
400, and names and values cannot inject solver syntax.

```
go test ./cmd/nomos/ -run SubmitLifts -count=1
go test ./internal/lower/ -run Injection -count=1
make fuzz
```

## 4. Your spec, your model

This step needs an API key or an MCP-capable agent.

Read [limits.md](limits.md) first, because it tells you what result to expect:
findings are proofs, and misses are common on prose that words the same thing
two ways.

```
docker run --rm -v "$PWD:/specs" -e ANTHROPIC_API_KEY \
  nomos:local check --llm-backend anthropic /specs/your-spec.md
```

Things to try:

- **Plant a contradiction** in a document you know: two requirements that cannot
  both hold on the same input, such as a pair of deadlines or a header that is
  both mandatory and forbidden. Check that the report cites your sentences.
- **Run a spec you believe is clean.** Expect exit 0, or exit 4 or 5 if nomos
  could not read enough of it or has a question for you. Read the lifted
  sentences beside any finding before you trust it.
- **Let your own agent do the lift**: `nomos mcp --llm-backend client`, driven
  as described in
  [`skills/nomos-consistency-byom/SKILL.md`](../skills/nomos-consistency-byom/SKILL.md).

## If something does not reproduce

Then it is a bug in nomos or in this page. Please
[open an issue](https://github.com/to-lose-letrec/nomos/issues) either way.
