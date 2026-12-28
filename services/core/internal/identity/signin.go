package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aanthonytomas/settlequill/services/core/internal/audit"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/actor"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/ids"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/mail"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/problem"
)

var emailRe = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

// RateLimited is returned when an email asked for too many links; RetryAfter says when the
// oldest request in the window stops counting.
type RateLimited struct {
	*problem.Problem
	RetryAfter time.Duration
}

func normalizeEmail(s string) (string, error) {
	e := strings.ToLower(strings.TrimSpace(s))
	if len(e) > 254 || !emailRe.MatchString(e) {
		return "", problem.Validation("Enter a valid email address.",
			problem.FieldError{Field: "email", Code: "invalid", Message: "Use an address like name@example.com."})
	}
	return e, nil
}

// RequestSignIn emails a sign-in link if email has an account, or a notice that it does not.
// The caller cannot tell which, so the API never reveals who has an account.
func (s *Service) RequestSignIn(ctx context.Context, email string) error {
	email, err := normalizeEmail(email)
	if err != nil {
		return err
	}
	return s.sendLink(ctx, email, func(tx pgx.Tx, hasAccount bool) (string, map[string]any, error) {
		if hasAccount {
			return "sign_in", nil, nil
		}
		return "notice", nil, nil
	})
}

// RequestSignUp emails a link that creates the account and business when used. An email that
// already has an account gets a sign-in link instead.
func (s *Service) RequestSignUp(ctx context.Context, email, businessName string) error {
	email, err := normalizeEmail(email)
	if err != nil {
		return err
	}
	name := strings.Join(strings.Fields(businessName), " ")
	if len(name) == 0 || len(name) > 100 {
		return problem.Validation("Enter your business name.",
			problem.FieldError{Field: "business_name", Code: "invalid", Message: "Use 1 to 100 characters."})
	}
	return s.sendLink(ctx, email, func(tx pgx.Tx, hasAccount bool) (string, map[string]any, error) {
		if hasAccount {
			return "sign_in", map[string]any{"existing": true}, nil
		}
		return "sign_up", map[string]any{"business_name": name}, nil
	})
}

func (s *Service) sendLink(ctx context.Context, email string, choose func(pgx.Tx, bool) (string, map[string]any, error)) error {
	if _, off := s.mailer.(mail.Disabled); off {
		return problem.Unavailable("Email sign-in is not set up on this server yet, so no link can be sent.")
	}
	ttl, _, err := s.settings.Int(ctx, "auth.magic_link.ttl_minutes", "")
	if err != nil {
		return err
	}
	limit, _, err := s.settings.Int(ctx, "auth.magic_link.max_per_hour", "")
	if err != nil {
		return err
	}

	var purpose, raw string
	var payload map[string]any
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Serialize requests for one email so the count below cannot be raced.
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext('sign_in:' || $1))", email); err != nil {
			return err
		}
		var recent int
		var oldest *time.Time
		if err := tx.QueryRow(ctx, `SELECT count(*), min(created_at) FROM sign_in_token
			WHERE email = $1 AND created_at > now() - interval '1 hour'`, email).Scan(&recent, &oldest); err != nil {
			return err
		}
		if recent >= limit {
			wait := time.Hour
			if oldest != nil {
				wait = time.Until(oldest.Add(time.Hour)).Round(time.Second)
			}
			return &RateLimited{
				Problem: problem.New(http.StatusTooManyRequests, "rate_limited", "Too many links requested",
					fmt.Sprintf("This email asked for %d links in the last hour. Use the newest one, or try again later.", recent)),
				RetryAfter: max(wait, time.Second),
			}
		}
		var hasAccount bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM account WHERE email = $1 AND disabled_at IS NULL)", email).Scan(&hasAccount); err != nil {
			return err
		}
		var err error
		if purpose, payload, err = choose(tx, hasAccount); err != nil {
			return err
		}
		var hash []byte
		raw, hash = newToken()
		body, _ := json.Marshal(payload)
		if payload == nil {
			body = []byte("{}")
		}
		_, err = tx.Exec(ctx, `INSERT INTO sign_in_token (id, email, purpose, token_hash, payload, expires_at)
			VALUES ($1, $2, $3, $4, $5, now() + make_interval(mins => $6))`,
			ids.New("sit"), email, purpose, hash, body, ttl)
		return err
	})
	if err != nil {
		return err
	}

	msg := s.message(email, purpose, raw, payload, ttl)
	if err := s.mailer.Send(ctx, msg); err != nil {
		s.log.Error("sign-in email failed", "purpose", purpose, "err", err)
		return problem.Unavailable("The email could not be sent. Try again in a minute.")
	}
	return nil
}

func (s *Service) message(email, purpose, raw string, payload map[string]any, ttl int) mail.Message {
	link := s.webOrigin + "/sign-in/verify#token=" + raw
	expiry := fmt.Sprintf("It works once and expires in %d minutes.", ttl)
	ignore := "If you did not ask for this, ignore this email. Nobody can sign in without the link."
	switch {
	case purpose == "sign_up":
		business, _ := payload["business_name"].(string)
		return mail.Message{To: email, Subject: "Finish creating " + business + " on Settlequill",
			Text: "Open this link to create " + business + " on Settlequill:\n\n" + link + "\n\n" + expiry + "\n\n" + ignore + "\n"}
	case purpose == "sign_in" && payload["existing"] == true:
		return mail.Message{To: email, Subject: "You already have a Settlequill account",
			Text: "You tried to sign up, but this email already has an account. Open this link to sign in:\n\n" +
				link + "\n\n" + expiry + "\n\n" + ignore + "\n"}
	case purpose == "sign_in":
		return mail.Message{To: email, Subject: "Your Settlequill sign-in link",
			Text: "Open this link to sign in to Settlequill:\n\n" + link + "\n\n" + expiry + "\n\n" + ignore + "\n"}
	default:
		return mail.Message{To: email, Subject: "Sign-in attempt on Settlequill",
			Text: "Someone asked to sign in to Settlequill with this email address, but it has no account.\n\n" +
				"To create one, go to " + s.webOrigin + "/sign-up\n\nIf it was not you, ignore this email.\n"}
	}
}

// errLinkInvalid covers every unusable link the same way, so it reveals nothing.
func errLinkInvalid(ttl int) error {
	return problem.New(http.StatusBadRequest, "link_invalid", "This link is no longer valid",
		fmt.Sprintf("Links work once and expire after %d minutes. Request a new one.", ttl))
}

// Verify uses a link token: it creates the account and business for a sign-up link, then
// starts a session. It returns the session and its raw cookie token.
func (s *Service) Verify(ctx context.Context, raw, userAgent string) (Session, Account, string, error) {
	ttl, _, err := s.settings.Int(ctx, "auth.magic_link.ttl_minutes", "")
	if err != nil {
		return Session{}, Account{}, "", err
	}
	maxAge, _, err := s.settings.Int(ctx, "auth.session.max_age_days", "")
	if err != nil {
		return Session{}, Account{}, "", err
	}
	if raw == "" || len(raw) > 100 {
		return Session{}, Account{}, "", errLinkInvalid(ttl)
	}

	var sess Session
	var acc Account
	var cookie string
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var id, email, purpose string
		var payload map[string]any
		var expires time.Time
		var used *time.Time
		err := tx.QueryRow(ctx, `SELECT id, email, purpose, payload, expires_at, used_at FROM sign_in_token
			WHERE token_hash = $1 FOR UPDATE`, hashToken(raw)).Scan(&id, &email, &purpose, &payload, &expires, &used)
		if errors.Is(err, pgx.ErrNoRows) {
			return errLinkInvalid(ttl)
		} else if err != nil {
			return err
		}
		if purpose == "notice" || used != nil || !expires.After(s.now()) {
			return errLinkInvalid(ttl)
		}
		if _, err := tx.Exec(ctx, "UPDATE sign_in_token SET used_at = now() WHERE id = $1", id); err != nil {
			return err
		}

		if purpose == "sign_up" {
			if acc, err = createAccount(ctx, tx, email); err != nil {
				return err
			}
			name, _ := payload["business_name"].(string)
			if err := createMerchant(ctx, tx, acc, name); err != nil {
				return err
			}
		} else {
			err := tx.QueryRow(ctx, "SELECT id, email, name, created_at FROM account WHERE email = $1 AND disabled_at IS NULL",
				email).Scan(&acc.ID, &acc.Email, &acc.Name, &acc.CreatedAt)
			if errors.Is(err, pgx.ErrNoRows) {
				return errLinkInvalid(ttl)
			} else if err != nil {
				return err
			}
		}

		sess, cookie, err = startSession(ctx, tx, acc.ID, userAgent, maxAge, false)
		return err
	})
	if err != nil {
		return Session{}, Account{}, "", err
	}
	return sess, acc, cookie, nil
}

// startSession creates a session lasting maxAgeDays and returns it with its raw cookie token.
// withPasskey marks it as confirmed with a passkey.
func startSession(ctx context.Context, tx pgx.Tx, accountID, userAgent string, maxAgeDays int, withPasskey bool) (Session, string, error) {
	cookie, hash := newToken()
	sess := Session{ID: ids.New("ses"), AccountID: accountID}
	err := tx.QueryRow(ctx, `INSERT INTO session (id, account_id, token_hash, expires_at, user_agent, passkey_verified_at)
		VALUES ($1, $2, $3, now() + make_interval(days => $4), left($5, 300), CASE WHEN $6 THEN now() END)
		RETURNING created_at, last_seen_at, expires_at, passkey_verified_at`,
		sess.ID, accountID, hash, maxAgeDays, userAgent, withPasskey).
		Scan(&sess.CreatedAt, &sess.LastSeenAt, &sess.ExpiresAt, &sess.PasskeyVerifiedAt)
	return sess, cookie, err
}

func createAccount(ctx context.Context, tx pgx.Tx, email string) (Account, error) {
	var acc Account
	// Two sign-up links for one email may both be used; the second joins the existing account.
	_, err := tx.Exec(ctx, "INSERT INTO account (id, email) VALUES ($1, $2) ON CONFLICT (email) DO NOTHING", ids.New("acc"), email)
	if err != nil {
		return acc, err
	}
	err = tx.QueryRow(ctx, "SELECT id, email, name, created_at FROM account WHERE email = $1", email).
		Scan(&acc.ID, &acc.Email, &acc.Name, &acc.CreatedAt)
	return acc, err
}

func createMerchant(ctx context.Context, tx pgx.Tx, acc Account, name string) error {
	merchantID := ids.New("mer")
	if _, err := tx.Exec(ctx, "INSERT INTO merchant (id, name) VALUES ($1, $2)", merchantID, name); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "INSERT INTO membership (account_id, merchant_id, role_id) VALUES ($1, $2, 'rol_owner')", acc.ID, merchantID); err != nil {
		return err
	}
	ctx = actor.With(ctx, actor.Actor{Type: actor.Member, ID: acc.ID, MerchantID: merchantID})
	return audit.Record(ctx, tx, audit.Entry{
		Action: "identity.merchant.created", TargetType: "merchant", TargetID: merchantID,
		After: map[string]any{"name": name, "owner": acc.ID},
	})
}
