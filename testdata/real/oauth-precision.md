# OAuth 2.0 authorization-code requirements (real prose, RFC 6749)

The authorization code MUST expire shortly after it is issued to mitigate the risk of leaks.

The client MUST NOT use the authorization code more than once.

If an authorization code is used more than once, the authorization server MUST deny the request.

Confidential clients or other clients issued client credentials MUST authenticate with the authorization server when making requests to the token endpoint.

The authorization server MUST include the HTTP Cache-Control response header field with a value of no-store in any response containing tokens, credentials, or other sensitive information.
