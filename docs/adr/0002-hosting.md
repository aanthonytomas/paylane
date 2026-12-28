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

| Component | Service |
| --- | --- |
| Web app, acquirer-sim | Vercel Hobby |
| core (Go) | Render free web service |
| billing (Java, native image) | Render free web service #2 |
| Postgres | Neon free |
| Queue and cron | Upstash QStash free |
| Telemetry and alerts | New Relic free plan (OpenTelemetry) |
| Errors | GlitchTip hosted free |
| Email | Brevo free plan |
| Status page | Upptime on GitHub Pages |

## Limits and budget (checked 2026-12-27)

Numbers come from each provider's pricing or limits page on that date. "Budget" is the most
Settlequill plans to use; the quota report alerts at 70% of each limit.

| Service | Limit | Budget and how it is kept |
| --- | --- | --- |
| Render | 750 instance-hours per workspace per month, shared by both services; all free services stop when used up. Sleep after 15 min idle, about 1 min to wake. 512 MB, 0.1 CPU. 5 GB outbound, 500 build minutes. | Upptime every 30 min keeps core awake about half the time (≈360 h). Billing wakes for hourly renewals (≈180 h). Total ≈540 h. No keep-alive pings beyond Upptime. |
| Neon | 1 GB storage per project; 100 CU-hours per project per month; scale to zero after 5 min; 6 h restore window; 5 GB egress per month, compute suspended if exceeded. | At 0.25 CU, 100 CU-hours is 400 active hours. `/healthz` never touches the database, so uptime checks don't wake it; `/readyz` does. Sandbox workspaces expire after 24 h to keep storage under 500 MB. |
| QStash | 1,000 messages per day, retries included; 10 active schedules; DLQ and logs kept 3 days; queue parallelism 2. | Schedules: outbox sweep every 15 min (96/day), renewals hourly (24), reconciliation and cleanup nightly (2). About 870/day left for events, enough for roughly 200 demo payments a day. A daily cap per sandbox is a setting. Failed events are copied to our own `dead_letter` table, because QStash keeps its DLQ only 3 days. |
| Vercel Hobby | 1M function invocations, 4 active-CPU hours, 100 GB transfer per month; 100 deploys per day; **personal, non-commercial use only**. | Settlequill is a non-commercial portfolio project. A business adopting it would self-host or use a paid plan; the README says so. |
| New Relic | 100 GB ingest per month, then ingest stops; 1 full user; 8+ days retention. | Traces sampled; health checks not traced. Expected well under 5 GB. |
| GlitchTip | 1,000 events per month, then throttled; 30 days retention. | Only unexpected errors are reported (not 4xx), with a sample rate that is a setting. |
| Brevo | 300 emails per day; "Sent with Brevo" footer on the free plan. | Only real sign-in emails leave the system. Customer emails in sandbox workspaces go to the in-app demo inbox. Sign-in emails per address per hour are capped by a setting. |
| GitHub | Actions free on standard runners for public repos; Pages 1 GB site, 100 GB/month soft bandwidth; scheduled workflows stop after 60 days without repository activity. | The status page is not commercial use. Repository activity continues through normal work; the runbook covers re-enabling schedules. |
| Cloudflare | 200 DNS records per zone. | 6 used by Settlequill. |
| SonarCloud | Free for public projects, no line limit; free plan analyzes main and PRs into main. | Matches our workflow. |

Not used, because they are not free forever: Render free Postgres (expires after 30 days) and the
Sonar 14-day trial.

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
