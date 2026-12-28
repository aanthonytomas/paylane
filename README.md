# Settlequill

A production-grade bills-and-subscriptions payment platform, built as an open portfolio project.
Merchants bill customers, customers pay, every money movement lands in a double-entry ledger,
and merchants receive signed webhooks. It runs publicly end to end on managed free tiers, at $0.

> Synthetic data only. Settlequill is a learning and showcase project, not a licensed payment processor.

## Live

| What | URL |
|---|---|
| API health | https://api.settlequill.anthonytomas.com/healthz |
| Status page (Upptime) | https://status.settlequill.anthonytomas.com |

The API runs on a free plan that sleeps when idle, so the first request after a quiet period
takes up to about a minute while it wakes.

## Why it exists

To show, in working code, how a payments backend stays correct when things fail:
no double charges on timeouts, a ledger that always balances, billing that never runs twice,
and events delivered at least once and processed exactly once, on infrastructure that sleeps.

## Architecture

```mermaid
flowchart LR
  U[Customer / Merchant] --> W[web · Next.js · Vercel]
  W --> C
  subgraph C[core · Go · Render]
    GW[gateway] --> PAY[payments]
    PAY --> FR[fraud]
    PAY --> LED[ledger]
    WH[webhooks]
    NO[notifications]
  end
  PAY -->|HTTP| ACQ[acquirer-sim · Vercel function]
  C <-->|HTTP| B[billing + reconciliation · Java · Render]
  C --> PG[(Neon Postgres)]
  B --> PG
  PG -. outbox .-> Q[Upstash QStash]
  Q -->|signed push| WH
  Q -->|signed push| NO
  Q -->|cron| B
```

| Part | Where | What it proves |
|---|---|---|
| core / gateway | Go, Render | API keys, rate limiting, request IDs |
| core / payments | Go | Idempotency keys, payment state machine, retries, circuit breaker |
| core / ledger | Go | Double-entry accounting, optimistic locking, sum-to-zero invariant |
| core / fraud | Go | Rules scoring under a 50 ms budget, fail-open vs fail-closed |
| core / webhooks | Go | Outbox, at-least-once delivery, HMAC signatures, replay |
| core / notifications | Go | Push consumers, dedupe, dead-letter queue, provider throttling |
| billing + reconciliation | Java (GraalVM native), Render | Renewals, proration, dunning, advisory locks, nightly matching |
| acquirer-sim | Vercel function | A deliberately unreliable card network on a separate host |
| web | Next.js, Vercel | Merchant dashboard, hosted checkout, docs, demo inbox |

Key decisions are recorded in [`docs/adr`](docs/adr):
- [modular monolith with extraction seams](docs/adr/0001-architecture.md)
- [managed free tiers and their quotas](docs/adr/0002-hosting.md)
- [only free-forever tools](docs/adr/0004-free-forever-tooling.md)
- [outbox + QStash instead of Kafka](docs/adr/0005-outbox-qstash.md)
- [database-backed, versioned settings registry](docs/adr/0006-settings-registry.md)
- [database roles, module isolation and migrations](docs/adr/0007-database-access.md)
- [identity: magic-link sign-in, sessions, roles and permissions](docs/adr/0008-identity.md)

The [design gap review](docs/design/gap-review.md) lists what the plan was missing and which phase fills each gap.

## Run locally

Requirements: Docker Desktop, Go 1.27+, Java 21, Node 22+.

```bash
cp .env.example .env
docker compose -f deploy/compose/docker-compose.yml --env-file .env up --build
curl localhost:8080/healthz      # core
open http://localhost:8025       # Mailpit inbox for local emails
```

## Repository layout

```
services/core/      Go: cmd/core (main), internal/<module>, internal/platform, migrations/<module>
services/billing/   Java 21 / Spring Boot 3, GraalVM native
web/                Next.js dashboard, checkout, docs, inbox, acquirer-sim API route
api/                OpenAPI spec and event schemas
render.yaml         Render blueprint (core; billing added in Phase 3)
deploy/             terraform (Neon, Cloudflare DNS; see deploy/terraform/README.md), docker compose
tests/              e2e (Playwright), load (k6), chaos, contract
docs/               ADRs, design docs, runbooks, case studies, diagrams
```

## Status

| Phase | Scope | State |
|---|---|---|
| 1 | Foundation: skeleton, CI, compose, core live | in progress |
| 2 | Payments, ledger, acquirer-sim | planned |
| 3 | Billing (Java) | planned |
| 4 | Outbox, QStash, webhooks, notifications | planned |
| 5 | Rate limiting, fraud, API keys, docs | planned |
| 6 | Web dashboard and checkout | planned |
| 7 | Load, chaos, SLOs, case studies | planned |
