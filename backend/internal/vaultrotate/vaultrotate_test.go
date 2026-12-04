package vaultrotate

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/abubakarsiddik31/golem-chatbot/internal/vault"
)

func ring(t *testing.T, primary vault.Key, others ...vault.Key) *vault.Ring {
	t.Helper()
	r, err := vault.NewRing(primary, others...)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func envelope(t *testing.T, r *vault.Ring, plain string) []byte {
	t.Helper()
	enc, err := r.Encrypt([]byte(plain))
	if err != nil {
		t.Fatal(err)
	}
	return enc
}

func TestPlanRotatesOnlyRowsOutsidePrimary(t *testing.T) {
	oldRing := ring(t, vault.Key{ID: "v0", Secret: "old"})
	newRing := ring(t, vault.Key{ID: "v1", Secret: "new"}, vault.Key{ID: "v0", Secret: "old"})

	rows := []row{
		{table: "t", id: "a", data: envelope(t, oldRing, `{"k":"secret-a"}`)},
		{table: "t", id: "b", data: envelope(t, newRing, `{"k":"secret-b"}`)},
	}
	rep := newReport()
	ups, err := plan(newRing, rows, Options{}, &rep)
	if err != nil {
		t.Fatal(err)
	}
	if len(ups) != 1 || ups[0].id != "a" {
		t.Fatalf("expected only row a to rotate, got %+v", ups)
	}
	got, err := newRing.DecryptStrict(ups[0].newData)
	if err != nil || string(got) != `{"k":"secret-a"}` {
		t.Fatalf("rotated value: %q, %v", got, err)
	}
	if id, _ := vault.KeyID(ups[0].newData); id != "v1" {
		t.Fatalf("rotated under %q, want v1", id)
	}
	if rep.Rotated != 1 || rep.After["v1"] != 2 || rep.After["v0"] != 0 {
		t.Fatalf("report = %+v", rep)
	}
}

func TestPlanIsIdempotent(t *testing.T) {
	oldRing := ring(t, vault.Key{ID: "v0", Secret: "old"})
	newRing := ring(t, vault.Key{ID: "v1", Secret: "new"}, vault.Key{ID: "v0", Secret: "old"})
	rows := []row{{table: "t", id: "a", data: envelope(t, oldRing, "x")}}

	rep := newReport()
	ups, err := plan(newRing, rows, Options{}, &rep)
	if err != nil || len(ups) != 1 {
		t.Fatalf("first pass: %v %d", err, len(ups))
	}
	rows[0].data = ups[0].newData

	rep = newReport()
	ups, err = plan(newRing, rows, Options{}, &rep)
	if err != nil || len(ups) != 0 || rep.Rotated != 0 {
		t.Fatalf("second pass must be a no-op: %v %d %+v", err, len(ups), rep)
	}
}

func TestPlanPlaintextSkippedByDefault(t *testing.T) {
	r := ring(t, vault.Key{ID: "v1", Secret: "new"})
	rows := []row{{table: "t", id: "p", data: []byte(`{"token":"plain"}`)}}

	rep := newReport()
	ups, err := plan(r, rows, Options{}, &rep)
	if err != nil || len(ups) != 0 || rep.SkippedPlaintext != 1 || rep.After[PlaintextBucket] != 1 {
		t.Fatalf("default: %v %d %+v", err, len(ups), rep)
	}

	rep = newReport()
	ups, err = plan(r, rows, Options{IncludePlaintext: true}, &rep)
	if err != nil || len(ups) != 1 {
		t.Fatalf("include: %v %d", err, len(ups))
	}
	got, err := r.DecryptStrict(ups[0].newData)
	if err != nil || string(got) != `{"token":"plain"}` {
		t.Fatalf("plaintext round trip: %q, %v", got, err)
	}
	if rep.SkippedPlaintext != 0 || rep.After["v1"] != 1 {
		t.Fatalf("report = %+v", rep)
	}
}

func TestPlanErrorNamesRowNotPlaintext(t *testing.T) {
	good := ring(t, vault.Key{ID: "v0", Secret: "old"})
	other := ring(t, vault.Key{ID: "v0", Secret: "different"})
	r := ring(t, vault.Key{ID: "v1", Secret: "new"}, vault.Key{ID: "v0", Secret: "old"})

	rows := []row{
		{table: "workflow_credentials", id: "ok", data: envelope(t, good, "PLAINTEXT-SENTINEL-1")},
		{table: "workflow_credentials", id: "bad-row", data: envelope(t, other, "PLAINTEXT-SENTINEL-2")},
	}
	rep := newReport()
	ups, err := plan(r, rows, Options{}, &rep)
	if err == nil {
		t.Fatal("expected error")
	}
	if ups != nil {
		t.Fatal("no updates may be returned on error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "workflow_credentials") || !strings.Contains(msg, "bad-row") {
		t.Fatalf("error must name table and row: %v", err)
	}
	if strings.Contains(msg, "PLAINTEXT-SENTINEL") {
		t.Fatalf("error leaked plaintext: %v", err)
	}
	if !errors.Is(err, vault.ErrDecryptionFailed) {
		t.Fatalf("want ErrDecryptionFailed in chain, got %v", err)
	}
}

func TestPlanUnknownKeyIDAborts(t *testing.T) {
	stranger := ring(t, vault.Key{ID: "v7", Secret: "s"})
	r := ring(t, vault.Key{ID: "v1", Secret: "new"})
	rows := []row{{table: "user_provider_keys", id: "u/openai", data: envelope(t, stranger, "x")}}
	rep := newReport()
	if _, err := plan(r, rows, Options{}, &rep); !errors.Is(err, vault.ErrUnknownKey) {
		t.Fatalf("want ErrUnknownKey, got %v", err)
	}
}

func TestBucketLabels(t *testing.T) {
	r := ring(t, vault.Key{ID: "v3", Secret: "s"})
	if got := bucket(envelope(t, r, "x")); got != "v3" {
		t.Fatalf("bucket = %q", got)
	}
	if got := bucket([]byte(`{"_enc":"AAAA"}`)); got != "v0" {
		t.Fatalf("legacy bucket = %q", got)
	}
	if got := bucket(json.RawMessage(`{}`)); got != PlaintextBucket {
		t.Fatalf("plaintext bucket = %q", got)
	}
}

func TestPlanVerifiesRowsAlreadyUnderPrimary(t *testing.T) {
	wrongSecret := ring(t, vault.Key{ID: "v1", Secret: "not-the-configured-secret"})
	r := ring(t, vault.Key{ID: "v1", Secret: "configured"})
	rows := []row{{table: "user_provider_keys", id: "u/openai", data: envelope(t, wrongSecret, "PLAINTEXT-SENTINEL")}}

	rep := newReport()
	ups, err := plan(r, rows, Options{}, &rep)
	if !errors.Is(err, vault.ErrDecryptionFailed) || ups != nil {
		t.Fatalf("a row labelled with the primary id but unreadable must abort: %v", err)
	}
	if !strings.Contains(err.Error(), "u/openai") || strings.Contains(err.Error(), "PLAINTEXT-SENTINEL") {
		t.Fatalf("error = %v", err)
	}
}
