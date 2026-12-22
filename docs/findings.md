# Findings: contradictions in published standards

nomos re-derives contradictions in published, widely deployed IETF RFCs that
the IETF itself later confirmed through official errata. These are not
constructed test cases. Each is a pair of normative sentences quoted from the
RFC, and each erratum is the standards body's own acknowledgement that the
conflict is real.

## Confirmed

| Spec | The contradiction | Erratum |
|---|---|---|
| **RFC 1035** (DNS) §3.2.1 vs §4.1.3 | The TTL field is defined as a 32-bit **signed** integer in one section and **unsigned** in another. | [2130](https://www.rfc-editor.org/errata/eid2130), Verified. Corrects "signed" to "unsigned". |
| **RFC 7231 / 7230** (HTTP/1.1) §4.3.7 vs §3.3.2 | An OPTIONS response with no body and status 204: §4.3.7 requires `Content-Length: 0`, and §3.3.2 forbids any `Content-Length` on a 204. | [5806](https://www.rfc-editor.org/errata/eid5806), Held for Document Update. |
| **RFC 6265** (cookies) §3 vs §7.2 | §3 requires a user agent to process `Set-Cookie` on every response outside the 100 range. §7.2 forbids processing it when cookies are disabled. | [7604](https://www.rfc-editor.org/errata/eid7604), Verified 2025-02-12. |
| **RFC 7519 / 7515** (JWT) §7.2 step 5 vs step 7 | A header parameter the implementation does not understand: one step requires the JWT to be **rejected**, and the step it delegates to requires the parameter to be **ignored**. | [8060](https://www.rfc-editor.org/errata/eid8060), Verified 2025-04-03. |

For each, nomos produces a z3 proof that names the two sentences.

## Reproduce

```
go test ./internal/check/ -run FindingsDetect      # HTTP, cookies, JWT
go test ./internal/lower/ -run TestDNSTTLSignedUnsignedSurfacesContradiction   # DNS
bash demo/run.sh                                   # cookies, JWT and HTTP, on screen
```

The lifts that these tests check are committed under
`testdata/real/findings/`, next to the RFC text they were lifted from.

## How to read this

- **Each finding is a real defect in a real standard**, confirmed by someone
  other than us.
- **The lifts are committed, and they came from a strong model.** nomos detects
  a contradiction when the two sentences are lifted into structure that
  collides. A model that normalizes wording ("an implementation" in one
  sentence, "endpoints" in the next) produces that structure. A model that
  keeps the prose's surface variety does not, and nomos then reports nothing.
  That is a miss, not a false alarm. See [limits.md](limits.md).
- **Some real conflicts are out of reach, and are not claimed.** Three further
  errata-confirmed conflicts (RFC 5905 NTP, RFC 2046 MIME, RFC 4861 NDP) are in
  the corpus and marked as not expressible. They turn on arithmetic, or on the
  difference between a permission and an obligation, which nomos does not force
  into a contradiction. It is silent on them, correctly.
- **Two near-misses, also not claimed.** RFC 8446 (TLS 1.3) has two requirements
  that mandate different alert codes; they lift with different actors and do not
  collide. RFC 5280 (PKIX) says a serial number is "positive" in one place and
  "non-negative" in another; both can hold as lifted, so there is no clean
  contradiction to prove.
