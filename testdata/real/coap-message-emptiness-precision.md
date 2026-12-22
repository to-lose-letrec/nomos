# CoAP message-emptiness rules across message types (consistent, with trap)

Implementations of this specification MUST set this field to 1 (01 binary).

The Token Length field MUST be set to 0 and bytes of data MUST NOT be present after the Message ID field.

The Acknowledgement message MUST echo the Message ID of the Confirmable message and MUST carry a response or be Empty.

The Reset message MUST echo the Message ID of the Confirmable message and MUST be Empty.

A Non-confirmable message always carries either a request or response and MUST NOT be Empty.
