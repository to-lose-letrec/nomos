# RFC 2818 §2.2 — Connection Closure (precision)

TLS implementations MUST initiate an exchange of closure alerts before closing a connection.

Clients MUST send a closure alert before closing the connection.

Servers MUST attempt to initiate an exchange of closure alerts with the client before closing the connection.

Because HTTP uses connection closure to signal end of server data, client implementations MUST treat any premature closes as errors and the data received as potentially truncated.
