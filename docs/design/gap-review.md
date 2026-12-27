# Design gap review (before Phase 2)

Date: 2026-12-27. Reviewed: the project plan, ADR-0001 to ADR-0005, and the code on `main`.

Two rules shape everything below:

- **Values live in the database.** Fees, limits, schedules, thresholds, templates, branding and
  switches are data, not constants. Code only seeds safe defaults.
- **Admins can change behaviour.** Anything that reasonably differs per merchant or over time is a
  setting, with validation, an audit trail and, where customers are affected, a preview.

## Decisions taken

| Topic | Decision |
| --- | --- |
| Phase order | Screens stay in Phase 6. Settings, roles and audit are built API-first from Phase 2, so Phase 6 only adds screens on top. |
| Public demo | Each visitor gets a seeded sandbox workspace that expires after 24 hours; rate limited; nightly cleanup. |
| Sign-in | Email magic link (Brevo) plus optional passkeys; MFA required for admin roles. No stored passwords. |
| Money | PHP and USD from day one, minor units, a currencies table; per-merchant tax rates. No FX in v1. |

## Gaps and what fills them

### Who uses the system

| Gap | Resolution | Phase |
| --- | --- | --- |
| Actors are not modelled | Tenants (merchants), members, invitations; platform admin vs merchant admin | 2 |
| Permissions are fixed in code | Roles and permissions are tables; admins compose custom roles | 2 |
| No identity design | Magic link + passkeys for members, signed links for customers, test/live API keys | 2 |

### Money and the business model

| Gap | Resolution | Phase |
| --- | --- | --- |
| No settlement to merchants | Platform fee rules, payout schedules, settlement batches, payout reports | 2–4 |
| Money rules undefined | Currencies table, rounding policy, per-merchant tax rates | 2 |
| Invoice numbering | Gapless per-merchant sequence with configurable prefix | 3 |
| Thin pricing model | Products and immutable, versioned prices; trials, coupons, proration policy as a setting | 3 |
| No disputes | Dispute lifecycle with held/released/debited ledger entries; acquirer-sim raises disputes | 2–4 |
| No customer self-service | Portal: update payment method, pause or cancel, download invoices (API in 3, screens in 6) | 3, 6 |
| Payment methods | Saved methods for recurring, simulated 3-D Secure step, partial refunds, generic e-wallet | 2 |

### Configuration architecture

See [ADR-0006](../adr/0006-settings-registry.md) for the full design.

| Gap | Resolution |
| --- | --- |
| Settings are ad-hoc | Typed registry: key, JSON Schema, default, scope (platform → merchant → plan), editor role |
| History gets rewritten | Settings are versioned; each money operation records the rule versions it used |
| No accountability | Append-only audit log: actor, time, before, after, reason |
| Risky edits | Range validation, impact preview, required reason, optional four-eyes approval |
| Fast reads without Redis | In-process cache refreshed by Postgres `LISTEN/NOTIFY` on save |
| No operational switches | Kill switches and feature flags as settings (maintenance mode, pause acquirer, close signups) |
| Content in code | Email templates (versioned, previewable) and merchant branding with automatic contrast checks |

### Correctness and operations

| Gap | Resolution | Phase |
| --- | --- | --- |
| Idempotency is a slogan | Key scoped to merchant + endpoint, configurable retention, 422 on body mismatch | 2 |
| Reconciliation has no source | Acquirer-sim emits a daily settlement file; mismatches go to a work queue | 2–3 |
| Time handling | Merchant timezone, billing anchors in that zone, UTC storage, month-end and DST tests | 3 |
| API contract | RFC 9457 errors, cursor pagination, dated API versions pinned per merchant, per-key rate limits | 2 |
| Webhook endpoints | Per-endpoint event selection, secret rotation with overlap, delivery log, auto-disable + email | 4 |
| Secrets at rest | Envelope encryption for webhook secrets; secrets masked in logs | 4 |
| Demo abuse | Sandbox per visitor (above) | 6 |

### UX

| Gap | Resolution |
| --- | --- |
| No information architecture | Four surfaces with distinct jobs: public site and demo entry, merchant dashboard, customer checkout and portal, platform admin console |
| Cold starts | Warm the API on landing, honest "starting the server" state, queue the action; read-only banner when a quota runs out |
| First run | Short setup checklist; empty states say what to do next |
| Debugging for merchants | Payment timeline: every state change, ledger entry, webhook attempt and email for one payment in one place |
| Finding things | Search, saved filters, CSV export |
| Accessibility and locale | WCAG 2.2 AA; locale-aware currency and dates; plain words ("notifications", not "webhook config") |
| Generic look | Visual idea is double-entry balance, not parchment; full token plan reviewed against generic defaults before the first screen |
