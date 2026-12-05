// Package reqid carries the per-request correlation ID across packages so
// storage and logging can stamp it without importing the HTTP layer.
package reqid

import (
	"context"
	"regexp"

	"github.com/google/uuid"
)

type ctxKey struct{}

var valid = regexp.MustCompile(`^[A-Za-z0-9._-]{8,64}$`)

// With returns ctx carrying id.
func With(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxKey{}, id)
}

// From returns the request ID on ctx, or "" when there is none.
func From(ctx context.Context) string {
	id, _ := ctx.Value(ctxKey{}).(string)
	return id
}

// Sanitize accepts a caller-supplied ID only when it is a short run of safe
// characters; anything else is replaced with a fresh UUID so hostile input
// never reaches logs, headers or the database.
func Sanitize(inbound string) string {
	if valid.MatchString(inbound) {
		return inbound
	}
	return uuid.NewString()
}
