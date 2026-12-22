# Real-spec external-validity set

The external check that the synthesized corpus (`internal/corpusgen`) cannot replace.
The synthesized corpus proves nomos's detection on DSL-expressible, in-distribution
defects rendered in pretty-printer prose. This set tests nomos against **real prose
nomos never authored**, from real public specifications.

## The finding that shapes it

Naturally-occurring, DSL-expressible contradictions in real **published** specs are
genuinely rare — published specs are reviewed into consistency, and even the
requirements-engineering literature largely evaluates conflict detection on
*injected* conflicts ("mutants") over real-prose bases. This confirms nomos's own
thesis: defects concentrate in **first-draft** requirements, not polished specs. So
the *natural* arm is rare by nature, while precision and mutant breadth
is plentiful — the set uses three arms over real prose:

| arm | what it is | what it measures |
|-----|-----------|------------------|
| **precision** | real, internally-consistent spec prose | how often nomos **cries wolf** on out-of-distribution prose (the cleanest external check — *no synthetic gold*). Any defect it reports end-to-end is a candidate false positive to triage. |
| **mutant** | real base sentence + **one injected** DSL-expressible conflict | detection **recall on real prose** — does the gate catch a planted obligation/prohibition conflict once it is (faithfully) lifted? |
| **expressiveness ledger** (`dsl_expressible: false`) | a real conflict the DSL **cannot represent** (e.g. cardinality) | the **coverage ceiling** — a miss here is a class the DSL can't express, *not* a detection bug. The synthesized corpus can never surface these. |

## Integrity rules

- **The prose is really sourced.** Every fixture cites a real public spec (RFC 6749,
  RFC 6455, …) with verbatim normative sentences; mutant lines are flagged as
  injected and not in the source.
- **The gold is `HUMAN-VERIFIED 2026-06-02`** (see each `.expected.json`).
  An external check whose labels are authored by an LLM is not an external check — it
  is LLM-agrees-with-LLM — so these labels, restricted to *objectively verifiable*
  conflicts (explicit MUST vs MUST NOT on the same action+condition), were signed off
  by a human: provenance confirmed verbatim against the cited RFCs (6749, 6455) and
  every classification confirmed from the cited text. Only after that sign-off does
  the set count as external validity. (New fixtures start `AI-PROPOSED, PENDING human
  sign-off` until verified the same way.)
- **End-to-end is the measurement.** Real prose must be lifted by a real model, so
  scoring this set measures **lift × detection** (the user-facing number) on
  out-of-distribution prose — *not* the model-free detection number.

## Measuring

Scoring this set needs a real model, so it is not part of CI.

```
# one report per fixture, with a real lift:
nomos check --llm-backend=<backend> --model=<...> --format=json testdata/real/<name>.md > out/<name>.json
# then score the reports against the gold, per arm:
nomos real-score --out-dir out
```
Precision fixtures: expect zero defects (triage any). Mutant fixtures: expect the
cited contradiction (a miss on a `dsl_expressible: true` case is a lift-fidelity miss;
a miss on a `dsl_expressible: false` case is the expected expressiveness gap).

## Size and limits

- **The natural arm has 17 fixtures.** A *naturally-occurring* contradiction in a
  real spec (not injected) is the purest fixture and the hardest to source. Almost
  all of these are corroborated by an RFC erratum (most *Verified*): e.g. DNS TTL signed-vs-unsigned (RFC 1035 §3.2.1 vs
  §4.1.3, Errata 2130 *Verified*), PKIX serial-number positive-vs-non-negative (RFC 5280
  §4.1.2.2, Errata 3200), SSH `want_reply` (Errata 8764), LDAP `residentialPerson`
  MUST/MAY (Errata 6974), plus the original HTTP Content-Length/204 and RFC 6265 cookie
  conflicts. The RFC errata database is the place to look: published specs are
  reviewed *almost* into consistency, and the residue is exactly these. More are
  welcome.
- The set is **50 fixtures** (18 precision / 15 mutant / 17 natural) across ~30 specs,
  gold **human-verified** (2026-06-02). Each natural fixture was human-confirmed for both
  verbatim provenance and a genuine forced-opposite conflict; borderline candidates
  (declarative-not-normative wording, editorial-only errata) were rejected.
- A CI test (`cmd/nomos`) checks well-formedness only; it does **not** run the lift.

## Adding a fixture

Add `<name>.md` (real prose, cited in the `.md` heading and the gold `source`) and
`<name>.expected.json` with `source`, `provenance` (precision|mutant|natural),
`dsl_expressible`, a `verification` note (start it `AI-PROPOSED, PENDING ...` until
verified), and `defects` (`[]` for precision) keyed to the `.md` line numbers.

## Provenance & attribution (IETF Trust)

RFC text reproduced in this corpus is copyright the IETF Trust and the persons
identified as the document authors of each cited RFC. It is reproduced under the
IETF Trust Legal Provisions
(https://trustee.ietf.org/documents/trust-legal-provisions/); excerpts are
reproduced for software-testing purposes with this attribution. Each fixture's
`.expected.json` `source` field cites the exact RFC, section(s), and rfc-editor URL.

### Inventory

Fixture prose files (`*.md`) containing RFC text, in `testdata/real/` unless
prefixed. Files suffixed `-mutant` are verbatim RFC base text **plus injected
sentences** (see Derivatives below); all other listed files are verbatim excerpts.

| RFC | Section(s) | Fixture file(s) |
|-----|------------|-----------------|
| 1035 | §3.2.1, §4.1.3 | dns-ttl-signed-unsigned-natural.md |
| 1122 | §4.2.3.2, §4.2.5 | tcp-delayed-ack-should-vs-must-natural.md |
| 2046 | §5.1.4 | mime-multipart-alternative-show-both-natural.md |
| 2818 | §2.2–§2.2.2, §3.1 | https-connection-closure-precision.md, https-server-identity-precision.md, https-premature-close-mutant.md |
| 3501 | §6.3.1 | imap-select-unseen-required-vs-missing-natural.md |
| 3986 | §2.2, §2.4 | uri-percent-encoding-precision.md, uri-percent-deny-mutant.md |
| 4254 | §4 | ssh-global-request-want-reply-failure-natural.md |
| 4519 | §3.13 | ldap-residentialperson-l-must-may-natural.md |
| 4861 | §6.2.1 | ndp-minrtradvinterval-default-natural.md |
| 5280 | §4.1.2.2 | pkix-serial-number-positive-vs-nonnegative-natural.md |
| 5321 | §4.1.1.5 | smtp-rset-close-mutant.md |
| 5905 + 7822 | §7.5 / §1 | ntp-extfield-mac-always-present-natural.md |
| 5952 | §4.2.1, §4.2.2 | ipv6-double-colon-max-capability-natural.md |
| 6265 | §3, §7.2 | http-cookies-disabled-setcookie-natural.md |
| 6298 | §2–§5 | whole/rfc6298-rto-timer.md |
| 6455 | §4.2.2, §5.1, §5.5.1–§5.5.2, §11.3.2 | websocket-precision.md, websocket-extensions-response-multiplicity-natural.md, websocket-close-mutant.md |
| 6749 | §2.3–§3.1, §3.2.1, §4.1.2, §5.1 | oauth-precision.md, oauth-deny-mutant.md, oauth-reuse-cardinality.md (mutant), whole/rfc6749-client-auth.md |
| 6750 | §2.1–§2.3, §3, §5.3; whole document | bearer-tls-precision.md, bearer-uri-query-precision.md, bearer-resource-server-method-mutant.md, whole/rfc6750-oauth-bearer-whole.md, cmd/nomos/demodata/rfc6750-oauth-bearer-whole.md |
| 7230 | §3.3, §3.3.2 | whole/rfc7230-message-body.md, http-content-length-options-204-natural.md |
| 7231 | §4.3.7, §6.5–§6.6 | http-content-length-options-204-natural.md, whole/rfc7231-status-codes.md |
| 7232 | §3–§6 | whole/rfc7232-conditional-requests.md |
| 7233 | §3.2–§4 | whole/rfc7233-range-requests.md |
| 7234 | §3, §5.2 | whole/rfc7234-cache-storing-directives.md |
| 7252 | §3, §4.1–§4.3 | coap-message-emptiness-precision.md |
| 7519 (+7515) | §4.1.3–§4.1.5, §7.2 / §4 | jwt-temporal-claims-precision.md, jwt-jose-header-unknown-param-natural.md, jwt-expiration-reject-mutant.md |
| 7540 | §6.5 | whole/rfc7540-settings.md |
| 8200 | §4, §5 | ipv6-extension-headers-precision.md, ipv6-hop-by-hop-position-mutant.md |
| 8259 | §3, §8.1 | json-encoding-precision.md |
| 8415 | §16, §18.4 | dhcpv6-information-request-unicast-discard-natural.md; excerpt embedded in cmd/nomos/demo_live.go |
| 8446 | §4.1.2–§4.1.3, §4.2, §6.2 | tls13-downgrade-compression-precision.md, tls13-extension-alert-illegal-parameter-vs-unsupported-natural.md, tls13-renegotiation-mutant.md |
| 8555 | §8, §8.2 | acme-challenge-error-status-natural.md |
| 8949 | §3, §4.2.1 | cbor-wellformedness-precision.md, cbor-indefinite-length-mutant.md |
| 9000 | §6.1, §12.3, §17.2.5 | quic-retry-precision.md, quic-packet-number-reuse-mutant.md |
| 9110 | §7.2, §9.3.6, §9.3.8 | http-connect-trace-host-precision.md, http-trace-content-deny-mutant.md |
| 9111 | §3.5, §5.2 | http-caching-private-directive-precision.md, http-caching-no-store-request-mutant.md |
| 9113 | §3.4, §4.2, §4.3, §5.1.1, §6.2 | http2-connection-setup-precision.md, http2-frame-size-trap-precision.md, http2-stream-parity-mutant.md |

Not RFC-derived: `probe-objdrift-synthetic.md` (hand-authored).

JSON lift fixtures (`*.expected.json`, `findings/*.detectlifts.json`,
`whole/*.cleanlifts.json`, `whole/*-fp-lifts.json`,
`cmd/nomos/demodata/rfc6750-lifts.json`) contain nomos-generated structures plus
quoted RFC sentences from the same sources as their companion `.md` files; this
attribution covers those quotations as a class.

Beyond the fixture files, verbatim RFC sentences from the same corpus also appear
as **embedded string literals in Go test and production code** (deliberate: the
tests exercise real prose; do not de-verbatim them). This attribution covers those
literals as a class. Locations:

- `internal/ears/ears_test.go` — RFC 1035, 2818, 3501, 4861, 5321, 6455, 6749, 7515, 7822, 8200, 8415, 8446
- `internal/ears/precision_guard_test.go` — RFC 1035, 6455, 7515, 8200, 8415, 8446
- `internal/ears/realprose_test.go` — RFC 6749, 6455
- `internal/ears/definition.go` — RFC 8446 (the one **production-code** instance)
- `internal/normative/normative_test.go` — RFC 3501
- `cmd/nomos/serve_test.go` — RFC 3501
- `internal/lower/fuzz_test.go` — RFC 7231 (§4.3.7, §6.5)

### Derivatives (mutants)

Fixtures suffixed `-mutant` (and `oauth-reuse-cardinality`) contain DELIBERATELY
MODIFIED RFC text: verbatim base sentences plus injected contradictions (planted
defects for detector testing). They are **not** IETF documents and must never be
republished as standards text. Each mutant's `.expected.json` `source` field
identifies which sentences are injected.

The IETF Trust Legal Provisions restrict modification of RFC text outside the
IETF Standards Process. The mutant fixtures exist only to test a detector, are
marked as modified wherever they appear, and are distributed with this
attribution.
