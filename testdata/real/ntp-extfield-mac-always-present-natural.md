# NTP extension field: MAC 'always present' (RFC 5905 §7.5) vs 'not mandatory' (RFC 7822 §1)

In NTPv4, one or more extension fields can be inserted after the header and before the MAC, which is always present when an extension field is present.

However, a MAC is not mandatory after an extension field; an NTPv4 packet can include one or more extension fields without including a MAC.
