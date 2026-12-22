# RFC 2818 §2.2.1 — Premature Close Handling (mutant)

Because HTTP uses connection closure to signal end of server data, client implementations MUST treat any premature closes as errors and the data received as potentially truncated.

Client implementations MUST NOT treat premature closes as errors and MUST accept the data received as complete.
