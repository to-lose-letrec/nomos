# TLS 1.3 extension-in-wrong-message: MUST illegal_parameter (§4.2) vs MUST unsupported_extension (§6.2)

If an implementation receives an extension which it recognizes and which is not specified for the message in which it appears, it MUST abort the handshake with an "illegal_parameter" alert.

unsupported_extension:  Sent by endpoints receiving any handshake message containing an extension known to be prohibited for inclusion in the given handshake message, or including any extensions in a ServerHello or Certificate not first offered in the corresponding ClientHello or CertificateRequest.
