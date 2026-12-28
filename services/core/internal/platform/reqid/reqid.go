// Package reqid carries the request ID through a context so logs, errors and audit
// records can all quote the same value.
package reqid

import "context"

type ctxKey struct{}

// Header is the HTTP header that carries the request ID in both directions.
const Header = "X-Request-Id"

// With returns a copy of ctx that carries id.
func With(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKey{}, id)
}

// From returns the request ID in ctx, or "" if there is none.
func From(ctx context.Context) string {
	id, _ := ctx.Value(ctxKey{}).(string)
	return id
}
