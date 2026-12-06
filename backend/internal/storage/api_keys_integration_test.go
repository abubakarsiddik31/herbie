package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
)

func TestAPIKeysLifecycleAndCap(t *testing.T) {
	pool, _ := newTempTestDatabase(t)
	ctx := context.Background()
	if err := Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	users := NewUsers(pool)
	hash, _ := auth.HashPassword("longenough1")
	user, err := users.Create(ctx, "apikeys@test.dev", hash)
	if err != nil {
		t.Fatal(err)
	}
	store := NewAPIKeys(pool)

	// Concurrent creates race for 3 active slots; exactly 3 win.
	const maxActive = 3
	const attempts = 10
	var wg sync.WaitGroup
	results := make(chan error, attempts)
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := store.Create(ctx, APIKey{
				UserID: user.ID, Name: fmt.Sprintf("k%d", i), Prefix: "p",
				KeyHash: fmt.Sprintf("hash-%d", i),
				Scopes:  []string{"models:read"},
			}, maxActive)
			results <- err
		}(i)
	}
	wg.Wait()
	close(results)
	ok, conflicts := 0, 0
	for err := range results {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrConflict):
			conflicts++
		default:
			t.Fatalf("unexpected create error: %v", err)
		}
	}
	if ok != maxActive || conflicts != attempts-maxActive {
		t.Fatalf("cap race: %d ok, %d conflict; want %d/%d", ok, conflicts, maxActive, attempts-maxActive)
	}

	rows, err := store.ListByUser(ctx, user.ID)
	if err != nil || len(rows) != maxActive {
		t.Fatalf("list = %d rows, err %v", len(rows), err)
	}
	// Which attempts won the cap race is nondeterministic; exercise the
	// winner's hash path with one of the rows that actually landed.
	got, err := store.GetByHash(ctx, rows[0].KeyHash)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Active(time.Now()) {
		t.Fatalf("new key must be active: %+v", got)
	}
	if _, err := store.GetByHash(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing hash: %v", err)
	}

	revoked, err := store.Revoke(ctx, user.ID, got.ID)
	if err != nil || !revoked {
		t.Fatalf("revoke = %v, %v", revoked, err)
	}
	revoked, err = store.Revoke(ctx, user.ID, got.ID)
	if err != nil || revoked {
		t.Fatalf("second revoke = %v, %v; want false/nil", revoked, err)
	}
	// Revoking frees a cap slot.
	if _, err := store.Create(ctx, APIKey{
		UserID: user.ID, Name: "after", Prefix: "p", KeyHash: "hash-after",
		Scopes: []string{"chat:completions:create"},
	}, maxActive); err != nil {
		t.Fatalf("create after revoke: %v", err)
	}
}

func TestAPIKeysExportResetAndCascade(t *testing.T) {
	pool, _ := newTempTestDatabase(t)
	ctx := context.Background()
	if err := Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	users := NewUsers(pool)
	hash, _ := auth.HashPassword("longenough1")
	user, err := users.Create(ctx, "apikeys2@test.dev", hash)
	if err != nil {
		t.Fatal(err)
	}
	store := NewAPIKeys(pool)
	key, err := store.Create(ctx, APIKey{
		UserID: user.ID, Name: "exported", Prefix: "prefix123",
		KeyHash: "supersecrethashvalue",
		Scopes:  []string{"models:read"},
	}, 20)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.TouchUsed(ctx, key.ID); err != nil {
		t.Fatal(err)
	}

	// Export includes key metadata but never the hash.
	var buf bytes.Buffer
	if _, err := NewAccounts(pool).WriteExport(ctx, user.ID, &buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, "apiKeys") || !strings.Contains(out, "prefix123") {
		t.Fatalf("export missing apiKeys metadata:\n%.400s", out)
	}
	if strings.Contains(out, "supersecrethashvalue") || strings.Contains(out, "key_hash") || strings.Contains(out, "keyHash") {
		t.Fatalf("export leaked key hash:\n%.400s", out)
	}

	// Password reset revokes all active keys in the same transaction.
	tokens := NewAuthTokens(pool)
	resetHash := "resettokenhash"
	if err := tokens.Create(ctx, user.ID, resetHash, auth.PurposeResetPassword, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	newHash, _ := auth.HashPassword("evenlongerpassword")
	if _, err := tokens.ConsumeReset(ctx, resetHash, newHash, time.Now()); err != nil {
		t.Fatal(err)
	}
	after, err := store.GetByHash(ctx, "supersecrethashvalue")
	if err != nil {
		t.Fatal(err)
	}
	if after.RevokedAt == nil {
		t.Fatal("password reset must revoke api keys")
	}

	// Deleting the user cascades the keys away.
	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetByHash(ctx, "supersecrethashvalue"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("keys must cascade on user delete, got %v", err)
	}
}
