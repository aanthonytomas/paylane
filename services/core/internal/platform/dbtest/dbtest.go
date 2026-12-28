// Package dbtest gives integration tests a fresh database with Settlequill's real layout.
//
// Each call creates a new database, runs the production bootstrap against it, and returns a
// connection string for core_app. Roles are cluster-wide in Postgres, so bootstrap runs under
// an advisory lock to keep test packages that run in parallel from racing to create them.
// Tests are skipped when TEST_DATABASE_URL is not set.
package dbtest

import (
	"context"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aanthonytomas/settlequill/services/core/internal/platform/db"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/ids"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/migrate"
)

// Password used for login roles in test databases only.
const loginPassword = "test-only-login-password"

const bootstrapLock = 727_001

// DB is a throwaway database.
type DB struct {
	// AppURL connects as core_app.
	AppURL string
	t      *testing.T
}

// New creates a database, bootstraps it and registers cleanup.
func New(t *testing.T) *DB {
	t.Helper()
	owner := os.Getenv("TEST_DATABASE_URL")
	if owner == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping database integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	id := ids.New("test")
	name := "sq_" + id[len(id)-12:]

	admin, err := pgx.Connect(ctx, owner)
	if err != nil {
		t.Fatalf("dbtest: connect: %v", err)
	}
	defer admin.Close(ctx)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatalf("dbtest: create database: %v", err)
	}
	t.Cleanup(func() {
		c, err := pgx.Connect(context.Background(), owner)
		if err != nil {
			return
		}
		defer c.Close(context.Background())
		_, _ = c.Exec(context.Background(), "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
	})

	ownerNew := withDB(t, owner, name, "", "")
	conn, err := pgx.Connect(ctx, ownerNew)
	if err != nil {
		t.Fatalf("dbtest: connect new database: %v", err)
	}
	defer conn.Close(ctx)

	// Serialize role creation across parallel test processes (lock held on the shared DB).
	if _, err := admin.Exec(ctx, "SELECT pg_advisory_lock($1)", bootstrapLock); err != nil {
		t.Fatalf("dbtest: lock: %v", err)
	}
	pw := migrate.Passwords{}
	for login := range migrate.Default.Logins {
		pw[login] = loginPassword
	}
	_, err = migrate.Bootstrap(ctx, conn, migrate.Default, pw)
	_, _ = admin.Exec(ctx, "SELECT pg_advisory_unlock($1)", bootstrapLock)
	if err != nil {
		t.Fatalf("dbtest: bootstrap: %v", err)
	}
	return &DB{AppURL: withDB(t, owner, name, "core_app", loginPassword), t: t}
}

// Module opens a pool for module, applies its migrations, and closes it at cleanup.
func (d *DB) Module(module string, migrations fs.FS) *pgxpool.Pool {
	d.t.Helper()
	ctx := context.Background()
	pool, err := db.ModulePool(ctx, d.AppURL, module, db.Options{MaxConns: 4})
	if err != nil {
		d.t.Fatalf("dbtest: pool %s: %v", module, err)
	}
	d.t.Cleanup(pool.Close)
	if migrations != nil {
		if err := migrate.Up(ctx, pool, module, migrations, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
			d.t.Fatalf("dbtest: migrate %s: %v", module, err)
		}
	}
	return pool
}

func withDB(t *testing.T, raw, name, user, password string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("dbtest: parse url: %v", err)
	}
	u.Path = "/" + name
	if user != "" {
		u.User = url.UserPassword(user, password)
	}
	return u.String()
}
