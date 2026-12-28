-- +goose Up
-- Settings used by the platform, API and sign-in. Defaults are the only place these values
-- appear; code reads them through the registry. Money settings arrive with payments.
INSERT INTO definition (key, category, description, schema, default_value, scopes, edit_permission) VALUES
('settings.cache.ttl_seconds', 'platform',
 'How long a service may use cached settings before reloading them. Changes made through this service apply immediately.',
 '{"type":"integer","minimum":5,"maximum":3600}', '30', '{platform}', 'settings.platform.edit'),

('api.page_size.default', 'api',
 'Number of items a list endpoint returns when the request does not say.',
 '{"type":"integer","minimum":1,"maximum":100}', '20', '{platform}', 'settings.platform.edit'),
('api.page_size.max', 'api',
 'Largest page a list endpoint will return.',
 '{"type":"integer","minimum":10,"maximum":500}', '100', '{platform}', 'settings.platform.edit'),
('api.idempotency.retention_hours', 'api',
 'How long an Idempotency-Key is remembered. A retry within this window returns the original response.',
 '{"type":"integer","minimum":1,"maximum":720}', '24', '{platform}', 'settings.platform.edit'),

('auth.magic_link.ttl_minutes', 'sign-in',
 'How long a sign-in link stays valid.',
 '{"type":"integer","minimum":5,"maximum":60}', '15', '{platform}', 'settings.platform.edit'),
('auth.magic_link.max_per_hour', 'sign-in',
 'Sign-in emails one address can request per hour. Protects the daily email quota.',
 '{"type":"integer","minimum":1,"maximum":20}', '5', '{platform}', 'settings.platform.edit'),
('auth.session.idle_timeout_minutes', 'sign-in',
 'Sign a member out after this long without activity.',
 '{"type":"integer","minimum":15,"maximum":10080}', '720', '{platform,merchant}', 'settings.merchant.edit'),
('auth.session.max_age_days', 'sign-in',
 'Sign a member out after this many days even if they stay active.',
 '{"type":"integer","minimum":1,"maximum":90}', '30', '{platform,merchant}', 'settings.merchant.edit'),
('auth.admin_requires_passkey', 'sign-in',
 'Members with admin roles must confirm sign-in with a passkey.',
 '{"type":"boolean"}', 'true', '{platform}', 'settings.platform.edit'),

('demo.sandbox.ttl_hours', 'demo',
 'How long a visitor''s sandbox workspace lives before it is deleted.',
 '{"type":"integer","minimum":1,"maximum":168}', '24', '{platform}', 'settings.platform.edit'),
('demo.sandbox.daily_payment_cap', 'demo',
 'Payments one sandbox workspace can make per day. Protects the free event quota.',
 '{"type":"integer","minimum":1,"maximum":500}', '50', '{platform}', 'settings.platform.edit'),

('observability.error_sample_rate', 'operations',
 'Share of unexpected errors sent to error tracking (1 = all). Lower it if the monthly event cap is near.',
 '{"type":"number","minimum":0,"maximum":1}', '1', '{platform}', 'settings.platform.edit');

-- +goose Down
DELETE FROM definition WHERE key IN (
    'settings.cache.ttl_seconds', 'api.page_size.default', 'api.page_size.max', 'api.idempotency.retention_hours',
    'auth.magic_link.ttl_minutes', 'auth.magic_link.max_per_hour', 'auth.session.idle_timeout_minutes',
    'auth.session.max_age_days', 'auth.admin_requires_passkey', 'demo.sandbox.ttl_hours',
    'demo.sandbox.daily_payment_cap', 'observability.error_sample_rate');
