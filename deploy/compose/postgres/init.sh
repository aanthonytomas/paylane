#!/bin/sh
# One schema and one least-privilege role per module (same layout as Neon in production).
# Each role can only use its own schema.
# The password comes from the environment (SERVICE_DB_PASSWORD); nothing secret lives in git.
set -eu
: "${SERVICE_DB_PASSWORD:?SERVICE_DB_PASSWORD is required}"

for svc in gateway payments ledger fraud webhooks notifications billing reconciliation; do
  psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" \
    -v svc="$svc" -v pw="$SERVICE_DB_PASSWORD" <<'SQL'
SELECT format('CREATE ROLE %I LOGIN PASSWORD %L', :'svc', :'pw')
WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = :'svc') \gexec
SELECT format('CREATE SCHEMA IF NOT EXISTS %I AUTHORIZATION %I', :'svc', :'svc') \gexec
SELECT format('REVOKE ALL ON SCHEMA %I FROM PUBLIC', :'svc') \gexec
SELECT format('ALTER ROLE %I SET search_path = %I', :'svc', :'svc') \gexec
SQL
done
psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "REVOKE CREATE ON SCHEMA public FROM PUBLIC;"
