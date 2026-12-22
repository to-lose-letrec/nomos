# Concepts: how to read a finding

What nomos is entitled to say, and what each label on a finding does and does
not mean. [architecture.md](architecture.md) covers how the pipeline runs; this
page covers how to interpret its output.

## The layer nomos owns

A natural-language spec can fail in several ways. nomos addresses one of them.

| Layer | Question | Who answers it |
|---|---|---|
| Desire | Is this worth building? | People |
| Faithfulness | Do the lifted constraints capture what the prose means? | People. No cheap check can certify it |
| **Internal consistency** | **Do the stated requirements contradict each other?** | **nomos** |
| World-truth | Are the requirements correct about the world? | Downstream tools, and ultimately people |

nomos certifies one proposition: *your requirements, as lifted, do not
conflict.*

## Two parts with different authority

- **The gate is symbolic.** A contradiction is an unsatisfiable core from z3. It
  can be checked independently: assert the named constraints again and the
  solver reports UNSAT again. This part is proven, and it does not depend on
  which model was used.
- **The lift is probabilistic and replaceable.** Turning prose into constraints
  is a model call behind one interface. A faithful lift yields a real finding.
  An unfaithful lift can yield a spurious one that looks exactly the same.

So nomos offers the gate, plus honest signals about the lift it was given.

## Three labels on every finding

Each finding carries three independent annotations.

### Kind: proven or heuristic

- **`contradiction`** is proven. It comes from a solver core.
- **`gap`** is heuristic. A condition is tested for one value and the spec
  defines that condition's states, but no requirement covers the other branch.
  It is a structural observation.

Kind is the only label that separates a proof from an observation.

### Confidence: how stable the lift was

`high`, `medium` or `low`. Confidence grades agreement between repeated lifts of
the same paragraph and, with `--resample-rounds`, how often the finding survives
when the document is rebuilt from different samples. It is computed from the
constraints alone; the source text is never consulted. Details in
[confidence.md](confidence.md).

### Conflation: did the lift merge two different things?

`suspected`, or absent. Set when a contradiction's constraints come from
different paragraphs that were lifted onto one action-and-condition signature
although their prose has little in common. It suggests the lift flattened two
different requirements into one false conflict. It is advisory and changes
nothing else. Details in [conflation.md](conflation.md).

### The labels are independent

A finding can be `confidence: high` and `conflation: suspected` together:

```
[CONTRADICTION] (confidence: high, agreement: 1.00, conflation: suspected) ...
```

`testdata/confident-wrong-lift.md` is that case. A deliberately wrong lift
merges two unrelated requirements; every sample agrees, so confidence is `high`;
the paragraphs share few words, so conflation is flagged. Confidence alone could
not have caught it, because the error is in the lift, below the level confidence
observes.

## What the labels cannot tell you

- **High confidence does not mean correct.** It means the lift was stable. A
  lift that is wrong the same way every time is a `high` confidence false
  finding, and no `--min-confidence` setting filters it.
- **No conflation flag does not mean faithful.** The check sees only merges
  where the two paragraphs visibly differ. Two paragraphs that differ by one
  dropped word pass unflagged.
- **General faithfulness has no cheap check.** Verifying that the constraints
  match the prose means deriving the constraints from the prose again, which is
  the operation in doubt.

The practical rule: read the lifted sentence that nomos prints beside each
source sentence. If the reading is right, the proof is about your spec.

## The model is a mirror

Any model can do the lift, provided it can be made to emit the constraint
schema. What nomos reports is shaped by that model in two ways:

- **The shapes of the signals do not depend on the model.** Kind, the tier
  rules and the conflation test are facts about the structure of a finding.
- **The numeric cut-offs do.** The stability mid-band (0.5), the conflation
  word-overlap threshold (0.5), the coverage-loss threshold (0.5) and the
  default of three samples were chosen against a small labelled corpus. They are
  sensible defaults. If the tiers drive an automated decision for you, check
  them against your own model and a few specs whose answers you know.

A weaker model does not make nomos unsafe. It finds less; it does not raise more
false alarms. The cost of a weaker model is recall.

### Making any model produce valid lifts

Three mechanisms in `internal/lift` keep a model's formatting habits from
turning into dropped paragraphs:

- **Schema-constrained decoding.** The Fireworks backend requests strict
  `json_schema` output, so a field cannot arrive with the wrong type.
- **Type coercion.** Unambiguous slips (a number sent as a string, an array sent
  as a string) are repaired before parsing. Anything ambiguous is left to fail.
- **One retry with feedback.** A sample that still fails to parse is retried
  once with the validation error in the prompt, then dropped.

Two flags let a model run on the interface it reads best through:
`--lift-interface` (`response_format` or `tool-call`) and `--few-shot`
(`on` or `off`). The defaults, `response_format` with the worked example, suit
the widest range of models. Models fluent in tool calls often lift more
accurately with `--lift-interface=tool-call --few-shot=off`. If recall matters
to you, try both on a spec with a known contradiction.

`lift_incomplete` is a related advisory: when a paragraph contains noticeably
more "shall" and "must" than the lift produced constraints, nomos says so on
stderr. It never changes the result.
