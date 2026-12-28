-- +goose Up
-- Typed, scoped, versioned settings (ADR-0006).

-- What can be set: one row per key, with a JSON Schema for its value and a safe default.
CREATE TABLE definition (
    key             text        PRIMARY KEY CHECK (key ~ '^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$'),
    category        text        NOT NULL,
    description     text        NOT NULL,
    schema          jsonb       NOT NULL,
    default_value   jsonb       NOT NULL,
    scopes          text[]      NOT NULL CHECK (scopes <@ ARRAY['platform', 'merchant']::text[] AND cardinality(scopes) > 0),
    edit_permission text        NOT NULL,
    affects_money   boolean     NOT NULL DEFAULT false,
    created_at      timestamptz NOT NULL DEFAULT now()
);

-- What was set: every change is a new version; rows are never updated.
CREATE TABLE value (
    id             text        PRIMARY KEY,
    key            text        NOT NULL REFERENCES definition (key),
    scope          text        NOT NULL CHECK (scope IN ('platform', 'merchant')),
    scope_id       text        NOT NULL,
    version        integer     NOT NULL CHECK (version > 0),
    value          jsonb       NOT NULL,
    effective_from timestamptz NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    actor_type     text        NOT NULL,
    actor_id       text        NOT NULL,
    reason         text,
    UNIQUE (key, scope, scope_id, version),
    CHECK ((scope = 'platform') = (scope_id = 'platform'))
);

CREATE INDEX value_lookup ON value (key, scope, scope_id, effective_from DESC, version DESC);

-- +goose StatementBegin
CREATE FUNCTION reject_value_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'settings.value is append-only; set a new version instead' USING ERRCODE = 'insufficient_privilege';
END $$;
-- +goose StatementEnd
CREATE TRIGGER value_append_only BEFORE UPDATE OR DELETE OR TRUNCATE ON value
    FOR EACH STATEMENT EXECUTE FUNCTION reject_value_change();

-- +goose Down
DROP TABLE value;
DROP FUNCTION reject_value_change();
DROP TABLE definition;
