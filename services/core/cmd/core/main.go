// Command core runs Settlequill's Go modules (gateway, payments, ledger, fraud,
// webhooks, notifications) in one process. Modules own their schemas and talk
// through interfaces or events, so any of them can be extracted later (ADR-0001).
//
// Usage:
//
//	core            serve HTTP (default)
//	core bootstrap  create module roles and schemas; needs DATABASE_OWNER_URL (ADR-0007)
//
// Only infrastructure comes from the environment (PORT, LOG_LEVEL, DATABASE_URL,
// DATABASE_OWNER_URL, WEB_ORIGIN, SMTP_URL, MAIL_FROM, PLATFORM_OWNER_EMAIL). Every business value
// lives in the database (ADR-0006).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aanthonytomas/settlequill/services/core/internal/app"
	"github.com/aanthonytomas/settlequill/services/core/internal/gateway"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/mail"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/migrate"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: levelFromEnv()}))
	slog.SetDefault(logger)

	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve(logger)
	case "bootstrap":
		err = bootstrap(logger)
	default:
		err = fmt.Errorf("unknown command %q (want serve or bootstrap)", cmd)
	}
	if err != nil {
		logger.Error("core failed", "command", cmd, "err", err)
		os.Exit(1)
	}
}

func bootstrap(logger *slog.Logger) error {
	url := os.Getenv("DATABASE_OWNER_URL")
	if url == "" {
		return errors.New("DATABASE_OWNER_URL is required for bootstrap")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return fmt.Errorf("connect as owner: %w", err)
	}
	defer conn.Close(ctx)
	// CORE_APP_DB_PASSWORD, BILLING_APP_DB_PASSWORD, ACQUIRER_APP_DB_PASSWORD: optional.
	// When set, the login role is created or its password rotated.
	passwords := migrate.Passwords{}
	for login := range migrate.Default.Logins {
		if v := os.Getenv(strings.ToUpper(login) + "_DB_PASSWORD"); v != "" {
			passwords[login] = v
		}
	}
	res, err := migrate.Bootstrap(ctx, conn, migrate.Default, passwords)
	if err != nil {
		return err
	}
	logger.Info("bootstrap done",
		"roles_created", strings.Join(res.RolesCreated, ","),
		"schemas_created", strings.Join(res.SchemasCreated, ","),
		"logins_created", strings.Join(res.LoginsCreated, ","),
		"passwords_rotated", strings.Join(res.PasswordsRotated, ","),
		"grants", len(res.Grants),
		"missing_logins", strings.Join(res.MissingLogins, ","))
	return nil
}

func serve(logger *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	webOrigin := envOr("WEB_ORIGIN", "http://localhost:3000")
	opts := gateway.Options{AllowedOrigins: []string{webOrigin}}
	if url := os.Getenv("DATABASE_URL"); url != "" {
		// SMTP_URL is a secret (Brevo SMTP key in production); without it sign-in answers 503.
		mailer, err := mail.New(os.Getenv("SMTP_URL"), envOr("MAIL_FROM", "Settlequill <no-reply@mail.settlequill.anthonytomas.com>"))
		if err != nil {
			return err
		}
		if _, off := mailer.(mail.Disabled); off {
			logger.Warn("SMTP_URL not set; email sign-in is off")
		}
		// Neon may be waking from scale-to-zero; give connect + migrations time.
		openCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		a, err := app.Open(openCtx, url, app.Config{
			Logger: logger, WebOrigin: webOrigin, Mailer: mailer,
			PlatformOwnerEmail: os.Getenv("PLATFORM_OWNER_EMAIL"),
		})
		cancel()
		if err != nil {
			return err
		}
		defer a.Close()
		opts.Ready = a.Ready
		opts.Routes = a.Identity.Routes
	} else {
		logger.Warn("DATABASE_URL not set; serving without a database")
	}

	// PORT is set by Render; default for local runs.
	addr := ":" + envOr("PORT", "8080")
	srv := &http.Server{
		Addr:              addr,
		Handler:           gateway.NewRouter(logger, opts),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errc := make(chan error, 1)
	go func() {
		logger.Info("core listening", "addr", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()

	select {
	case err := <-errc:
		return fmt.Errorf("server failed: %w", err)
	case <-ctx.Done():
	}
	logger.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown failed: %w", err)
	}
	return nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func levelFromEnv() slog.Level {
	var l slog.Level
	if err := l.UnmarshalText([]byte(envOr("LOG_LEVEL", "info"))); err != nil {
		return slog.LevelInfo
	}
	return l
}
