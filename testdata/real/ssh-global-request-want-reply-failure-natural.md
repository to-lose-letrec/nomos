# RFC 4254 §4: unrecognized global request response vs want-reply=FALSE

The recipient will respond to this message with SSH_MSG_REQUEST_SUCCESS or SSH_MSG_REQUEST_FAILURE if 'want reply' is TRUE.

If the recipient does not recognize or support the request, it simply responds with SSH_MSG_REQUEST_FAILURE.
