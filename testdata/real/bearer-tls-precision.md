# RFC 6750 Bearer Token: transport security and authentication method (consistent)

Clients SHOULD make authenticated requests with a bearer token using the "Authorization" request header field with the "Bearer" HTTP authorization scheme.

Resource servers MUST support this method.

If the protected resource request does not include authentication credentials or does not contain an access token that enables access to the protected resource, the resource server MUST include the HTTP "WWW-Authenticate" response header field; it MAY include it in response to other conditions as well.

Clients MUST always use TLS [RFC5246] (https) or equivalent transport security when making requests with bearer tokens.

Implementations MUST NOT store bearer tokens within cookies that can be sent in the clear (which is the default transmission mode for cookies).
