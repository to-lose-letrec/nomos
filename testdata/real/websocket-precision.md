# WebSocket endpoint requirements (real prose, RFC 6455)

A client MUST mask all frames that it sends to the server.

The server MUST close the connection upon receiving a frame that is not masked.

The application MUST NOT send any more data frames after sending a Close frame.

Upon receipt of a Ping frame, an endpoint MUST send a Pong frame in response, unless it already received a Close frame.
