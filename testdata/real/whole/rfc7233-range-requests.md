# RFC 7233 §3.2-§4: HTTP/1.1 If-Range + range responses (206/416, Content-Range, combining ranges)

3.2.  If-Range

If a client has a partial copy of a representation and wishes to have
an up-to-date copy of the entire representation, it could use the
Range header field with a conditional GET (using either or both of
If-Unmodified-Since and If-Match.)  However, if the precondition
fails because the representation has been modified, the client would
then have to make a second request to obtain the entire current
representation.

The "If-Range" header field allows a client to "short-circuit" the
second request.  Informally, its meaning is as follows: if the
representation is unchanged, send me the part(s) that I am requesting
in Range; otherwise, send me the entire representation.

  If-Range = entity-tag / HTTP-date

A client MUST NOT generate an If-Range header field in a request that
does not contain a Range header field.  A server MUST ignore an
If-Range header field received in a request that does not contain a
Range header field.  An origin server MUST ignore an If-Range header
field received in a request for a target resource that does not
support Range requests.

A client MUST NOT generate an If-Range header field containing an
entity-tag that is marked as weak.  A client MUST NOT generate an
If-Range header field containing an HTTP-date unless the client has
no entity-tag for the corresponding representation and the date is a
strong validator in the sense defined by Section 2.2.2 of [RFC7232].

A server that evaluates an If-Range precondition MUST use the strong
comparison function when comparing entity-tags (Section 2.3.2 of
[RFC7232]) and MUST evaluate the condition as false if an HTTP-date

validator is provided that is not a strong validator in the sense
defined by Section 2.2.2 of [RFC7232].  A valid entity-tag can be
distinguished from a valid HTTP-date by examining the first two
characters for a DQUOTE.

If the validator given in the If-Range header field matches the
current validator for the selected representation of the target
resource, then the server SHOULD process the Range header field as
requested.  If the validator does not match, the server MUST ignore
the Range header field.  Note that this comparison by exact match,
including when the validator is an HTTP-date, differs from the
"earlier than or equal to" comparison used when evaluating an
If-Unmodified-Since conditional.

4.  Responses to a Range Request

4.1.  206 Partial Content

The 206 (Partial Content) status code indicates that the server is
successfully fulfilling a range request for the target resource by
transferring one or more parts of the selected representation that
correspond to the satisfiable ranges found in the request's Range
header field (Section 3.1).

If a single part is being transferred, the server generating the 206
response MUST generate a Content-Range header field, describing what
range of the selected representation is enclosed, and a payload
consisting of the range.  For example:

  HTTP/1.1 206 Partial Content
  Date: Wed, 15 Nov 1995 06:25:24 GMT
  Last-Modified: Wed, 15 Nov 1995 04:58:08 GMT
  Content-Range: bytes 21010-47021/47022
  Content-Length: 26012
  Content-Type: image/gif

  ... 26012 bytes of partial image data ...

If multiple parts are being transferred, the server generating the
206 response MUST generate a "multipart/byteranges" payload, as
defined in Appendix A, and a Content-Type header field containing the
multipart/byteranges media type and its required boundary parameter.
To avoid confusion with single-part responses, a server MUST NOT
generate a Content-Range header field in the HTTP header section of a
multiple part response (this field will be sent in each part
instead).

Within the header area of each body part in the multipart payload,
the server MUST generate a Content-Range header field corresponding
to the range being enclosed in that body part.  If the selected
representation would have had a Content-Type header field in a 200
(OK) response, the server SHOULD generate that same Content-Type
field in the header area of each body part.  For example:

  HTTP/1.1 206 Partial Content
  Date: Wed, 15 Nov 1995 06:25:24 GMT
  Last-Modified: Wed, 15 Nov 1995 04:58:08 GMT
  Content-Length: 1741
  Content-Type: multipart/byteranges; boundary=THIS_STRING_SEPARATES

  --THIS_STRING_SEPARATES
  Content-Type: application/pdf
  Content-Range: bytes 500-999/8000

  ...the first range...
  --THIS_STRING_SEPARATES
  Content-Type: application/pdf
  Content-Range: bytes 7000-7999/8000

  ...the second range
  --THIS_STRING_SEPARATES--

When multiple ranges are requested, a server MAY coalesce any of the
ranges that overlap, or that are separated by a gap that is smaller
than the overhead of sending multiple parts, regardless of the order
in which the corresponding byte-range-spec appeared in the received
Range header field.  Since the typical overhead between parts of a
multipart/byteranges payload is around 80 bytes, depending on the
selected representation's media type and the chosen boundary
parameter length, it can be less efficient to transfer many small
disjoint parts than it is to transfer the entire selected
representation.

A server MUST NOT generate a multipart response to a request for a
single range, since a client that does not request multiple parts
might not support multipart responses.  However, a server MAY
generate a multipart/byteranges payload with only a single body part
if multiple ranges were requested and only one range was found to be
satisfiable or only one range remained after coalescing.  A client
that cannot process a multipart/byteranges response MUST NOT generate
a request that asks for multiple ranges.

When a multipart response payload is generated, the server SHOULD
send the parts in the same order that the corresponding
byte-range-spec appeared in the received Range header field,

excluding those ranges that were deemed unsatisfiable or that were
coalesced into other ranges.  A client that receives a multipart
response MUST inspect the Content-Range header field present in each
body part in order to determine which range is contained in that body
part; a client cannot rely on receiving the same ranges that it
requested, nor the same order that it requested.

When a 206 response is generated, the server MUST generate the
following header fields, in addition to those required above, if the
field would have been sent in a 200 (OK) response to the same
request: Date, Cache-Control, ETag, Expires, Content-Location, and
Vary.

If a 206 is generated in response to a request with an If-Range
header field, the sender SHOULD NOT generate other representation
header fields beyond those required above, because the client is
understood to already have a prior response containing those header
fields.  Otherwise, the sender MUST generate all of the
representation header fields that would have been sent in a 200 (OK)
response to the same request.

A 206 response is cacheable by default; i.e., unless otherwise
indicated by explicit cache controls (see Section 4.2.2 of
[RFC7234]).

4.2.  Content-Range

The "Content-Range" header field is sent in a single part 206
(Partial Content) response to indicate the partial range of the
selected representation enclosed as the message payload, sent in each
part of a multipart 206 response to indicate the range enclosed
within each body part, and sent in 416 (Range Not Satisfiable)
responses to provide information about the selected representation.

  Content-Range       = byte-content-range
                      / other-content-range

  byte-content-range  = bytes-unit SP
                        ( byte-range-resp / unsatisfied-range )

  byte-range-resp     = byte-range "/" ( complete-length / "*" )
  byte-range          = first-byte-pos "-" last-byte-pos
  unsatisfied-range   = "*/" complete-length

  complete-length     = 1*DIGIT

  other-content-range = other-range-unit SP other-range-resp
  other-range-resp    = *CHAR

If a 206 (Partial Content) response contains a Content-Range header
field with a range unit (Section 2) that the recipient does not
understand, the recipient MUST NOT attempt to recombine it with a
stored representation.  A proxy that receives such a message SHOULD
forward it downstream.

For byte ranges, a sender SHOULD indicate the complete length of the
representation from which the range has been extracted, unless the
complete length is unknown or difficult to determine.  An asterisk
character ("*") in place of the complete-length indicates that the
representation length was unknown when the header field was
generated.

The following example illustrates when the complete length of the
selected representation is known by the sender to be 1234 bytes:

  Content-Range: bytes 42-1233/1234

and this second example illustrates when the complete length is
unknown:

  Content-Range: bytes 42-1233/*

A Content-Range field value is invalid if it contains a
byte-range-resp that has a last-byte-pos value less than its
first-byte-pos value, or a complete-length value less than or equal
to its last-byte-pos value.  The recipient of an invalid
Content-Range MUST NOT attempt to recombine the received content with
a stored representation.

A server generating a 416 (Range Not Satisfiable) response to a
byte-range request SHOULD send a Content-Range header field with an
unsatisfied-range value, as in the following example:

  Content-Range: bytes */1234

The complete-length in a 416 response indicates the current length of
the selected representation.

The Content-Range header field has no meaning for status codes that
do not explicitly describe its semantic.  For this specification,
only the 206 (Partial Content) and 416 (Range Not Satisfiable) status
codes describe a meaning for Content-Range.

The following are examples of Content-Range values in which the
selected representation contains a total of 1234 bytes:

o  The first 500 bytes:

     Content-Range: bytes 0-499/1234

o  The second 500 bytes:

     Content-Range: bytes 500-999/1234

o  All except for the first 500 bytes:

     Content-Range: bytes 500-1233/1234

o  The last 500 bytes:

     Content-Range: bytes 734-1233/1234

4.3.  Combining Ranges

A response might transfer only a subrange of a representation if the
connection closed prematurely or if the request used one or more
Range specifications.  After several such transfers, a client might
have received several ranges of the same representation.  These
ranges can only be safely combined if they all have in common the
same strong validator (Section 2.1 of [RFC7232]).

A client that has received multiple partial responses to GET requests
on a target resource MAY combine those responses into a larger
continuous range if they share the same strong validator.

If the most recent response is an incomplete 200 (OK) response, then
the header fields of that response are used for any combined response
and replace those of the matching stored responses.

If the most recent response is a 206 (Partial Content) response and
at least one of the matching stored responses is a 200 (OK), then the
combined response header fields consist of the most recent 200
response's header fields.  If all of the matching stored responses
are 206 responses, then the stored response with the most recent
header fields is used as the source of header fields for the combined
response, except that the client MUST use other header fields
provided in the new response, aside from Content-Range, to replace
all instances of the corresponding header fields in the stored
response.

The combined response message body consists of the union of partial
content ranges in the new response and each of the selected
responses.  If the union consists of the entire range of the
representation, then the client MUST process the combined response as
if it were a complete 200 (OK) response, including a Content-Length
header field that reflects the complete length.  Otherwise, the
client MUST process the set of continuous ranges as one of the
following: an incomplete 200 (OK) response if the combined response
is a prefix of the representation, a single 206 (Partial Content)
response containing a multipart/byteranges body, or multiple 206
(Partial Content) responses, each with one continuous range that is
indicated by a Content-Range header field.

4.4.  416 Range Not Satisfiable

The 416 (Range Not Satisfiable) status code indicates that none of
the ranges in the request's Range header field (Section 3.1) overlap
the current extent of the selected resource or that the set of ranges
requested has been rejected due to invalid ranges or an excessive
request of small or overlapping ranges.

For byte ranges, failing to overlap the current extent means that the
first-byte-pos of all of the byte-range-spec values were greater than
the current length of the selected representation.  When this status
code is generated in response to a byte-range request, the sender
SHOULD generate a Content-Range header field specifying the current
length of the selected representation (Section 4.2).

For example:

  HTTP/1.1 416 Range Not Satisfiable
  Date: Fri, 20 Jan 2012 15:41:54 GMT
  Content-Range: bytes */47022

   Note: Because servers are free to ignore Range, many
   implementations will simply respond with the entire selected
   representation in a 200 (OK) response.  That is partly because
   most clients are prepared to receive a 200 (OK) to complete the
   task (albeit less efficiently) and partly because clients might
   not stop making an invalid partial request until they have
   received a complete representation.  Thus, clients cannot depend
   on receiving a 416 (Range Not Satisfiable) response even when it
   is most appropriate.
