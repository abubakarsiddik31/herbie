package storage

import (
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrNotFound  = errors.New("storage: not found")
	ErrDuplicate = errors.New("storage: duplicate")
	// ErrConflict: a guarded state transition found the row in another state.
	ErrConflict = errors.New("storage: state conflict")
	// ErrInvalid: the row would violate a data invariant (e.g. a CHECK
	// constraint). Callers surface it as 4xx, never as a 500.
	ErrInvalid = errors.New("storage: invalid")
)

// pgxErrNoRows aliases pgx.ErrNoRows so repos can map it to ErrNotFound
// without importing pgx in every file.
var pgxErrNoRows = pgx.ErrNoRows

func isDuplicate(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// isCheckViolation reports a violated CHECK constraint (23514): the payload
// broke a table invariant and must read as a caller error, not a fault.
func isCheckViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23514"
}
