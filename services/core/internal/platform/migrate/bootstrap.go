// Package migrate prepares the database: Bootstrap creates roles and schemas (run with the
// owner account), and Up applies one module's SQL migrations (run as that module's role).
package migrate

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Layout says which schema-owning roles exist and which login role may act as each.
type Layout struct {
	// Modules are NOLOGIN roles; each owns a schema of the same name.
	Modules []string
	// Logins maps a login role to the modules it may SET ROLE to.
	Logins map[string][]string
}

// Passwords maps a login role to the password it should have. A login with a password is
// created if missing, or its password is rotated if present; a login without one is only
// granted membership if it already exists.
//
// Login roles are created here with SQL, not through Neon's API or Terraform, because Neon
// adds API-created roles to neon_superuser, which can read every table and would undo the
// per-module isolation (ADR-0007).
type Passwords map[string]string

// Default is Settlequill's layout. One place lists every module, Go and Java alike.
var Default = Layout{
	Modules: []string{
		// core (Go)
		"gateway", "identity", "settings", "audit", "payments", "ledger", "fraud", "webhooks", "notifications",
		// billing (Java)
		"billing", "reconciliation",
		// acquirer-sim (Vercel function)
		"acquirer",
	},
	Logins: map[string][]string{
		"core_app":     {"gateway", "identity", "settings", "audit", "payments", "ledger", "fraud", "webhooks", "notifications"},
		"billing_app":  {"billing", "reconciliation"},
		"acquirer_app": {"acquirer"},
	},
}

// Result reports what Bootstrap did, for logs.
type Result struct {
	RolesCreated     []string
	SchemasCreated   []string
	LoginsCreated    []string
	PasswordsRotated []string
	Grants           []string
	MissingLogins    []string
}

// Bootstrap creates missing module roles and schemas, creates or rotates login roles that
// have a password, and grants login roles SET-only membership. It is idempotent and runs in
// one transaction. conn must belong to the database owner (neondb_owner on Neon, the
// superuser locally).
func Bootstrap(ctx context.Context, conn *pgx.Conn, l Layout, pw Passwords) (Result, error) {
	var res Result
	if err := validate(l); err != nil {
		return res, err
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for _, m := range l.Modules {
		id := pgx.Identifier{m}.Sanitize()
		exists, err := roleExists(ctx, tx, m)
		if err != nil {
			return res, err
		}
		if !exists {
			if _, err := tx.Exec(ctx, "CREATE ROLE "+id+" NOLOGIN"); err != nil {
				return res, fmt.Errorf("create role %s: %w", m, err)
			}
			res.RolesCreated = append(res.RolesCreated, m)
		}
		// On Neon the owner is not a superuser. Since Postgres 16, creating a role gives its
		// creator only ADMIN over it, yet creating a schema owned by the role (and changing its
		// privileges) needs the right to act as it. The owner runs no application code, so
		// letting it act as module roles widens nothing; logins stay limited by INHERIT FALSE.
		if _, err := tx.Exec(ctx, "GRANT "+id+" TO CURRENT_USER WITH INHERIT TRUE, SET TRUE"); err != nil {
			return res, fmt.Errorf("let owner act as %s: %w", m, err)
		}
		var schemaExists bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)", m).Scan(&schemaExists); err != nil {
			return res, err
		}
		if !schemaExists {
			if _, err := tx.Exec(ctx, "CREATE SCHEMA "+id+" AUTHORIZATION "+id); err != nil {
				return res, fmt.Errorf("create schema %s: %w", m, err)
			}
			res.SchemasCreated = append(res.SchemasCreated, m)
		}
		if _, err := tx.Exec(ctx, "REVOKE ALL ON SCHEMA "+id+" FROM PUBLIC"); err != nil {
			return res, fmt.Errorf("revoke schema %s: %w", m, err)
		}
	}

	logins := make([]string, 0, len(l.Logins))
	for login := range l.Logins {
		logins = append(logins, login)
	}
	slices.Sort(logins)
	for _, login := range logins {
		exists, err := roleExists(ctx, tx, login)
		if err != nil {
			return res, err
		}
		if password := pw[login]; password != "" {
			if err := setLogin(ctx, tx, login, password, exists); err != nil {
				return res, err
			}
			if exists {
				res.PasswordsRotated = append(res.PasswordsRotated, login)
			} else {
				res.LoginsCreated = append(res.LoginsCreated, login)
				exists = true
			}
		}
		if !exists {
			res.MissingLogins = append(res.MissingLogins, login)
			continue
		}
		for _, m := range l.Logins[login] {
			stmt := fmt.Sprintf("GRANT %s TO %s WITH INHERIT FALSE, SET TRUE",
				pgx.Identifier{m}.Sanitize(), pgx.Identifier{login}.Sanitize())
			if _, err := tx.Exec(ctx, stmt); err != nil {
				return res, fmt.Errorf("grant %s to %s: %w", m, login, err)
			}
			res.Grants = append(res.Grants, m+"->"+login)
		}
	}

	// Nobody but the owner may create objects in public; module tables live in module schemas.
	if _, err := tx.Exec(ctx, "REVOKE CREATE ON SCHEMA public FROM PUBLIC"); err != nil {
		return res, fmt.Errorf("revoke create on public: %w", err)
	}
	return res, tx.Commit(ctx)
}

// setLogin creates the login role or rotates its password. The statement is built by the
// server's format(), so the value is always quoted and cannot inject SQL.
//
// Normally the password is sent as a SCRAM verifier, so the plain password never reaches the
// server, its logs or statement statistics. Neon is the exception: it checks role changes in its
// control plane when the transaction commits and accepts only plain passwords, so on Neon the
// plain password is sent over the same TLS connection (Neon stores it as SCRAM too).
func setLogin(ctx context.Context, tx pgx.Tx, login, password string, exists bool) error {
	if len(password) < 16 {
		return fmt.Errorf("migrate: password for %s must be at least 16 characters", login)
	}
	onNeon, err := isNeon(ctx, tx)
	if err != nil {
		return err
	}
	secret := password
	if !onNeon {
		if secret, err = scramVerifier(password); err != nil {
			return err
		}
	}
	if err := execLogin(ctx, tx, login, secret, exists); err != nil {
		return fmt.Errorf("set login %s: %w", login, redact(err, password))
	}
	return nil
}

// isNeon reports whether the server is a Neon compute, which always has the neon_superuser role.
func isNeon(ctx context.Context, tx pgx.Tx) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'neon_superuser')").Scan(&ok)
	return ok, err
}

func execLogin(ctx context.Context, tx pgx.Tx, login, secret string, exists bool) error {
	tmpl := "CREATE ROLE %I LOGIN PASSWORD %L"
	if exists {
		tmpl = "ALTER ROLE %I LOGIN PASSWORD %L"
	}
	var stmt string
	if err := tx.QueryRow(ctx, "SELECT format($1, $2::text, $3::text)", tmpl, login, secret).Scan(&stmt); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, stmt)
	return err
}

// redact keeps a password out of error messages and logs.
func redact(err error, secret string) error {
	if secret == "" || !strings.Contains(err.Error(), secret) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), secret, "[redacted]"))
}

func roleExists(ctx context.Context, tx pgx.Tx, name string) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)", name).Scan(&ok)
	return ok, err
}

func validate(l Layout) error {
	known := make(map[string]bool, len(l.Modules))
	for _, m := range l.Modules {
		if !moduleRe.MatchString(m) {
			return fmt.Errorf("migrate: invalid module name %q", m)
		}
		known[m] = true
	}
	for login, mods := range l.Logins {
		if !moduleRe.MatchString(login) {
			return fmt.Errorf("migrate: invalid login role %q", login)
		}
		for _, m := range mods {
			if !known[m] {
				return fmt.Errorf("migrate: login %s lists unknown module %q", login, m)
			}
		}
	}
	return nil
}
