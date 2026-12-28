package identity

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aanthonytomas/settlequill/services/core/internal/platform/actor"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/problem"
)

// touchEvery limits how often last_seen_at is written: once per five minutes is enough for
// idle timeouts measured in hours, and it saves a database write on almost every request.
const touchEvery = 5 * time.Minute

// Unwrap lets errors.As find the problem inside a RateLimited error.
func (r *RateLimited) Unwrap() error { return r.Problem }

func errSignedOut() error {
	return problem.Unauthenticated("Your session ended or you are not signed in. Sign in again.")
}

// Principal is the signed-in person behind a request.
type Principal struct {
	Account Account
	Session Session
}

type principalKey struct{}

// PrincipalFrom returns the signed-in person for a request handled by one of the Require
// middlewares.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

// authenticate finds the live, unexpired session for a raw cookie token.
func (s *Service) authenticate(ctx context.Context, raw string) (Principal, error) {
	var p Principal
	if raw == "" || len(raw) > 100 {
		return p, errSignedOut()
	}
	err := s.pool.QueryRow(ctx, `
		SELECT s.id, s.account_id, s.created_at, s.last_seen_at, s.expires_at, s.passkey_verified_at,
		       a.email, a.name, a.created_at
		FROM session s JOIN account a ON a.id = s.account_id
		WHERE s.token_hash = $1 AND s.revoked_at IS NULL AND a.disabled_at IS NULL`, hashToken(raw)).
		Scan(&p.Session.ID, &p.Session.AccountID, &p.Session.CreatedAt, &p.Session.LastSeenAt, &p.Session.ExpiresAt,
			&p.Session.PasskeyVerifiedAt, &p.Account.Email, &p.Account.Name, &p.Account.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, errSignedOut()
	} else if err != nil {
		return p, err
	}
	p.Account.ID = p.Session.AccountID
	if !p.Session.ExpiresAt.After(s.now()) {
		return p, errSignedOut()
	}
	return p, nil
}

// keepAlive ends sessions idle longer than merchantID's timeout ("" for the platform value)
// and records activity for the rest.
func (s *Service) keepAlive(ctx context.Context, p *Principal, merchantID string) error {
	idle, _, err := s.settings.Int(ctx, "auth.session.idle_timeout_minutes", merchantID)
	if err != nil {
		return err
	}
	now := s.now()
	if now.Sub(p.Session.LastSeenAt) > time.Duration(idle)*time.Minute {
		return errSignedOut()
	}
	if now.Sub(p.Session.LastSeenAt) > touchEvery {
		if _, err := s.pool.Exec(ctx, "UPDATE session SET last_seen_at = now() WHERE id = $1", p.Session.ID); err != nil {
			return err
		}
		p.Session.LastSeenAt = now
	}
	return nil
}

// SignOut revokes the session.
func (s *Service) SignOut(ctx context.Context, sessionID string) error {
	_, err := s.pool.Exec(ctx, "UPDATE session SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL", sessionID)
	return err
}

// Memberships lists the merchants an account belongs to, oldest first. Expired sandboxes are
// left out.
func (s *Service) Memberships(ctx context.Context, accountID string) ([]Membership, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT m.merchant_id, mer.name, mer.kind, r.key, r.name
		FROM membership m
		JOIN merchant mer ON mer.id = m.merchant_id
		JOIN role r ON r.id = m.role_id
		WHERE m.account_id = $1 AND (mer.expires_at IS NULL OR mer.expires_at > now())
		ORDER BY m.created_at`, accountID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Membership, error) {
		var m Membership
		err := r.Scan(&m.MerchantID, &m.MerchantName, &m.MerchantKind, &m.RoleKey, &m.RoleName)
		return m, err
	})
}

// PlatformRole returns the account's platform role key and its permissions, or "" if none.
func (s *Service) PlatformRole(ctx context.Context, accountID string) (string, []string, error) {
	var key string
	var perms []string
	err := s.pool.QueryRow(ctx, `
		SELECT r.key, coalesce(array_agg(rp.permission_key ORDER BY rp.permission_key)
		                       FILTER (WHERE rp.permission_key IS NOT NULL), '{}')
		FROM platform_member pm
		JOIN role r ON r.id = pm.role_id
		LEFT JOIN role_permission rp ON rp.role_id = pm.role_id
		WHERE pm.account_id = $1
		GROUP BY r.key`, accountID).Scan(&key, &perms)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, nil
	}
	return key, perms, err
}

// memberActor resolves which merchant the request acts for and the account's permissions
// there. requested may be empty when the account belongs to exactly one merchant.
func (s *Service) memberActor(ctx context.Context, accountID, requested string) (actor.Actor, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT m.merchant_id, coalesce(array_agg(rp.permission_key ORDER BY rp.permission_key)
		                               FILTER (WHERE rp.permission_key IS NOT NULL), '{}')
		FROM membership m
		JOIN merchant mer ON mer.id = m.merchant_id
		LEFT JOIN role_permission rp ON rp.role_id = m.role_id
		WHERE m.account_id = $1 AND ($2 = '' OR m.merchant_id = $2)
		  AND (mer.expires_at IS NULL OR mer.expires_at > now())
		GROUP BY m.merchant_id
		LIMIT 2`, accountID, requested)
	if err != nil {
		return actor.Actor{}, err
	}
	type row struct {
		merchant string
		perms    []string
	}
	found, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		err := r.Scan(&x.merchant, &x.perms)
		return x, err
	})
	if err != nil {
		return actor.Actor{}, err
	}
	switch {
	case len(found) == 1:
		return actor.Actor{Type: actor.Member, ID: accountID, MerchantID: found[0].merchant, Permissions: found[0].perms}, nil
	case len(found) > 1:
		return actor.Actor{}, problem.New(http.StatusBadRequest, "merchant_required", "Choose a business",
			"You belong to more than one business. Send its ID in the "+MerchantHeader+" header.")
	case requested != "":
		// Same answer whether the merchant does not exist or the account is not in it.
		return actor.Actor{}, problem.Forbidden("You are not a member of that business.")
	default:
		return actor.Actor{}, problem.Forbidden("You do not belong to any business yet.")
	}
}
