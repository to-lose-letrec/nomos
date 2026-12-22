# Defect Confidence Tiers

## Overview

Nomos lifts each spec paragraph with N samples and votes on the result (the
agreement gate; see `internal/lift/agreement.go`). When the samples disagree,
that disagreement is a signal about spec ambiguity, not noise to discard.
Nomos **grades, it does not gate**: the plurality lift is kept and annotated with an
agreement ratio, and `defect.Classify` attaches a **confidence tier** —
`high`, `medium`, or `low` — to every defect it reports.

## How Confidence Is Derived

Confidence combines two inputs: per-paragraph lift agreement and a
defect-kind prior.

### Per-paragraph agreement

`sampleAndAgree` runs N lift samples per paragraph. When the successful
samples do not all carry the same canonical constraint set, it takes the
plurality whole-set signature (`pluralityGroup`) and stamps the representative
paragraph with a `dsl.LiftAgreement`:

```go
// internal/dsl/dsl.go
type LiftAgreement struct {
    Ratio   float64 `json:"ratio"`   // plurality / successful samples
    Agreed  int     `json:"agreed"`
    Samples int     `json:"samples"`
}
```

- `Ratio` is `agreed / samples` — the size of the winning group over the
  number of successful samples.
- When all successful samples agree, `Ratio == 1.0` (unanimous).
- `Paragraph.Agreement` is a pointer. **`nil` means ungraded**: a
  single-sample lift (`--lift-samples=1`), a pre-grading cache entry, or a
  deterministic stub lift never sets it.

### Defect-kind prior

The kind of defect sets a baseline:

- **Contradiction** is *proven* — it comes from a solver UNSAT core
  (`classifyContradictions`).
- **Gap** is *heuristic* — a structural missing-negative-branch observation
  (`classifyGaps`).

### The tier matrix

`tierFor(kind, ratio)` in `internal/defect/defect.go` combines the two. A
paragraph is treated as unanimous when `ratio >= 1.0`:

| Defect kind   | Agreement       | Tier     |
|---------------|-----------------|----------|
| contradiction | unanimous (1.0) | `high`   |
| contradiction | split (< 1.0)   | `medium` |
| gap           | unanimous (1.0) | `medium` |
| gap           | split (< 1.0)   | `low`    |

A proven contradiction always outranks a heuristic gap; unanimous agreement
always outranks a split lift.

### MIN over source paragraphs

A defect can cite several paragraphs. Its `AgreementRatio` is the **minimum**
agreement ratio over its source paragraph hashes (`minAgreementRatio`). The
weakest contributing lift sets the defect's confidence — a defect is only as
trustworthy as its least-agreed source. A source hash with no agreement record
(`nil` `Agreement`, or a hash not present in the document) counts as `1.0`
(unanimous), so ungraded sources never drag a tier down.

### Single-sample and ungraded lifts

With `--lift-samples=1` the agreement gate is disabled and no paragraph is
graded. Every `AgreementRatio` is then `1.0`, so the tier collapses to the
kind prior alone:

- contradiction → `high`
- gap → `medium`

```mermaid
graph TD
    A[N lift samples] --> B{samples agree?}
    B -- "all agree" --> C[Ratio = 1.0]
    B -- "disagree" --> D[plurality kept, Ratio = agreed/samples]
    B -- "N == 1" --> E[ungraded, Agreement = nil]
    C --> F[minAgreementRatio over source paragraphs]
    D --> F
    E -- "treated as 1.0" --> F
    F --> G["tierFor(kind, ratio)"]
    G --> H[Confidence: high / medium / low]
```

## Usage

### `--min-confidence`

```
--min-confidence  high | medium | low   (default: low)
```

`parseMinConfidence` accepts exactly `high`, `medium`, or `low`; any other
value is a usage error (exit `2`). The flag both **hides** defects below the
tier and **gates the exit code**:

- `low` (default) — show all defects. Preserves prior behaviour: every defect
  surfaces, including any with an unset tier.
- `medium` — hide `low`-tier defects.
- `high` — show only `high`-tier defects. This is approximately a
  proven-only gate: with multi-sample lifts only unanimous contradictions
  survive, recovering the conservative pre-grading posture.

`filterByConfidence` drops defects ranking below the threshold
(`low < medium < high` via `confidenceRank`) before the report is rendered.

### Exit-code semantics

Filtering happens before the exit-code decision, so the exit code reflects
only the defects at or above the threshold:

| Code | Meaning |
|------|---------|
| `0`  | no surviving defect, pipeline complete |
| `1`  | at least one defect at or above the threshold remains |
| `2`  | bad invocation (e.g. unknown `--min-confidence` value) |
| `3`  | pipeline-level failure (read, lift, solve, render) |
| `4`  | no defects but coverage loss exceeded the threshold |

`exit 1` fires only when a defect at or above the requested tier remains.
`--min-confidence high` therefore returns `0` for a spec whose only findings
are gaps or split contradictions, even though those findings still exist in a
`low` run.

### Sampling temperature (`--lift-temperature`)

Grading only does real work when the lift samples can actually differ. The
fireworks backend calls the model with this temperature
(`internal/lift/fireworks.go`, `FireworksClient.Temperature`):

```
--lift-temperature  <float>   (default: 0)
```

At the default `0` the lift is **greedy/deterministic**: every one of the N
`--lift-samples` returns the same constraint set, so they always agree, every
`Agreement.Ratio` is `1.0`, and confidence collapses to the kind prior alone
(contradiction → `high`, gap → `medium`) exactly as in the single-sample case.
To elicit genuine disagreement — and therefore `medium`/`low` tiers — the lift
must sample with `--lift-temperature > 0` (e.g. `0.7`–`1.0`) **and**
`--lift-samples > 1`. The canon-vocabulary `Normalize` call stays greedy
regardless. The stub backend is always deterministic, so it is never graded.

### Core-stability resampling (`--resample-rounds`)

```
--resample-rounds  N   (default: 0 = off)
--resample-seed    int (default: 1)
```

Per-paragraph agreement (above) measures whether each paragraph *individually*
lifts consistently. That is a **proxy** for defect robustness: a defect's tier
is inferred from the agreement of its source paragraphs, never from re-running
detection. Core-stability resampling measures robustness **directly** — it
re-runs the whole detect chain on many resampled documents and asks how often
each defect actually reappears.

The two can diverge, because contradictions and gaps are *combination* effects:

- A contradiction can depend on one specific pairing of paragraph samples and
  vanish under others, even though every source paragraph agrees at `1.0`
  (fragile despite unanimous paragraphs).
- A contradiction can survive every resampled document even though its source
  paragraphs each wobble below `1.0` (robust despite split paragraphs).

Per-paragraph agreement cannot see either case; survival can.

#### How it works

1. **Retain samples.** When `--resample-rounds > 0`, `cmd/nomos` sets
   `lift.Options.RetainSamples = true`. `lift.Lift` then returns its third
   value — a `map[string][]dsl.Paragraph` of every successful per-paragraph
   sample, not just the plurality paragraph that landed in the `Document`.
2. **Assemble variants.** `stability.Resample` builds `N` whole-document
   variants. For each round it walks the paragraph hashes in document `order`
   and picks one retained sample per hash. A single seeded generator
   (`rand.New(rand.NewSource(--resample-seed))`, created once) drives the whole
   run, so the output is **reproducible** for a fixed
   `(samples, order, rounds, seed)`. A hash with exactly one sample always
   picks it; a hash with no samples contributes no paragraph.
3. **Detect per round.** The injected `detect` closure mirrors the single-pass
   `lower → solve → defect.Classify` chain on each variant, including the same
   z3-missing handling (gaps-only when the solver is absent).
4. **Union and tally.** Defects are unioned across rounds, keyed by
   `(Kind, sorted set of ParagraphHashes)` (`defectKey`). A key counted at most
   once per round. `survival = appearances / rounds`. The representative
   instance is the one from the first round the key appeared in.

The returned `[]defect.Defect` is a drop-in replacement for the single-pass
classify result: each defect is stamped with
`AgreementRatio = survival` and `Confidence = TierForStability(Kind, survival)`,
and these **replace** the single-pass set in `processFile`. Drops and coverage
accounting are untouched.

#### Stability tier matrix

`defect.TierForStability(kind, survival)` bins on survival rather than
per-paragraph agreement, with an explicit mid-band for contradictions:

| Defect kind   | Survival                 | Tier     |
|---------------|--------------------------|----------|
| contradiction | `== 1.0`                 | `high`   |
| contradiction | `0.5 <= survival < 1.0`  | `medium` |
| contradiction | `< 0.5`                  | `low`    |
| gap           | `== 1.0`                 | `medium` |
| gap           | `< 1.0`                  | `low`    |

When `--resample-rounds > 0`, a defect's `AgreementRatio` carries the
**survival fraction** (`appearances / rounds`); when `--resample-rounds == 0`
it carries the per-paragraph agreement fraction from `minAgreementRatio`. The
field is the same; its meaning depends on the mode.

#### Union semantics and `--min-confidence`

Resampling **surfaces every defect that appears in any round** and grades it by
survival. A finding that appeared once in 20 rounds is still reported — at
`low` (or `medium` for a fully-surviving gap). To recover the clean,
high-trust view, combine with `--min-confidence high`: only fully-surviving
contradictions (`survival == 1.0`) pass, exactly as `--min-confidence high`
recovers the proven-only posture in the single-pass case.

#### Requires a fresh multi-sample lift (forced automatically)

`--resample-rounds > 0` needs the in-memory sample set from a **fresh**
multi-sample lift, because `lift.Lift` captures samples only on a cache *miss*
(the path that actually invokes the LLM). A cache *hit* returns only the cached
plurality paragraph and contributes no retained samples, so a resample over a
fully-cached spec would have nothing to vary — `stability.Resample` would build
zero document variants and report an empty defect set, a silent false "clean".

To remove that footgun, **`--resample-rounds > 0` automatically forces a fresh
lift** — it implies `--no-cache` for that run. `cmd/nomos` computes
`effectiveNoCache := noCache || resampleRounds > 0` and threads it into
`lift.Options.NoCache`, so the lift always re-samples and `RetainSamples`
receives real samples regardless of cache state. When the operator did not
already pass `--no-cache`, a single stderr line announces the override
(`nomos check: --resample-rounds>0 forces a fresh lift (bypassing the cache)`)
so the cache bypass is visible. The single-pass (`--resample-rounds == 0`) path
is unchanged and still honours the cache.

Operational notes:

- **Make samples vary.** A fresh lift guarantees samples *exist*; for them to
  *differ* (and so for resampling to do real work rather than reduce to the
  single-pass result) run with `--lift-samples > 1` and `--lift-temperature > 0`.
  The stub backend is deterministic, so every variant is identical and each
  defect survives every round (survival `1.0`).
- **No extra API cost beyond the forced lift.** Resampling reuses the samples
  the single fresh lift produced. The added cost is `N` runs of the fast
  `lower → solve → Classify` chain per file — no additional LLM calls per round.
  The cache bypass does mean the resampling run itself always pays for one lift
  rather than reusing a warm cache entry.

### Report fields

The JSON envelope (`internal/report/json.go`) adds two `omitempty` fields per
defect, keeping pre-grading fixtures shape-compatible:

```json
{
  "kind": "contradiction",
  "explanation": "...",
  "confidence": "high",
  "agreement_ratio": 1
}
```

The text report (`internal/report/text.go`) annotates the defect header:

```
[CONTRADICTION] (confidence: high, agreement: 1.00) Under the antecedent ...
```

Both annotations are additive: an empty tier falls back to the bare
`[KIND] explanation` header and the JSON fields are omitted.

## Operational Notes

- **Cache compatibility.** Grading did not change `dsl.SchemaVersion` (still
  `v0` in `internal/dsl/dsl.go`). Graded and ungraded entries coexist at the
  same schema version. An old cache entry written before grading simply
  deserialises with `Agreement == nil` and reads as ungraded (ratio `1.0`); it
  is not invalidated or re-lifted.
- **Gold corpus unaffected.** Deterministic stub lifts never set `Agreement`,
  so every stubbed paragraph is ungraded and scores purely on its kind prior.
  Confidence grading does not move the corpus precision/recall numbers.
- **Grading needs sampling variation.** With the fireworks backend at the
  default `--lift-temperature 0` the N samples are identical, so every defect
  is unanimous and grades on its kind prior alone — the agreement signal is
  inert. Pass `--lift-temperature > 0` together with `--lift-samples > 1` for
  it to do real work; otherwise `--min-confidence` only ever separates gaps
  (`medium`) from contradictions (`high`). Verified end-to-end against a real
  multi-sample lift: a clear contradiction lifted unanimously (`high`) at temperature `0.7`,
  while a borderline timing contradiction split 3-of-5 (ratio `0.6`) at
  temperature `1.0` and was correctly graded `medium`.
- **Triage hint.** A `high` defect is a proven contradiction with a unanimous
  lift — act on it. A `low` defect is a heuristic gap on a contested lift —
  worth a second look at the source prose before trusting it.

## Boundary: confidence is not correctness

The tier grades how **stable and agreed** a LIFT is — across samples
(`tierFor`, via the `LiftAgreement` ratio) and across resamples
(`TierForStability`, via survival). It never grades whether the lift is
**faithful** to the prose. Both inputs are measured on the lifted constraints
alone; the source paragraph text is not consulted once a constraint set has
been produced.

The structural consequence: a unanimous-but-wrong lift — all N samples agreeing
on the same mis-formalization — produces a **`high`-confidence false positive
that no `--min-confidence` threshold catches**. `high` means "the lift was
consistent," not "the lift was correct." `--min-confidence high` filters out
fragile and heuristic findings; it cannot filter out a confidently wrong one,
because the wrongness lives in the lift, below the layer confidence observes.

### Worked counterexample

`testdata/confident-wrong-lift.md` is an internally consistent spec:

```
When a token is valid, the gateway shall forward the request.
When a token is expired, the gateway shall reject the request.
```

Valid and expired are distinct conditions, so the prose does not contradict
itself. But the (deliberately wrong) gold lift in
`testdata/confident-wrong-lift.stub-lifts/` conflates both requirements onto a
single action under a single antecedent with **opposite deontics**:

| Source line | Prose condition | Lifted `when`            | `kind`        | `action`         |
|-------------|-----------------|--------------------------|---------------|------------------|
| 3           | token valid     | `token_state == present` | `obligation`  | `handle request` |
| 5           | token expired   | `token_state == present` | `prohibition` | `handle request` |

Both paragraphs now assert the same actor must and must-not perform
`handle request` under `token_state == present`. `classifyContradictions` walks
the resulting UNSAT core and reports a **contradiction the spec does not
contain**. Because the stub lift is unanimous (ratio `1.0`), `tierFor` grades it
`high`:

```
$ nomos check --min-confidence=high --format=json testdata/confident-wrong-lift.md
# defect kind=contradiction, confidence=high, agreement_ratio=1 — survives the high gate
```

The defect is a pure artifact of the mis-formalization, yet it carries the
maximum tier. The stability resampler does not catch it either. Because the
stub lifts are deterministic, every sample and every resample round is
identical, so each resampled document is identical and the spurious
contradiction survives every round (survival `1.0`); `TierForStability`
therefore also grades it `high`:

```
$ nomos check --resample-rounds=8 --stub-dir=testdata/confident-wrong-lift.stub-lifts \
    --lift-samples=1 testdata/confident-wrong-lift.md
# same single contradiction, confidence=high — exit 1
```

So neither the agreement gate nor the stability resampler demotes the false
positive: both signals see a perfectly consistent lift.

This counterexample is locked in by
`TestConfidentWrongLiftIsHighConfidenceFalsePositive` in
`cmd/nomos/confident_wrong_lift_test.go`. Its `resample_does_not_catch_it`
subtest asserts exactly the resample behavior above — a single `high`-confidence
contradiction survives `--resample-rounds=8`.

### Contrast with a fragile false positive

Most spurious defects are **fragile**: they depend on one particular sampling
and dissolve on resampling, so they land in `low`, which is where a useful
signal should put them. The counterexample above is the other kind: a false
positive that is stable, and is therefore graded `high`.

### The limit, stated plainly

Confidence is **conditional on a faithful lift**. It scores agreement and
survival *given* the lift; it cannot validate the lift against the prose. A
`high` tier therefore raises trust **given a faithful lift** — it cannot certify
that the lift is faithful. This is the same boundary as consistency-not-
correctness: the pipeline proves the lifted constraints are jointly
unsatisfiable, never that they are the right formalization of the spec.

## References

- `internal/lift/agreement.go` — `sampleAndAgree`, `pluralityGroup`,
  `ConstraintsAgree`.
- `internal/dsl/dsl.go` — `Paragraph.Agreement`, `LiftAgreement`,
  `SchemaVersion`.
- `internal/defect/defect.go` — `Tier`, `tierFor`, `minAgreementRatio`,
  `agreementRatioByHash`, `Classify`, `TierForStability`.
- `internal/stability/stability.go` — `Resample`, `defectKey`.
- `internal/lift/lift.go` — `Options.RetainSamples`, `Lift`'s retained-samples
  return.
- `cmd/nomos/main.go` — `--min-confidence`, `parseMinConfidence`,
  `filterByConfidence`, `confidenceRank`, `--resample-rounds`,
  `--resample-seed`, the `detect` closure in `processFile`, exit-code
  constants.
- `internal/report/json.go`, `internal/report/text.go` — `confidence` and
  `agreement_ratio` rendering.
