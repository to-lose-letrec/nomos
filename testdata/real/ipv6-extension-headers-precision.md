# IPv6 Extension Header & MTU Requirements (RFC 8200) — Precision

The Hop-by-Hop Options header, when present, must immediately follow the IPv6 header.

IPv6 nodes must accept and attempt to process extension headers in any order and occurring any number of times in the same packet, except for the Hop-by-Hop Options header, which is restricted to appear immediately after an IPv6 header only.

Extension headers must be processed strictly in the order they appear in the packet; a receiver must not, for example, scan through a packet looking for a particular kind of extension header and process that header prior to processing all preceding ones.

IPv6 requires that every link in the Internet have an MTU of 1280 octets or greater.

A node must be able to accept a fragmented packet that, after reassembly, is as large as 1500 octets.
