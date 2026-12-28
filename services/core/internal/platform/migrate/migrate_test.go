package migrate_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/aanthonytomas/settlequill/services/core/internal/platform/db"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/ids"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/migrate"
)

// ownerURL returns a superuser/owner connection string, or skips the test.
func ownerURL(t *testing.T) string {
	t.Helper()
	u := os.Getenv("TEST_DATABASE_URL")
	if u == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping database integration test")
	}
	return u
}

func TestBootstrapIsolatesModules(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	owner := ownerURL(t)

	// Unique names so parallel or repeated runs never collide.
	id := ids.New("test")
	suffix := id[len(id)-10:] // the random part
	alpha, beta, login := "t_alpha_"+suffix, "t_beta_"+suffix, "t_app_"+suffix
	const password = "test-only-password-1"
	const rotated = "test-only-password-2"

	conn, err := pgx.Connect(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	t.Cleanup(func() {
		c, err := pgx.Connect(context.Background(), owner)
		if err != nil {
			return
		}
		defer c.Close(context.Background())
		for _, s := range []string{alpha, beta} {
			_, _ = c.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+pgx.Identifier{s}.Sanitize()+" CASCADE")
		}
		for _, r := range []string{login, alpha, beta} {
			_, _ = c.Exec(context.Background(), "DROP ROLE IF EXISTS "+pgx.Identifier{r}.Sanitize())
		}
	})

	layout := migrate.Layout{
		Modules: []string{alpha, beta},
		Logins:  map[string][]string{login: {alpha, beta}, "t_missing_" + suffix: {alpha}},
	}
	res, err := migrate.Bootstrap(ctx, conn, layout, migrate.Passwords{login: password})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.RolesCreated) != 2 || len(res.SchemasCreated) != 2 || len(res.LoginsCreated) != 1 || len(res.MissingLogins) != 1 {
		t.Fatalf("unexpected bootstrap result %+v", res)
	}
	// Running it again changes nothing and still succeeds.
	res2, err := migrate.Bootstrap(ctx, conn, layout, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.RolesCreated) != 0 || len(res2.SchemasCreated) != 0 || len(res2.LoginsCreated) != 0 {
		t.Fatalf("second bootstrap was not idempotent: %+v", res2)
	}

	appURL := withUser(t, owner, login, password)
	alphaPool, err := db.ModulePool(ctx, appURL, alpha, db.Options{MaxConns: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer alphaPool.Close()

	migrations := fstest.MapFS{
		"00001_create_thing.sql": {Data: []byte("-- +goose Up\nCREATE TABLE thing (id text PRIMARY KEY);\nINSERT INTO thing VALUES ('a');\n-- +goose Down\nDROP TABLE thing;\n")},
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := migrate.Up(ctx, alphaPool, alpha, migrations, logger); err != nil {
		t.Fatal(err)
	}
	if err := migrate.Up(ctx, alphaPool, alpha, migrations, logger); err != nil {
		t.Fatalf("second Up should be a no-op: %v", err)
	}

	var n int
	if err := alphaPool.QueryRow(ctx, "SELECT count(*) FROM thing").Scan(&n); err != nil || n != 1 {
		t.Fatalf("alpha reads its own table: n=%d err=%v", n, err)
	}

	betaPool, err := db.ModulePool(ctx, appURL, beta, db.Options{MaxConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer betaPool.Close()
	_, err = betaPool.Exec(ctx, "SELECT * FROM "+pgx.Identifier{alpha, "thing"}.Sanitize())
	requireCode(t, err, "42501") // insufficient_privilege

	// The login role on its own (no SET ROLE) can't read module tables either.
	plain, err := pgx.Connect(ctx, appURL)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close(ctx)
	_, err = plain.Exec(ctx, "SELECT * FROM "+pgx.Identifier{alpha, "thing"}.Sanitize())
	requireCode(t, err, "42501")

	// Nobody but the owner can create tables in public.
	_, err = alphaPool.Exec(ctx, "CREATE TABLE public.sneaky (id int)")
	requireCode(t, err, "42501")

	// Rotating the password: the old one stops working, the new one works.
	res3, err := migrate.Bootstrap(ctx, conn, layout, migrate.Passwords{login: rotated})
	if err != nil {
		t.Fatal(err)
	}
	if len(res3.PasswordsRotated) != 1 {
		t.Fatalf("expected one rotation, got %+v", res3)
	}
	if c, err := pgx.Connect(ctx, appURL); err == nil {
		c.Close(ctx)
		t.Fatal("old password still accepted after rotation")
	}
	c, err := pgx.Connect(ctx, withUser(t, owner, login, rotated))
	if err != nil {
		t.Fatalf("new password rejected: %v", err)
	}
	c.Close(ctx)

	// The server stored a SCRAM verifier, never the plain password.
	var stored string
	if err := conn.QueryRow(ctx, "SELECT rolpassword FROM pg_authid WHERE rolname = $1", login).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored, "SCRAM-SHA-256$4096:") || strings.Contains(stored, rotated) {
		t.Fatalf("unexpected stored password format %q", stored[:20])
	}
}

func TestBootstrapRejectsShortPassword(t *testing.T) {
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, ownerURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	_, err = migrate.Bootstrap(ctx, conn, migrate.Layout{Logins: map[string][]string{"t_short_pw": nil}}, migrate.Passwords{"t_short_pw": "short"})
	if err == nil || !strings.Contains(err.Error(), "at least 16") {
		t.Fatalf("err = %v", err)
	}
}

func TestBootstrapRejectsUnknownModuleInLogins(t *testing.T) {
	_, err := migrate.Bootstrap(context.Background(), nil, migrate.Layout{
		Modules: []string{"payments"},
		Logins:  map[string][]string{"core_app": {"ledger"}},
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "unknown module") {
		t.Fatalf("err = %v", err)
	}
}

// TestBootstrapAsNonSuperuserOwner mirrors Neon, where the database owner has CREATEROLE but
// is not a superuser.
func TestBootstrapAsNonSuperuserOwner(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	super := ownerURL(t)

	id := ids.New("test")
	suffix := id[len(id)-10:]
	owner, dbName := "t_owner_"+suffix, "t_db_"+suffix
	mod, login := "t_mod_"+suffix, "t_login_"+suffix
	const ownerPassword = "test-only-owner-password"

	admin, err := pgx.Connect(ctx, super)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	for _, stmt := range []string{
		"CREATE ROLE " + owner + " LOGIN CREATEROLE PASSWORD '" + ownerPassword + "'",
		"CREATE DATABASE " + dbName + " OWNER " + owner,
	} {
		if _, err := admin.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		c, err := pgx.Connect(context.Background(), super)
		if err != nil {
			return
		}
		defer c.Close(context.Background())
		_, _ = c.Exec(context.Background(), "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
		for _, r := range []string{login, mod, owner} {
			_, _ = c.Exec(context.Background(), "DROP ROLE IF EXISTS "+r)
		}
	})

	u, err := url.Parse(withUser(t, super, owner, ownerPassword))
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + dbName
	conn, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)

	l := migrate.Layout{Modules: []string{mod}, Logins: map[string][]string{login: {mod}}}
	res, err := migrate.Bootstrap(ctx, conn, l, migrate.Passwords{login: "test-only-login-password"})
	if err != nil {
		t.Fatalf("bootstrap as a non-superuser owner: %v", err)
	}
	if len(res.SchemasCreated) != 1 || len(res.LoginsCreated) != 1 {
		t.Fatalf("result = %+v", res)
	}
	// Running it again changes nothing and still succeeds.
	if _, err := migrate.Bootstrap(ctx, conn, l, migrate.Passwords{}); err != nil {
		t.Fatalf("second run: %v", err)
	}
}

func withUser(t *testing.T, raw, user, password string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(user, password)
	return u.String()
}

func requireCode(t *testing.T, err error, code string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != code {
		t.Fatalf("want SQLSTATE %s, got %v", code, err)
	}
}
