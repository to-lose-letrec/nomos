# TLS session-ticket lifetime: hint required vs disclosure forbidden (synthetic drift probe)

A server MUST include a session-ticket lifetime hint, expressed in seconds, within the NewSessionTicket message it sends to a resuming client.

A server MUST NOT advertise the ticket lifetime to the client, since exposing that interval leaks the server's session-cache retention policy.
