# RFC 6455 — Sec-WebSocket-Extensions multiplicity in the HTTP response

If multiple extensions are to be used, they can all be listed in a single |Sec-WebSocket-Extensions| header field or split between multiple instances of the |Sec-WebSocket-Extensions| header field.

However, the |Sec-WebSocket-Extensions| header field MUST NOT appear more than once in an HTTP response.
