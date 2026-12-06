package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

var (
	ErrInvalidCiphertext = errors.New("vault: invalid ciphertext")
	ErrDecryptionFailed  = errors.New("vault: decryption failed")
	ErrNotEncrypted      = errors.New("vault: value is not an encrypted envelope")
	ErrUnknownKey        = errors.New("vault: ciphertext key id is not configured")
	ErrInvalidKeyRing    = errors.New("vault: invalid key ring")
)

// LegacyKeyID names the key of envelopes written before key ids existed.
const LegacyKeyID = "v0"

// Key is one named master secret in a Ring.
type Key struct {
	ID     string
	Secret string
}

type keyEntry struct {
	id  string
	gcm cipher.AEAD
}

// Ring encrypts with its primary key and decrypts with any key it holds, so a
// master secret can be rotated without making existing ciphertext unreadable.
type Ring struct {
	primary keyEntry
	others  []keyEntry
}

// Vault is the AES-256-GCM encryption service used for secrets at rest.
type Vault = Ring

func deriveEntry(id, secret string) keyEntry {
	h := sha256.Sum256([]byte(secret))
	block, err := aes.NewCipher(h[:])
	if err != nil {
		panic("vault: aes key size is fixed at 32 bytes: " + err.Error())
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		panic("vault: gcm over aes block cannot fail: " + err.Error())
	}
	return keyEntry{id: id, gcm: gcm}
}

func newEntry(k Key) (keyEntry, error) {
	if k.ID == "" {
		return keyEntry{}, fmt.Errorf("%w: empty key id", ErrInvalidKeyRing)
	}
	if k.Secret == "" {
		return keyEntry{}, fmt.Errorf("%w: key %q has an empty secret", ErrInvalidKeyRing, k.ID)
	}
	return deriveEntry(k.ID, k.Secret), nil
}

// NewRing builds a Ring that writes with primary and can additionally read
// ciphertext produced by others.
func NewRing(primary Key, others ...Key) (*Ring, error) {
	p, err := newEntry(primary)
	if err != nil {
		return nil, err
	}
	r := &Ring{primary: p}
	seen := map[string]bool{primary.ID: true}
	for _, k := range others {
		if seen[k.ID] {
			return nil, fmt.Errorf("%w: duplicate key id %q", ErrInvalidKeyRing, k.ID)
		}
		seen[k.ID] = true
		e, err := newEntry(k)
		if err != nil {
			return nil, err
		}
		r.others = append(r.others, e)
	}
	return r, nil
}

// New creates a single-key Ring under the legacy key id from a master secret.
func New(masterSecret string) *Vault {
	return &Ring{primary: deriveEntry(LegacyKeyID, masterSecret)}
}

// PrimaryID returns the id of the key used for new writes.
func (r *Ring) PrimaryID() string { return r.primary.id }

type encryptedEnvelope struct {
	Enc string `json:"_enc"`
	KID string `json:"kid,omitempty"`
}

func parseEnvelope(raw json.RawMessage) (encryptedEnvelope, bool) {
	var env encryptedEnvelope
	if len(raw) == 0 {
		return env, false
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.Enc == "" {
		return encryptedEnvelope{}, false
	}
	return env, true
}

// KeyID reports which key id an envelope was written under. Envelopes without
// a kid are legacy (LegacyKeyID). ok is false when raw is not an envelope.
func KeyID(raw json.RawMessage) (id string, ok bool) {
	env, isEnv := parseEnvelope(raw)
	if !isEnv {
		return "", false
	}
	if env.KID == "" {
		return LegacyKeyID, true
	}
	return env.KID, true
}

// NeedsRotation reports whether raw is an envelope not sealed by the primary
// key. Plaintext (non-envelope) values return false. An envelope without a kid
// carries no proof of which key sealed it, so it only counts as already under
// the primary key when the primary key itself opens it.
func (r *Ring) NeedsRotation(raw json.RawMessage) bool {
	env, ok := parseEnvelope(raw)
	if !ok {
		return false
	}
	if env.KID != "" {
		return env.KID != r.primary.id
	}
	if r.primary.id != LegacyKeyID {
		return true
	}
	data, err := base64.StdEncoding.DecodeString(env.Enc)
	if err != nil {
		return true
	}
	_, err = open(r.primary, data)
	return err != nil
}

// Encrypt encrypts plaintext with the primary key and returns a JSON envelope.
func (r *Ring) Encrypt(plaintext []byte) (json.RawMessage, error) {
	nonce := make([]byte, r.primary.gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("generate nonce: %w", err)
	}
	sealed := r.primary.gcm.Seal(nonce, nonce, plaintext, nil)
	return json.Marshal(encryptedEnvelope{
		Enc: base64.StdEncoding.EncodeToString(sealed),
		KID: r.primary.id,
	})
}

// Decrypt decrypts an envelope created by Encrypt. If the input is not
// an encrypted envelope, it returns the raw bytes unmodified for backwards compatibility.
func (r *Ring) Decrypt(raw json.RawMessage) ([]byte, error) {
	if _, ok := parseEnvelope(raw); !ok {
		return raw, nil
	}
	return r.DecryptStrict(raw)
}

// DecryptStrict decrypts an envelope and fails on input that is not one. An
// envelope naming a key id the ring does not hold is an error; a legacy
// envelope without a kid is tried against every key in the ring.
func (r *Ring) DecryptStrict(raw json.RawMessage) ([]byte, error) {
	env, ok := parseEnvelope(raw)
	if !ok {
		return nil, ErrNotEncrypted
	}
	data, err := base64.StdEncoding.DecodeString(env.Enc)
	if err != nil {
		return nil, fmt.Errorf("%w: base64 decode: %v", ErrInvalidCiphertext, err)
	}

	if env.KID != "" {
		for _, e := range r.entries() {
			if e.id == env.KID {
				return open(e, data)
			}
		}
		return nil, fmt.Errorf("%w: %q", ErrUnknownKey, env.KID)
	}

	var lastErr error
	for _, e := range r.entries() {
		plain, err := open(e, data)
		if err == nil {
			return plain, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func (r *Ring) entries() []keyEntry {
	out := make([]keyEntry, 0, 1+len(r.others))
	out = append(out, r.primary)
	return append(out, r.others...)
}

func open(e keyEntry, data []byte) ([]byte, error) {
	ns := e.gcm.NonceSize()
	if len(data) < ns {
		return nil, ErrInvalidCiphertext
	}
	plain, err := e.gcm.Open(nil, data[:ns], data[ns:], nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecryptionFailed, err)
	}
	return plain, nil
}

// Common token regex patterns for redaction
var (
	bearerPattern    = regexp.MustCompile(`(?i)(bearer\s+)([A-Za-z0-9_\-\.~+/=]{8,})`)
	githubPattern    = regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9_]{16,}\b`)
	slackPattern     = regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9\-]{10,}\b`)
	apiKeyPattern    = regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{20,}\b`)
	herbieKeyPattern = regexp.MustCompile(`\bhbk_[A-Za-z0-9_\-]{8,}\b`)
	jsonAuthRegex    = regexp.MustCompile(`(?i)"(password|secret|token|apiKey|access_token|refresh_token)"\s*:\s*"([^"]+)"`)
)

// RedactSecrets scrubs known secret values and common token patterns from strings.
func RedactSecrets(text string, knownSecrets []string) string {
	if text == "" {
		return text
	}

	res := text

	// Redact known secrets first (longest to shortest)
	for _, s := range knownSecrets {
		s = strings.TrimSpace(s)
		if len(s) >= 4 { // Avoid scrubbing short generic substrings
			res = strings.ReplaceAll(res, s, "[REDACTED_SECRET]")
		}
	}

	// Pattern based scrubbing
	res = bearerPattern.ReplaceAllString(res, "${1}[REDACTED_TOKEN]")
	res = githubPattern.ReplaceAllString(res, "[REDACTED_GITHUB_TOKEN]")
	res = slackPattern.ReplaceAllString(res, "[REDACTED_SLACK_TOKEN]")
	res = apiKeyPattern.ReplaceAllString(res, "[REDACTED_API_KEY]")
	res = herbieKeyPattern.ReplaceAllString(res, "[REDACTED_API_KEY]")
	res = jsonAuthRegex.ReplaceAllString(res, `"$1":"[REDACTED]"`)

	return res
}

// SanitizeValue recursively sanitizes strings in arbitrary JSON/Go data structures.
func SanitizeValue(v any, knownSecrets []string) any {
	if v == nil {
		return nil
	}
	switch val := v.(type) {
	case string:
		return RedactSecrets(val, knownSecrets)
	case map[string]any:
		res := make(map[string]any, len(val))
		for k, item := range val {
			res[k] = SanitizeValue(item, knownSecrets)
		}
		return res
	case []any:
		res := make([]any, len(val))
		for i, item := range val {
			res[i] = SanitizeValue(item, knownSecrets)
		}
		return res
	default:
		return v
	}
}
