package vaultrotate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/vault"
	"github.com/jackc/pgx/v5/pgxpool"
)

func tempPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping database test")
	}
	ctx := context.Background()
	admin, err := storage.Open(ctx, base)
	if err != nil {
		t.Fatalf("open admin: %v", err)
	}
	t.Cleanup(admin.Close)

	name := fmt.Sprintf("herbie_rotate_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, fmt.Sprintf(`CREATE DATABASE "%s"`, name)); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("cannot create temporary database: %v", err)
		}
		t.Skipf("cannot create temporary database: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), fmt.Sprintf(`DROP DATABASE IF EXISTS "%s" WITH (FORCE)`, name))
	})

	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	pool, err := storage.Open(ctx, u.String())
	if err != nil {
		t.Fatalf("open temp database: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := storage.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return pool
}

type seeded struct {
	userID string
	credID string
}

func seed(t *testing.T, pool *pgxpool.Pool, old *vault.Ring) seeded {
	t.Helper()
	ctx := context.Background()
	var s seeded
	if err := pool.QueryRow(ctx,
		`INSERT INTO users (email, password_hash, role) VALUES ('rotate@test.dev', 'h', 'user') RETURNING id::text`).Scan(&s.userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	for _, p := range []struct{ provider, key string }{{"openai", "sk-openai-secret"}, {"gemini", "gem-secret"}} {
		enc, err := old.Encrypt([]byte(p.key))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx,
			`INSERT INTO user_provider_keys (user_id, provider, encrypted_key) VALUES ($1::uuid, $2, $3)`,
			s.userID, p.provider, enc); err != nil {
			t.Fatalf("seed provider key: %v", err)
		}
	}
	enc, err := old.Encrypt([]byte(`{"access_token":"gho_secrettoken"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO workflow_credentials (user_id, name, type, provider, data)
		 VALUES ($1::uuid, 'gh', 'oauth', 'github', $2) RETURNING id::text`, s.userID, enc).Scan(&s.credID); err != nil {
		t.Fatalf("seed credential: %v", err)
	}
	return s
}

func snapshot(t *testing.T, pool *pgxpool.Pool) map[string]string {
	t.Helper()
	out := map[string]string{}
	ctx := context.Background()
	for _, q := range []string{
		`SELECT 'upk:' || user_id::text || '/' || provider, encrypted_key::text FROM user_provider_keys`,
		`SELECT 'wc:' || id::text, data::text FROM workflow_credentials`,
	} {
		rows, err := pool.Query(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var k, v string
			if err := rows.Scan(&k, &v); err != nil {
				t.Fatal(err)
			}
			out[k] = v
		}
		rows.Close()
	}
	return out
}

func updatedAts(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var s string
	err := pool.QueryRow(context.Background(), `
		SELECT (SELECT string_agg(updated_at::text, ',' ORDER BY provider) FROM user_provider_keys)
		    || '|' || (SELECT string_agg(updated_at::text, ',') FROM workflow_credentials)`).Scan(&s)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func rings(t *testing.T) (old, rotated *vault.Ring) {
	t.Helper()
	return ring(t, vault.Key{ID: "v0", Secret: "old-secret"}),
		ring(t, vault.Key{ID: "v1", Secret: "new-secret"}, vault.Key{ID: "v0", Secret: "old-secret"})
}

func TestRunDryRunChangesNothing(t *testing.T) {
	pool := tempPool(t)
	old, rotated := rings(t)
	seed(t, pool, old)
	before := snapshot(t, pool)

	rep, err := Run(context.Background(), pool, rotated, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Applied || rep.Before["v0"] != 3 || rep.After["v1"] != 3 || rep.Rotated != 3 {
		t.Fatalf("report = %+v", rep)
	}
	if got := snapshot(t, pool); !equalMaps(before, got) {
		t.Fatal("dry run modified rows")
	}
}

func TestRunApplyRotatesBothTablesAndIsIdempotent(t *testing.T) {
	pool := tempPool(t)
	old, rotated := rings(t)
	s := seed(t, pool, old)
	stamps := updatedAts(t, pool)

	rep, err := Run(context.Background(), pool, rotated, Options{Apply: true})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Applied || rep.Rotated != 3 || rep.After["v1"] != 3 {
		t.Fatalf("report = %+v", rep)
	}

	after := snapshot(t, pool)
	for k, v := range after {
		if id, ok := vault.KeyID([]byte(v)); !ok || id != "v1" {
			t.Fatalf("%s not under v1: %s", k, v)
		}
	}
	newOnly := ring(t, vault.Key{ID: "v1", Secret: "new-secret"})
	if plain, err := newOnly.DecryptStrict([]byte(after["wc:"+s.credID])); err != nil || string(plain) != `{"access_token":"gho_secrettoken"}` {
		t.Fatalf("credential after rotation: %q, %v", plain, err)
	}
	if plain, err := newOnly.DecryptStrict([]byte(after["upk:"+s.userID+"/openai"])); err != nil || string(plain) != "sk-openai-secret" {
		t.Fatalf("provider key after rotation: %q, %v", plain, err)
	}
	if got := updatedAts(t, pool); got != stamps {
		t.Fatalf("updated_at changed: %q -> %q", stamps, got)
	}

	rep, err = Run(context.Background(), pool, rotated, Options{Apply: true})
	if err != nil || rep.Rotated != 0 {
		t.Fatalf("second run: %v %+v", err, rep)
	}
	if got := snapshot(t, pool); !equalMaps(after, got) {
		t.Fatal("idempotent run rewrote rows")
	}
}

func TestRunMidRunFailureLeavesRowsByteIdentical(t *testing.T) {
	pool := tempPool(t)
	old, rotated := rings(t)
	seed(t, pool, old)
	before := snapshot(t, pool)

	calls := 0
	boom := errors.New("injected failure")
	_, err := Run(context.Background(), pool, rotated, Options{
		Apply: true,
		beforeUpdate: func(string, string) error {
			calls++
			if calls == 3 {
				return boom
			}
			return nil
		},
	})
	if !errors.Is(err, boom) {
		t.Fatalf("want injected failure, got %v", err)
	}
	if calls != 3 {
		t.Fatalf("hook calls = %d; two rows must have been updated before the failure", calls)
	}
	after := snapshot(t, pool)
	if !equalMaps(before, after) {
		t.Fatal("rows changed despite rollback")
	}
	for k, v := range after {
		if _, err := old.DecryptStrict([]byte(v)); err != nil {
			t.Fatalf("%s unreadable after failed rotation: %v", k, err)
		}
	}
}

func TestRunUndecryptableRowRollsBackEverything(t *testing.T) {
	pool := tempPool(t)
	old, rotated := rings(t)
	s := seed(t, pool, old)
	stranger := ring(t, vault.Key{ID: "v0", Secret: "someone-else"})
	enc, _ := stranger.Encrypt([]byte("lost"))
	if _, err := pool.Exec(context.Background(),
		`UPDATE workflow_credentials SET data = $2 WHERE id = $1::uuid`, s.credID, enc); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, pool)

	_, err := Run(context.Background(), pool, rotated, Options{Apply: true})
	if !errors.Is(err, vault.ErrDecryptionFailed) {
		t.Fatalf("want decryption failure, got %v", err)
	}
	if got := snapshot(t, pool); !equalMaps(before, got) {
		t.Fatal("rows changed despite a failing row")
	}
}

func TestRunPlaintextSkippedUnlessIncluded(t *testing.T) {
	pool := tempPool(t)
	old, rotated := rings(t)
	s := seed(t, pool, old)
	if _, err := pool.Exec(context.Background(),
		`UPDATE workflow_credentials SET data = '{"token":"legacy-plain"}'::jsonb WHERE id = $1::uuid`, s.credID); err != nil {
		t.Fatal(err)
	}

	rep, err := Run(context.Background(), pool, rotated, Options{Apply: true})
	if err != nil {
		t.Fatal(err)
	}
	if rep.SkippedPlaintext != 1 || rep.Rotated != 2 {
		t.Fatalf("report = %+v", rep)
	}
	var data string
	if err := pool.QueryRow(context.Background(), `SELECT data::text FROM workflow_credentials WHERE id = $1::uuid`, s.credID).Scan(&data); err != nil {
		t.Fatal(err)
	}
	if _, ok := vault.KeyID([]byte(data)); ok {
		t.Fatalf("plaintext row was encrypted without --include-plaintext: %s", data)
	}

	rep, err = Run(context.Background(), pool, rotated, Options{Apply: true, IncludePlaintext: true})
	if err != nil || rep.Rotated != 1 || rep.SkippedPlaintext != 0 {
		t.Fatalf("include run: %v %+v", err, rep)
	}
	if err := pool.QueryRow(context.Background(), `SELECT data::text FROM workflow_credentials WHERE id = $1::uuid`, s.credID).Scan(&data); err != nil {
		t.Fatal(err)
	}
	plain, err := rotated.DecryptStrict([]byte(data))
	var got struct {
		Token string `json:"token"`
	}
	if err != nil || json.Unmarshal(plain, &got) != nil || got.Token != "legacy-plain" {
		t.Fatalf("plaintext after include: %q, %v", plain, err)
	}
}

func equalMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
