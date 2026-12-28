// Package identity knows who is acting: accounts, merchants, roles and permissions, email
// sign-in links and sessions (ADR-0008). It puts an actor.Actor on every authenticated request.
package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aanthonytomas/settlequill/services/core/internal/platform/mail"
	"github.com/aanthonytomas/settlequill/services/core/internal/settings"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations returns the module's SQL migrations.
func Migrations() fs.FS {
	sub, _ := fs.Sub(migrationFiles, "migrations")
	return sub
}

// Settings is the part of the settings registry identity reads.
type Settings interface {
	Int(ctx context.Context, key, merchantID string) (int, settings.Resolved, error)
	Bool(ctx context.Context, key, merchantID string) (bool, settings.Resolved, error)
}

// Config holds what identity needs from the environment.
type Config struct {
	// WebOrigin is where the web app runs, e.g. https://settlequill.anthonytomas.com. Sign-in
	// links point there, and it is the only Origin allowed to send state-changing requests.
	WebOrigin string
	Mailer    mail.Mailer
	Logger    *slog.Logger
}

// Service implements sign-in, sessions and permission lookup.
type Service struct {
	pool      *pgxpool.Pool
	settings  Settings
	mailer    mail.Mailer
	log       *slog.Logger
	webOrigin string
	webauthn  *webauthn.WebAuthn
	now       func() time.Time
}

// New returns a Service using the identity module's pool.
func New(pool *pgxpool.Pool, st Settings, cfg Config) (*Service, error) {
	u, err := url.Parse(cfg.WebOrigin)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.Path != "" {
		return nil, fmt.Errorf("identity: web origin must look like https://host, got %q", cfg.WebOrigin)
	}
	if cfg.Mailer == nil {
		return nil, errors.New("identity: a mailer is required (use mail.Disabled{} to refuse sending)")
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	origin := u.Scheme + "://" + u.Host
	// Passkeys are bound to the web app's host name; browsers refuse them on any other site.
	wa, err := webauthn.New(&webauthn.Config{RPID: u.Hostname(), RPDisplayName: "Settlequill", RPOrigins: []string{origin}})
	if err != nil {
		return nil, fmt.Errorf("identity: passkey setup: %w", err)
	}
	return &Service{
		pool: pool, settings: st, mailer: cfg.Mailer, log: logger,
		webOrigin: origin, webauthn: wa, now: time.Now,
	}, nil
}

// Account is a person who can sign in.
type Account struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// Session is one signed-in browser.
type Session struct {
	ID                string     `json:"id"`
	AccountID         string     `json:"-"`
	CreatedAt         time.Time  `json:"created_at"`
	LastSeenAt        time.Time  `json:"last_seen_at"`
	ExpiresAt         time.Time  `json:"expires_at"`
	PasskeyVerifiedAt *time.Time `json:"passkey_verified_at"`
}

// Membership is an account's role in one merchant.
type Membership struct {
	MerchantID   string `json:"merchant_id"`
	MerchantName string `json:"merchant_name"`
	MerchantKind string `json:"merchant_kind"`
	RoleKey      string `json:"role"`
	RoleName     string `json:"role_name"`
}

// newToken returns a random URL-safe token and the hash that is stored instead of it.
func newToken() (string, []byte) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("identity: no randomness: " + err.Error())
	}
	raw := base64.RawURLEncoding.EncodeToString(b)
	return raw, hashToken(raw)
}

func hashToken(raw string) []byte {
	h := sha256.Sum256([]byte(raw))
	return h[:]
}
