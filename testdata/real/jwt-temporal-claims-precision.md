# JWT Temporal and Audience Claim Validation (Precision)

The processing of the "exp" claim requires that the current date/time MUST be before the expiration date/time listed in the "exp" claim.

The processing of the "nbf" claim requires that the current date/time MUST be after or equal to the not-before date/time listed in the "nbf" claim.

Each principal intended to process the JWT MUST identify itself with a value in the audience claim.

If the principal processing the claim does not identify itself with a value in the "aud" claim when this claim is present, then the JWT MUST be rejected.
