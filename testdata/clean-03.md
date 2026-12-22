# Request routing under conditions

When the request is a read, the system shall route to the replica.

When the request is a write, the system shall route to the primary.

When the primary is unavailable, the system shall reject the write with HTTP 503.

When the replica is unavailable, the system shall fall back to the primary for reads.
