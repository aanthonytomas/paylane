// Package settings is the registry of everything an admin can change without a deploy
// (ADR-0006). Definitions say what can be set and how it is validated; values are
// versioned, never updated in place, and resolved merchant → platform → default.
//
// Every resolved value carries the ID of the version it came from. Code that moves money
// stores that ID next to the result, so a later change never rewrites what happened.
package settings

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"

	"github.com/aanthonytomas/settlequill/services/core/internal/audit"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/actor"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/ids"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/problem"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations returns the module's SQL migrations.
func Migrations() fs.FS {
	sub, _ := fs.Sub(migrationFiles, "migrations")
	return sub
}

// Scope is where a value applies.
type Scope string

// Scopes, from widest to narrowest.
const (
	Platform Scope = "platform"
	Merchant Scope = "merchant"
)

// DefaultVersionID marks a value that came from the definition's default.
const DefaultVersionID = "default"

// ErrUnknownKey means code asked for a setting that has no definition (a programming error).
var ErrUnknownKey = errors.New("settings: unknown key")

// Definition describes one setting.
type Definition struct {
	Key            string          `json:"key"`
	Category       string          `json:"category"`
	Description    string          `json:"description"`
	Schema         json.RawMessage `json:"schema"`
	Default        json.RawMessage `json:"default"`
	Scopes         []Scope         `json:"scopes"`
	EditPermission string          `json:"edit_permission"`
	AffectsMoney   bool            `json:"affects_money"`
	compiled       *jsonschema.Schema
}

// Version is one stored value.
type Version struct {
	ID            string          `json:"id"`
	Key           string          `json:"key"`
	Scope         Scope           `json:"scope"`
	ScopeID       string          `json:"scope_id"`
	Version       int             `json:"version"`
	Value         json.RawMessage `json:"value"`
	EffectiveFrom time.Time       `json:"effective_from"`
	CreatedAt     time.Time       `json:"created_at"`
	ActorType     string          `json:"actor_type"`
	ActorID       string          `json:"actor_id"`
	Reason        *string         `json:"reason,omitempty"`
}

// Resolved is the value in force for one key and merchant.
type Resolved struct {
	Key       string          `json:"key"`
	Value     json.RawMessage `json:"value"`
	Source    string          `json:"source"`     // "merchant", "platform" or "default"
	VersionID string          `json:"version_id"` // a value ID, or "default"
}

type snapshot struct {
	defs     map[string]*Definition
	values   map[string][]Version // by valueKey; newest effective_from first
	loadedAt time.Time
}

func valueKey(key string, scope Scope, scopeID string) string {
	return key + "|" + string(scope) + "|" + scopeID
}

// Service reads and changes settings using the settings module's pool.
type Service struct {
	pool *pgxpool.Pool
	now  func() time.Time

	mu       sync.RWMutex
	snap     *snapshot
	reloadMu sync.Mutex
}

// New returns a Service. Call Load before use.
func New(pool *pgxpool.Pool) *Service {
	return &Service{pool: pool, now: time.Now}
}

// Load reads all definitions and values into memory. The data set is small (hundreds of
// rows), so a full reload is simpler and safer than incremental updates.
func (s *Service) Load(ctx context.Context) error {
	snap, err := s.read(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.snap = snap
	s.mu.Unlock()
	return nil
}

func (s *Service) read(ctx context.Context) (*snapshot, error) {
	rows, err := s.pool.Query(ctx, `SELECT key, category, description, schema, default_value, scopes,
		edit_permission, affects_money FROM definition`)
	if err != nil {
		return nil, fmt.Errorf("settings: load definitions: %w", err)
	}
	defs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*Definition, error) {
		var d Definition
		var scopes []string
		if err := r.Scan(&d.Key, &d.Category, &d.Description, &d.Schema, &d.Default, &scopes, &d.EditPermission, &d.AffectsMoney); err != nil {
			return nil, err
		}
		for _, sc := range scopes {
			d.Scopes = append(d.Scopes, Scope(sc))
		}
		return &d, nil
	})
	if err != nil {
		return nil, fmt.Errorf("settings: load definitions: %w", err)
	}
	snap := &snapshot{defs: make(map[string]*Definition, len(defs)), values: map[string][]Version{}, loadedAt: s.now()}
	for _, d := range defs {
		if d.compiled, err = compile(d.Key, d.Schema); err != nil {
			return nil, err
		}
		snap.defs[d.Key] = d
	}

	rows, err = s.pool.Query(ctx, `SELECT id, key, scope, scope_id, version, value, effective_from,
		created_at, actor_type, actor_id, reason FROM value`)
	if err != nil {
		return nil, fmt.Errorf("settings: load values: %w", err)
	}
	vals, err := pgx.CollectRows(rows, scanVersion)
	if err != nil {
		return nil, fmt.Errorf("settings: load values: %w", err)
	}
	for _, v := range vals {
		k := valueKey(v.Key, v.Scope, v.ScopeID)
		snap.values[k] = append(snap.values[k], v)
	}
	for k := range snap.values {
		sortVersions(snap.values[k])
	}
	return snap, nil
}

func scanVersion(r pgx.CollectableRow) (Version, error) {
	var v Version
	var scope string
	err := r.Scan(&v.ID, &v.Key, &scope, &v.ScopeID, &v.Version, &v.Value, &v.EffectiveFrom, &v.CreatedAt, &v.ActorType, &v.ActorID, &v.Reason)
	v.Scope = Scope(scope)
	return v, err
}

func sortVersions(vs []Version) {
	sort.Slice(vs, func(i, j int) bool {
		if !vs[i].EffectiveFrom.Equal(vs[j].EffectiveFrom) {
			return vs[i].EffectiveFrom.After(vs[j].EffectiveFrom)
		}
		return vs[i].Version > vs[j].Version
	})
}

func compile(key string, schema json.RawMessage) (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schema))
	if err != nil {
		return nil, fmt.Errorf("settings: schema for %s: %w", key, err)
	}
	c := jsonschema.NewCompiler()
	loc := "mem://settings/" + key
	if err := c.AddResource(loc, doc); err != nil {
		return nil, fmt.Errorf("settings: schema for %s: %w", key, err)
	}
	sch, err := c.Compile(loc)
	if err != nil {
		return nil, fmt.Errorf("settings: schema for %s: %w", key, err)
	}
	return sch, nil
}

// current returns the snapshot, reloading it if it is older than settings.cache.ttl_seconds.
// Changes made through this Service update the snapshot at once; the TTL only bounds how
// long another process's changes take to appear. A LISTEN connection would avoid the TTL
// but would keep Neon's compute from scaling to zero (ADR-0006 amendment).
func (s *Service) current(ctx context.Context) (*snapshot, error) {
	s.mu.RLock()
	snap := s.snap
	s.mu.RUnlock()
	if snap == nil {
		return nil, errors.New("settings: not loaded")
	}
	if s.now().Sub(snap.loadedAt) < ttl(snap, s.now()) {
		return snap, nil
	}
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	s.mu.RLock()
	if s.snap != snap { // another goroutine already reloaded
		snap = s.snap
		s.mu.RUnlock()
		return snap, nil
	}
	s.mu.RUnlock()
	fresh, err := s.read(ctx)
	if err != nil {
		// Serve the last good snapshot rather than failing requests; the next call retries.
		return snap, nil
	}
	s.mu.Lock()
	s.snap = fresh
	s.mu.Unlock()
	return fresh, nil
}

func ttl(snap *snapshot, now time.Time) time.Duration {
	r, err := resolveIn(snap, "settings.cache.ttl_seconds", "", now)
	if err != nil {
		return 30 * time.Second
	}
	var secs int
	if json.Unmarshal(r.Value, &secs) != nil || secs <= 0 {
		return 30 * time.Second
	}
	return time.Duration(secs) * time.Second
}

func resolveIn(snap *snapshot, key, merchantID string, at time.Time) (Resolved, error) {
	d, ok := snap.defs[key]
	if !ok {
		return Resolved{}, fmt.Errorf("%w: %s", ErrUnknownKey, key)
	}
	if merchantID != "" && slices.Contains(d.Scopes, Merchant) {
		if v, ok := inForce(snap.values[valueKey(key, Merchant, merchantID)], at); ok {
			return Resolved{Key: key, Value: v.Value, Source: "merchant", VersionID: v.ID}, nil
		}
	}
	if v, ok := inForce(snap.values[valueKey(key, Platform, string(Platform))], at); ok {
		return Resolved{Key: key, Value: v.Value, Source: "platform", VersionID: v.ID}, nil
	}
	return Resolved{Key: key, Value: d.Default, Source: "default", VersionID: DefaultVersionID}, nil
}

// inForce returns the newest version whose effective_from is not in the future.
func inForce(vs []Version, at time.Time) (Version, bool) {
	for _, v := range vs {
		if !v.EffectiveFrom.After(at) {
			return v, true
		}
	}
	return Version{}, false
}

// Resolve returns the value in force now for key, for merchantID ("" for platform-wide).
func (s *Service) Resolve(ctx context.Context, key, merchantID string) (Resolved, error) {
	snap, err := s.current(ctx)
	if err != nil {
		return Resolved{}, err
	}
	return resolveIn(snap, key, merchantID, s.now())
}

// Decode resolves key and unmarshals its value into dst.
func (s *Service) Decode(ctx context.Context, key, merchantID string, dst any) (Resolved, error) {
	r, err := s.Resolve(ctx, key, merchantID)
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(r.Value, dst); err != nil {
		return r, fmt.Errorf("settings: decode %s: %w", key, err)
	}
	return r, nil
}

// Int resolves an integer setting.
func (s *Service) Int(ctx context.Context, key, merchantID string) (int, Resolved, error) {
	var n int
	r, err := s.Decode(ctx, key, merchantID, &n)
	return n, r, err
}

// Bool resolves a boolean setting.
func (s *Service) Bool(ctx context.Context, key, merchantID string) (bool, Resolved, error) {
	var b bool
	r, err := s.Decode(ctx, key, merchantID, &b)
	return b, r, err
}

// Definitions lists every setting, sorted by category then key, for admin screens.
func (s *Service) Definitions(ctx context.Context) ([]Definition, error) {
	snap, err := s.current(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Definition, 0, len(snap.defs))
	for _, d := range snap.defs {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Category != out[j].Category {
			return out[i].Category < out[j].Category
		}
		return out[i].Key < out[j].Key
	})
	return out, nil
}

// History lists every version set for key at one scope, newest first, including values
// scheduled for the future.
func (s *Service) History(ctx context.Context, key string, scope Scope, scopeID string) ([]Version, error) {
	snap, err := s.current(ctx)
	if err != nil {
		return nil, err
	}
	if _, ok := snap.defs[key]; !ok {
		return nil, problem.NotFound("No setting is called " + key + ".")
	}
	return slices.Clone(snap.values[valueKey(key, scope, normalizeScopeID(scope, scopeID))]), nil
}

func normalizeScopeID(scope Scope, id string) string {
	if scope == Platform {
		return string(Platform)
	}
	return id
}

// Change is a request to set a new value.
type Change struct {
	Key     string
	Scope   Scope
	ScopeID string // merchant ID for Merchant scope; ignored for Platform
	Value   json.RawMessage
	Reason  string
	// EffectiveFrom schedules the value; zero means now. It may not be in the past.
	EffectiveFrom time.Time
}

const minMoneyReason = 10

// Set validates c, stores it as a new version and records it in the audit log, in one
// transaction. The actor comes from ctx.
func (s *Service) Set(ctx context.Context, c Change) (Version, error) {
	a, ok := actor.From(ctx)
	if !ok {
		return Version{}, problem.Unauthenticated("Sign in to change settings.")
	}
	snap, err := s.current(ctx)
	if err != nil {
		return Version{}, err
	}
	d, ok := snap.defs[c.Key]
	if !ok {
		return Version{}, problem.NotFound("No setting is called " + c.Key + ".")
	}
	if err := authorize(a, d, c); err != nil {
		return Version{}, err
	}
	if err := validateChange(d, &c, s.now()); err != nil {
		return Version{}, err
	}

	var v Version
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Serialize versions per key so two admins saving at once get 3 and 4, not 3 and 3.
		if _, err := tx.Exec(ctx, "SELECT 1 FROM definition WHERE key = $1 FOR UPDATE", c.Key); err != nil {
			return err
		}
		var prev Version
		var hasPrev bool
		rows, err := tx.Query(ctx, `SELECT id, key, scope, scope_id, version, value, effective_from,
			created_at, actor_type, actor_id, reason FROM value
			WHERE key = $1 AND scope = $2 AND scope_id = $3 ORDER BY version DESC LIMIT 1`,
			c.Key, string(c.Scope), c.ScopeID)
		if err != nil {
			return err
		}
		if prevs, err := pgx.CollectRows(rows, scanVersion); err != nil {
			return err
		} else if len(prevs) == 1 {
			prev, hasPrev = prevs[0], true
		}

		v = Version{
			ID: ids.New("setv"), Key: c.Key, Scope: c.Scope, ScopeID: c.ScopeID, Version: prev.Version + 1,
			Value: c.Value, EffectiveFrom: c.EffectiveFrom, ActorType: string(a.Type), ActorID: a.ID,
		}
		if c.Reason != "" {
			v.Reason = &c.Reason
		}
		err = tx.QueryRow(ctx, `INSERT INTO value (id, key, scope, scope_id, version, value, effective_from, actor_type, actor_id, reason)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING created_at`,
			v.ID, v.Key, string(v.Scope), v.ScopeID, v.Version, v.Value, v.EffectiveFrom, v.ActorType, v.ActorID, v.Reason).Scan(&v.CreatedAt)
		if err != nil {
			return err
		}

		var before any
		if hasPrev {
			before = map[string]any{"value": prev.Value, "version": prev.Version, "effective_from": prev.EffectiveFrom}
		}
		return audit.Record(ctx, tx, audit.Entry{
			Action:     "settings.value.set",
			TargetType: "setting",
			TargetID:   valueKey(c.Key, c.Scope, c.ScopeID),
			Before:     before,
			After:      map[string]any{"value": v.Value, "version": v.Version, "effective_from": v.EffectiveFrom},
			Reason:     c.Reason,
		})
	})
	if err != nil {
		return Version{}, fmt.Errorf("settings: set %s: %w", c.Key, err)
	}
	s.apply(v)
	return v, nil
}

// apply adds v to the in-memory snapshot (copy on write, so readers never see a half update).
func (s *Service) apply(v Version) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := &snapshot{defs: s.snap.defs, values: make(map[string][]Version, len(s.snap.values)+1), loadedAt: s.snap.loadedAt}
	for k, vs := range s.snap.values {
		next.values[k] = vs
	}
	k := valueKey(v.Key, v.Scope, v.ScopeID)
	vs := append(slices.Clone(next.values[k]), v)
	sortVersions(vs)
	next.values[k] = vs
	s.snap = next
}

func authorize(a actor.Actor, d *Definition, c Change) error {
	if !a.Can(d.EditPermission) {
		return problem.Forbidden("Changing " + d.Key + " needs the " + d.EditPermission + " permission.")
	}
	elevated := a.Type == actor.PlatformAdmin || a.Type == actor.System
	switch c.Scope {
	case Platform:
		if !elevated {
			return problem.Forbidden("Only platform admins can change platform-wide settings.")
		}
	case Merchant:
		if !elevated && a.MerchantID != c.ScopeID {
			return problem.Forbidden("You can only change settings for your own business.")
		}
	}
	return nil
}

func validateChange(d *Definition, c *Change, now time.Time) error {
	if !slices.Contains(d.Scopes, c.Scope) {
		return problem.Validation(d.Key+" cannot be set at "+string(c.Scope)+" level.",
			problem.FieldError{Field: "scope", Code: "scope_not_allowed", Message: "Allowed: " + joinScopes(d.Scopes) + "."})
	}
	c.ScopeID = normalizeScopeID(c.Scope, c.ScopeID)
	if c.Scope == Merchant && !ids.Valid("mer", c.ScopeID) {
		return problem.Validation("A merchant setting needs a merchant ID.",
			problem.FieldError{Field: "scope_id", Code: "invalid", Message: "Use the merchant's ID, like mer_01…"})
	}
	if len(bytes.TrimSpace(c.Value)) == 0 {
		return problem.Validation("A value is required.", problem.FieldError{Field: "value", Code: "required", Message: "Send the new value."})
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(c.Value))
	if err != nil {
		return problem.Validation("The value is not valid JSON.", problem.FieldError{Field: "value", Code: "invalid_json", Message: err.Error()})
	}
	if err := d.compiled.Validate(doc); err != nil {
		return problem.Validation("The value does not fit this setting's rules.",
			problem.FieldError{Field: "value", Code: "out_of_range", Message: schemaMessage(err)})
	}
	// Store the value in canonical form so history diffs are meaningful.
	var buf bytes.Buffer
	if err := json.Compact(&buf, c.Value); err == nil {
		c.Value = buf.Bytes()
	}
	c.Reason = strings.TrimSpace(c.Reason)
	if d.AffectsMoney && len(c.Reason) < minMoneyReason {
		return problem.Validation("This setting changes what customers pay, so a reason is required.",
			problem.FieldError{Field: "reason", Code: "required", Message: fmt.Sprintf("Explain the change in at least %d characters.", minMoneyReason)})
	}
	if c.EffectiveFrom.IsZero() {
		c.EffectiveFrom = now
	} else if c.EffectiveFrom.Before(now.Add(-time.Minute)) {
		return problem.Validation("A change cannot take effect in the past.",
			problem.FieldError{Field: "effective_from", Code: "in_past", Message: "Use now or a future time."})
	}
	c.EffectiveFrom = c.EffectiveFrom.UTC()
	return nil
}

func joinScopes(ss []Scope) string {
	parts := make([]string, len(ss))
	for i, s := range ss {
		parts[i] = string(s)
	}
	return strings.Join(parts, ", ")
}

// schemaMessage turns a jsonschema error into its specific reasons, e.g. "minimum: got 2, want 5".
func schemaMessage(err error) string {
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return err.Error()
	}
	var reasons []string
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) == 0 {
			reasons = append(reasons, e.ErrorKind.LocalizedString(englishPrinter))
			return
		}
		for _, c := range e.Causes {
			walk(c)
		}
	}
	walk(ve)
	return strings.Join(reasons, "; ")
}

var englishPrinter = message.NewPrinter(language.English)
