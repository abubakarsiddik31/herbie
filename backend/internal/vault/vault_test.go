package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func legacyEnvelope(t *testing.T, secret string, plaintext []byte) json.RawMessage {
	t.Helper()
	h := sha256.Sum256([]byte(secret))
	block, err := aes.NewCipher(h[:])
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	sealed := gcm.Seal(nonce, nonce, plaintext, nil)
	return json.RawMessage(`{"_enc":"` + base64.StdEncoding.EncodeToString(sealed) + `"}`)
}

func mustRing(t *testing.T, primary Key, others ...Key) *Ring {
	t.Helper()
	r, err := NewRing(primary, others...)
	if err != nil {
		t.Fatalf("NewRing: %v", err)
	}
	return r
}

func TestVaultEncryptDecrypt(t *testing.T) {
	v := New("super-secret-master-key-12345678")

	original := []byte(`{"token":"ghp_abcdef12345678901234","username":"testuser"}`)
	encrypted, err := v.Encrypt(original)
	if err != nil {
		t.Fatalf("encrypt failed: %v", err)
	}

	if strings.Contains(string(encrypted), "ghp_abcdef12345678901234") {
		t.Fatalf("encrypted payload leaked plaintext: %s", string(encrypted))
	}

	decrypted, err := v.Decrypt(encrypted)
	if err != nil {
		t.Fatalf("decrypt failed: %v", err)
	}

	if string(decrypted) != string(original) {
		t.Fatalf("expected %s, got %s", string(original), string(decrypted))
	}
}

func TestVaultBackwardCompatibilityPlaintext(t *testing.T) {
	v := New("super-secret-master-key-12345678")

	plain := json.RawMessage(`{"token":"my-old-token"}`)
	decrypted, err := v.Decrypt(plain)
	if err != nil {
		t.Fatalf("expected no error for plaintext backward compat: %v", err)
	}
	if string(decrypted) != string(plain) {
		t.Fatalf("expected %s, got %s", string(plain), string(decrypted))
	}
}

func TestVaultTamperedCiphertext(t *testing.T) {
	v := New("super-secret-master-key-12345678")
	original := []byte(`{"token":"secret"}`)
	encrypted, err := v.Encrypt(original)
	if err != nil {
		t.Fatalf("encrypt failed: %v", err)
	}

	var env encryptedEnvelope
	if err := json.Unmarshal(encrypted, &env); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}

	data, _ := base64.StdEncoding.DecodeString(env.Enc)
	data[len(data)-1] ^= 0xFF // Flip bits in GCM tag
	env.Enc = base64.StdEncoding.EncodeToString(data)
	tampered, _ := json.Marshal(env)

	_, err = v.Decrypt(tampered)
	if err == nil {
		t.Fatal("expected error on tampered ciphertext, got nil")
	}
}

func TestRedactSecrets(t *testing.T) {
	secrets := []string{"super_private_token_xyz"}

	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "known secret",
			input:    "Error: failed connecting with super_private_token_xyz to server",
			expected: "Error: failed connecting with [REDACTED_SECRET] to server",
		},
		{
			name:     "bearer token",
			input:    "Authorization: Bearer mySecretToken123456",
			expected: "Authorization: Bearer [REDACTED_TOKEN]",
		},
		{
			name:     "github token pattern",
			input:    "Found token ghp_1234567890abcdef1234 in response",
			expected: "Found token [REDACTED_GITHUB_TOKEN] in response",
		},
		{
			name:     "slack token pattern",
			input:    "Using xoxb-1234567890-abcdefghij",
			expected: "Using [REDACTED_SLACK_TOKEN]",
		},
		{
			name:     "openai api key pattern",
			input:    "API key: sk-abcdefghijklmnopqrstuvwxyz123456",
			expected: "API key: [REDACTED_API_KEY]",
		},
		{
			name:     "herbie api key pattern",
			input:    "key hbk_0123456789abcdef_AbCdEfGhIjKlMnOpQrStUvWxYz0123456789abcd leaked",
			expected: "key [REDACTED_API_KEY] leaked",
		},
		{
			name:     "json secret field",
			input:    `{"status":"ok","token":"my-super-secret-token"}`,
			expected: `{"status":"ok","token":"[REDACTED]"}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			actual := RedactSecrets(tc.input, secrets)
			if actual != tc.expected {
				t.Fatalf("expected:\n%q\ngot:\n%q", tc.expected, actual)
			}
		})
	}
}

func TestSanitizeValue(t *testing.T) {
	secrets := []string{"super_secret_val"}
	data := map[string]any{
		"message": "Hello super_secret_val",
		"auth":    "Bearer 12345678abcdef",
		"nested": []any{
			"sk-123456789012345678901234",
			123,
		},
	}

	sanitized := SanitizeValue(data, secrets).(map[string]any)
	if sanitized["message"] != "Hello [REDACTED_SECRET]" {
		t.Errorf("expected redacted message, got %v", sanitized["message"])
	}
	if sanitized["auth"] != "Bearer [REDACTED_TOKEN]" {
		t.Errorf("expected redacted auth, got %v", sanitized["auth"])
	}
	nestedList := sanitized["nested"].([]any)
	if nestedList[0] != "[REDACTED_API_KEY]" {
		t.Errorf("expected redacted api key, got %v", nestedList[0])
	}
	if nestedList[1] != 123 {
		t.Errorf("expected number intact, got %v", nestedList[1])
	}
}

func TestLegacyEnvelopeDecryptsUnderRing(t *testing.T) {
	legacy := legacyEnvelope(t, "old-secret", []byte("sk-legacy"))
	if id, ok := KeyID(legacy); !ok || id != LegacyKeyID {
		t.Fatalf("KeyID = %q, %v; want %q, true", id, ok, LegacyKeyID)
	}

	ring := mustRing(t, Key{"v1", "new-secret"}, Key{"v0", "old-secret"})
	plain, err := ring.Decrypt(legacy)
	if err != nil || string(plain) != "sk-legacy" {
		t.Fatalf("decrypt legacy: %q, %v", plain, err)
	}
	if !ring.NeedsRotation(legacy) {
		t.Fatal("legacy envelope should need rotation under a v1 primary")
	}
}

func TestLegacyEnvelopeTriedAgainstEveryKey(t *testing.T) {
	legacy := legacyEnvelope(t, "old-secret", []byte("x"))
	ring := mustRing(t, Key{"v2", "newest"}, Key{"mid", "middle"}, Key{"old", "old-secret"})
	plain, err := ring.DecryptStrict(legacy)
	if err != nil || string(plain) != "x" {
		t.Fatalf("decrypt: %q, %v", plain, err)
	}
}

func TestEncryptCarriesPrimaryKeyID(t *testing.T) {
	ring := mustRing(t, Key{"2026-12", "s3cret-primary"})
	enc, err := ring.Encrypt([]byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	if id, ok := KeyID(enc); !ok || id != "2026-12" {
		t.Fatalf("KeyID = %q, %v", id, ok)
	}
	if ring.NeedsRotation(enc) {
		t.Fatal("fresh envelope must not need rotation")
	}
	if ring.PrimaryID() != "2026-12" {
		t.Fatalf("PrimaryID = %q", ring.PrimaryID())
	}
	if got := New("whatever").PrimaryID(); got != LegacyKeyID {
		t.Fatalf("New primary id = %q", got)
	}
}

func TestKeySwapOldRowsDecryptViaPrevious(t *testing.T) {
	oldRing := mustRing(t, Key{"v0", "old-secret"})
	enc, err := oldRing.Encrypt([]byte("payload"))
	if err != nil {
		t.Fatal(err)
	}

	swapped := mustRing(t, Key{"v1", "new-secret"}, Key{"v0", "old-secret"})
	plain, err := swapped.Decrypt(enc)
	if err != nil || string(plain) != "payload" {
		t.Fatalf("decrypt via previous: %q, %v", plain, err)
	}

	fresh, err := swapped.Encrypt([]byte("payload"))
	if err != nil {
		t.Fatal(err)
	}
	if id, _ := KeyID(fresh); id != "v1" {
		t.Fatalf("new writes must use the primary, got %q", id)
	}
	if _, err := mustRing(t, Key{"v0", "old-secret"}).Decrypt(fresh); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("old-only ring reading a v1 row: want ErrUnknownKey, got %v", err)
	}
}

func TestWrongOrUnknownKeyErrors(t *testing.T) {
	enc, err := mustRing(t, Key{"v1", "right"}).Encrypt([]byte("payload"))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := mustRing(t, Key{"v1", "wrong"}).Decrypt(enc); !errors.Is(err, ErrDecryptionFailed) {
		t.Fatalf("same id, wrong secret: want ErrDecryptionFailed, got %v", err)
	}
	if _, err := mustRing(t, Key{"v9", "other"}).Decrypt(enc); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("unknown kid: want ErrUnknownKey, got %v", err)
	}

	legacy := legacyEnvelope(t, "right", []byte("payload"))
	if _, err := mustRing(t, Key{"v1", "wrong"}, Key{"v0", "alsowrong"}).Decrypt(legacy); !errors.Is(err, ErrDecryptionFailed) {
		t.Fatalf("legacy with no matching key: want ErrDecryptionFailed, got %v", err)
	}
}

func TestDecryptStrictRejectsNonEnvelope(t *testing.T) {
	ring := mustRing(t, Key{"v1", "k"})
	for _, raw := range []string{`{"token":"plain"}`, `"str"`, `null`, ``} {
		if _, err := ring.DecryptStrict(json.RawMessage(raw)); !errors.Is(err, ErrNotEncrypted) {
			t.Errorf("DecryptStrict(%q) = %v, want ErrNotEncrypted", raw, err)
		}
	}
	if _, ok := KeyID(json.RawMessage(`{"token":"plain"}`)); ok {
		t.Fatal("KeyID must report not-an-envelope for plaintext")
	}
	if ring.NeedsRotation(json.RawMessage(`{"token":"plain"}`)) {
		t.Fatal("plaintext does not need rotation")
	}
}

func TestNewRingValidation(t *testing.T) {
	cases := map[string][]Key{
		"empty primary id":     {{"", "s"}},
		"empty primary secret": {{"v1", ""}},
		"duplicate id":         {{"v1", "a"}, {"v1", "b"}},
		"empty previous id":    {{"v1", "a"}, {"", "b"}},
	}
	for name, keys := range cases {
		if _, err := NewRing(keys[0], keys[1:]...); !errors.Is(err, ErrInvalidKeyRing) {
			t.Errorf("%s: want ErrInvalidKeyRing, got %v", name, err)
		}
	}
}

func TestEnvelopeFormatIsStable(t *testing.T) {
	enc, err := mustRing(t, Key{"v1", "k"}).Encrypt([]byte("p"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]string
	if err := json.Unmarshal(enc, &m); err != nil {
		t.Fatal(err)
	}
	if len(m) != 2 || m["kid"] != "v1" || m["_enc"] == "" {
		t.Fatalf("unexpected envelope shape: %s", enc)
	}
}

func TestNeedsRotationKidlessEnvelopeRequiresPrimaryToOpenIt(t *testing.T) {
	legacy := legacyEnvelope(t, "old-secret", []byte(`{"a":1}`))

	sameID, err := NewRing(Key{ID: LegacyKeyID, Secret: "new-secret"}, Key{ID: "old", Secret: "old-secret"})
	if err != nil {
		t.Fatal(err)
	}
	if !sameID.NeedsRotation(legacy) {
		t.Fatal("kid-less envelope sealed by a previous key must need rotation when the primary id is v0")
	}

	own := legacyEnvelope(t, "new-secret", []byte(`{"a":1}`))
	if sameID.NeedsRotation(own) {
		t.Fatal("kid-less envelope opened by the primary key must not need rotation")
	}

	renamed, err := NewRing(Key{ID: "v1", Secret: "new-secret"}, Key{ID: LegacyKeyID, Secret: "old-secret"})
	if err != nil {
		t.Fatal(err)
	}
	if !renamed.NeedsRotation(legacy) {
		t.Fatal("kid-less envelope must need rotation when the primary id is not v0")
	}
}
