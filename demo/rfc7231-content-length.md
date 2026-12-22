# HTTP OPTIONS empty response: Content-Length required vs forbidden (204)

A server MUST generate a Content-Length field with a value of "0" if no payload body is to be sent in the response.

A server MUST NOT send a Content-Length header field in any response with a status code of 1xx (Informational) or 204 (No Content).
