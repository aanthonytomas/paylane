package audit

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aanthonytomas/settlequill/services/core/internal/platform/actor"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/dbtest"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/reqid"
)

func record(t *testing.T, pool *pgxpool.Pool, ctx context.Context, e Entry) error {
	t.Helper()
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return Record(ctx, tx, e) })
}

func TestRecordAndList(t *testing.T) {
	d := dbtest.New(t)
	pool := d.Module("audit", Migrations())
	// A module with no tables of its own still gets INSERT on audit.event.
	writer := d.Module("payments", nil)

	admin := actor.With(reqid.With(context.Background(), "req_1"), actor.Actor{Type: actor.PlatformAdmin, ID: "adm_1"})
	memberA := actor.With(context.Background(), actor.Actor{Type: actor.Member, ID: "mem_a", MerchantID: "mer_a"})
	memberB := actor.With(context.Background(), actor.Actor{Type: actor.Member, ID: "mem_b", MerchantID: "mer_b"})

	for i, c := range []context.Context{admin, memberA, memberA, memberB} {
		e := Entry{Action: "test.thing.changed", TargetType: "thing", TargetID: string(rune('a' + i)), After: map[string]int{"n": i}}
		if err := record(t, writer, c, e); err != nil {
			t.Fatal(err)
		}
	}
	if err := record(t, writer, context.Background(), Entry{Action: "test.thing.changed", TargetType: "thing"}); err == nil {
		t.Fatal("recording without an actor must fail")
	}
	if err := record(t, writer, admin, Entry{Action: "NotDotted", TargetType: "thing"}); err == nil {
		t.Fatal("an action that is not dotted lower case must be rejected")
	}

	r := NewReader(pool)
	ctx := context.Background()
	platform, err := r.List(ctx, Query{Limit: 10})
	if err != nil || len(platform) != 1 || platform[0].RequestID == nil || *platform[0].RequestID != "req_1" {
		t.Fatalf("platform-level events = %+v, %v", platform, err)
	}
	a, _ := r.List(ctx, Query{MerchantID: "mer_a", Limit: 10})
	if len(a) != 2 {
		t.Fatalf("merchant A sees %d events, want 2 (never merchant B's)", len(a))
	}
	all, _ := r.List(ctx, Query{PlatformWide: true, Limit: 10})
	if len(all) != 4 {
		t.Fatalf("platform-wide = %d, want 4", len(all))
	}

	// Cursor paging returns every event once, newest first.
	page1, _ := r.List(ctx, Query{PlatformWide: true, Limit: 3})
	page2, _ := r.List(ctx, Query{PlatformWide: true, Limit: 3, Before: page1[len(page1)-1].ID})
	if len(page1) != 3 || len(page2) != 1 || page1[0].ID <= page1[1].ID || page2[0].ID >= page1[2].ID {
		t.Fatalf("paging: %d + %d", len(page1), len(page2))
	}
	if _, err := r.List(ctx, Query{Limit: 0}); err == nil {
		t.Fatal("limit 0 must be rejected")
	}

	// Writers cannot read the log, and nobody can rewrite it.
	_, err = writer.Exec(ctx, "SELECT 1 FROM audit.event")
	requireCode(t, err, "42501")
	_, err = pool.Exec(ctx, "UPDATE event SET reason = 'edited'")
	requireCode(t, err, "42501")
	_, err = pool.Exec(ctx, "TRUNCATE event")
	requireCode(t, err, "42501")
}

func requireCode(t *testing.T, err error, code string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != code {
		t.Fatalf("want SQLSTATE %s, got %v", code, err)
	}
}
