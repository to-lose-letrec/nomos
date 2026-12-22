# RFC 9111 HTTP Caching — no-store request directive (mutant, injected MUST-store contradiction)

The no-store request directive indicates that a cache MUST NOT store any part of either this request or any response to it.

When the no-store request directive is present, a cache MUST store every part of both this request and any response to it.
