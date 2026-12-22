# Lift Fidelity

## Overview

`nomos lift-fidelity` measures how faithfully a *predicted* lift (prose → DSL)
reproduces a *gold* lift over the same spec. It exists to decompose end-to-end
defect error: the detector and lowering passes already score 0 FP / 0 FN on the
gold stub-lifts, so any recall a deployed model loses must originate in the LIFT
formalization step. Reporting one end-to-end number conflates LIFT error with
lowering/detector error; this tool isolates the LIFT contribution so you can see
*where* deployed recall actually leaks.

The scorer is **offline**. It reads two directories of lifted paragraphs from
disk and compares them. No paid model deployment is required to run it.

## Metric

The scorer (`fidelity.Score`) produces a single `fidelity.Report` at two
granularities.

### Strict constraint-level headline

The unforgiving headline is exact-match precision/recall, keyed on
`dsl.CanonicalConstraintKey` — a signature over every field that
`reflect.DeepEqual` would distinguish (`Kind`, `Actor`, `Action`, `When`,
`Timing`, `Excludes`). A predicted constraint is *exact* iff its canonical key
hits a gold key in the same paragraph; each gold key is consumed at most once, so
duplicate predictions cannot all claim a single gold constraint.

| Field (`Report`)     | Meaning                                              |
|----------------------|------------------------------------------------------|
| `ExactMatches`       | predicted constraints whose canonical key hit a gold key |
| `PredTotal`          | total predicted constraints                          |
| `GoldTotal`          | total gold constraints                               |
| `StrictPrecision()`  | `ExactMatches / PredTotal` (0 when no predictions)   |
| `StrictRecall()`     | `ExactMatches / GoldTotal` (0 when no gold)          |

`FP` / `FN` count constraints left entirely unpaired by the alignment below — a
coarser signal than the per-field tallies, which only range over pairs that did
align.

### Field-level attribution over aligned pairs

To explain *where* an inexact prediction went wrong rather than collapsing the
whole constraint to a miss, `Score` greedily aligns predicted → gold constraints
per paragraph and tallies per-field agreement. Pairs are committed in ascending
field-distance order (`fieldDistance`), each constraint consuming at most one
partner.

**Kind + Actor alignment floor.** A `(predicted, gold)` pair is a candidate only
if it shares `Kind` *and* `Actor`. Without this floor, greedy matching would pair
unrelated constraints merely because every other field differs equally, polluting
the per-field tallies with non-signal. Kind + Actor is the cheapest pair of fields
that establishes "these two are plausibly the same requirement."

Each aligned pair contributes one to the `Total` of every field and one to `Match`
where the field agrees:

| Field      | Equality rule                                              |
|------------|------------------------------------------------------------|
| `Kind`     | string equality                                            |
| `Actor`    | string equality                                            |
| `Action`   | string equality (free-text; see near-miss below)           |
| `When`     | nil-aware `Condition` compare (`Variable`, `Op`, `Value`)  |
| `Timing`   | nil-aware `Timing` compare (`Bound`, `MinSec`, `MaxSec`, `Trigger`) |
| `Excludes` | set compare (order- and duplicate-insensitive)             |

### Free-text near-miss bucket

The free-text fields `Action` and `When.Value` get an exact + near-miss split.
A value that is exact-unequal but **normalize-equal** is *not* scored as a match
and *not* counted as a clean error; it is tallied separately as a canonicalization
near-miss (`ActionNearMiss`, `WhenValueNearMiss`).

`normalize` (in `internal/fidelity/fidelity.go`) applies:

1. lowercase,
2. collapse internal whitespace runs to single spaces,
3. strip **one** leading article (`a`, `an`, or `the`).

This isolates the #1 known recall leak — casing / spacing / article drift such as
`"respond to request"` vs `"respond to a request"` — from genuine semantic errors.
The `When.Value` near-miss is gated on the condition agreeing on `Variable` and
`Op`, so it stays a value-text artifact rather than crediting a structurally
different condition.

## Usage

```
nomos lift-fidelity --gold-dir <dir> --pred-dir <dir> [--format text|json] <spec.md ...>
```

| Flag         | Required | Default | Description                                           |
|--------------|----------|---------|-------------------------------------------------------|
| `--gold-dir` | yes      | —       | directory of gold lift JSON, keyed by paragraph hash  |
| `--pred-dir` | yes      | —       | directory of predicted lift JSON; may be a real run's `.nomos/lifts` cache |
| `--format`   | no       | `text`  | `text` (readable block) or `json` (snake_case)        |

One or more `<spec.md>` paths are positional and required. The spec files are the
source of truth for which paragraphs are in scope: both lift directories are
restricted to exactly the spec's paragraph hashes (`parse.Paragraphs`), so a dir
carrying extra or stale paragraphs does not pollute the score. Multiple specs
accumulate into one aggregate `Report`.

### Example

Score the OOD traffic-control gold stub-lifts against themselves (an identity
check that should report perfect precision/recall):

```
nomos lift-fidelity \
  --gold-dir testdata/ood-traffic-control.stub-lifts \
  --pred-dir testdata/ood-traffic-control.stub-lifts \
  testdata/ood-traffic-control.md
```

`text` output:

```
lift fidelity
=============
strict precision : 1.000  (N exact / N predicted)
strict recall    : 1.000  (N exact / N gold)
false positives  : 0  (predicted constraints with no gold partner)
false negatives  : 0  (gold constraints with no predicted partner)

per-field match rate (over aligned pairs):
  kind     : 1.000  (N/N)
  actor    : 1.000  (N/N)
  action   : 1.000  (N/N)
  when     : 1.000  (N/N)
  timing   : 1.000  (N/N)
  excludes : 1.000  (N/N)

free-text near-misses (exact-unequal but normalize-equal):
  action     : 0
  when.value : 0
```

To score a deployed model, point `--pred-dir` at that model's lift directory and
keep `--gold-dir` on the stub-lifts.

## Operational Notes

- **Score a deployed model with no capture step.** `--pred-dir` can point
  directly at a real lift run's `.nomos/lifts/` cache. `fidelity.LoadDir` accepts
  both on-disk shapes transparently: the cache-wrapped entry
  (`{"schema_version":...,"paragraph":{...}}`) written by `internal/lift`, and the
  bare `dsl.Paragraph` shape used by the stub-lift testdata. Detection tries the
  wrapped form first; a non-empty paragraph hash means it succeeded, otherwise the
  bytes are parsed as a bare paragraph. No unwrapping or re-export is needed.

- **Offline.** Because both sides are read from disk, scoring a model costs
  nothing and needs no live deployment — run the model once to populate its cache,
  then score the cache.

- **Strict failure on malformed input.** A `*.json` file that yields a non-empty
  hash under *neither* parse is an error, not a silent skip; so are read and
  directory-listing failures. A missing/invalid flag or absent spec arg exits
  `exitUsage` (2); a load/parse failure exits `exitError` (3); success exits
  `exitOK` (0).

## References

- `cmd/nomos/fidelity.go` — CLI driver, flags, text/json renderers, exit codes.
- `internal/fidelity/fidelity.go` — `Report`, `Score`, alignment, `normalize`.
- `internal/fidelity/load.go` — `LoadDir`, dual-shape (wrapped / bare) detection.
- `internal/dsl/dsl.go` — `Constraint`, `Condition`, `Timing` definitions.
- `internal/dsl/compare.go` — `CanonicalConstraintKey`.
- `testdata/ood-traffic-control.{md,stub-lifts}` — example spec and gold lifts.
