# Orchard — Object Storage Gateway Specification

Orchard is a multi-tenant gateway in front of an object store. This document
specifies the requirements for request admission, caching, replication,
retention, and access control.

## 1. Request admission

When a request arrives without a valid bearer token, the gateway shall reject
the request with 401.

When a request arrives during a scheduled maintenance window, the gateway shall
reject the request with 503.

When the tenant has exceeded its rate limit, the gateway shall reject the
request with 429.

When a request body exceeds 5 GiB, the gateway shall reject the request with
413.

## 2. Caching

When an object is smaller than 1 MiB and is not marked no-store by the tenant,
the gateway shall cache the object in the edge tier.

When an object is requested more than 10 times per minute and is not marked
no-store by the tenant, the gateway shall cache the object in the edge tier.

When an object is marked no-store by the tenant, the gateway shall not cache the
object in the edge tier.

When the edge tier is above 90 percent capacity, the gateway shall evict the
least-recently-used objects.

## 3. Replication

When an object is written by a tenant that is not on the single-region plan, the
gateway shall replicate the object to at least two regions.

When the tenant is on the single-region plan, the gateway shall not replicate
the object to a second region.

When a region is unreachable for more than 30 seconds, the gateway shall mark
the region degraded.

## 4. Retention and deletion

When a tenant issues a delete and the object is neither under a legal hold nor
within an unexpired retention period, the gateway shall remove the object within
24 hours.

When an object is under a legal hold or its retention period has not elapsed,
the gateway shall retain the object and shall not remove it.

## 5. Access control and audit

When a principal lacks the read capability, the gateway shall deny the read.

When a principal presents a valid signed URL, the gateway shall allow the read.

When any read is denied, the gateway shall record an audit entry.

When a read is served entirely from the edge cache and the read is not denied,
the gateway shall not record an audit entry.
