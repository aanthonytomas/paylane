-- Built-in permissions and roles. Merchants compose custom roles from the same permissions;
-- later modules add their permissions in their own migrations.

-- +goose Up
INSERT INTO permission (key, scope, description) VALUES
    ('settings.view',          'merchant', 'See this business''s settings'),
    ('settings.merchant.edit', 'merchant', 'Change this business''s settings'),
    ('members.manage',         'merchant', 'Invite and remove team members and change their roles'),
    ('roles.manage',           'merchant', 'Create and edit custom roles'),
    ('api_keys.manage',        'merchant', 'Create and revoke API keys'),
    ('audit.read',             'merchant', 'See this business''s activity log'),
    ('payments.read',          'merchant', 'See payments and refunds'),
    ('payments.create',        'merchant', 'Take payments'),
    ('refunds.create',         'merchant', 'Refund payments'),
    ('customers.read',         'merchant', 'See customers'),
    ('customers.write',        'merchant', 'Add and edit customers'),
    ('billing.manage',         'merchant', 'Manage products, prices, coupons and subscriptions'),
    ('webhooks.manage',        'merchant', 'Manage webhook endpoints and replay deliveries'),
    ('settings.platform.edit',     'platform', 'Change platform-wide settings'),
    ('platform.settings.view',     'platform', 'See platform-wide settings'),
    ('platform.merchants.read',    'platform', 'See every business on the platform'),
    ('platform.merchants.manage',  'platform', 'Suspend and restore businesses'),
    ('platform.admins.manage',     'platform', 'Add and remove platform admins'),
    ('platform.audit.read',        'platform', 'See the activity log of every business'),
    ('platform.fraud.review',      'platform', 'Review payments held by fraud checks');

INSERT INTO role (id, scope, key, name, description) VALUES
    ('rol_owner',            'merchant', 'owner',            'Owner',            'Everything, including team and roles. Every business keeps at least one owner.'),
    ('rol_admin',            'merchant', 'admin',            'Admin',            'Everything an owner can do.'),
    ('rol_developer',        'merchant', 'developer',        'Developer',        'API keys, webhooks and read access for building an integration.'),
    ('rol_finance',          'merchant', 'finance',          'Finance',          'Payments, refunds, billing and the activity log.'),
    ('rol_viewer',           'merchant', 'viewer',           'Viewer',           'Read-only access to payments, customers and settings.'),
    ('rol_platform_owner',   'platform', 'platform_owner',   'Platform owner',   'Runs Settlequill: every platform permission.'),
    ('rol_platform_support', 'platform', 'platform_support', 'Platform support', 'Looks up businesses and their activity to help them.');

INSERT INTO role_permission (role_id, permission_key)
SELECT r.id, p.key FROM role r JOIN permission p ON p.scope = r.scope
WHERE r.id IN ('rol_owner', 'rol_admin', 'rol_platform_owner');

INSERT INTO role_permission (role_id, permission_key) VALUES
    ('rol_developer', 'settings.view'), ('rol_developer', 'api_keys.manage'),
    ('rol_developer', 'webhooks.manage'), ('rol_developer', 'payments.read'),
    ('rol_developer', 'customers.read'), ('rol_developer', 'audit.read'),
    ('rol_finance', 'settings.view'), ('rol_finance', 'payments.read'),
    ('rol_finance', 'refunds.create'), ('rol_finance', 'customers.read'),
    ('rol_finance', 'billing.manage'), ('rol_finance', 'audit.read'),
    ('rol_viewer', 'settings.view'), ('rol_viewer', 'payments.read'), ('rol_viewer', 'customers.read'),
    ('rol_platform_support', 'platform.settings.view'), ('rol_platform_support', 'platform.merchants.read'),
    ('rol_platform_support', 'platform.audit.read');

-- +goose Down
DELETE FROM role_permission WHERE role_id IN (SELECT id FROM role WHERE merchant_id IS NULL);
DELETE FROM role WHERE merchant_id IS NULL;
DELETE FROM permission WHERE key IN (
    'settings.view', 'settings.merchant.edit', 'members.manage', 'roles.manage', 'api_keys.manage',
    'audit.read', 'payments.read', 'payments.create', 'refunds.create', 'customers.read',
    'customers.write', 'billing.manage', 'webhooks.manage', 'settings.platform.edit',
    'platform.settings.view', 'platform.merchants.read', 'platform.merchants.manage',
    'platform.admins.manage', 'platform.audit.read', 'platform.fraud.review');
