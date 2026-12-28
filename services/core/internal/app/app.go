// Package app wires the core modules: one database pool per module (each acting as its own
// role, ADR-0007), migrations in dependency order, then the services that use them.
package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aanthonytomas/settlequill/services/core/internal/audit"
	"github.com/aanthonytomas/settlequill/services/core/internal/identity"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/db"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/mail"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/migrate"
	"github.com/aanthonytomas/settlequill/services/core/internal/settings"
)

// App holds the running modules.
type App struct {
	// Gateway's pool backs /readyz.
	Gateway  *pgxpool.Pool
	Audit    *audit.Reader
	Settings *settings.Service
	Identity *identity.Service

	pools []*pgxpool.Pool
}

type module struct {
	name       string
	migrations fs.FS // nil when the module has no tables yet
	maxConns   int32
}

// Order matters: a module's migrations may grant on, or reference, earlier modules' tables.
var modules = []module{
	{name: "gateway", maxConns: 2},
	{name: "audit", migrations: audit.Migrations(), maxConns: 2},
	{name: "settings", migrations: settings.Migrations(), maxConns: 2},
	{name: "identity", migrations: identity.Migrations(), maxConns: 4},
}

// Config is what the modules need from the environment besides the database.
type Config struct {
	Logger *slog.Logger
	// WebOrigin is the web app's origin (sign-in links, CORS, request-forgery checks).
	WebOrigin string
	Mailer    mail.Mailer
	// PlatformOwnerEmail, when set, gets the platform owner role at startup if nobody has a
	// platform role yet. It is how a new installation gets its first admin.
	PlatformOwnerEmail string
}

// Open connects every module, migrates it and loads the settings cache. Each pool idles to
// zero connections so Neon's compute can scale to zero.
func Open(ctx context.Context, url string, cfg Config) (*App, error) {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	a := &App{}
	byName := map[string]*pgxpool.Pool{}
	for _, m := range modules {
		pool, err := db.ModulePool(ctx, url, m.name, db.Options{MaxConns: m.maxConns, AppName: "settlequill-core"})
		if err != nil {
			a.Close()
			return nil, err
		}
		a.pools = append(a.pools, pool)
		byName[m.name] = pool
		if m.migrations != nil {
			if err := migrate.Up(ctx, pool, m.name, m.migrations, logger); err != nil {
				a.Close()
				return nil, fmt.Errorf("migrate %s: %w", m.name, err)
			}
		}
	}
	a.Gateway = byName["gateway"]
	a.Audit = audit.NewReader(byName["audit"])
	a.Settings = settings.New(byName["settings"])
	if err := a.Settings.Load(ctx); err != nil {
		a.Close()
		return nil, err
	}
	id, err := identity.New(byName["identity"], a.Settings, identity.Config{WebOrigin: cfg.WebOrigin, Mailer: cfg.Mailer, Logger: logger})
	if err != nil {
		a.Close()
		return nil, err
	}
	a.Identity = id
	if cfg.PlatformOwnerEmail != "" {
		granted, err := id.EnsurePlatformOwner(ctx, cfg.PlatformOwnerEmail)
		if err != nil {
			a.Close()
			return nil, fmt.Errorf("platform owner: %w", err)
		}
		// The email itself is not logged.
		if granted {
			logger.Info("platform owner role granted from PLATFORM_OWNER_EMAIL")
		} else {
			logger.Info("PLATFORM_OWNER_EMAIL ignored: a platform admin exists or that account has not signed up yet")
		}
	}
	return a, nil
}

// Ready reports whether the database answers.
func (a *App) Ready(ctx context.Context) error {
	if a.Gateway == nil {
		return errors.New("app: not open")
	}
	return a.Gateway.Ping(ctx)
}

// Close releases every pool.
func (a *App) Close() {
	for _, p := range a.pools {
		p.Close()
	}
	a.pools = nil
}
