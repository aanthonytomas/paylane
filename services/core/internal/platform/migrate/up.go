package migrate

import (
	"context"
	"fmt"
	"hash/fnv"
	"io/fs"
	"log/slog"
	"regexp"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

var moduleRe = regexp.MustCompile(`^[a-z][a-z0-9_]{1,30}$`)

// Up applies the module's pending migrations from fsys (files like 00001_create_x.sql).
//
// pool must come from db.ModulePool for the same module, so tables are created in the
// module's schema and owned by its role. goose's version table also lives in that schema.
// A Postgres advisory lock keyed by the module name makes concurrent starts safe: during a
// zero-downtime deploy the new instance migrates while the old one keeps serving, which is
// why migrations must be backward compatible (expand first, contract in a later release).
func Up(ctx context.Context, pool *pgxpool.Pool, module string, fsys fs.FS, logger *slog.Logger) error {
	if !moduleRe.MatchString(module) {
		return fmt.Errorf("migrate: invalid module name %q", module)
	}
	locker, err := lock.NewPostgresSessionLocker(lock.WithLockID(lockID(module)))
	if err != nil {
		return err
	}
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()

	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, fsys,
		goose.WithSessionLocker(locker),
		goose.WithDisableGlobalRegistry(true),
	)
	if err != nil {
		return fmt.Errorf("migrate %s: %w", module, err)
	}
	results, err := p.Up(ctx)
	if err != nil {
		return fmt.Errorf("migrate %s: %w", module, err)
	}
	for _, r := range results {
		logger.Info("migration applied", "module", module, "version", r.Source.Version, "file", r.Source.Path, "duration_ms", r.Duration.Milliseconds())
	}
	return nil
}

// lockID derives a stable advisory-lock key per module, offset so it can't collide with
// goose's default key or keys other code uses.
func lockID(module string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("settlequill-migrate:" + module))
	return int64(h.Sum64() >> 1)
}
