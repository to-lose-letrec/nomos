# HTTP/2 connection setup and framing requirements (consistent)

This sequence MUST be followed by a SETTINGS frame (Section 6.5), which MAY be empty.

The server connection preface consists of a potentially empty SETTINGS frame (Section 6.5) that MUST be the first frame the server sends in the HTTP/2 connection.

Clients and servers MUST treat an invalid connection preface as a connection error (Section 5.4.1) of type PROTOCOL_ERROR.

Field blocks MUST be transmitted as a contiguous sequence of frames, with no interleaved frames of any other type or from any other stream.

A HEADERS frame without the END_HEADERS flag set MUST be followed by a CONTINUATION frame for the same stream.
