# ADR-0001: Modular monolith (Go core) plus a separate billing service (Java)

- Status: accepted (revised 2026-12-26 for managed free hosting)
- Date: 2026-12-26

## Context
Settlequill must show correctness under partial failure: a card network that times out, a process
that dies mid-request, an event delivered twice. It also has to run on managed free tiers, which
give very few always-on service slots (see ADR-0002).

## Options considered
1. **One microservice per capability (about nine services).** The textbook shape, but free hosts
   cannot run nine always-on services, and most of the complexity would be deployment, not design.
2. **A plain monolith.** Fits anywhere, but hides boundaries and network failure.
3. **A modular monolith with extraction seams, plus genuinely separate processes where a network
   boundary is part of the lesson.**

## Decision
Option 3.
- **core (Go)** runs the gateway, payments, ledger, fraud, webhooks and notifications modules in
  one process. Rules: each module owns its own Postgres schema and role, no module reads another's
  tables, and modules talk only through Go interfaces (synchronous) or outbox events
  (asynchronous). Extracting a module later means moving a package and swapping an interface for
  an HTTP client; no other module changes.
- **billing (Java)** is a separate service (its own Render free web service), so core ↔ billing is a real network
  boundary with timeouts, retries and idempotency.
- **acquirer-sim** runs on a third host (a Vercel function), so the card network is a real remote
  dependency that can be made slow or flaky on demand.

## Consequences
- Two backend deployables to run instead of nine; fits the free tiers.
- Module boundaries are enforced by convention plus an architecture test (no cross-module imports
  of internal packages, no cross-schema SQL).
- Network-failure handling is demonstrated on the boundaries that matter: acquirer and billing.
