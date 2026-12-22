# Conflation detection

## Overview

Conflation detection is a structural red flag that the lift **collapsed two
distinct prose requirements onto one `(action, when)` signature**, manufacturing
a spurious contradiction. It is a post-classification advisory pass
(`internal/conflation/conflation.go`): it never invokes the solver and never
changes a defect's `Confidence`. It only stamps `defect.Conflation` and
`defect.ConflationReason` on contradiction defects that match its two-condition
heuristic.

The motivating case is the confident-but-wrong lift: a spec that does not
contradict itself, lifted so that two separate obligations land on the same
signature with opposing deontics, producing an UNSAT core that
`classifyContradictions` reports as a contradiction the prose never contained.
Confidence alone cannot catch this (see
[`docs/confidence.md`](confidence.md#boundary-confidence-is-not-correctness)),
because the wrongness lives in the lift, below the layer confidence observes.

## How it works

A genuine contradiction and a conflation are **indistinguishable at the
constraint level** — both present as two constraints sharing one `(action, when)`
signature with opposing deontics ("X" vs "not X"), which is exactly why the
solver reports UNSAT for both. The separating signal lives upstream, in the
**prose** of the source paragraphs.

`conflation.Flag` walks each `KindContradiction` defect and flags it as a
suspected conflation **iff BOTH conditions hold**:

1. **Structural collapse** — at least two of the defect's constraints come from
   **distinct source paragraphs** (distinct `paragraph.Hash`) yet share an
   **identical** `(action, when)` signature (`actionWhenSig`).
2. **Prose divergence** — the Jaccard overlap of those distinct paragraphs'
   normalized content tokens is **below `jaccardThreshold` (`0.5`)**.

Condition (2) is the distinguisher. A genuine contradiction arises from
paragraphs that say nearly the same thing, so their prose overlap is high and
the defect is **not** flagged. A conflation arises from paragraphs that say
**different** things, which the lift wrongly flattened, so their overlap is low
and the defect **is** flagged.

### The two canonical cases

The constant `0.5` sits in the wide gap between the two reference cases that
`conflation_test.go` asserts:

| Case        | Source paragraphs                                          | Content-token Jaccard | Flagged? |
|-------------|------------------------------------------------------------|-----------------------|----------|
| Conflation  | "...token is valid, forward the request." vs "...token is expired, reject the request." | ~0.43 (3/7) | yes |
| Genuine     | "...shall hold all signals red." vs "...shall **not** hold all signals red." | ~0.89 (8/9) | no |

The genuine case is the `ood-traffic-control` fixture: the two paragraphs differ
only by the word `not`, so their content tokens overlap almost entirely
(`inter=8, union=9 → 8/9 ≈ 0.89`), landing above `0.5`. The conflation case is
the `confident-wrong-lift` fixture: the paragraphs share only
`{token, gateway, request}` out of a seven-token union
(`3/7 ≈ 0.43`), landing below `0.5`.

```mermaid
graph TD
  A[KindContradiction defect] --> B{>=2 distinct source paragraphs<br/>share one action,when signature?}
  B -- no --> P[pass through, Conflation = ""]
  B -- yes --> C{min pairwise Jaccard<br/>of those paragraphs &lt; 0.5?}
  C -- no, prose near-identical --> P
  C -- yes, prose divergent --> F[stamp Conflation = suspected<br/>+ ConflationReason]
```

### Algorithm notes

- The collapse is grouped per `(action, when)` signature; a signature carrying
  two or more distinct paragraph hashes is a collapse (`suspect`).
- Divergence uses the **minimum pairwise Jaccard** over the collapsed paragraphs
  (`minPairwiseJaccard`): the most divergent pair betrays the collapse, so one
  outlier paragraph is enough.
- `actionWhenSig` normalizes the action (lowercase, strip punctuation, drop
  stopwords) so trivial casing/spacing differences do not defeat the signature
  match; the antecedent is rendered as `variable + op + value`.
- `tokenize` drops a stopword set wider than `internal/fidelity`'s — articles
  plus closed-class fillers (`shall`, `must`, `will`, `when`, `is`, `are`,
  `to`, `of`) — so filler does not inflate the intersection of any two English
  sentences.
- Two empty token sets are defined as fully overlapping (`jaccard` returns
  `1.0`), i.e. no divergence to report.

## Scope honesty

**This is not a general faithfulness check.** It is one narrow, deterministic,
non-circular structural red flag — not a guarantee of lift correctness.

### Why a "groundedness" framing was rejected

A broader design would flag any contradiction whose lifted action is not
"grounded" in the source prose. That framing does not work, for two reasons:

- **Groundedness measures lexical overlap, not structural correctness.** It is
  unmeasurable without a gold alignment, and every lift is by construction a
  lossy paraphrase — so a groundedness check fires on everything.
- **A faithful prose→obligation-structure parser would just be the lift again
  (circular).** Certifying that the obligation structure faithfully reflects the
  prose requires reconstructing the obligation structure from the prose, which
  is precisely the operation whose output is under suspicion.

The current check sidesteps both by measuring a **relative** quantity — do the
two *collapsed* paragraphs resemble each other? — which needs no gold and only
ever fires when a collapse actually occurred.

### Blind spots (explicit)

- **Subtle collapse is missed.** When the merged paragraphs are mostly similar —
  e.g. they differ by a single dropped distinguishing word — their overlap stays
  high (above `0.5`), so the collapse is **not** flagged. The check only catches
  collapses where the divergence is lexically visible.
- **No deontic / semantic validation.** The check does not verify that the
  lifted obligations are deontically or semantically correct. It says nothing
  about whether the lifted `kind`, actor, or antecedent is right; it only asks
  whether two divergent paragraphs were flattened onto one signature.

## Orthogonal to confidence

`Conflation` is a **separate axis** from `Confidence`. A defect can be
`Confidence=high` **and** `Conflation=suspected` at once. This is exactly the
`testdata/confident-wrong-lift` case:

- The stub lift is unanimous (agreement ratio `1.0`), so `tierFor` grades the
  contradiction `high`, and it survives `--resample-rounds` because the
  deterministic stub is identical every round. Neither the agreement gate nor
  the stability resampler demotes it (see
  [`docs/confidence.md`](confidence.md#boundary-confidence-is-not-correctness)).
- The two source paragraphs ("...token is valid, forward..." /
  "...token is expired, reject...") are prose-divergent (~0.43), so conflation
  detection flags the same defect.

The text report (`internal/report/text.go`) renders both annotations in the
defect header, conflation appearing alongside confidence:

```
[CONTRADICTION] (confidence: high, agreement: 1.00, conflation: suspected) Under the antecedent token_state == present, the following constraints are jointly unsatisfiable: ...
```

In JSON output (`internal/report/json.go`) the same finding carries the additive
`conflation` and `conflation_reason` fields; both are `omitempty`, so unflagged
defects stay byte-compatible with pre-conflation fixtures.

This is the corner confidence cannot reach: confidence grades how **stable and
agreed** the lift is, never whether it is **faithful**. Conflation supplies a
second, structural signal on exactly that blind spot — but only for the one
class it can see.

## Usage

The pass is driven by a single flag (`cmd/nomos/main.go`):

```
--conflation-check  on (default) | off
```

- `on` (default): `conflation.Flag` runs after defect classification and stamps
  suspected lift-collapse contradictions.
- `off`: the pass is skipped; no defect carries a conflation flag.

The check is **advisory**. It annotates contradiction defects and never changes
exit codes or filtering — a conflation-suspected defect is still reported, and
`--min-confidence` continues to operate solely on the confidence tier. An
unrecognized value is rejected with `unknown --conflation-check %q; want on or
off`.

## Operational notes

- **Layering: consistency, not correctness.** Conflation detection catches **one
  structural class** of spurious contradiction — a lexically visible collapse of
  divergent paragraphs onto one signature. General lift-faithfulness remains
  outside what a cheap, deterministic, non-circular check can certify; do not
  read an absent conflation flag as evidence the lift is correct.
- **Determinism.** The flag is a pure function of the document and defect set:
  no sampling, no model call, no randomness. Re-running over identical inputs
  yields identical flags and reasons (signature and paragraph-hash orderings are
  sorted for stability).
- **Reason string.** `ConflationReason` records the colliding paragraph hashes,
  the collapsed action signature, and the measured overlap, e.g.
  `distinct paragraphs <h1>, <h2> collapsed onto action "handle request"; prose overlap 0.43`.

## References

- `internal/conflation/conflation.go` — `Flag`, `suspect`, `actionWhenSig`,
  `minPairwiseJaccard`, `jaccardThreshold`.
- `internal/conflation/conflation_test.go` — asserts the ~0.43 / ~0.89 reference
  values straddle `0.5`.
- `internal/defect/defect.go` — `Conflation`, `ConflationSuspected`,
  `ConflationReason`, `KindContradiction`, `classifyContradictions`.
- `internal/report/text.go`, `internal/report/json.go` — annotation rendering.
- `cmd/nomos/main.go` — the `--conflation-check` flag and pass invocation.
- `cmd/nomos/confident_wrong_lift_test.go` — the high-confidence false-positive
  fixture this pass complements.
- [`docs/confidence.md`](confidence.md#boundary-confidence-is-not-correctness) —
  "Boundary: confidence is not correctness".
