# QUIC (RFC 9000) — Retry / packet-number requirements (consistent, with false-positive trap)

A QUIC endpoint MUST NOT reuse a packet number within the same packet number space in one connection.

A server MUST NOT send more than one Retry packet in response to a single UDP datagram.

A client MUST accept and process at most one Retry packet for each connection attempt.

An endpoint MUST NOT send a Version Negotiation packet in response to receiving a Version Negotiation packet.
