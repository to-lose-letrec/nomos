# API gateway requirements

The system shall validate each incoming request and reject invalid
input within 100 milliseconds of receipt.

When operating in production mode, the gateway shall require TLS 1.3
or higher for all connections.

If the deployment is in production, the gateway is required to enforce
mutual TLS authentication.

Where a request body exceeds 1 MB, the system rejects it with HTTP 413.

The system must log every authentication attempt; failed attempts
ought to be reported to the security audit channel.

In staging environments, the system shall not enforce rate limits.

A request that has been rejected shall not be retried by the system
within 30 seconds.

A request that has been rejected may be retried after 10 seconds.
