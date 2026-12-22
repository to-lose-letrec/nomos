# RFC 6298 §2-§5: Computing TCP Retransmission Timer (RTO algorithm + timer management)

2.  The Basic Algorithm

To compute the current RTO, a TCP sender maintains two state
variables, SRTT (smoothed round-trip time) and RTTVAR (round-trip
time variation).  In addition, we assume a clock granularity of G
seconds.

The rules governing the computation of SRTT, RTTVAR, and RTO are as
follows:

(2.1) Until a round-trip time (RTT) measurement has been made for a
      segment sent between the sender and receiver, the sender SHOULD
      set RTO <- 1 second, though the "backing off" on repeated
      retransmission discussed in (5.5) still applies.

      Note that the previous version of this document used an initial
      RTO of 3 seconds [PA00].  A TCP implementation MAY still use
      this value (or any other value > 1 second).  This change in the
      lower bound on the initial RTO is discussed in further detail
      in Appendix A.

(2.2) When the first RTT measurement R is made, the host MUST set

         SRTT <- R
         RTTVAR <- R/2
         RTO <- SRTT + max (G, K*RTTVAR)

      where K = 4.

(2.3) When a subsequent RTT measurement R' is made, a host MUST set

         RTTVAR <- (1 - beta) * RTTVAR + beta * |SRTT - R'|
         SRTT <- (1 - alpha) * SRTT + alpha * R'

      The value of SRTT used in the update to RTTVAR is its value
      before updating SRTT itself using the second assignment.  That
      is, updating RTTVAR and SRTT MUST be computed in the above
      order.

      The above SHOULD be computed using alpha=1/8 and beta=1/4 (as
      suggested in [JK88]).

      After the computation, a host MUST update
      RTO <- SRTT + max (G, K*RTTVAR)

(2.4) Whenever RTO is computed, if it is less than 1 second, then the
      RTO SHOULD be rounded up to 1 second.

      Traditionally, TCP implementations use coarse grain clocks to
      measure the RTT and trigger the RTO, which imposes a large
      minimum value on the RTO.  Research suggests that a large
      minimum RTO is needed to keep TCP conservative and avoid
      spurious retransmissions [AP99].  Therefore, this specification
      requires a large minimum RTO as a conservative approach, while

      at the same time acknowledging that at some future point,
      research may show that a smaller minimum RTO is acceptable or
      superior.

(2.5) A maximum value MAY be placed on RTO provided it is at least 60
      seconds.

3.  Taking RTT Samples

TCP MUST use Karn's algorithm [KP87] for taking RTT samples.  That
is, RTT samples MUST NOT be made using segments that were
retransmitted (and thus for which it is ambiguous whether the reply
was for the first instance of the packet or a later instance).  The
only case when TCP can safely take RTT samples from retransmitted
segments is when the TCP timestamp option [JBB92] is employed, since
the timestamp option removes the ambiguity regarding which instance
of the data segment triggered the acknowledgment.

Traditionally, TCP implementations have taken one RTT measurement at
a time (typically, once per RTT).  However, when using the timestamp
option, each ACK can be used as an RTT sample.  RFC 1323 [JBB92]
suggests that TCP connections utilizing large congestion windows
should take many RTT samples per window of data to avoid aliasing
effects in the estimated RTT.  A TCP implementation MUST take at
least one RTT measurement per RTT (unless that is not possible per
Karn's algorithm).

For fairly modest congestion window sizes, research suggests that
timing each segment does not lead to a better RTT estimator [AP99].
Additionally, when multiple samples are taken per RTT, the alpha and
beta defined in Section 2 may keep an inadequate RTT history.  A
method for changing these constants is currently an open research
question.

4.  Clock Granularity

There is no requirement for the clock granularity G used for
computing RTT measurements and the different state variables.
However, if the K*RTTVAR term in the RTO calculation equals zero, the
variance term MUST be rounded to G seconds (i.e., use the equation
given in step 2.3).

    RTO <- SRTT + max (G, K*RTTVAR)

Experience has shown that finer clock granularities (<= 100 msec)
perform somewhat better than coarser granularities.

Note that [Jac88] outlines several clever tricks that can be used to
obtain better precision from coarse granularity timers.  These
changes are widely implemented in current TCP implementations.

5.  Managing the RTO Timer

An implementation MUST manage the retransmission timer(s) in such a
way that a segment is never retransmitted too early, i.e., less than
one RTO after the previous transmission of that segment.

The following is the RECOMMENDED algorithm for managing the
retransmission timer:

(5.1) Every time a packet containing data is sent (including a
      retransmission), if the timer is not running, start it running
      so that it will expire after RTO seconds (for the current value
      of RTO).

(5.2) When all outstanding data has been acknowledged, turn off the
      retransmission timer.

(5.3) When an ACK is received that acknowledges new data, restart the
      retransmission timer so that it will expire after RTO seconds
      (for the current value of RTO).

When the retransmission timer expires, do the following:

(5.4) Retransmit the earliest segment that has not been acknowledged
      by the TCP receiver.

(5.5) The host MUST set RTO <- RTO * 2 ("back off the timer").  The
      maximum value discussed in (2.5) above may be used to provide
      an upper bound to this doubling operation.

(5.6) Start the retransmission timer, such that it expires after RTO
      seconds (for the value of RTO after the doubling operation
      outlined in 5.5).

(5.7) If the timer expires awaiting the ACK of a SYN segment and the
      TCP implementation is using an RTO less than 3 seconds, the RTO
      MUST be re-initialized to 3 seconds when data transmission
      begins (i.e., after the three-way handshake completes).

      This represents a change from the previous version of this
      document [PA00] and is discussed in Appendix A.

Note that after retransmitting, once a new RTT measurement is
obtained (which can only happen when new data has been sent and
acknowledged), the computations outlined in Section 2 are performed,
including the computation of RTO, which may result in "collapsing"
RTO back down after it has been subject to exponential back off (rule
5.5).

Note that a TCP implementation MAY clear SRTT and RTTVAR after
backing off the timer multiple times as it is likely that the current
SRTT and RTTVAR are bogus in this situation.  Once SRTT and RTTVAR
are cleared, they should be initialized with the next RTT sample
taken per (2.2) rather than using (2.3).
