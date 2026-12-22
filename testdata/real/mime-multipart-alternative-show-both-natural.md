# RFC 2046 §5.1.4 multipart/alternative: 'may show ... both' vs 'not automatically be shown multiple versions'

In the case where one of the alternatives is itself of type "multipart" and contains unrecognized sub-parts, the user agent may choose either to show that alternative, an earlier alternative, or both.

What is most critical, however, is that the user not automatically be shown multiple versions of the same data.
