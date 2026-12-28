-- Passkeys (ADR-0008): WebAuthn credentials, and the short-lived state of each passkey prompt.

-- +goose Up
CREATE TABLE passkey (
    id            text PRIMARY KEY,
    account_id    text NOT NULL REFERENCES account (id) ON DELETE CASCADE,
    credential_id bytea NOT NULL UNIQUE,
    name          text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 60),
    -- The WebAuthn library's credential record (public key, flags, sign count), stored whole so
    -- fields added by library upgrades are kept.
    credential    jsonb NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_used_at  timestamptz
);
CREATE INDEX passkey_account ON passkey (account_id, created_at);

-- One row per passkey prompt shown in a browser. The browser has a few minutes to answer, and
-- each row can be answered once: it is deleted when the answer arrives.
CREATE TABLE passkey_ceremony (
    id         text PRIMARY KEY,
    purpose    text NOT NULL CHECK (purpose IN ('register', 'sign_in', 'confirm')),
    -- Known for register and confirm; a passkey sign-in learns who it is from the answer.
    account_id text REFERENCES account (id) ON DELETE CASCADE,
    session    jsonb NOT NULL,
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((purpose = 'sign_in') = (account_id IS NULL))
);
CREATE INDEX passkey_ceremony_expires ON passkey_ceremony (expires_at);

-- +goose Down
DROP TABLE passkey_ceremony;
DROP TABLE passkey;
