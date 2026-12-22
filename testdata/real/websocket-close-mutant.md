# WebSocket unmasked-frame handling — MUTANT (real RFC 6455 base + one injected conflict)

The server MUST close the connection upon receiving a frame that is not masked.

The server MUST NOT close the connection upon receiving a frame that is not masked, and MUST process the frame normally.
