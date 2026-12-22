# ACME (RFC 8555): challenge-with-error MUST be "invalid" vs. server MUST add an error after each failed validation query during retries

A challenge object with an error MUST have status equal to "invalid".

The server MUST add an entry to the "error" field in the challenge after each failed validation query.
