# Walkthrough: an agent drives nomos over MCP

A complete session in which an agent (Claude Code here; any MCP client works)
is the lifter. It reads a short access policy, turns it into constraints, and
hands them to nomos. nomos raises a question, a reviewer answers it, the
consequence is proven, and a verified repair resolves it. The model and the
policy text stay with the agent throughout.

## The example

A feature that is meant to depend on the plan (the audit log is for Enterprise
workspaces) is also granted by a role (Compliance Officer), whatever the plan.
If the plan rule was meant to be exclusive, the role rule leaks access. The two
rules read fine side by side, and only the policy's owner knows which was
intended.

```
# Platform Entitlements Policy

## 3. Feature access

When a workspace is on the Enterprise plan, the platform shall grant access to the audit log.

When a user holds the Compliance Officer role, the platform shall grant access to the audit log.

## 5. Activity tracking

The platform shall record every access grant in the activity log.
```

## Setup

1. Build the binary: `make nomos`.
2. Register it with your MCP client in bring-your-own-model mode:
   ```json
   { "mcpServers": { "nomos": {
       "command": "/path/to/nomos", "args": ["mcp", "--llm-backend", "client"] } } }
   ```
3. Start the client and confirm the `nomos` tools are listed.

The paragraph and constraint ids below are derived from the exact policy text
above. If you change the text, read the new ids from each response. The
`session_id` always comes from step 1.

## Step 1: open a session

Tool: `open_lift_session`, with `content` set to the policy and
`options: {"interpret": true}`.

The response carries a `session_id`, the constraint schema, and three
paragraphs:

- `db58b9a8…` (line 5, the Enterprise-plan grant)
- `b1985a3f…` (line 7, the Compliance-Officer grant)
- `db3c276d…` (line 11, the activity log)

No check has run yet. nomos is waiting for the agent's lifts.

## Step 2: submit the lifts

Tool: `submit_lifts`. The agent lifts both grants onto the same act, "grant
access to the audit log", each with its own condition:

```json
{ "session_id": "<from step 1>", "lifts": [
  {"para_id": "db58b9a8d7989317f6333c285d7c2b5ecdeaff1c6c1ce5d9feb916d892406df0",
   "constraints": [{"id":"db58b9a8d7989317f6333c285d7c2b5ecdeaff1c6c1ce5d9feb916d892406df0:0",
     "kind":"obligation","actor":"the platform","action":"grant access to the audit log",
     "when":{"variable":"plan","op":"==","value":"enterprise"}}]},
  {"para_id": "b1985a3f37447cf25c660de22f0f503fabc2fdda1bad9e0056deddc5690d1519",
   "constraints": [{"id":"b1985a3f37447cf25c660de22f0f503fabc2fdda1bad9e0056deddc5690d1519:0",
     "kind":"obligation","actor":"the platform","action":"grant access to the audit log",
     "when":{"variable":"user_role","op":"==","value":"compliance_officer"}}]},
  {"para_id": "db3c276dbde29b27a3bae426bc15387329def7a797c04c08588ac1aeb0c01bab",
   "constraints": [{"id":"db3c276dbde29b27a3bae426bc15387329def7a797c04c08588ac1aeb0c01bab:0",
     "kind":"obligation","actor":"the platform","action":"record the access grant in the activity log"}]}
]}
```

Result: `defects: []`, all three paragraphs `checked`. As written, nothing is
provably wrong. But `questions[]` has one entry.

## Step 3: the question

`questions[0].text`:

> §3's Enterprise-plan rule reads its condition as a plain 'if'. Does it mean
> 'only if' — the platform must NOT grant audit-log access otherwise? If so, it
> conflicts with the Compliance-Officer rule.

It offers three answers: yes, it is a conflict; no, both are fine; reword.

nomos has proven that the "only if" reading would create a contradiction. It
has not decided that the reading is right. That is the reviewer's call.

## Step 4: answer it

The policy owner confirms that the audit log is an Enterprise-only feature.

```json
{ "session_id": "<from step 1>",
  "move": {"kind":"answer",
    "question_constraint_id":"db58b9a8d7989317f6333c285d7c2b5ecdeaff1c6c1ce5d9feb916d892406df0:0"} }
```

Result: a `contradiction`, proven by z3, citing both rules with their line
numbers (5 and 7). Both paragraphs become `defective`; the activity-log rule
stays `checked`. A Compliance Officer on a workspace that is not on the
Enterprise plan would have to be both granted and denied access.

The response includes a `defect_id`, which step 5 uses.

## Step 5: apply a verified repair

nomos offers a menu of repairs, each re-checked to resolve the conflict without
creating another: retract either rule, or weaken either to "may". The owner
removes the role-based grant:

```json
{ "session_id": "<from step 1>",
  "move": {"kind":"repair",
    "defect_id":"<the defect_id from step 4, passed through unchanged>",
    "repair_kind":"retract",
    "target_constraint_id":"b1985a3f37447cf25c660de22f0f503fabc2fdda1bad9e0056deddc5690d1519:0"} }
```

The `defect_id` contains NUL separators. An agent passes it through from the
previous response; do not retype it.

Result: `defects: []`, all three paragraphs `checked`.

## The other answer

Run steps 1 to 3 again and suppose the owner says a role can grant the audit
log too.

- **In an interactive session** there is nothing to do. The spec was already
  consistent as lifted after step 2, and the question was advisory. Nothing is
  recorded as a finding and nothing is edited.
- **In CI**, an open question fails the build by default (exit 5), so that an
  ambiguity cannot ship unreviewed. The owner records the decision in an answers
  file keyed by the question id:

  ```json
  { "q_986392441f81f488": "distinguish" }
  ```

  `distinguish` clears the question and the run exits 0. `confirm` would turn
  the proven consequence into a finding (exit 1). `reword`, or no answer, leaves
  it open (exit 5).

## Notes

- Sessions are held in memory. Call `open_lift_session` again for a fresh run.
- To reword a requirement in bring-your-own-model mode, edit the text and open a
  new lift session, since the agent has to lift the new wording. nomos says so
  if you call `revise_session` on a client-lift session.
- The same "did you mean *only*?" pattern applies to any policy with two
  conditional grants of one thing: claims routing, trading permissions, data
  access tiers.
