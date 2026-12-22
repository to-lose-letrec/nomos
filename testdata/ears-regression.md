# EARS regression bed (v2 SOW)

The 8 numbered paragraphs in this fixture were originally rejected by
the EARS matchers in v1 (they classified as `needs_classification` at
the canon layer, blocking cross-paragraph vocabulary normalization).

After the v2 extensions every paragraph below classifies into one of
Mavin's five EARS patterns. Future EARS work must preserve these
matches; a regression would re-introduce the needs_classification
cliff on `testdata/stress-agreement.md` and
`testdata/ood-elevator-control.md`.

| # | Class | Matcher | Antecedent |
|---|-------|---------|------------|
| 1 | A: bare-comma connector | unwanted | "the deployment is in production" |
| 2 | A: bare-comma connector | unwanted | "the load weight exceeds 110 percent of rated capacity" |
| 3 | A: bare-comma connector | unwanted | "the emergency stop button is pressed" |
| 4 | A: bare-comma connector | unwanted | "the door fails to close within 30 seconds" |
| 5 | B: indicative modality | optional | "a request body exceeds 1 MB" |
| 6 | C: indefinite subject "A request" | ubiquitous | (none — ubiquitous) |
| 7 | C: indefinite subject "A request" | ubiquitous | (none — ubiquitous) |
| 8 | C: bare-plural subject "hall buttons" | state_driven | "the elevator is in maintenance lockout" |

Each requirement below is blank-line-separated so the parser yields
one chunk per requirement. Header prose above parses as separate
chunks; those are expected to fail classification because they are
documentation, not requirements.

If the deployment is in production, the gateway is required to enforce mutual TLS authentication.

If the load weight exceeds 110 percent of rated capacity, the system shall not initiate travel.

If the emergency stop button is pressed, the controller shall halt the car at the next safe floor.

If the door fails to close within 30 seconds, the controller shall sound an alarm.

Where a request body exceeds 1 MB, the system rejects it with HTTP 413.

A request that has been rejected shall not be retried by the system within 30 seconds.

A request that has been rejected may be retried after 10 seconds.

While the elevator is in maintenance lockout, hall buttons shall not accept calls.
