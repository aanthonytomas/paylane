-- Identity (ADR-0008): people, businesses, roles, sign-in links and sessions.

-- +goose Up
CREATE TABLE account (
    id          text PRIMARY KEY,
    email       text NOT NULL UNIQUE CHECK (email = lower(email) AND email ~ '^[^@\s]+@[^@\s]+\.[^@\s]+$'),
    name        text NOT NULL DEFAULT '' CHECK (length(name) <= 100),
    created_at  timestamptz NOT NULL DEFAULT now(),
    disabled_at timestamptz
);

CREATE TABLE merchant (
    id         text PRIMARY KEY,
    name       text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 100),
    kind       text NOT NULL DEFAULT 'standard' CHECK (kind IN ('standard', 'sandbox')),
    -- Demo sandboxes expire; real businesses never do.
    expires_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((kind = 'sandbox') = (expires_at IS NOT NULL))
);

CREATE TABLE permission (
    key         text PRIMARY KEY CHECK (key ~ '^[a-z_]+(\.[a-z_]+)+$'),
    scope       text NOT NULL CHECK (scope IN ('merchant', 'platform')),
    description text NOT NULL
);

CREATE TABLE role (
    id          text PRIMARY KEY,
    -- NULL for built-in roles; set for a merchant's custom roles.
    merchant_id text REFERENCES merchant (id) ON DELETE CASCADE,
    scope       text NOT NULL CHECK (scope IN ('merchant', 'platform')),
    key         text NOT NULL CHECK (key ~ '^[a-z][a-z0-9_]{1,39}$'),
    name        text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 60),
    description text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    CHECK (merchant_id IS NULL OR scope = 'merchant')
);
CREATE UNIQUE INDEX role_key ON role (coalesce(merchant_id, ''), key);

CREATE TABLE role_permission (
    role_id        text NOT NULL REFERENCES role (id) ON DELETE CASCADE,
    permission_key text NOT NULL REFERENCES permission (key),
    PRIMARY KEY (role_id, permission_key)
);

CREATE TABLE membership (
    account_id  text NOT NULL REFERENCES account (id) ON DELETE CASCADE,
    merchant_id text NOT NULL REFERENCES merchant (id) ON DELETE CASCADE,
    role_id     text NOT NULL REFERENCES role (id),
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, merchant_id)
);
CREATE INDEX membership_merchant ON membership (merchant_id);

CREATE TABLE platform_member (
    account_id text PRIMARY KEY REFERENCES account (id) ON DELETE CASCADE,
    role_id    text NOT NULL REFERENCES role (id),
    created_at timestamptz NOT NULL DEFAULT now()
);

-- A role, its permissions and where it is used must share a scope: a merchant role never
-- grants platform powers, and a custom role belongs to the merchant that uses it.
-- +goose StatementBegin
CREATE FUNCTION check_scope() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    r role;
BEGIN
    SELECT * INTO r FROM role WHERE id = NEW.role_id;
    IF TG_TABLE_NAME = 'role_permission' THEN
        IF (SELECT scope FROM permission WHERE key = NEW.permission_key) <> r.scope THEN
            RAISE EXCEPTION 'permission % does not fit % role %', NEW.permission_key, r.scope, r.key
                USING ERRCODE = 'check_violation';
        END IF;
    ELSIF TG_TABLE_NAME = 'membership' THEN
        IF r.scope <> 'merchant' OR (r.merchant_id IS NOT NULL AND r.merchant_id <> NEW.merchant_id) THEN
            RAISE EXCEPTION 'role % cannot be used in merchant %', r.key, NEW.merchant_id
                USING ERRCODE = 'check_violation';
        END IF;
    ELSIF TG_TABLE_NAME = 'platform_member' THEN
        IF r.scope <> 'platform' THEN
            RAISE EXCEPTION 'role % is not a platform role', r.key USING ERRCODE = 'check_violation';
        END IF;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER role_permission_scope BEFORE INSERT OR UPDATE ON role_permission
    FOR EACH ROW EXECUTE FUNCTION check_scope();
CREATE TRIGGER membership_scope BEFORE INSERT OR UPDATE ON membership
    FOR EACH ROW EXECUTE FUNCTION check_scope();
CREATE TRIGGER platform_member_scope BEFORE INSERT OR UPDATE ON platform_member
    FOR EACH ROW EXECUTE FUNCTION check_scope();

-- One-time sign-in and sign-up links. Only a hash of the token is stored. Every email sent
-- gets a row, including 'notice' emails to addresses without an account (they carry no
-- usable link), so the hourly limit also stops anyone flooding a stranger's inbox.
CREATE TABLE sign_in_token (
    id         text PRIMARY KEY,
    email      text NOT NULL,
    purpose    text NOT NULL CHECK (purpose IN ('sign_in', 'sign_up', 'notice')),
    token_hash bytea NOT NULL UNIQUE,
    payload    jsonb NOT NULL DEFAULT '{}',
    expires_at timestamptz NOT NULL,
    used_at    timestamptz,
    created_at timestamptz NOT NULL DEFAULT now()
);
-- Rate limiting counts recent requests per email.
CREATE INDEX sign_in_token_email ON sign_in_token (email, created_at DESC);

CREATE TABLE session (
    id           text PRIMARY KEY,
    account_id   text NOT NULL REFERENCES account (id) ON DELETE CASCADE,
    token_hash   bytea NOT NULL UNIQUE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    -- Set when the person proved a passkey in this session (required for admin routes).
    passkey_verified_at timestamptz,
    revoked_at   timestamptz,
    user_agent   text NOT NULL DEFAULT ''
);
CREATE INDEX session_account ON session (account_id) WHERE revoked_at IS NULL;

-- +goose Down
DROP TABLE session;
DROP TABLE sign_in_token;
DROP TABLE platform_member;
DROP TABLE membership;
DROP TABLE role_permission;
DROP TABLE role;
DROP TABLE permission;
DROP TABLE merchant;
DROP TABLE account;
DROP FUNCTION check_scope();
