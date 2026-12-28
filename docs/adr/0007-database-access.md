# ADR-0007: Database roles, module isolation and migrations

- Status: accepted
- Date: 2026-12-28

## Context
ADR-0001 says each module owns its schema and no module reads another's tables. In one Go
process that rule is easy to break by accident: one connection string can reach every table.
We also need a way to create roles and schemas in Neon, apply each module's migrations, and
keep secrets out of logs, on a free tier with no pre-deploy hook on Render.

## Decision

**Roles.**
- Every module is a `NOLOGIN` role that owns a schema of the same name (`payments`, `ledger`, …).
- Each deployable logs in as one login role: `core_app`, `billing_app`, `acquirer_app`.
- A login role is granted its modules `WITH INHERIT FALSE, SET TRUE`: it has no table privileges
  of its own and can only act through `SET ROLE`.
- `db.ModulePool` opens one small pool per module; every connection runs `SET ROLE <module>` and
  `SET search_path = <module>` when it opens. A query from the payments pool against
  `ledger.entries` fails with `insufficient_privilege`. This is tested against Postgres 18.
- Nobody but the owner can create objects in `public`.
- Deliberate cross-module grants are written in the owning module's migration (for example,
  every module may `INSERT` into `audit.event`, and none may read or change it).

**Login roles are created with SQL, not Neon's API or Terraform.** Neon adds roles created
through its API to `neon_superuser`, which can read all data and would undo the isolation.
`core bootstrap` creates login roles from `<LOGIN>_DB_PASSWORD` variables and rotates their
passwords on later runs. It sends a SCRAM-SHA-256 verifier, never the plain password, so the
password cannot appear in server logs or statement statistics. Neon is the exception: it passes
role changes to its control plane when the transaction commits and accepts only plain passwords,
so when bootstrap sees Neon (its `neon_superuser` role exists) it sends the plain password over the
same TLS connection and keeps it out of its own errors.
Neon still stores the password as SCRAM.

**The owner may act as module roles.** Neon's owner has `CREATEROLE` but is not a superuser.
Since Postgres 16 a role's creator gets only `ADMIN` over it, which is not enough to create a
schema the role owns, so bootstrap grants the owner membership in each module role. The owner
runs no application code; login roles keep `INHERIT FALSE`.

**Bootstrap** (`core bootstrap`, owner connection): creates module roles, schemas, login roles
and grants in one idempotent transaction. It runs from the `db-bootstrap` workflow against Neon
and as a one-shot Compose service locally, so both databases have the same layout.

**Migrations** (goose, SQL files embedded in each module) run when `core` starts, each as its
module's role, so tables are owned by the module. An advisory lock per module makes concurrent
starts safe. Render starts the new instance before stopping the old one, so every migration
must work with the previous release's code: add first, remove in a later release.

**What comes from the environment**: only what is needed to reach the database (`PORT`,
`LOG_LEVEL`, `DATABASE_URL`, and for bootstrap `DATABASE_OWNER_URL` plus login passwords).
Everything else is a setting in the database (ADR-0006).

**Health checks**: `/healthz` never touches the database, so uptime checks don't wake Neon;
`/readyz` pings it.

## Consequences
- Module boundaries are enforced by Postgres, not only by code review.
- One connection secret per deployable, rotated by re-running the workflow.
- Each module pool holds a few connections; with nine core modules at most about 20 connections
  are open, well inside Neon's limit.
- Migrations must be written expand-then-contract; a breaking change takes two releases.
