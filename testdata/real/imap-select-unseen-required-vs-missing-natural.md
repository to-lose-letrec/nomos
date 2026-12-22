# IMAP SELECT: UNSEEN is a REQUIRED untagged response the server MUST send, yet may be missing

Before returning an OK to the client, the server MUST send the following untagged data to the client.

If this is missing, the client can not make any assumptions about the first unseen message in the mailbox, and needs to issue a SEARCH command if it wants to find it.
