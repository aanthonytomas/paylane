# ADR-0004: Only free-forever tooling

- Status: accepted
- Date: 2026-12-26

## Context
Settlequill is a long-lived public showcase. If a tool's free trial or credits end, the live demo
breaks or starts costing money, possibly months after anyone is watching. Many SaaS "free" tiers
are trials, credits, or plans that shrink over time.

## Options considered
1. **Best-in-class SaaS on free tiers** (Sentry, UptimeRobot, Postman, managed Kafka).
   Polished, but terms can change and some are time-limited.
2. **Open-source, self-hosted equivalents, plus services that are free for public repos.**

## Decision
Option 2. A tool qualifies only if it is open source and self-hosted, or free with no trial and
no credit timer (for example GitHub Actions for public repos).

| Need | Choice | Instead of |
|---|---|---|
| Error tracking | GlitchTip hosted free plan (accepts Sentry SDKs) | Sentry trial |
| Metrics, logs, traces, alerts | New Relic free plan (OpenTelemetry) | Grafana Cloud (starts as a 14-day trial) |
| Uptime / status page | Upptime (GitHub Actions + Pages) | UptimeRobot, Better Stack |
| Email | Brevo free plan (300/day), plus an in-app demo inbox | Resend free (100/day) |
| Local email | Mailpit | - |
| API collections | Bruno (collections in git) | Postman |
| Secret scanning | gitleaks CLI | gitleaks GitHub Action (org license) |
| Event delivery | Upstash QStash free plan | Managed Kafka (no free tier) |

## Consequences
- Free plans can still change terms; every provider sits behind an adapter and the runbook lists
  a replacement for each (ADR-0002).
- Because GlitchTip uses the Sentry SDK protocol, moving to Sentry later is a DSN change.
- Upptime checks from GitHub's runners, outside every host we use, so any outage is reported.
