-- +goose Up
-- Passkey rules (ADR-0008). A stolen session must not be enough to add a passkey, so the first
-- one needs a recent email sign-in and later changes need a passkey confirmation.
INSERT INTO definition (key, category, description, schema, default_value, scopes, edit_permission) VALUES
('auth.passkey.fresh_sign_in_minutes', 'sign-in',
 'Adding a first passkey needs an email sign-in this recent. Later passkey changes need confirmation with an existing passkey.',
 '{"type":"integer","minimum":5,"maximum":60}', '15', '{platform}', 'settings.platform.edit'),
('auth.passkey.max_per_account', 'sign-in',
 'Most passkeys one person can register.',
 '{"type":"integer","minimum":1,"maximum":20}', '10', '{platform}', 'settings.platform.edit');

-- +goose Down
DELETE FROM definition WHERE key IN ('auth.passkey.fresh_sign_in_minutes', 'auth.passkey.max_per_account');
