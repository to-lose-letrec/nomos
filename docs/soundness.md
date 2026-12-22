# Soundness

What nomos proves, what it only measures, and how each claim is enforced. Every
number on this page comes with the command that reproduces it.

## The claim

> A `contradiction` in a nomos report is a z3 proof that the cited constraints
> cannot all hold in some reachable situation.

That is a statement about the **lifted constraints**, the structured reading
that a model produced from the prose. It is not a statement about the prose
itself. The pipeline has two halves, and they have different kinds of evidence:

| half | what it does | status |
|---|---|---|
| **Lift** (prose → constraints) | A language model reads each paragraph | Probabilistic. Measured, never proven |
| **Detection** (constraints → findings) | Lowering to SMT-LIB, z3, classification | Deterministic. Tested exhaustively against constructed ground truth |

nomos's guarantees are about the second half, plus honest signals about the
first.

## What is proven, what is heuristic

| output | basis |
|---|---|
| `contradiction` | **Proven.** An unsatisfiable core from z3 over the constraints named in the finding. Re-run those assertions and the solver says UNSAT again |
| `gap` | **Heuristic.** A structural observation: a condition is tested one way and its other branch is never addressed |
| questions (`action_identity`, `interpret`) | **Proven conditionally.** z3 proves that a contradiction *would* exist under the reading being asked about. Nothing is reported unless a person confirms the reading |
| questions (`ambiguity`, `completeness`) | **Heuristic.** Structural observations over the lifts. Never findings |
| `confidence`, `conflation`, `lift_incomplete` | **Advisory.** Signals about lift stability and shape ([concepts.md](concepts.md)) |

## Detection: measured against constructed ground truth

`nomos corpus matrix` generates specifications with planted contradictions and
planted clean controls, where the expected result is known by construction and
never derived from nomos's own output. It runs the real lowering, the real
solver and the real classifier over them and scores the result.

```
nomos corpus matrix --gate --count=400 --seed=1
```

Fifteen kinds of contradiction, 400 specs each, 6,000 in all: precision 1.000,
recall 1.000, no false positives and no false negatives. The kinds are plain
modal conflicts, deadlines, mutual exclusions, numeric range clashes, conflicts
hidden behind antonyms or reworded actors and objects, conflicts that need two
or more conditions to hold together, "only if" contrapositives, and
requirements that mandate different values for one outcome. `--gate` exits
non-zero on any miss, any false alarm, or a missing solver. Change `--seed` to
check that the result is not tuned to one sample.

This establishes that **given a faithful lift, detection finds every
contradiction of these kinds and invents none.** It says nothing about how often
a model produces a faithful lift.

## Precision on real documents

The generated corpus is written in nomos's own vocabulary. To check that clean
real-world prose stays clean, `testdata/real/whole/` holds whole sections of
published RFCs with a recorded lift of every paragraph: HTTP status codes,
message framing and range requests, HTTP/2 settings, TCP retransmission timers
and OAuth client authentication. Together with the whole of RFC 6750 (OAuth
bearer tokens), which the offline demo checks, that is seven documents and
about 450 paragraphs.

```
go test ./internal/check/ -run WholeDocPrecision
go test ./cmd/nomos/ -run TestDemoMatchesGolden
```

No contradiction is reported on any of them. Building this corpus surfaced three
classes of false alarm, in RFC 7234 (HTTP caching), RFC 7232 (conditional
requests) and RFC 7233. Each is fixed and pinned by a regression test; for the
first two, the test feeds the original offending lifts back through the
pipeline:

- a permission treated as colliding with a prohibition (a permission can simply
  go unexercised, so the pair is consistent);
- "must not X unless C" read as forcing X whenever C is false;
- a boolean condition reported as a gap because its other value was implicit.

## Recall on real documents

`testdata/real/` holds 50 labelled excerpts from about 30 published
specifications: 18 clean ones, 15 with a single contradiction injected into real
text, and 17 contradictions that occur in the published text itself, most of
them confirmed by an RFC erratum. The labels were checked by a person against
the cited RFCs.

Scoring this set needs a real model, so it is not part of CI. Capture
`nomos check --format=json` output per fixture and score it with
`nomos real-score`. We publish no recall figure for this set: the result depends
on the model doing the lift, and a number from one model on one day would not be
a benchmark. The four natural catches that reproduce deterministically are in
[findings.md](findings.md), with their lifts committed.

## How a wrong lift is contained

A model can misread a paragraph. Several mechanisms keep a misreading from
becoming a confident finding:

- **Agreement.** Each paragraph is lifted several times (three by default). If
  the samples differ, the majority reading is kept and anything found there is
  graded down ([confidence.md](confidence.md)). A sample that fails is set
  aside and lowers the paragraph's confidence. A paragraph that loses most of
  its samples is dropped and counted as coverage loss.
- **Isolation check.** A single paragraph whose own constraints are
  unsatisfiable is almost certainly misread, and is dropped.
- **Input validation.** Lifts supplied by a caller (the `client` backend) are
  validated strictly; a malformed or unrecognised constraint is rejected, not
  silently ignored ([contract.md](contract.md)).
- **Coverage accounting.** Everything dropped is counted. Above half the
  document, or when nothing was checkable at all, the run exits 4.
- **The reading is shown.** Every finding prints each constraint next to the
  sentence it came from.

None of these certifies that a lift is faithful. A model that makes the same
mistake on every sample produces a stable, wrong lift, and a correct proof about
it. [limits.md](limits.md) describes the case that is easiest to fall into.

## No false "all clear"

A clean verdict requires that z3 ran and that every check came back decided.

- z3 missing, or any check undecided or cut short: exit 3, `cannot verify`.
- An undecided check is never classified as a contradiction either. It costs
  recall, not precision.
- Nothing checkable: exit 4.

The solver-truncation and unattributed-UNSAT cases are pinned by regression
tests in `internal/solve` and `internal/defect`.

## What runs where

| check | command | runs in |
|---|---|---|
| Detection gate, 100 specs per kind | `nomos corpus matrix --gate --count=100` | CI, every push |
| Detection gate, 400 specs per kind | `nomos corpus matrix --gate --count=400` | CI, every release |
| Whole-document precision | `go test ./internal/check/ -run 'WholeDocPrecision\|FalsePositive'` | CI, every push |
| Errata findings | `go test ./internal/check/ -run FindingsDetect` | CI, every push |
| JSON report schema | `go test ./internal/report/ -run EnvelopeSchemaContract` | CI, every push |
| Race detector | `go test -race -short ./...` | CI, every push |
| Fuzzing of the three input boundaries | `make fuzz` | on demand |
| All of the offline checks | `make verify` | on demand |

## What is not claimed

- **Completeness.** nomos misses contradictions the lift does not surface.
- **Faithfulness of the lift.** Nothing here certifies that the constraints mean
  what the prose means.
- **Anything about a spec beyond self-consistency.**
