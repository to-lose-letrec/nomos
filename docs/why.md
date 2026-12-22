# Why nomos

Specifications contradict themselves, and the cost lands downstream, on the
engineers, agents and tools that build against them. nomos checks a spec for
internal consistency before that happens, and proves every contradiction it
reports.

## The problem is real, and the open option was missing

Finding inconsistency in informal requirements is a thirty-year-old research
problem (see [The work it builds on](#the-work-it-builds-on)). Pairing a
language model with an SMT solver made it practical: the model turns prose into
logic, the solver proves over it.

AWS's Kiro ships exactly that pipeline in its Requirements Analysis feature, and
it flags the same class of contradiction nomos does. That a hyperscaler built it
is good evidence the problem is worth solving. But Kiro's analysis is bundled
with Kiro: it runs on a Kiro account against AWS's hosted model catalog, in the
IDE and the CLI alike. We could find no open, self-hosted equivalent, so nomos
is one.

nomos makes no claim to a new algorithm. It uses the same technique and the same
solver. What differs is how it is delivered: open source, embeddable, running on
a model you choose, and checkable by anyone.

## What Kiro has not published

Kiro's Requirements Analysis shipped on 12 May 2026. Its
[launch post](https://kiro.dev/blog/deep-spec-analysis/) explains the design
carefully and says "Our own evaluation tells a more nuanced story", but the
evaluation itself is not in it. As of December 2026 we can find no published
evaluation of the feature: no accuracy figures of any kind, no benchmark or
dataset, no description of how it was validated, and nothing a user can re-run.

None of this means Kiro is bad at the job. It means nobody outside Amazon can
tell. A checker whose whole purpose is to replace "trust me" with a proof should
not ask to be taken on trust itself.

nomos does not have every number either. It publishes no end-to-end recall
figure on real documents, because that depends on the model doing the reading;
[soundness.md](soundness.md#recall-on-real-documents) says so and gives the
labelled set and the scoring command so you can measure your own model. What it
does publish, you can re-run: `make verify` repeats the detection gate and the
whole-document false-alarm corpus, [findings.md](findings.md) reproduces four
contradictions in published RFCs that the IETF has confirmed, and
[verify.md](verify.md) lists every claim with the command that tests it and the
recipes for attacking it. If Amazon has published an evaluation we missed, open
an issue and this section will be corrected.

## Four properties

Each of these is architectural, and you can check each yourself.

- **Sound.** A reported `contradiction` is a z3 proof over the lifted
  requirements, and it names the two colliding requirements with line numbers.
  Detection scores precision 1.000 and recall 1.000 on the release gate: 15
  kinds of contradiction × 400 generated specs each, 6,000 in all
  (`nomos corpus matrix --gate`). [soundness.md](soundness.md) says exactly what
  that does and does not establish.
- **Bring your own model.** The lift from prose to logic runs on your model, in
  your environment, or your own agent does it over MCP. No spec text goes to a
  vendor. A weaker model mostly catches fewer contradictions rather than
  inventing them; [limits.md](limits.md) covers where a misreading can still
  get through.
- **Embeddable.** A static binary, a container of about 120 MB with z3 bundled,
  an HTTP service, or an MCP server. The JSON report and exit codes are a stable
  contract ([contract.md](contract.md)).
- **Independently verifiable.** The mechanical claims re-run on your machine in
  about two minutes. Statements about other tools, including the ones on this page,
  are judgment and are labelled as such.

## The evidence

nomos re-derives contradictions in published RFCs that the IETF later confirmed
through official errata: DNS, HTTP, cookies and JWT. Each has a z3 proof and a
committed test ([findings.md](findings.md)).

## Approaches to spec consistency

| Approach | Proven findings? | Your model and data? | Embeddable? | Verifiable? |
|---|---|---|---|---|
| Manual review | n/a | yes | n/a | no |
| "Check my spec" prompt to an LLM | no | varies | yes | no |
| Vendor-bundled analysis | varies | no | no | no |
| **nomos** | **yes** | **yes** | **yes** | **yes** |

## The work it builds on

**Requirements engineering: inconsistency and conflict detection.**

- **KAOS** (van Lamsweerde et al., 1990s–2000s). Goal-oriented requirements
  engineering with explicit goal-conflict detection.
- **SCR** (Heitmeyer et al., 1990s). Tabular requirements with automated
  consistency checking.
- **EARS** (Mavin et al.). The catalogue of natural-language requirement
  patterns that nomos uses as a guide-rail when reading paragraphs.
- **NASA FRET** (Giannakopoulou, Pressburger, Mavridou, Schumann). Controlled
  natural-language requirements compiled to temporal logic and
  realizability-checked. nomos's constraint language is shaped like FRET's but
  does not use FRET.

**LLM plus SMT for specification analysis.**

- **VERGE** (arXiv 2601.20055). LLMs combined with SMT solvers and iterative
  refinement.
- **FormalJudge** (arXiv 2602.11136). LLMs as specification compilers, with
  atomic facts verified by SMT.
- **Neuro-Symbolic Verification on Instruction Following of LLMs**
  (arXiv 2601.17789).
- **Integrating LLMs and SMT Solvers for Automated Financial Legal Analysis**
  (arXiv 2601.06181).

**Tooling.** [Z3](https://github.com/Z3Prover/z3) (de Moura and Bjørner,
Microsoft Research, MIT licence) is the solver, driven as a subprocess over
SMT-LIB v2.

## What nomos does not claim

- That it is more accurate than a vendor's closed implementation of the same
  idea. Nobody outside those vendors can measure that.
- That lifting prose with a language model is rigorous in the formal-methods
  sense. It is not; only the step after the lift is.
- That a better model closes the gap on real prose. Recall is bounded by how the
  model reads the text, and some conflicts cannot be expressed in the constraint
  language at all.

[limits.md](limits.md) is the full list.
