# JSON Encoding and BOM Requirements (RFC 8259)

JSON text exchanged between systems that are not part of a closed ecosystem MUST be encoded using UTF-8 [RFC3629].

Implementations MUST NOT add a byte order mark (U+FEFF) to the beginning of a networked-transmitted JSON text.

In the interests of interoperability, implementations that parse JSON texts MAY ignore the presence of a byte order mark rather than treating it as an error.

A JSON value MUST be an object, array, number, or string, or one of the following three literal names: false, null, true.

The literal names MUST be lowercase.
