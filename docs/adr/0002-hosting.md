# ADR-0002: Managed free tiers only

- Status: accepted (supersedes the earlier Oracle Cloud VM decision)
- Date: 2026-12-26

## Context
The live demo must be public end to end, cost $0 indefinitely, need no payment card, and require
no servers to administer. Every service must be free with no trial or credit timer (ADR-0004).

## Options considered
1. **AWS (ECS/EKS, RDS, MSK, ElastiCache).** The realistic production target; far above $0, and
   free credits expire.
2. **One free VM (Oracle Always Free) running everything.** Plenty of memory, but needs a card,
   servers to administer, and idle VMs can be reclaimed.
3. **Composed managed free tiers.**

## Decision
Option 3:

| Component | Service | Limit we budget against (confirm at sign-up) |
|---|---|---|
| Web app, acquirer-sim | Vercel Hobby | Function invocations, bandwidth |
| core (Go) | Render free web service | Sleeps when idle; monthly instance-hours |
| billing (Java, native image) | Render free web service #2 | Shares the workspace's monthly instance-hours |
| Postgres | Neon free | Storage cap; compute scales to zero |
| Queue and cron | Upstash QStash free | Daily message quota |
| Telemetry and alerts | New Relic free plan (OpenTelemetry) | 100 GB ingest per month, 1 full user |
| Errors | GlitchTip hosted free | Monthly event cap |
| Email | Brevo free plan | 300 emails per day |
| Status page | Upptime on GitHub Pages | Free for public repos |

The exact numbers are filled in during Phase 1 from each provider's current pricing page, next to
our expected usage, so the budget is explicit.

The AWS architecture is documented in `docs/diagrams` as the target at real scale.

## Findings during sign-up (2026-12-26)
- **Koyeb** is closed to new accounts ("Koyeb is joining Mistral"), so billing runs as a second
  Render free web service. Free services sleep when idle and consume no instance-hours while
  asleep, so neither service is kept warm; Upptime checks every 30 minutes, not every 5.
- **Upstash Redis** allows one free database per account, already used by another project, and
  deletes free databases after 14 days without activity. Settlequill does not use Redis: idempotency
  keys are stored in Postgres (durable, which suits payments), billing uses Postgres advisory
  locks, and the rate limiter is in memory behind an interface (core runs as one instance).

## Findings during setup (2026-12-27)
- **Email sending domain** is `mail.settlequill.anthonytomas.com`, not the apex. The apex already
  sends through another provider for a different site, and Brevo asks that a sending domain not be
  shared. `settlequill.anthonytomas.com` itself will be a CNAME to Vercel, and a CNAME cannot sit
  beside Brevo's verification TXT record. The verification code, DKIM (two CNAMEs) and DMARC (`p=none`
  while warming up) are on the subdomain; Brevo reports the domain as authenticated.
- **Upptime runs without a personal access token.** Its workflows use the built-in
  `GITHUB_TOKEN` (repository default set to write). That token may not edit workflow files, so the
  template self-update step is removed and its daily workflow disabled; Upptime is upgraded by hand.
  This avoids storing a long-lived token with access to other repositories.

## Consequences
- **Cold starts.** Free services sleep. Go starts in about a second; billing is a GraalVM native
  image; the web app shows a "waking up" state; QStash retries cover a sleeping consumer.
- **Quotas are a design input.** Redis-light rate limiting, batched outbox publishing, and a
  scheduled quota report with alerts at 70% of every limit.
- **Provider risk.** A free tier can change its terms. Each provider sits behind an adapter
  (database URL, Redis client, queue client, mail sender), and the runbook lists the swap for each.
