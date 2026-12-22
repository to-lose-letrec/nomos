# SMTP RSET must not close the connection (RFC 5321 §4.1.1.5)

Any stored sender, recipients, and mail data MUST be discarded, and all buffers and state tables cleared.

An SMTP server MUST NOT close the connection as the result of receiving a RSET; that action is reserved for QUIT.

An SMTP server MUST close the connection as the result of receiving a RSET.
