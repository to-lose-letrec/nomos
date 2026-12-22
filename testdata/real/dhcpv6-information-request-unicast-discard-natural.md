# DHCPv6 (RFC 8415): server MUST discard unicast Information-request (§16) vs unicast Information-request allowed when Server Unicast option is configured (§18.4)

A server MUST discard any Solicit, Confirm, Rebind, or Information-request messages it receives with a Layer 3 unicast destination address.

For Request, Renew, Information-request, Release, and Decline messages, it is allowed only if the Server Unicast option is configured.
