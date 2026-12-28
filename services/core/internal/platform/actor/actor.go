// Package actor describes who is acting: a signed-in member, an API key, a platform admin
// or the system itself. Identity puts the actor in the request context; modules read it for
// permission checks and audit records.
package actor

import (
	"context"
	"slices"
)

// Type of actor, as stored in audit records.
type Type string

// Actor types.
const (
	Member        Type = "member"         // a merchant's team member, signed in
	APIKey        Type = "api_key"        // a merchant's server using an API key
	PlatformAdmin Type = "platform_admin" // someone who runs Settlequill itself
	System        Type = "system"         // scheduled jobs, migrations, event consumers
)

// Actor is the authenticated caller.
type Actor struct {
	Type Type
	ID   string
	// MerchantID is the tenant the actor works in; empty for platform admins and the system.
	MerchantID string
	// Permissions are resolved from the actor's roles at sign-in (roles live in the database).
	Permissions []string
}

// Can reports whether the actor holds permission p. The system actor can do anything.
func (a Actor) Can(p string) bool {
	return a.Type == System || slices.Contains(a.Permissions, p)
}

// SystemActor is used for work no person started, such as scheduled renewals.
func SystemActor(job string) Actor {
	return Actor{Type: System, ID: "system:" + job}
}

type ctxKey struct{}

// With returns ctx carrying a.
func With(ctx context.Context, a Actor) context.Context {
	return context.WithValue(ctx, ctxKey{}, a)
}

// From returns the actor in ctx and whether one was set.
func From(ctx context.Context) (Actor, bool) {
	a, ok := ctx.Value(ctxKey{}).(Actor)
	return a, ok
}
