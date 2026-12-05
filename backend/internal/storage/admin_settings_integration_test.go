package storage

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestProviderSettingsRoundTrip(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	ps := NewProviderSettings(pool)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM provider_settings WHERE provider = 'anthropic'`)
	})

	if err := ps.ClearKey(ctx, "anthropic", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("clear without key = %v", err)
	}
	if err := ps.SetKey(ctx, "anthropic", []byte(`{"v":1}`), ""); err != nil {
		t.Fatalf("set key: %v", err)
	}
	if err := ps.SetEnabled(ctx, "anthropic", false, ""); err != nil {
		t.Fatalf("set enabled: %v", err)
	}
	rows, err := ps.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got *ProviderSetting
	for i := range rows {
		if rows[i].Provider == "anthropic" {
			got = &rows[i]
		}
	}
	if got == nil || got.Enabled || len(got.Encrypted) == 0 {
		t.Fatalf("row = %+v", got)
	}
	if err := ps.ClearKey(ctx, "anthropic", ""); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if err := ps.SetKey(ctx, "bogus", []byte(`{}`), ""); err == nil {
		t.Fatal("unknown provider must violate the check constraint")
	}
}

func TestAppSettingsRoundTrip(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	as := NewAppSettings(pool)
	const key = "test_setting"
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM app_settings WHERE key = $1`, key) })

	if _, err := as.Get(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get missing = %v", err)
	}
	if err := as.Set(ctx, key, []byte(`{"a":1}`), ""); err != nil {
		t.Fatal(err)
	}
	if err := as.Set(ctx, key, []byte(`{"a":2}`), ""); err != nil {
		t.Fatal(err)
	}
	raw, err := as.Get(ctx, key)
	var got map[string]int
	if err != nil || json.Unmarshal(raw, &got) != nil || got["a"] != 2 || len(got) != 1 {
		t.Fatalf("get = %s %v", raw, err)
	}
}
