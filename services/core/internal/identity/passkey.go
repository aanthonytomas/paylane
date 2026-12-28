package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/aanthonytomas/settlequill/services/core/internal/audit"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/actor"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/ids"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/mail"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/problem"
)

// ceremonyTTL is how long a browser has to answer a passkey prompt. It is a protocol limit,
// not a business rule: five minutes is the WebAuthn spec's recommended ceiling when the
// person must unlock their device.
const ceremonyTTL = 5 * time.Minute

// Passkey is a WebAuthn credential registered to an account.
type Passkey struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	// Synced passkeys are backed up by a password manager or the device maker's account, so
	// losing one device does not lose them.
	Synced bool `json:"synced"`
}

// PasskeyPrompt is what the browser needs to show a passkey prompt. Options go to
// navigator.credentials.create or .get; CeremonyID comes back with the answer.
type PasskeyPrompt struct {
	CeremonyID string `json:"ceremony_id"`
	Options    any    `json:"options"`
}

// passkeyUser adapts an account to the WebAuthn library.
type passkeyUser struct {
	acc   Account
	creds []webauthn.Credential
}

// WebAuthnID is the account ID: random, stable and free of personal data, as the spec asks.
func (u *passkeyUser) WebAuthnID() []byte                         { return []byte(u.acc.ID) }
func (u *passkeyUser) WebAuthnName() string                       { return u.acc.Email }
func (u *passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }
func (u *passkeyUser) WebAuthnDisplayName() string {
	if u.acc.Name != "" {
		return u.acc.Name
	}
	return u.acc.Email
}

// errPasskeyFailed covers every rejected passkey answer alike. The real reason is logged,
// never returned, so a failed attempt teaches an attacker nothing.
func errPasskeyFailed() error {
	return problem.New(http.StatusBadRequest, "passkey_failed", "Passkey not accepted",
		"The passkey prompt expired, was already answered, or the answer did not check out. Try again.")
}

func errPasskeyRequired() error {
	return problem.New(http.StatusForbidden, "passkey_required", "Confirm with a passkey",
		"This needs your session confirmed with one of your passkeys. Confirm and try again.")
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// loadUser returns an enabled account with its passkeys, or pgx.ErrNoRows.
func loadUser(ctx context.Context, q querier, accountID string) (*passkeyUser, error) {
	u := &passkeyUser{}
	err := q.QueryRow(ctx, "SELECT id, email, name, created_at FROM account WHERE id = $1 AND disabled_at IS NULL",
		accountID).Scan(&u.acc.ID, &u.acc.Email, &u.acc.Name, &u.acc.CreatedAt)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, "SELECT credential FROM passkey WHERE account_id = $1 ORDER BY created_at", accountID)
	if err != nil {
		return nil, err
	}
	u.creds, err = pgx.CollectRows(rows, pgx.RowTo[webauthn.Credential])
	return u, err
}

// checkStepUp guards adding and removing passkeys. Otherwise anyone holding a stolen session
// cookie could add their own passkey and pass the admin passkey check. A session confirmed
// with a passkey may change them; an account with no passkey yet may add its first one only
// from a recent email sign-in.
func (s *Service) checkStepUp(ctx context.Context, p Principal, passkeys int) error {
	if p.Session.PasskeyVerifiedAt != nil {
		return nil
	}
	if passkeys > 0 {
		return errPasskeyRequired()
	}
	fresh, _, err := s.settings.Int(ctx, "auth.passkey.fresh_sign_in_minutes", "")
	if err != nil {
		return err
	}
	if s.now().Sub(p.Session.CreatedAt) <= time.Duration(fresh)*time.Minute {
		return nil
	}
	return problem.New(http.StatusForbidden, "recent_sign_in_required", "Sign in again first",
		fmt.Sprintf("To keep your account safe, adding your first passkey needs a sign-in from the last %d minutes. "+
			"Sign in again with an email link, then add it.", fresh))
}

func (s *Service) saveCeremony(ctx context.Context, purpose, accountID string, sd *webauthn.SessionData) (string, error) {
	// Unanswered prompts are cleared here rather than by a scheduled job; the index keeps it cheap.
	if _, err := s.pool.Exec(ctx, "DELETE FROM passkey_ceremony WHERE expires_at < now()"); err != nil {
		return "", err
	}
	id := ids.New("pkc")
	_, err := s.pool.Exec(ctx, `INSERT INTO passkey_ceremony (id, purpose, account_id, session, expires_at)
		VALUES ($1, $2, nullif($3, ''), $4, $5)`, id, purpose, accountID, sd, s.now().Add(ceremonyTTL))
	return id, err
}

// takeCeremony deletes a prompt and returns its state if it fits. It runs on its own, outside
// any transaction, so a prompt is used up even when the answer is then rejected.
func (s *Service) takeCeremony(ctx context.Context, id, purpose, accountID string) (webauthn.SessionData, error) {
	var sd webauthn.SessionData
	var gotPurpose string
	var gotAccount *string
	var expires time.Time
	err := s.pool.QueryRow(ctx, "DELETE FROM passkey_ceremony WHERE id = $1 RETURNING purpose, account_id, session, expires_at",
		id).Scan(&gotPurpose, &gotAccount, &sd, &expires)
	if errors.Is(err, pgx.ErrNoRows) {
		return sd, errPasskeyFailed()
	} else if err != nil {
		return sd, err
	}
	if gotPurpose != purpose || !expires.After(s.now()) || (gotAccount == nil) != (accountID == "") ||
		(gotAccount != nil && *gotAccount != accountID) {
		return sd, errPasskeyFailed()
	}
	return sd, nil
}

// requireUV makes every passkey prompt ask for the device's PIN, fingerprint or face, so a
// passkey is two factors (the device and the person) and can stand in for admin MFA.
var requireUV = protocol.AuthenticatorSelection{
	ResidentKey:        protocol.ResidentKeyRequirementRequired,
	RequireResidentKey: protocol.ResidentKeyRequired(),
	UserVerification:   protocol.VerificationRequired,
}

// BeginPasskeyRegistration starts adding a passkey to the signed-in account.
func (s *Service) BeginPasskeyRegistration(ctx context.Context, p Principal) (PasskeyPrompt, error) {
	user, err := loadUser(ctx, s.pool, p.Account.ID)
	if err != nil {
		return PasskeyPrompt{}, err
	}
	if err := s.checkPasskeyCanBeAdded(ctx, p, len(user.creds)); err != nil {
		return PasskeyPrompt{}, err
	}
	creation, sd, err := s.webauthn.BeginRegistration(user,
		webauthn.WithAuthenticatorSelection(requireUV),
		// The browser skips authenticators that already hold a passkey for this account.
		webauthn.WithExclusions(webauthn.Credentials(user.creds).CredentialDescriptors()))
	if err != nil {
		return PasskeyPrompt{}, err
	}
	id, err := s.saveCeremony(ctx, "register", p.Account.ID, sd)
	return PasskeyPrompt{CeremonyID: id, Options: creation}, err
}

func (s *Service) checkPasskeyCanBeAdded(ctx context.Context, p Principal, existing int) error {
	if err := s.checkStepUp(ctx, p, existing); err != nil {
		return err
	}
	limit, _, err := s.settings.Int(ctx, "auth.passkey.max_per_account", "")
	if err != nil {
		return err
	}
	if existing >= limit {
		return problem.New(http.StatusConflict, "passkey_limit", "Too many passkeys",
			fmt.Sprintf("An account can have %d passkeys. Remove one you no longer use, then add this one.", limit))
	}
	return nil
}

// FinishPasskeyRegistration checks the browser's answer and stores the new passkey. The
// session counts as confirmed with a passkey afterwards: the person just proved they hold it.
func (s *Service) FinishPasskeyRegistration(ctx context.Context, p Principal, ceremonyID, name string, answer json.RawMessage) (Passkey, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Passkey"
	}
	if len([]rune(name)) > 60 {
		return Passkey{}, problem.Validation("Passkey names can be up to 60 characters.", problem.FieldError{Field: "name", Code: "too_long", Message: "Use up to 60 characters."})
	}
	sd, err := s.takeCeremony(ctx, ceremonyID, "register", p.Account.ID)
	if err != nil {
		return Passkey{}, err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(answer)
	if err != nil {
		s.log.Info("passkey registration answer unreadable", "account_id", p.Account.ID, "err", err)
		return Passkey{}, errPasskeyFailed()
	}
	user, err := loadUser(ctx, s.pool, p.Account.ID)
	if err != nil {
		return Passkey{}, err
	}
	// Checked again: another tab may have added passkeys since the prompt opened.
	if err := s.checkPasskeyCanBeAdded(ctx, p, len(user.creds)); err != nil {
		return Passkey{}, err
	}
	cred, err := s.webauthn.CreateCredential(user, sd, parsed)
	if err != nil {
		s.log.Info("passkey registration rejected", "account_id", p.Account.ID, "err", err)
		return Passkey{}, errPasskeyFailed()
	}

	pk := Passkey{ID: ids.New("pky"), Name: name, Synced: cred.Flags.BackupState}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `INSERT INTO passkey (id, account_id, credential_id, name, credential)
			VALUES ($1, $2, $3, $4, $5) RETURNING created_at`, pk.ID, p.Account.ID, cred.ID, name, cred).Scan(&pk.CreatedAt)
		if pgErr := (*pgconn.PgError)(nil); errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return problem.New(http.StatusConflict, "passkey_exists", "Passkey already added",
				"That passkey is already registered.")
		} else if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE session SET passkey_verified_at = now() WHERE id = $1", p.Session.ID); err != nil {
			return err
		}
		ctx := actor.With(ctx, actor.Actor{Type: actor.Member, ID: p.Account.ID})
		return audit.Record(ctx, tx, audit.Entry{
			Action: "identity.passkey.added", TargetType: "passkey", TargetID: pk.ID,
			After: map[string]any{"account": p.Account.ID, "name": name, "synced": pk.Synced},
		})
	})
	if err != nil {
		return Passkey{}, err
	}
	s.notifyPasskeyChange(ctx, p.Account, "added", name)
	return pk, nil
}

// BeginPasskeySignIn starts a sign-in where the browser offers whichever Settlequill passkey
// the person has; nobody types an email.
func (s *Service) BeginPasskeySignIn(ctx context.Context) (PasskeyPrompt, error) {
	assertion, sd, err := s.webauthn.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return PasskeyPrompt{}, err
	}
	id, err := s.saveCeremony(ctx, "sign_in", "", sd)
	return PasskeyPrompt{CeremonyID: id, Options: assertion}, err
}

// FinishPasskeySignIn checks the answer and starts a session already confirmed with a passkey.
func (s *Service) FinishPasskeySignIn(ctx context.Context, ceremonyID string, answer json.RawMessage, userAgent string) (Session, Account, string, error) {
	maxAge, _, err := s.settings.Int(ctx, "auth.session.max_age_days", "")
	if err != nil {
		return Session{}, Account{}, "", err
	}
	sd, err := s.takeCeremony(ctx, ceremonyID, "sign_in", "")
	if err != nil {
		return Session{}, Account{}, "", err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(answer)
	if err != nil {
		s.log.Info("passkey sign-in answer unreadable", "err", err)
		return Session{}, Account{}, "", errPasskeyFailed()
	}
	var user *passkeyUser
	found, cred, err := s.webauthn.ValidatePasskeyLogin(func(_, userHandle []byte) (webauthn.User, error) {
		u, err := loadUser(ctx, s.pool, string(userHandle))
		user = u
		return u, err
	}, sd, parsed)
	if err != nil || found == nil || user == nil {
		s.log.Info("passkey sign-in rejected", "err", err)
		return Session{}, Account{}, "", errPasskeyFailed()
	}
	var sess Session
	var cookie string
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.recordPasskeyUse(ctx, tx, user.acc.ID, cred); err != nil {
			return err
		}
		sess, cookie, err = startSession(ctx, tx, user.acc.ID, userAgent, maxAge, true)
		return err
	})
	if err != nil {
		return Session{}, Account{}, "", err
	}
	return sess, user.acc, cookie, nil
}

// BeginPasskeyConfirm asks a signed-in person to confirm this session with one of their
// passkeys, as platform admin pages and passkey changes require.
func (s *Service) BeginPasskeyConfirm(ctx context.Context, p Principal) (PasskeyPrompt, error) {
	user, err := loadUser(ctx, s.pool, p.Account.ID)
	if err != nil {
		return PasskeyPrompt{}, err
	}
	if len(user.creds) == 0 {
		return PasskeyPrompt{}, problem.New(http.StatusConflict, "no_passkey", "Add a passkey first",
			"Your account has no passkey to confirm with. Add one in your account settings.")
	}
	assertion, sd, err := s.webauthn.BeginLogin(user, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return PasskeyPrompt{}, err
	}
	id, err := s.saveCeremony(ctx, "confirm", p.Account.ID, sd)
	return PasskeyPrompt{CeremonyID: id, Options: assertion}, err
}

// FinishPasskeyConfirm checks the answer and marks the session as confirmed.
func (s *Service) FinishPasskeyConfirm(ctx context.Context, p Principal, ceremonyID string, answer json.RawMessage) (Session, error) {
	sd, err := s.takeCeremony(ctx, ceremonyID, "confirm", p.Account.ID)
	if err != nil {
		return Session{}, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(answer)
	if err != nil {
		s.log.Info("passkey confirm answer unreadable", "account_id", p.Account.ID, "err", err)
		return Session{}, errPasskeyFailed()
	}
	user, err := loadUser(ctx, s.pool, p.Account.ID)
	if err != nil {
		return Session{}, err
	}
	cred, err := s.webauthn.ValidateLogin(user, sd, parsed)
	if err != nil {
		s.log.Info("passkey confirm rejected", "account_id", p.Account.ID, "err", err)
		return Session{}, errPasskeyFailed()
	}
	sess := p.Session
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.recordPasskeyUse(ctx, tx, p.Account.ID, cred); err != nil {
			return err
		}
		return tx.QueryRow(ctx, "UPDATE session SET passkey_verified_at = now() WHERE id = $1 RETURNING passkey_verified_at",
			p.Session.ID).Scan(&sess.PasskeyVerifiedAt)
	})
	return sess, err
}

// recordPasskeyUse stores the updated sign counter and flags. A counter that went backwards
// means the passkey may have been copied, so the sign-in is refused. Synced passkeys always
// report zero and never trip this.
func (s *Service) recordPasskeyUse(ctx context.Context, tx pgx.Tx, accountID string, cred *webauthn.Credential) error {
	if cred.Authenticator.CloneWarning {
		s.log.Warn("passkey sign counter went backwards; possible cloned authenticator", "account_id", accountID)
		return errPasskeyFailed()
	}
	_, err := tx.Exec(ctx, "UPDATE passkey SET credential = $1, last_used_at = now() WHERE credential_id = $2 AND account_id = $3",
		cred, cred.ID, accountID)
	return err
}

// Passkeys lists the account's passkeys, oldest first.
func (s *Service) Passkeys(ctx context.Context, accountID string) ([]Passkey, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, created_at, last_used_at,
		coalesce((credential->'flags'->>'backupState')::boolean, false)
		FROM passkey WHERE account_id = $1 ORDER BY created_at`, accountID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Passkey, error) {
		var pk Passkey
		err := r.Scan(&pk.ID, &pk.Name, &pk.CreatedAt, &pk.LastUsedAt, &pk.Synced)
		return pk, err
	})
}

// RemovePasskey deletes one of the account's passkeys. It needs a passkey-confirmed session.
func (s *Service) RemovePasskey(ctx context.Context, p Principal, passkeyID string) error {
	if p.Session.PasskeyVerifiedAt == nil {
		return errPasskeyRequired()
	}
	var name string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, "DELETE FROM passkey WHERE id = $1 AND account_id = $2 RETURNING name",
			passkeyID, p.Account.ID).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return problem.NotFound("No passkey with that ID on your account.")
		} else if err != nil {
			return err
		}
		ctx := actor.With(ctx, actor.Actor{Type: actor.Member, ID: p.Account.ID})
		return audit.Record(ctx, tx, audit.Entry{
			Action: "identity.passkey.removed", TargetType: "passkey", TargetID: passkeyID,
			Before: map[string]any{"account": p.Account.ID, "name": name},
		})
	})
	if err != nil {
		return err
	}
	s.notifyPasskeyChange(ctx, p.Account, "removed", name)
	return nil
}

// notifyPasskeyChange tells the person by email, so a passkey added by someone else does not
// go unnoticed. The change already happened, so a failed email is logged, not returned.
func (s *Service) notifyPasskeyChange(ctx context.Context, acc Account, change, name string) {
	msg := mail.Message{To: acc.Email, Subject: "A passkey was " + change + " on your Settlequill account",
		Text: fmt.Sprintf("The passkey %q was %s on your Settlequill account.\n\n"+
			"If this was you, there is nothing to do. If it was not, sign in at %s, remove passkeys you do "+
			"not recognise, and sign out other sessions.\n", name, change, s.webOrigin)}
	if err := s.mailer.Send(ctx, msg); err != nil && !errors.Is(err, mail.ErrDisabled) {
		s.log.Warn("passkey change email not sent", "account_id", acc.ID, "err", err)
	}
}

// EnsurePlatformOwner makes the account with this email the platform owner, but only while
// nobody has a platform role. It is how a new installation gets its first admin
// (PLATFORM_OWNER_EMAIL); after that, platform roles are granted by admins. It reports whether
// it granted the role. The account must already exist.
func (s *Service) EnsurePlatformOwner(ctx context.Context, email string) (bool, error) {
	email, err := normalizeEmail(email)
	if err != nil {
		return false, err
	}
	granted := false
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Instances starting together must not both grant it.
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext('identity.platform_owner'))"); err != nil {
			return err
		}
		var anyAdmin bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM platform_member)").Scan(&anyAdmin); err != nil || anyAdmin {
			return err
		}
		var accountID string
		err := tx.QueryRow(ctx, "SELECT id FROM account WHERE email = $1 AND disabled_at IS NULL", email).Scan(&accountID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "INSERT INTO platform_member (account_id, role_id) VALUES ($1, 'rol_platform_owner')", accountID); err != nil {
			return err
		}
		granted = true
		ctx := actor.With(ctx, actor.SystemActor("platform-owner-bootstrap"))
		return audit.Record(ctx, tx, audit.Entry{
			Action: "identity.platform_member.added", TargetType: "account", TargetID: accountID,
			After: map[string]any{"role": "rol_platform_owner"}, Reason: "PLATFORM_OWNER_EMAIL at startup",
		})
	})
	return granted, err
}
