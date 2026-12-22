# RFC 4861 §6.2.1 — MinRtrAdvInterval default value contradicts its own MUST upper bound

The minimum time allowed between sending unsolicited multicast Router Advertisements from the interface, in seconds.  MUST be no less than 3 seconds and no greater than .75 * MaxRtrAdvInterval.

Default: 0.33 * MaxRtrAdvInterval If MaxRtrAdvInterval >= 9 seconds; otherwise, the Default is MaxRtrAdvInterval.
