# RFC 2818 §3.1 — Server Identity (precision, FP trap)

If the hostname is available, the client MUST check it against the server's identity as presented in the server's Certificate message, in order to prevent man-in-the-middle attacks.

If a subjectAltName extension of type dNSName is present, that MUST be used as the identity.

Otherwise, the (most specific) Common Name field in the Subject field of the certificate MUST be used.

Automated clients MUST log the error to an appropriate audit log (if available) and SHOULD terminate the connection (with a bad certificate error).

Automated clients MAY provide a configuration setting that disables this check, but MUST provide a setting which enables it.
