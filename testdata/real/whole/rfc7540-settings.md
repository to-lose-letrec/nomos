# RFC 7540 §6.5: HTTP/2 SETTINGS frame (numeric parameter bounds)

6.5.  SETTINGS

The SETTINGS frame (type=0x4) conveys configuration parameters that
affect how endpoints communicate, such as preferences and constraints
on peer behavior.  The SETTINGS frame is also used to acknowledge the
receipt of those parameters.  Individually, a SETTINGS parameter can
also be referred to as a "setting".

SETTINGS parameters are not negotiated; they describe characteristics
of the sending peer, which are used by the receiving peer.  Different
values for the same parameter can be advertised by each peer.  For
example, a client might set a high initial flow-control window,
whereas a server might set a lower value to conserve resources.

A SETTINGS frame MUST be sent by both endpoints at the start of a
connection and MAY be sent at any other time by either endpoint over
the lifetime of the connection.  Implementations MUST support all of
the parameters defined by this specification.

Each parameter in a SETTINGS frame replaces any existing value for
that parameter.  Parameters are processed in the order in which they
appear, and a receiver of a SETTINGS frame does not need to maintain
any state other than the current value of its parameters.  Therefore,
the value of a SETTINGS parameter is the last value that is seen by a
receiver.

SETTINGS parameters are acknowledged by the receiving peer.  To
enable this, the SETTINGS frame defines the following flag:

ACK (0x1):  When set, bit 0 indicates that this frame acknowledges
   receipt and application of the peer's SETTINGS frame.  When this
   bit is set, the payload of the SETTINGS frame MUST be empty.
   Receipt of a SETTINGS frame with the ACK flag set and a length
   field value other than 0 MUST be treated as a connection error
   (Section 5.4.1) of type FRAME_SIZE_ERROR.  For more information,
   see Section 6.5.3 ("Settings Synchronization").

SETTINGS frames always apply to a connection, never a single stream.
The stream identifier for a SETTINGS frame MUST be zero (0x0).  If an
endpoint receives a SETTINGS frame whose stream identifier field is
anything other than 0x0, the endpoint MUST respond with a connection
error (Section 5.4.1) of type PROTOCOL_ERROR.

The SETTINGS frame affects connection state.  A badly formed or
incomplete SETTINGS frame MUST be treated as a connection error
(Section 5.4.1) of type PROTOCOL_ERROR.

A SETTINGS frame with a length other than a multiple of 6 octets MUST
be treated as a connection error (Section 5.4.1) of type
FRAME_SIZE_ERROR.

6.5.1.  SETTINGS Format

The payload of a SETTINGS frame consists of zero or more parameters,
each consisting of an unsigned 16-bit setting identifier and an
unsigned 32-bit value.

 +-------------------------------+
 |       Identifier (16)         |
 +-------------------------------+-------------------------------+
 |                        Value (32)                             |
 +---------------------------------------------------------------+

                      Figure 10: Setting Format

6.5.2.  Defined SETTINGS Parameters

The following parameters are defined:

SETTINGS_HEADER_TABLE_SIZE (0x1):  Allows the sender to inform the
   remote endpoint of the maximum size of the header compression
   table used to decode header blocks, in octets.  The encoder can
   select any size equal to or less than this value by using
   signaling specific to the header compression format inside a
   header block (see [COMPRESSION]).  The initial value is 4,096
   octets.

SETTINGS_ENABLE_PUSH (0x2):  This setting can be used to disable
   server push (Section 8.2).  An endpoint MUST NOT send a
   PUSH_PROMISE frame if it receives this parameter set to a value of
   0.  An endpoint that has both set this parameter to 0 and had it
   acknowledged MUST treat the receipt of a PUSH_PROMISE frame as a
   connection error (Section 5.4.1) of type PROTOCOL_ERROR.

   The initial value is 1, which indicates that server push is
   permitted.  Any value other than 0 or 1 MUST be treated as a
   connection error (Section 5.4.1) of type PROTOCOL_ERROR.

SETTINGS_MAX_CONCURRENT_STREAMS (0x3):  Indicates the maximum number
   of concurrent streams that the sender will allow.  This limit is
   directional: it applies to the number of streams that the sender
   permits the receiver to create.  Initially, there is no limit to
   this value.  It is recommended that this value be no smaller than
   100, so as to not unnecessarily limit parallelism.

   A value of 0 for SETTINGS_MAX_CONCURRENT_STREAMS SHOULD NOT be
   treated as special by endpoints.  A zero value does prevent the
   creation of new streams; however, this can also happen for any

   limit that is exhausted with active streams.  Servers SHOULD only
   set a zero value for short durations; if a server does not wish to
   accept requests, closing the connection is more appropriate.

SETTINGS_INITIAL_WINDOW_SIZE (0x4):  Indicates the sender's initial
   window size (in octets) for stream-level flow control.  The
   initial value is 2^16-1 (65,535) octets.

   This setting affects the window size of all streams (see
   Section 6.9.2).

   Values above the maximum flow-control window size of 2^31-1 MUST
   be treated as a connection error (Section 5.4.1) of type
   FLOW_CONTROL_ERROR.

SETTINGS_MAX_FRAME_SIZE (0x5):  Indicates the size of the largest
   frame payload that the sender is willing to receive, in octets.

   The initial value is 2^14 (16,384) octets.  The value advertised
   by an endpoint MUST be between this initial value and the maximum
   allowed frame size (2^24-1 or 16,777,215 octets), inclusive.
   Values outside this range MUST be treated as a connection error
   (Section 5.4.1) of type PROTOCOL_ERROR.

SETTINGS_MAX_HEADER_LIST_SIZE (0x6):  This advisory setting informs a
   peer of the maximum size of header list that the sender is
   prepared to accept, in octets.  The value is based on the
   uncompressed size of header fields, including the length of the
   name and value in octets plus an overhead of 32 octets for each
   header field.

   For any given request, a lower limit than what is advertised MAY
   be enforced.  The initial value of this setting is unlimited.

An endpoint that receives a SETTINGS frame with any unknown or
unsupported identifier MUST ignore that setting.

6.5.3.  Settings Synchronization

Most values in SETTINGS benefit from or require an understanding of
when the peer has received and applied the changed parameter values.
In order to provide such synchronization timepoints, the recipient of
a SETTINGS frame in which the ACK flag is not set MUST apply the
updated parameters as soon as possible upon receipt.

The values in the SETTINGS frame MUST be processed in the order they
appear, with no other frame processing between values.  Unsupported
parameters MUST be ignored.  Once all values have been processed, the

recipient MUST immediately emit a SETTINGS frame with the ACK flag
set.  Upon receiving a SETTINGS frame with the ACK flag set, the
sender of the altered parameters can rely on the setting having been
applied.

If the sender of a SETTINGS frame does not receive an acknowledgement
within a reasonable amount of time, it MAY issue a connection error
(Section 5.4.1) of type SETTINGS_TIMEOUT.

6.6.  PUSH_PROMISE
