# CBOR Well-Formedness and Deterministic Encoding (Precision)

An encoder MUST produce only well-formed encoded data items.

A decoder MUST NOT return a decoded data item when it encounters input that is not a well-formed encoded CBOR data item.

The keys in every map MUST be sorted in the bytewise lexicographic order of their deterministic encodings.

Indefinite-length items MUST NOT appear.
