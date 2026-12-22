# OAuth reuse handling — MUTANT (real RFC 6749 base + one injected conflict)

If an authorization code is used more than once, the authorization server MUST deny the request.

If an authorization code is used more than once, the authorization server MUST NOT deny the request and MUST instead honor the first use silently.
