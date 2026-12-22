---
name: nomos-consistency-byom
description: >
  Check a software/system specification for internal logical contradictions using
  the nomos MCP server in BYOM (bring-your-own-model) mode — where YOU, the agent,
  lift the prose into constraints and nomos's z3 solver proves consistency. Use when
  asked to consistency-check, find contradictions in, or certify a spec/requirements
  document, and the nomos MCP tools (open_lift_session, submit_lifts, apply_move,
  get_session) are available.
---

# nomos consistency checking — you are the lifter (BYOM)

nomos finds **internal contradictions** in a specification: two requirements that
cannot both hold (an obligation to do X and a prohibition of X under conditions that
can co-occur). It does NOT judge whether the spec is *correct* or *complete* — only
whether it is self-consistent. The deterministic z3 proving is nomos's job. Turning
prose into logical constraints — the *lift* — is **your** job. This skill is that loop.

## The loop

1. **`open_lift_session(content)`** — pass the full spec text. Returns
   `{session_id, paragraphs:[{para_id, text, start_line, end_line}], dsl_schema}`.
   No check runs yet. `dsl_schema` is the authoritative JSON Schema for a constraint —
   read it; the shape below is the working summary.
2. **Lift every paragraph.** For each `para_id`, read its `text` and produce the
   `constraints` array it asserts (see *Lifting*). A paragraph with no normative
   content — a heading, an intro, a descriptive sentence — gets `constraints: []`.
   **You must submit one lift per `para_id`**, including the empty ones.
3. **`submit_lifts(session_id, lifts:[{para_id, constraints}])`** — hands nomos your
   lifts and runs the check. Returns revision 1's envelope: `{defects, questions,
   paragraphs, ...}`. `defects: []` with paragraphs `checked` is a clean certificate.
4. **If there are defects, converge.** Each defect is a proven contradiction citing the
   two `constraint_ids` and their source spans. Decide which side is wrong and fix it
   with **`apply_move`** (see *Repairing*), which returns the next revision's envelope.
   Repeat until `defects: []`. `get_session(session_id)` shows the revision trail.

A defect is **data, not an error** — surface it to the user with its source spans; do
not treat a contradiction as a tool failure.

## Lifting a paragraph

Each constraint is one normative clause:

```json
{ "id": "<globally-unique>", "kind": "obligation|prohibition|permission|timing|mutual_exclusion|domain",
  "actor": "<who>", "action": "<what>", "when": {"variable": "...", "op": "==|!=|<|<=|>|>=", "value": "..."},
  "mandate": {"attribute": "<outcome name>", "value": "<code>"} }
```

(`mandate` is valid only on an `obligation` — see *Single-valued outcomes* below;
nomos drops it from any other kind.)

- Give every constraint an `id` that is **unique across the whole spec** (e.g.
  `cache:0`, `cache:1`, `retain:0` — not `c0` restarted in every paragraph). nomos
  namespaces ids by paragraph internally, so two paragraphs that both use `c0`
  cannot be confused in the proof, but a unique id is what makes the surfaced
  `constraint_ids` clear and stable to reference across revisions and
  `apply_move`. Ids must be unique within a single paragraph's lift
  (`submit_lifts` rejects an in-paragraph duplicate with a 400).
- **obligation** = "shall / must X". **prohibition** = "shall not / must not X".
  **permission** = "may X". `when` is the optional antecedent ("when C, shall X").
- A **permission is not a contradiction with a prohibition.** A "may X" co-applicable
  with a "must not X" — same actor, same action, even with guards that can be true at
  once — is **clean**, not a conflict: a permission is a liberty the holder may decline,
  so the prohibition simply governs and the permission goes unexercised. Lift each as
  written; do not force a `may X` / `must not X` pair into a collision (and do not affirm
  one). Only **obligation ∧ prohibition** on the same act under co-occurring guards is a
  contradiction. (This is why **weaken_modal** below — obligation→permission — resolves a
  defect: demoting a "must X" facing a "must not X" to a "may X" removes the clash.)
- For a contradiction to be *findable*, the two clashing clauses must line up on the
  surface nomos compares: **same `actor`, same `action` string, and guards that can be
  true at once.** So lift "shall cache the object" and "shall not cache the object" with
  the **identical** `action` ("cache the object"), not paraphrases. If you describe the
  same act two different ways, the collision is invisible.

### Same act, different words — surface, don't silently resolve

The hard case: two requirements conflict **only if** two differently-phrased actions
are the *same act* — e.g. "pulse the amber signal" (obligation) vs "blink the amber
phase" (prohibition), or "register a thermal event" vs "record a thermal event". Whether
those denote one act is a **domain judgment**, and the worst possible move is to silently
certify the spec clean — a **false green over a real contradiction** is the cardinal sin
of this tool. You have three honest moves:

- **Confident they are the same act** → lift both with the *identical* `action` string;
  they collide and nomos reports the contradiction.
- **Confident they are different acts** → lift with different strings; no collision
  (correct — don't manufacture a conflict the prose doesn't state).
- **Unsure** → do **not** certify clean. *Surface* the ambiguity:
  - **Ask the user.** You are the user's agent, and act identity is often theirs to
    decide, not yours to silently assume: "Lines N and M conflict *if* «pulse the amber
    signal» and «blink the amber phase» are the same act — are they?" Then lift per their
    answer. This is frequently the right move — prefer it over guessing.
  - **Or affirm to test it.** Lift the two as written, then `apply_move` affirm the
    suspected conflict (give both sides the *same* canonical action in the affirm
    payload); z3 re-proves the structure and the contradiction materializes for the user
    to adjudicate. Affirm is the structured channel for "I suspect these collide."

The invariant: an action-identity ambiguity you cannot confidently resolve is **reported**
(a question to the user, or an affirm) — never dropped into a clean certificate.

### Conjunctive triggers

When a trigger is a conjunction — "A **and** B", "an X that is **not** Y", "when A and B
both hold" — do **NOT** fuse it into one invented variable like
`object_small_and_not_no_store`. Emit **`when_all`**, one atom per conjunct, and make
each atom name the **same variable another rule uses for that fact**:

```json
{ "id": "cache:0", "kind": "obligation", "actor": "gateway", "action": "cache the object in the edge tier",
  "when_all": [ {"variable": "object_size_lt_1mib", "op": "==", "value": "true"},
                {"variable": "cache_control",      "op": "!=", "value": "no_store"} ] }
```

Why it matters: a sibling rule "when marked no-store, shall not cache the object" lifts to
`when: {cache_control == no_store}`. Because both rules now talk about the **same**
`cache_control` variable, z3 sees the guards are mutually exclusive (`!= no_store` vs
`== no_store`) and correctly reports **no** contradiction. Fuse the conjunction into one
opaque atom and z3 can't relate the two — you get a **false** contradiction. Shared
variable names across rules are how real conflicts surface and false ones don't. Use
`when` for a single-condition trigger, `when_all` (2+ atoms) for a conjunction; never both
on one constraint.

A disjunctive guard ("under a legal hold **or** retention not elapsed → shall not remove")
is not `when_all`. Split it into one constraint per disjunct, each with the same `action`
and its own single `when` — `(A ∨ B) → ¬x` is `(A → ¬x)` and `(B → ¬x)`.

### Single-valued outcomes — lift the value as a `mandate`, not into the action string

Some requirements mandate that **one categorical result of an act** take a specific
value — an alert code, a status, an error code, a result code: a named outcome that can
hold exactly **one** value at a time. Lift the act and the mandated value **separately**:
the verb goes in `action`, and the outcome+value go in a `mandate` object on the
obligation:

```json
{ "id": "tls-illegal:0", "kind": "obligation", "actor": "endpoint",
  "action": "abort the handshake",
  "mandate": { "attribute": "alert", "value": "illegal_parameter" },
  "when": { "variable": "extension_misplaced", "op": "==", "value": "true" } }
```

`mandate` is valid **only on an `obligation`** (a "must be V"); nomos drops it from any
other kind. The `attribute` is the outcome's name ("alert", "status", "error code"); the
`value` is the categorical code it must equal. `when` keeps its normal antecedent meaning
(the mandate applies when the trigger holds).

**Why peel it out:** two requirements that mandate **different** values for the **same**
outcome — same `actor`, same `attribute`, guards that can be true at once — are a proven
contradiction (the single-valued outcome cannot equal two codes at once). nomos finds
this only if both halves expose the SAME `attribute` and their differing values. **Do
NOT bake the value into the action surface** — `action: "abort with an illegal_parameter
alert"` hides the value inside the verb phrase, so the two never collide and a real
contradiction is silently certified clean (the cardinal sin).

**Worked example — the tls13 alert-code clash, lifted WRONG then RIGHT.**
Two requirements, same actor `endpoint`, same act *abort the handshake*, same triggering
event, but §4.2 mandates the alert be `illegal_parameter` and §6.2 mandates
`unsupported_extension`:

WRONG (value baked into the action — no collision, false green):
```json
{ "id": "a:0", "kind": "obligation", "actor": "endpoint",
  "action": "abort the handshake with an illegal_parameter alert" }
{ "id": "b:0", "kind": "obligation", "actor": "endpoint",
  "action": "abort the handshake with an unsupported_extension alert" }
```
The two `action` strings differ, so nothing collides — nomos certifies clean over a real
contradiction.

RIGHT (value peeled into `mandate` — the outcome key collides, contradiction fires):
```json
{ "id": "a:0", "kind": "obligation", "actor": "endpoint", "action": "abort the handshake",
  "mandate": { "attribute": "alert", "value": "illegal_parameter" } }
{ "id": "b:0", "kind": "obligation", "actor": "endpoint", "action": "abort the handshake",
  "mandate": { "attribute": "alert", "value": "unsupported_extension" } }
```
Both expose `attribute: "alert"`; the values differ; nomos proves the single-valued
outcome cannot be both and reports the contradiction with both source spans.

**The precision boundary — outcome vs incidental qualifier.** Peel out a value only when
it is a genuine single-valued outcome, never an incidental qualifier:

- A **single-valued outcome** is a named result of the act that can hold exactly ONE
  value at a time and that the spec elsewhere also sets: an alert/status/error/result
  **code**. The diagnostic question is *"could a sibling requirement set this same named
  result to a DIFFERENT value?"* — if yes, it is an outcome; peel it into `mandate`.
- An **incidental qualifier** is scope/manner/context that is part of the act's identity,
  not a separately-settable result ("abort *immediately*", "abort *the current*
  handshake", "log *to the audit channel*"). Leave it in (or strip per the shortest-action
  discipline) — do **NOT** manufacture a `mandate` for it.

You can lean toward recognition without endangering precision: a value-distinctness
contradiction fires ONLY when nomos proves same actor + same `attribute` + **distinct**
values + **jointly-reachable** guards. On a clean spec a lone over-split mandate has no
partner setting the same outcome differently, so it stays satisfiable — no false positive.

## Repairing a defect with apply_move

`apply_move(session_id, move)` applies ONE move and returns the new envelope. The move the
defect supports:

- **retract** a wrong constraint: `{"kind":"repair","defect_id":"<id>","repair_kind":"retract","target_constraint_id":"<id>"}`.
- **weaken_modal** (obligation→permission) or **scope_antecedent** (add a guard) when the
  defect's repair menu offers them.
- **affirm** confirms a conflict reading nomos's lift *missed* (z3 re-proves it before it
  becomes a defect) — use when you believe two rules conflict but no defect fired.

If the real fix is rewording the requirement, do it in the source and open a **new**
`open_lift_session` with the edited text — a client-lift session can't re-lift edited prose
in place (its lifts are keyed to the original paragraphs).

## Reporting

When done, tell the user: the certificate status (clean, or the list of contradictions with
their source spans and which requirements clash), and any `questions` nomos raised
(near-miss interpretation choices). Quote `file:line` spans so they can find each rule.

nomos surfaces these `questions` by **default**: the action-identity near-miss prober
runs automatically (it is read-only — it never adds, removes, or mutates a `defect`,
only the `questions` channel). When the envelope carries an `action_identity` question,
it means two opposing requirements over the same actor would collide IF their
differently-phrased actions are the same act, and z3 has PROVEN the collision under that
reading — exactly the "same act, different words" case above. Surface it to the user
with both `sides[]` and adjudicate (`confirm` = same act → materializes the
contradiction; `distinguish` = distinct acts → clears it; `reword`). The escape hatch
that restores the old silent path is `--action-identity=false` on the CLI or
`action_identity: false` in the session/serve options — but the default is on, so by
default a proven near-miss is reported, never dropped into a clean certificate.
