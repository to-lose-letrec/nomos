# HTTP Semantics: CONNECT response header handling, TRACE, and Host (consistent)

A user agent MUST generate a Host header field in a request unless it sends that information as an ":authority" pseudo-header field.

A server MUST NOT send any Transfer-Encoding or Content-Length header fields in a 2xx (Successful) response to CONNECT.

A client MUST ignore any Content-Length or Transfer-Encoding header fields received in a successful response to CONNECT.

A client MUST NOT send content in a TRACE request.
