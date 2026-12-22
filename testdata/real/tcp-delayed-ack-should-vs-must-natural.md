# RFC 1122: ACK every second full-sized segment — SHOULD in prose vs MUST in requirements summary

A TCP SHOULD implement a delayed ACK, but an ACK should not be excessively delayed; in particular, the delay MUST be less than 0.5 seconds, and in a stream of full-sized segments there SHOULD be an ACK for at least every second segment.

Every 2nd full-sized segment ACK'd                 |4.2.3.2 |x| | | | |
