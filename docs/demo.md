# Demos

Four demos. The first three need no model, no API key and no network; they need
only `z3`.

## 1. Contradictions in published RFCs (about ninety seconds)

```
bash demo/run.sh            # instant
PACE=1 bash demo/run.sh     # paced, as in the recording
```

![the RFC demo](../demo/demo.gif)

What it shows:

1. Two sentences from RFC 6265 (cookies) that cannot both hold, proven by z3 and
   confirmed by IETF erratum 7604.
2. The same for RFC 7519 (JWT, erratum 8060) and RFC 7231 (HTTP, erratum 5806).
3. The cookie text reworded so that the two requirements agree, re-checked
   clean.
4. The whole of RFC 6750, 133 paragraphs, checked with no finding.
5. The detection gate on generated specs with planted defects.

Every command on screen is the command that runs. The one thing not live is the
lift: the constraints for each paragraph are committed in `demo/lifts/`, because
that step is the model's and this demo has no model.

To record it again (needs [vhs](https://github.com/charmbracelet/vhs)):

```
vhs demo/demo.tape
```

## 2. An interactive review (about a minute)

```
bash demo/review.sh
```

![the review demo](../demo/review.gif)

`nomos review` on a short data-handling policy (`demo/review/policy.md`), copied
to a temporary directory so the repository is not changed.

1. **A proven contradiction.** One section logs every sign-in; another forbids
   logging in private mode. nomos shows both lines and a menu of fixes, each
   already re-checked. The recorded session narrows the logging rule.
2. **A question answered "no".** Export is released to verified requesters, and
   also to requests from the partner API. Was verification meant to be the only
   route? The reviewer says no, and that is recorded as a decision.
3. **A question answered "yes".** One rule purges backups, another forbids
   deleting them during a restore. Are those the same act? The reviewer says
   yes; z3 proves the conflict. None of the offered fixes fits, so the reviewer
   rewords the purge rule and nomos reads and checks the new sentence.
4. **The result.** The policy is consistent. The two edits and the one decision
   are shown, written on confirmation, and a plain `nomos check` with the
   decisions file then exits 0.

As in the first demo, the reading of each sentence comes from committed fixtures
(`demo/review/lifts/`). They cover the policy as written, every fix on the
menus, and the reworded sentence in the recording. Any other wording you type
needs a model: offline it is reported as "could not be read", and with
`--llm-backend anthropic` it is read for real.

To record it again:

```
vhs demo/review.tape
```

## 3. The HTTP loop, offline (`nomos demo`)

```
nomos demo        # or: make demo
```

This one drives the HTTP server in-process with canned lifts and the real
solver. Its output is fixed, and a test (`TestDemoMatchesGolden`) fails if it
changes.

| act | what happens |
|---|---|
| **1. Precision** | The whole of RFC 6750 is checked. No finding, no question. |
| **2. A catch and its repairs** | Two sections of a payment spec disagree. nomos reports the contradiction with its proof, then lists repairs, each re-checked: retract either side, weaken either side to "may", or reword. |
| **3. The loop** | Two cases the one-shot check does not flag. In the first, nomos asks whether an "if" means "only if"; the reviewer rewords the requirement. In the second, a reviewer confirms a suspected conflict, z3 proves it, and a repair from the menu resolves it. |
| **4. Why sessions exist** | The same correction sent to the stateless endpoint fails, because re-lifting the prose forgets the previous answer. A session remembers. |

Throughout, nomos shows and a person decides. It never edits the spec, and a
clean result is reported as "consistent as lifted".

## 4. With a real model (`nomos demo --live`)

```
nomos demo --live [spec.md]     # needs ANTHROPIC_API_KEY or FIREWORKS_API_KEY
```

Runs the loop against a real model on a real RFC excerpt (by default, a passage
from RFC 8415, DHCPv6) and narrates each step. It costs a small amount of API
usage and its output varies from run to run.

## An agent as the lifter

[mcp-walkthrough.md](mcp-walkthrough.md) is a scripted session in which an
agent connected over MCP lifts a short access policy, nomos asks a question, a
reviewer answers, the consequence is proven, and a verified repair is applied.

## Before presenting

```
z3 --version
make nomos
go test ./cmd/nomos/ -run 'Demo|Review'
bash demo/run.sh
bash demo/review.sh
```
