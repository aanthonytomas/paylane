-- +goose Up
-- Append-only record of who changed what. Modules write rows in the same transaction as the
-- change itself, so a change without its audit row (or the reverse) cannot exist.
CREATE TABLE event (
    id          text        PRIMARY KEY,
    occurred_at timestamptz NOT NULL DEFAULT now(),
    actor_type  text        NOT NULL CHECK (actor_type IN ('member', 'api_key', 'platform_admin', 'system')),
    actor_id    text        NOT NULL,
    merchant_id text,
    action      text        NOT NULL CHECK (action ~ '^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$'),
    target_type text        NOT NULL,
    target_id   text        NOT NULL,
    before      jsonb,
    after       jsonb,
    reason      text,
    request_id  text
);

CREATE INDEX event_merchant_time ON event (merchant_id, occurred_at DESC, id DESC);
CREATE INDEX event_target_time ON event (target_type, target_id, occurred_at DESC, id DESC);

-- The table owner (audit) may only read and insert too: rows can never change or disappear.
-- +goose StatementBegin
CREATE FUNCTION reject_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'audit.event is append-only' USING ERRCODE = 'insufficient_privilege';
END $$;
-- +goose StatementEnd
CREATE TRIGGER event_append_only BEFORE UPDATE OR DELETE OR TRUNCATE ON event
    FOR EACH STATEMENT EXECUTE FUNCTION reject_change();

-- Every core module may append; none may read, update or delete.
GRANT USAGE ON SCHEMA audit TO gateway, identity, settings, payments, ledger, fraud, webhooks, notifications;
GRANT INSERT ON event TO gateway, identity, settings, payments, ledger, fraud, webhooks, notifications;

-- +goose Down
DROP TABLE event;
DROP FUNCTION reject_change();
