// Package audit records who changed what, and lets admins read that history.
//
// Writing: any module calls Record inside its own transaction; its role has INSERT on
// audit.event and nothing else. Reading: only the audit module's own pool can SELECT.
package audit

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aanthonytomas/settlequill/services/core/internal/platform/actor"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/ids"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/reqid"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations returns the module's SQL migrations.
func Migrations() fs.FS {
	sub, _ := fs.Sub(migrationFiles, "migrations")
	return sub
}

// Entry is one change to record.
type Entry struct {
	Action     string // dotted, e.g. "settings.value.set"
	TargetType string // e.g. "setting"
	TargetID   string
	Before     any // nil when the target is new
	After      any // nil when the target is removed
	Reason     string
}

// Record inserts e as the actor in ctx. Call it with the same transaction as the change.
func Record(ctx context.Context, tx pgx.Tx, e Entry) error {
	a, ok := actor.From(ctx)
	if !ok {
		return errors.New("audit: no actor in context")
	}
	before, err := toJSON(e.Before)
	if err != nil {
		return err
	}
	after, err := toJSON(e.After)
	if err != nil {
		return err
	}
	var merchant, reason, request *string
	if a.MerchantID != "" {
		merchant = &a.MerchantID
	}
	if e.Reason != "" {
		reason = &e.Reason
	}
	if r := reqid.From(ctx); r != "" {
		request = &r
	}
	_, err = tx.Exec(ctx, `INSERT INTO audit.event
		(id, actor_type, actor_id, merchant_id, action, target_type, target_id, before, after, reason, request_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		ids.New("aud"), string(a.Type), a.ID, merchant, e.Action, e.TargetType, e.TargetID, before, after, reason, request)
	if err != nil {
		return fmt.Errorf("audit: record %s: %w", e.Action, err)
	}
	return nil
}

func toJSON(v any) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	if raw, ok := v.(json.RawMessage); ok {
		return raw, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("audit: encode: %w", err)
	}
	return b, nil
}

// Event is one stored audit row.
type Event struct {
	ID         string          `json:"id"`
	OccurredAt time.Time       `json:"occurred_at"`
	ActorType  string          `json:"actor_type"`
	ActorID    string          `json:"actor_id"`
	MerchantID *string         `json:"merchant_id"`
	Action     string          `json:"action"`
	TargetType string          `json:"target_type"`
	TargetID   string          `json:"target_id"`
	Before     json.RawMessage `json:"before"`
	After      json.RawMessage `json:"after"`
	Reason     *string         `json:"reason"`
	RequestID  *string         `json:"request_id"`
}

// Reader reads history with the audit module's own pool.
type Reader struct{ pool *pgxpool.Pool }

// NewReader returns a Reader.
func NewReader(pool *pgxpool.Pool) *Reader { return &Reader{pool: pool} }

// Query filters history. Empty fields are ignored. Results are newest first.
type Query struct {
	MerchantID string // "" with PlatformWide=false means platform-level events only
	// PlatformWide lists events from every merchant (platform admins only).
	PlatformWide bool
	TargetType   string
	TargetID     string
	// Before is the cursor: the ID of the last event on the previous page.
	Before string
	Limit  int
}

// List returns events matching q.
func (r *Reader) List(ctx context.Context, q Query) ([]Event, error) {
	if q.Limit <= 0 || q.Limit > 200 {
		return nil, fmt.Errorf("audit: limit must be 1..200, got %d", q.Limit)
	}
	rows, err := r.pool.Query(ctx, `
		SELECT id, occurred_at, actor_type, actor_id, merchant_id, action, target_type, target_id,
		       before, after, reason, request_id
		FROM event
		WHERE ($1 OR merchant_id IS NOT DISTINCT FROM NULLIF($2, ''))
		  AND ($3 = '' OR target_type = $3)
		  AND ($4 = '' OR target_id = $4)
		  AND ($5 = '' OR id < $5)
		ORDER BY id DESC
		LIMIT $6`,
		q.PlatformWide, q.MerchantID, q.TargetType, q.TargetID, q.Before, q.Limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Event, error) {
		var e Event
		err := row.Scan(&e.ID, &e.OccurredAt, &e.ActorType, &e.ActorID, &e.MerchantID, &e.Action,
			&e.TargetType, &e.TargetID, &e.Before, &e.After, &e.Reason, &e.RequestID)
		return e, err
	})
}
