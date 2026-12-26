# ADR-0003: Apache Kafka (KRaft) as the event backbone

- Status: superseded by [ADR-0005](0005-outbox-qstash.md). There is no free-forever managed Kafka,
  and self-hosting it needs a server (ADR-0002). Kept for the decision history.
- Date: 2026-12-26

## Context
Payment events must be durable, ordered per payment, replayable for new consumers and
reconciliation, and consumable by several independent services.

## Options considered
1. **Redis Streams.** Already in the stack, but weaker retention and replay semantics.
2. **NATS JetStream.** Light and simple, less common in payments teams.
3. **Redpanda.** Kafka-compatible and lighter, a vendor distribution.
4. **Apache Kafka in KRaft mode.** The industry standard, open source (Apache 2.0), no ZooKeeper.

## Decision
Apache Kafka, single broker in KRaft mode. Topics are keyed by payment or subscription id so
events for one entity stay ordered. Each topic has a dead-letter topic.

## Consequences
- About 1 to 1.5 GB of memory on the VM; fits the 24 GB budget.
- Single broker means replication factor 1 in the demo; production values are documented.
- Consumers commit offsets only after processing and dedupe by event id.
