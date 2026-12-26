# ADR-0005: Transactional outbox + Upstash QStash for events

- Status: accepted (supersedes ADR-0003)
- Date: 2026-12-26

## Context
After a payment changes state, several things must happen: notify the customer, deliver the
merchant webhook, update billing, feed reconciliation. They must never be lost, never block the
payment, and tolerate consumers that are asleep (free tiers scale to zero).

## Options considered
1. **Kafka.** Ideal semantics, but there is no free-forever managed Kafka (ADR-0003).
2. **Redis Streams on Upstash.** Pull-based consumers poll constantly, which burns the command
   quota and keeps sleeping services awake.
3. **Postgres outbox + QStash push delivery.**

## Decision
Option 3.
1. A module writes its state change and an `outbox` row in the **same transaction**, so there is
   never a state change without its event, or an event without its state change.
2. A relay publishes unsent rows to QStash, triggered right after commit, plus a QStash cron sweep
   that catches anything missed if the process died after commit.
3. QStash POSTs each event to the consumer's endpoint. The consumer verifies the QStash signature,
   then records the event id in `processed_events` inside its own transaction. A duplicate
   delivery is acknowledged and skipped.
4. QStash retries with backoff; after the last retry the event lands in the dead-letter queue,
   which the admin UI shows with a replay button.
5. Events that must stay ordered (for example, all events for one payment) go through a QStash
   queue with parallelism 1, keyed by entity.

## Consequences
- At-least-once delivery with idempotent consumers: effectively exactly-once processing.
- Push delivery wakes sleeping services instead of requiring them to poll.
- The outbox table is the audit trail for "what did we tell the world, and when".
- QStash's daily message quota is budgeted in ADR-0002; the relay batches where it can.
