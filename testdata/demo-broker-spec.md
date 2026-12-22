# Relay — Message Broker Specification

Relay is a multi-tenant message broker. This document specifies delivery,
batching, retention, and connection management requirements.

## 1. Batching

When a message is smaller than 256 KB and is not marked priority, the broker
shall batch the message with others before delivery.

When a message is marked priority, the broker shall not batch the message.

## 2. Acknowledgement and retention

When a consumer acknowledges a message, the broker shall delete the message from
the queue.

When a message is within its retention window, the broker shall retain the
message.

## 3. Connection management

When a consumer has been idle for more than 5 minutes, the broker shall
disconnect the consumer.

When a consumer has unacknowledged messages outstanding, the broker shall not
disconnect the consumer.
