# ADR-0008: Identity, sign-in and permissions

- Status: accepted
- Date: 2026-12-29

## Context
Settlequill needs to know who is acting on every request: a merchant's team member, a merchant's
server (API key), a platform admin or the system. The gap review (docs/design/gap-review.md) chose
email magic links plus optional passkeys, no stored passwords, MFA for admins, and roles and
permissions that live in the database so admins can compose their own.

## Decision
**Model** (schema `identity`):
- `account` is a person, identified by email. `merchant` is a business (tenant); demo sandboxes
  are merchants of kind `sandbox` with an expiry.
- `permission` rows are seeded by migrations, each scoped to `merchant` or `platform`.
- `role` rows are either built in (`merchant_id` null: owner, admin, developer, finance, viewer;
  platform_owner, platform_support) or custom roles a merchant creates. `role_permission` links
  them.
- `membership` gives an account one role in one merchant; `platform_member` gives an account a
  platform role. One person can belong to several merchants and also be a platform admin.

**Sign-up and sign-in** use one-time email links:
- The token is 32 random bytes; only its SHA-256 hash is stored. It expires after
  `auth.magic_link.ttl_minutes` and works once.
- The link opens the web app with the token in the URL fragment, which browsers never send to a
  server or put in a Referer. The page then POSTs the token to the API. Email security scanners
  that prefetch links therefore cannot use up the token.
- Requests always answer 202, whether or not the email has an account. An unknown email gets a
  "you don't have an account yet" message instead of a link, so the API never reveals who has an
  account.
- Each email may request `auth.magic_link.max_per_hour` links; more get 429.
- A sign-up link carries the business name. The account, merchant and owner membership are
  created only when the link is used, so unverified addresses never create rows.

**Sessions**: an opaque random token in an `HttpOnly`, `Secure` (browsers treat `http://localhost`
as secure too), `SameSite=Lax` cookie; only its
hash is stored. A session ends after `auth.session.max_age_days`, or after
`auth.session.idle_timeout_minutes` without use (the merchant's value when acting for a merchant).
`last_seen_at` is written at most every five minutes, not on every request, to save database
writes. Signing out revokes the row.

**Request forgery**: requests that change state with a session cookie must send
`Content-Type: application/json` (which forces a CORS preflight), and a present `Origin` header
must be the web app's origin.

**Acting for a merchant**: a member names the merchant in the `Settlequill-Merchant` header. It
may be omitted when the account belongs to exactly one merchant. Permissions come from the
membership's role and are loaded per request, so a role change applies at once.

**Platform admin routes** require a platform role, and a passkey-verified session while
`auth.admin_requires_passkey` is true.

**Passkeys** (WebAuthn, `go-webauthn`) are bound to the web app's host name. Every prompt
requires user verification (device PIN, fingerprint or face) and a discoverable credential, so
a passkey is two factors on its own and supports sign-in without typing an email. There are
three ceremonies: add a passkey, sign in with one (the new session starts passkey-verified), and
confirm the current session (step-up). Each prompt's state is a `passkey_ceremony` row that
lives five minutes and is deleted when answered, so an answer cannot be replayed; it is bound to
the account that opened it. Credentials are stored whole as JSON. A sign counter that goes
backwards is refused as a possible clone; synced passkeys report zero and never trip it.

A stolen session cookie must not be enough to get past the admin passkey check, so adding or
removing a passkey needs a passkey-verified session. The one exception is an account's first
passkey, which needs an email sign-in from the last `auth.passkey.fresh_sign_in_minutes`.
`auth.passkey.max_per_account` caps the list. Adding or removing a passkey is audited and
emailed to the person. Every rejected answer returns the same `passkey_failed` error; the reason
is logged only.

**The first platform owner**: on startup, the account named by `PLATFORM_OWNER_EMAIL` gets the
platform owner role, but only while nobody has a platform role. Later changes to the variable do
nothing, so it cannot be used to take over a running platform. Further platform roles are granted
through the admin API.

**Email** goes through a small `Mailer` interface: SMTP to Mailpit locally and to Brevo's SMTP
relay in production, always over STARTTLS; only a local test inbox may opt out with `?tls=off`,
and never with credentials. Without `SMTP_URL` the API refuses sign-in requests with 503 rather than
pretending to send. Message templates move to database rows with the notifications module
(Phase 4).

## Consequences
- No passwords to leak, reset or brute-force; email access is the root of trust, and passkeys
  add a second factor.
- Every permission check is a database lookup of role permissions; cheap at this scale, and it
  can be cached behind the same interface later.
- The web app and API share a registrable domain (anthonytomas.com), so `SameSite=Lax` cookies
  work across `settlequill.` and `api.settlequill.` without third-party cookies.
