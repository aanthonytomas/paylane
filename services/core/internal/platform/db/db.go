// Package db opens Postgres connection pools that act as one module's role.
//
// core logs in once (role core_app, from DATABASE_URL). core_app has no table privileges of
// its own: it is a member of each module role WITH INHERIT FALSE, SET TRUE, so it can only
// work through SET ROLE. Each module gets its own small pool whose connections run
// SET ROLE <module> and search_path = <module> as soon as they open. The database, not
// convention, then stops the payments module from reading ledger tables (ADR-0007).
package db

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var moduleRe = regexp.MustCompile(`^[a-z][a-z0-9_]{1,30}$`)

// Options tunes a module pool. Zero values pick safe defaults for the free tier.
type Options struct {
	// MaxConns caps connections for this module. Neon's free compute allows about 100
	// direct connections in total; core opens one pool per module, so keep this small.
	MaxConns int32
	// AppName is reported in pg_stat_activity, e.g. "settlequill-core".
	AppName string
}

// ModulePool returns a pool whose every connection acts as the given module role.
func ModulePool(ctx context.Context, url, module string, o Options) (*pgxpool.Pool, error) {
	if !moduleRe.MatchString(module) {
		return nil, fmt.Errorf("db: invalid module name %q", module)
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("db: parse url: %w", err)
	}
	if o.MaxConns <= 0 {
		o.MaxConns = 4
	}
	if o.AppName == "" {
		o.AppName = "settlequill"
	}
	cfg.MaxConns = o.MaxConns
	cfg.MinConns = 0 // let Neon scale to zero when idle
	cfg.MaxConnIdleTime = 2 * time.Minute
	cfg.HealthCheckPeriod = time.Minute
	cfg.ConnConfig.RuntimeParams["application_name"] = o.AppName + "/" + module

	ident := pgx.Identifier{module}.Sanitize()
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		if _, err := c.Exec(ctx, "SET ROLE "+ident); err != nil {
			return fmt.Errorf("db: set role %s: %w", module, err)
		}
		if _, err := c.Exec(ctx, "SET search_path = "+ident); err != nil {
			return fmt.Errorf("db: set search_path %s: %w", module, err)
		}
		return nil
	}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("db: open pool for %s: %w", module, err)
	}
	return pool, nil
}
