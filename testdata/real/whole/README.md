# Whole-document precision corpus

Whole sections of published specifications, used to check **precision at
scale**. A well-regarded, errata-stable spec has been reviewed into internal
consistency, so any `contradiction` nomos reports on one is a candidate false
positive.

There is no injected defect here. The expectation is simply that nothing is
reported.

## Specs

| File | Source | Paragraphs | What it stresses |
|---|---|---|---|
| `rfc6750-oauth-bearer-whole.md` | RFC 6750 (OAuth 2.0 Bearer Token Usage), whole | 133 | Breadth: a complete RFC. Its lift is embedded in `cmd/nomos/demodata/` and checked by `TestDemoMatchesGolden`. |
| `rfc7540-settings.md` | RFC 7540 (HTTP/2) §6.5 | 36 | Numeric bounds on values |
| `rfc7231-status-codes.md` | RFC 7231 (HTTP/1.1 Semantics) §6.5–§6.6 | 63 | Requirements that mandate a specific status code |
| `rfc7230-message-body.md` | RFC 7230 (HTTP/1.1 Message Syntax) §3.3 | 53 | Mutual exclusion (Content-Length vs Transfer-Encoding) |
| `rfc6298-rto-timer.md` | RFC 6298 (Computing TCP's RTO) §2–§5 | 40 | Timing and deadlines |
| `rfc6749-client-auth.md` | RFC 6749 (OAuth 2.0) §2.3–§3.1 | 63 | Mutual exclusion (one authentication method per request) |
| `rfc7233-range-requests.md` | RFC 7233 (HTTP/1.1 Range Requests) §3.2–§4 | 67 | Dense conditional prose with many near-identical actions |
| `rfc7234-cache-storing-directives.md` | RFC 7234 (HTTP/1.1 Caching) §3, §5.2 | 111 | Permissions and prohibitions under independent conditions |
| `rfc7232-conditional-requests.md` | RFC 7232 (HTTP/1.1 Conditional Requests) §3–§6 | 86 | "Must not … unless …" rules |

Between them the specs exercise every detection mechanism at least twice.

## How they are pinned

- **`*.cleanlifts.json`** is a recorded lift of every paragraph of one spec.
  `TestWholeDocPrecisionCleanSpecs` (`internal/check`) runs each through the
  pipeline and asserts that no contradiction is reported. To add a spec, add
  its `.md` and a `.cleanlifts.json`; the test finds it.
- **`*-fp-lifts.json`** holds the exact lifts that once produced a false
  positive. A replay test feeds them back through the pipeline and asserts they
  now come out clean.

## False positives this corpus found

- **RFC 7234: a permission against a prohibition.** "A cache MAY store when
  public" and "MUST NOT store when no-store" were reported as a contradiction
  whenever both conditions could hold. A permission is never violated by a
  prohibition that also applies: the holder simply does not use it. Permission
  against prohibition is no longer a contradiction. Pinned by
  `rfc7234-permission-fp-lifts.json` and
  `TestRFC7234WholeDocFalsePositivesStayClean`.
- **RFC 7232: "must not … unless".** A prohibition lifted with `only_if` was
  given a contrapositive that forced the act whenever the condition was false.
  "MUST NOT X unless C" licenses at most "MAY X when C". `only_if` now applies
  to obligations only. Pinned by `rfc7232-onlyif-fp-lifts.json` and
  `TestRFC7232OnlyIfProhibitionFalsePositiveStaysClean`.
- **RFC 7233: a gap on a boolean.** A condition tested only as `== false` was
  reported as a gap. A boolean's other value is implicit, so boolean conditions
  are no longer gap candidates. Pinned by `TestClassifyNoGapForBooleanBranch`.

## A note on reading results

When checking a new spec against this corpus, look at
`coverage_loss.distinct_dropped` as well as at findings and questions. A lift
with a wrong type (`"value": true` where a string is expected, for instance) is
dropped and counted as coverage loss, which can hide both the mechanism under
test and a false positive behind it. The recorded lifts here are type-correct,
so every paragraph is checked.

## Checking a new document

Lift every paragraph (with a model backend, or with an agent over the `client`
backend), then run `nomos check` over it and expect no contradiction. To make it
a permanent regression, save the lift as `<name>.cleanlifts.json`.
