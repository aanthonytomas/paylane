# ADR-0006: Database-backed, versioned settings registry

- Status: accepted
- Date: 2026-12-27

## Context
Settlequill's behaviour must be changeable by admins without a deploy: fees, tax rates, retry and
dunning schedules, fraud thresholds, payout schedules, rate limits, templates, branding and
operational switches. Two kinds of admin change them: the platform admin (defaults for everyone)
and merchant admins (their own business). Money is involved, so every change must be explainable
later: "which fee rule applied to this charge, and who set it?" Gaps that led here are listed in
[the gap review](../design/gap-review.md).

Constraints: no Redis (ADR-0002), services sleep when idle, and reads happen on every request.

## Options considered
1. **Environment variables and constants.** No admin control, needs a deploy, no history.
2. **One key/value table.** Admin-editable, but untyped, unvalidated, and history is overwritten.
3. **A typed, scoped, versioned registry with an audit log.**

## Decision
Option 3.

- **Definitions** (`settings.definition`): key, JSON Schema for the value, default, allowed scopes,
  the permission needed to edit, whether it affects money, and a human description used to
  generate the admin form.
- **Values** (`settings.value`): one row per (key, scope, scope id, version), with `effective_from`
  and the actor. Rows are never updated; a change inserts a new version.
- **Resolution**: plan → merchant → platform → definition default. The resolved value carries its
  version id.
- **Pinning**: operations that move money store the version ids of the rules they used (fee, tax,
  proration, retry policy), so later changes never rewrite history.
- **Audit**: every change writes `audit.event` (actor, action, before, after, reason, request id)
  in the same transaction. The table is append-only for the application role.
- **Guardrails**: values are validated against the schema server-side; money-affecting keys require
  a reason and return an impact preview (for example, how many active subscriptions change); a
  platform setting can require a second approver.
- **Reads**: each service keeps an in-memory snapshot, loaded at startup. A save updates the
  saving process's snapshot at once (write-through); other processes reload the whole snapshot
  when it is older than `settings.cache.ttl_seconds` (default 30). If a reload fails, the last good
  snapshot keeps serving and the next read retries. Scheduled values (`effective_from` in the
  future) are already in the snapshot and take effect on time without a reload.
- **Seeding**: defaults live in migrations, not in Go or Java constants.

The admin API ships in Phase 2. Screens are generated from the definitions in Phase 6.

## Consequences
- Admins change behaviour without a deploy, and every money outcome can be traced to a rule version.
- Adding a setting is a migration plus a definition row; the admin form comes from its schema.
- Slightly more work per feature: each tunable value needs a definition, a schema and tests for
  the resolution order.
- Another process sees a change within `settings.cache.ttl_seconds`; the process that saved it sees
  it immediately.

## Amendment (2026-12-28): TTL reload instead of LISTEN/NOTIFY
The first draft refreshed caches with Postgres `LISTEN/NOTIFY`. A `LISTEN` needs a connection held
open forever, which keeps Neon's compute from scaling to zero and would use about 90 of the 100
free compute-hours a month (ADR-0002). A write-through cache plus a TTL reload costs one small query
per process per TTL, and only while the process is awake and serving requests.
