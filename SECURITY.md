# Security

## Reporting a vulnerability

Please report security problems privately, through
[GitHub's private vulnerability reporting](https://github.com/to-lose-letrec/nomos/security/advisories/new),
and not in a public issue. You should get a reply within a week.

## What counts

nomos reads untrusted text, and in some modes untrusted constraints. Reports in
these areas are especially welcome:

- **Solver injection.** Any way for spec text, or for a constraint submitted
  through `submit_lifts`, to change the structure of the SMT-LIB script that
  reaches z3.
- **A forged clean result.** Any input that makes nomos exit 0, or report no
  findings as verified, when a contradiction it should have proven is present.
- **Crashes and resource exhaustion** in `nomos serve` or `nomos mcp` from a
  single request.

## What nomos does not provide

`nomos serve` has no authentication, TLS or rate limiting. Put it behind a
reverse proxy if it is reachable by anyone you do not trust. With a model
backend configured, spec text is sent to that backend; with the `client` and
`stub` backends nothing leaves the machine.
