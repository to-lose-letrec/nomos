# Limits

What nomos does not do, and the ways it can be wrong. If a tool that checks
specifications has no page like this, ask why.

## Scope in one line

nomos checks a specification for **internal consistency**: does the spec
contradict itself? It is silent on every other question about a spec, and that
silence is what lets it prove the things it does say.

## What it does not check

- **Correctness or intent.** nomos cannot tell you the spec says the right
  thing. A spec can be perfectly consistent and perfectly wrong.
- **Faithfulness to a source.** It does not check the spec against a parent
  document, a contract, or an implementation.
- **Completeness.** A spec is allowed to be partial, and a case nobody wrote a
  rule for is not a logical defect. With `--completeness`, nomos will ask about
  a value the spec names but never governs. It will not report one as a finding.
- **Realizability, liveness, unbounded temporal properties.** nomos is not a
  model checker. It detects a bounded family of contradiction shapes over the
  lifted requirements.
- **Regulatory and legal text.** The constraint language is built for
  engineering and product specifications: who must do what, when, by what
  deadline, in which mode.

## It misses things

**nomos is sound, not complete.** It will miss real contradictions.

A contradiction is caught only when the lift produces *colliding structure*: the
same actor, the same act, conditions that can hold together. If two requirements
conflict in meaning but the model lifts them with different names for the same
act ("pulse the amber signal" in one place, "blink the amber phase" in another),
nothing collides and nomos reports nothing.

How often that happens depends on the model, and not simply on its size. What
matters is how readily it folds different wordings of one act onto one name. On
generated specs where the lift is given, detection is complete
([soundness.md](soundness.md)); on real prose, whatever is missed is missed in
the lift. The catches that reproduce on published RFCs are in
[findings.md](findings.md).

Two things narrow the gap without guessing:

- **Questions.** When two opposing requirements for the same actor would collide
  if their differently worded actions were the same act, nomos asks
  (`--action-identity`, on by default). The answer is yours; a "yes" turns the
  near-miss into a proven finding.
- **The interactive loop.** Over MCP or HTTP sessions, findings come with repair
  options that have each been re-checked, and a revised paragraph is re-lifted
  and re-proven before the session moves on.

Some real conflicts are also **outside what the constraint language expresses**.
They turn on arithmetic, cardinality, or the difference between "may" and "need
not". nomos is silent on those by design. Three such cases, each confirmed by an
IETF erratum, are kept in the test corpus and marked as not expressible so that
nobody mistakes the silence for a pass.

## A wrong lift can produce a correct proof of the wrong thing

The proof is about the constraints the model produced. z3 never sees the prose.
A model that under-reads a spec costs recall, as above. A model that reads
structure into a spec that is not there can cost precision, and the clearest way
to do that is with ordering.

A constraint can carry a deadline, but there is no operator that relates the
conditions of two requirements in time. So this ordinary pair:

> When the mode is held, the system shall not execute the plan **before** the
> operator instructs it to proceed.
>
> When the operator instructs the system to proceed, the system shall execute
> the plan.

has to be lifted with **one variable whose values are mutually exclusive**: a
`held_plan_state` that is either `awaiting_instruction` or `proceed_instructed`,
with the prohibition on the first value and the obligation on the second.

Lift it as two independent booleans instead (`awaiting_proceed`,
`proceed_instructed`) and z3 finds a state where both are true, and proves an
obligation and a prohibition over the same act. That proof is correct about the
lifted logic and wrong about the spec: the two states cannot occur together in
the world, only in the encoding.

The rule for a lifter is one variable per phase, with exclusive values, shared
by every requirement that talks about that phase. It matters most in specs that
are mostly sequencing: handshakes, approval gates, lifecycles, state machines.

This is why every finding prints the lifted reading of each sentence next to
the sentence itself. Check the reading first. nomos also flags one visible form
of this mistake itself, where two unrelated paragraphs were merged onto one
signature ([conflation.md](conflation.md)), but it cannot certify that a lift is
faithful in general. Nothing cheap can: checking the lift against the prose
would mean lifting the prose again.

## Confidence is not correctness

Each finding carries a confidence tier. It measures how stable the lift was
across samples, not whether the lift was right. A model that makes the same
mistake every time produces a `high` confidence finding.
[confidence.md](confidence.md) has a worked example.

## Where it refuses to answer

These restraints are part of the guarantee:

- nomos reports a `contradiction` only when z3 proves it. A clean result means
  "no provable self-contradiction in what was lifted", not "this spec is good".
- It never edits a spec. It shows the finding, the proof, and a menu of repairs
  that have each been re-checked; a person chooses.
- When it could lift nothing checkable, it exits 4 and says so.
- When it cannot verify, because z3 is missing or a solver check came back
  undecided, an otherwise clean run exits 3.

The guarantees an integrator can build on are stated precisely in
[contract.md](contract.md).
