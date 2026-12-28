package settings

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aanthonytomas/settlequill/services/core/internal/audit"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/actor"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/dbtest"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/ids"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/problem"
)

type fixture struct {
	svc       *Service
	pool      *pgxpool.Pool
	auditPool *pgxpool.Pool
	db        *dbtest.DB
}

func setup(t *testing.T) fixture {
	t.Helper()
	d := dbtest.New(t)
	auditPool := d.Module("audit", audit.Migrations())
	pool := d.Module("settings", Migrations())
	svc := New(pool)
	if err := svc.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	return fixture{svc: svc, pool: pool, auditPool: auditPool, db: d}
}

var (
	merchantA = ids.New("mer")
	merchantB = ids.New("mer")
	admin     = actor.Actor{Type: actor.PlatformAdmin, ID: "adm_test", Permissions: []string{"settings.platform.edit", "settings.merchant.edit"}}
	ownerA    = actor.Actor{Type: actor.Member, ID: "mem_test_a", MerchantID: merchantA, Permissions: []string{"settings.merchant.edit"}}
	viewerA   = actor.Actor{Type: actor.Member, ID: "mem_test_v", MerchantID: merchantA}
)

func as(a actor.Actor) context.Context { return actor.With(context.Background(), a) }

func TestResolveFallsBackToDefault(t *testing.T) {
	f := setup(t)
	n, r, err := f.svc.Int(context.Background(), "api.page_size.default", "")
	if err != nil {
		t.Fatal(err)
	}
	if n != 20 || r.Source != "default" || r.VersionID != DefaultVersionID {
		t.Fatalf("got %d %+v", n, r)
	}
	if _, err := f.svc.Resolve(context.Background(), "no.such.key", ""); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("unknown key err = %v", err)
	}
}

func TestScopesOverrideInOrder(t *testing.T) {
	f := setup(t)
	key := "auth.session.idle_timeout_minutes"
	if _, err := f.svc.Set(as(admin), Change{Key: key, Scope: Platform, Value: json.RawMessage(`60`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Set(as(ownerA), Change{Key: key, Scope: Merchant, ScopeID: merchantA, Value: json.RawMessage(` 30 `)}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if n, r, _ := f.svc.Int(ctx, key, merchantA); n != 30 || r.Source != "merchant" {
		t.Fatalf("merchant A: %d %+v", n, r)
	}
	if n, r, _ := f.svc.Int(ctx, key, merchantB); n != 60 || r.Source != "platform" {
		t.Fatalf("merchant B: %d %+v", n, r)
	}
	// Platform-only keys ignore the merchant even if one is given.
	if n, r, _ := f.svc.Int(ctx, "api.page_size.default", merchantA); n != 20 || r.Source != "default" {
		t.Fatalf("platform-only key: %d %+v", n, r)
	}
}

func TestPermissionsAndScopeRules(t *testing.T) {
	f := setup(t)
	cases := []struct {
		name string
		who  actor.Actor
		c    Change
		code string
	}{
		{"member cannot change platform", ownerA, Change{Key: "auth.session.idle_timeout_minutes", Scope: Platform, Value: json.RawMessage(`60`)}, "forbidden"},
		{"member cannot change another merchant", ownerA, Change{Key: "auth.session.idle_timeout_minutes", Scope: Merchant, ScopeID: merchantB, Value: json.RawMessage(`60`)}, "forbidden"},
		{"missing permission", viewerA, Change{Key: "auth.session.idle_timeout_minutes", Scope: Merchant, ScopeID: merchantA, Value: json.RawMessage(`60`)}, "forbidden"},
		{"scope not allowed", admin, Change{Key: "api.page_size.default", Scope: Merchant, ScopeID: merchantA, Value: json.RawMessage(`10`)}, "validation_failed"},
		{"out of range", admin, Change{Key: "api.page_size.default", Scope: Platform, Value: json.RawMessage(`1000`)}, "validation_failed"},
		{"wrong type", admin, Change{Key: "auth.admin_requires_passkey", Scope: Platform, Value: json.RawMessage(`"yes"`)}, "validation_failed"},
		{"not json", admin, Change{Key: "api.page_size.default", Scope: Platform, Value: json.RawMessage(`{`)}, "validation_failed"},
		{"in the past", admin, Change{Key: "api.page_size.default", Scope: Platform, Value: json.RawMessage(`10`), EffectiveFrom: time.Now().Add(-time.Hour)}, "validation_failed"},
		{"unknown key", admin, Change{Key: "no.such.key", Scope: Platform, Value: json.RawMessage(`1`)}, "not_found"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := f.svc.Set(as(c.who), c.c)
			var p *problem.Problem
			if !errors.As(err, &p) || p.Code != c.code {
				t.Fatalf("want %s, got %v", c.code, err)
			}
		})
	}
	if _, err := f.svc.Set(context.Background(), Change{Key: "api.page_size.default", Scope: Platform, Value: json.RawMessage(`10`)}); err == nil {
		t.Fatal("a change without an actor must fail")
	}
}

func TestVersionsHistoryAndScheduledValues(t *testing.T) {
	f := setup(t)
	key := "api.page_size.default"
	v1, err := f.svc.Set(as(admin), Change{Key: key, Scope: Platform, Value: json.RawMessage(`25`), Reason: "bigger pages"})
	if err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(48 * time.Hour)
	v2, err := f.svc.Set(as(admin), Change{Key: key, Scope: Platform, Value: json.RawMessage(`50`), EffectiveFrom: future})
	if err != nil {
		t.Fatal(err)
	}
	if v1.Version != 1 || v2.Version != 2 {
		t.Fatalf("versions %d, %d", v1.Version, v2.Version)
	}
	ctx := context.Background()
	if n, r, _ := f.svc.Int(ctx, key, ""); n != 25 || r.VersionID != v1.ID {
		t.Fatalf("before schedule: %d %+v", n, r)
	}
	h, err := f.svc.History(ctx, key, Platform, "")
	if err != nil || len(h) != 2 || h[0].ID != v2.ID {
		t.Fatalf("history = %+v, %v", h, err)
	}

	f.svc.now = func() time.Time { return future.Add(time.Minute) }
	if n, r, _ := f.svc.Int(ctx, key, ""); n != 50 || r.VersionID != v2.ID {
		t.Fatalf("after schedule: %d %+v", n, r)
	}
}

func TestOtherProcessSeesChangeAfterReload(t *testing.T) {
	f := setup(t)
	other := New(f.pool)
	if err := other.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Set(as(admin), Change{Key: "api.page_size.default", Scope: Platform, Value: json.RawMessage(`42`)}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if n, _, _ := other.Int(ctx, "api.page_size.default", ""); n != 20 {
		t.Fatalf("before TTL the other process may still see the old value; got %d", n)
	}
	other.now = func() time.Time { return time.Now().Add(31 * time.Second) }
	if n, _, _ := other.Int(ctx, "api.page_size.default", ""); n != 42 {
		t.Fatalf("after TTL the other process must reload; got %d", n)
	}
}

func TestValuesAreAppendOnlyAndAudited(t *testing.T) {
	f := setup(t)
	ctx := actor.With(context.Background(), admin)
	v, err := f.svc.Set(ctx, Change{Key: "demo.sandbox.ttl_hours", Scope: Platform, Value: json.RawMessage(`12`), Reason: "shorter demo life"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.pool.Exec(context.Background(), "UPDATE value SET value = '99' WHERE id = $1", v.ID)
	requireCode(t, err, "42501")
	_, err = f.pool.Exec(context.Background(), "DELETE FROM value WHERE id = $1", v.ID)
	requireCode(t, err, "42501")

	events, err := audit.NewReader(f.auditPool).List(context.Background(), audit.Query{TargetType: "setting", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Action != "settings.value.set" || events[0].ActorID != admin.ID ||
		events[0].Reason == nil || *events[0].Reason != "shorter demo life" {
		t.Fatalf("audit events = %+v", events)
	}

	// The settings role may append to the audit log but never read or change it.
	_, err = f.pool.Exec(context.Background(), "SELECT * FROM audit.event")
	requireCode(t, err, "42501")
	_, err = f.auditPool.Exec(context.Background(), "DELETE FROM event")
	requireCode(t, err, "42501")
}

func requireCode(t *testing.T, err error, code string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != code {
		t.Fatalf("want SQLSTATE %s, got %v", code, err)
	}
}
