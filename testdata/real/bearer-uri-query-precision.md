# RFC 6750 Bearer Token: form-body vs URI-query method constraints (consistent)

The client MUST NOT use this method unless all of the following conditions are met:

The HTTP request method is one for which the request-body has defined semantics. In particular, this means that the "GET" method MUST NOT be used.

Clients using the URI Query Parameter method SHOULD also send a Cache-Control header containing the "no-store" option.
