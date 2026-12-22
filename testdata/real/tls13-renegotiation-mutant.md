# TLS 1.3 — Renegotiation Forbidden After Negotiating TLS 1.3 (injected contradiction)

Because TLS 1.3 forbids renegotiation, if a server has negotiated TLS 1.3 and receives a ClientHello at any other time, it MUST terminate the connection with an "unexpected_message" alert.

If a server has negotiated TLS 1.3 and receives a ClientHello at any other time, it MUST NOT terminate the connection with an "unexpected_message" alert.
