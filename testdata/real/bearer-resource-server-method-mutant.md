# RFC 6750 Bearer Token: resource server support for the Authorization header method (mutant)

Clients SHOULD make authenticated requests with a bearer token using the "Authorization" request header field with the "Bearer" HTTP authorization scheme.

Resource servers MUST support this method.

Resource servers MUST NOT support the "Authorization" request header field method for bearer tokens.
