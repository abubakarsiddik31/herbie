package httpapi

import (
	"context"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

// API keys: long-lived, scoped credentials for the public /v1 API. Secrets
// are shown once at creation; only their SHA-256 hash is stored, and
// authentication looks keys up by hash only. API-key identity travels in
// its own context keys — never via withUser — so an hbk_… token can never
// satisfy the JWT surface, and vice versa.

// APIKeyStore is the api_keys surface; *storage.APIKeys satisfies it.
type APIKeyStore interface {
	Create(ctx context.Context, key storage.APIKey, maxActive int) (storage.APIKey, error)
	GetByHash(ctx context.Context, keyHash string) (storage.APIKey, error)
	ListByUser(ctx context.Context, userID string) ([]storage.APIKey, error)
	Revoke(ctx context.Context, userID, id string) (bool, error)
	TouchUsed(ctx context.Context, id string) error
}

var _ APIKeyStore = (*storage.APIKeys)(nil)

const (
	ScopeModelsRead            = "models:read"
	ScopeChatCompletionsCreate = "chat:completions:create"

	// maxAPIKeySecretLen bounds a presented bearer before any DB work.
	maxAPIKeySecretLen = 128
	// apiKeyAuthIPMax bounds unauthenticated key-guessing per IP per minute.
	apiKeyAuthIPMax   = 300
	apiKeyAuthWindow  = time.Minute
	defaultMaxAPIKeys = 20
)

var apiKeyScopeAllowlist = []string{ScopeModelsRead, ScopeChatCompletionsCreate}

// canonicalAPIKeyScopes trims, dedupes, and orders scopes into allowlist
// order. At least one known scope is required.
func canonicalAPIKeyScopes(in []string) ([]string, error) {
	seen := map[string]bool{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			return nil, errors.New("scopes must not contain empty entries")
		}
		known := false
		for _, allowed := range apiKeyScopeAllowlist {
			if s == allowed {
				known = true
				break
			}
		}
		if !known {
			return nil, fmt.Errorf("unknown scope %q", s)
		}
		seen[s] = true
	}
	if len(seen) == 0 {
		return nil, errors.New("at least one scope is required")
	}
	out := make([]string, 0, len(seen))
	for _, allowed := range apiKeyScopeAllowlist {
		if seen[allowed] {
			out = append(out, allowed)
		}
	}
	return out, nil
}

// generateAPIKeySecret mints a new secret: hbk_<16 hex chars>_<43-char
// base64url>, plus its lookup hash.
func generateAPIKeySecret() (secret, prefix, hash string, err error) {
	prefixBytes := make([]byte, 8)
	if _, err := cryptorand.Read(prefixBytes); err != nil {
		return "", "", "", err
	}
	secretBytes := make([]byte, 32)
	if _, err := cryptorand.Read(secretBytes); err != nil {
		return "", "", "", err
	}
	prefix = hex.EncodeToString(prefixBytes)
	secret = "hbk_" + prefix + "_" + base64.RawURLEncoding.EncodeToString(secretBytes)
	return secret, prefix, hashAPIKeySecret(secret), nil
}

func hashAPIKeySecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func (s *Server) effectiveMaxAPIKeys() int {
	if s.deps.Cfg.MaxAPIKeysPerUser <= 0 {
		return defaultMaxAPIKeys
	}
	return s.deps.Cfg.MaxAPIKeysPerUser
}

// --- DTOs ---

type apiKeyDTO struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Prefix     string   `json:"prefix"`
	Scopes     []string `json:"scopes"`
	CreatedAt  string   `json:"createdAt"`
	LastUsedAt *string  `json:"lastUsedAt"`
	ExpiresAt  *string  `json:"expiresAt"`
	RevokedAt  *string  `json:"revokedAt"`
}

func toAPIKeyDTO(k storage.APIKey) apiKeyDTO {
	scopes := k.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	return apiKeyDTO{
		ID: k.ID, Name: k.Name, Prefix: k.Prefix, Scopes: scopes,
		CreatedAt:  k.CreatedAt.UTC().Format(timeRFC3339),
		LastUsedAt: formatTimePtr(k.LastUsedAt),
		ExpiresAt:  formatTimePtr(k.ExpiresAt),
		RevokedAt:  formatTimePtr(k.RevokedAt),
	}
}

type createAPIKeyResponse struct {
	apiKeyDTO
	Key string `json:"key"`
}

// --- Management handlers (JWT surface) ---

func (s *Server) handleListAPIKeys(w http.ResponseWriter, r *http.Request) {
	if s.deps.APIKeys == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "api keys are not configured")
		return
	}
	userID, _ := userIDFrom(r.Context())
	rows, err := s.deps.APIKeys.ListByUser(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not list api keys")
		return
	}
	keys := make([]apiKeyDTO, 0, len(rows))
	for _, k := range rows {
		keys = append(keys, toAPIKeyDTO(k))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": s.deps.Cfg.PublicAPIEnabled,
		"keys":    keys,
	})
}

func (s *Server) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) {
	if s.deps.APIKeys == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "api keys are not configured")
		return
	}
	if !s.deps.Cfg.PublicAPIEnabled {
		writeError(w, http.StatusForbidden, "public_api_disabled", "the public API is disabled")
		return
	}
	userID, _ := userIDFrom(r.Context())
	if !s.allowAuth(w, r, "api-key-create", userID) {
		return
	}
	var req struct {
		Name      string   `json:"name"`
		Scopes    []string `json:"scopes"`
		ExpiresAt *string  `json:"expiresAt"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request body")
		return
	}
	name := strings.TrimSpace(storage.SanitizeText(req.Name))
	if n := utf8.RuneCountInString(name); n < 1 || n > 64 {
		writeError(w, http.StatusBadRequest, "validation_error", "name must be 1-64 characters")
		return
	}
	scopes, err := canonicalAPIKeyScopes(req.Scopes)
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	var expiresAt *time.Time
	if req.ExpiresAt != nil {
		t, err := time.Parse(time.RFC3339, *req.ExpiresAt)
		if err != nil {
			writeError(w, http.StatusBadRequest, "validation_error", "expiresAt must be an RFC3339 timestamp")
			return
		}
		if !t.After(s.now()) {
			writeError(w, http.StatusBadRequest, "validation_error", "expiresAt must be in the future")
			return
		}
		expiresAt = &t
	}

	var created storage.APIKey
	var secret string
	for attempt := 0; attempt < 3; attempt++ {
		var prefix, hash string
		secret, prefix, hash, err = generateAPIKeySecret()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not create api key")
			return
		}
		created, err = s.deps.APIKeys.Create(r.Context(), storage.APIKey{
			UserID: userID, Name: name, Prefix: prefix, KeyHash: hash,
			Scopes: scopes, ExpiresAt: expiresAt,
		}, s.effectiveMaxAPIKeys())
		if err == nil {
			break
		}
		if errors.Is(err, storage.ErrDuplicate) {
			continue // hash collision: regenerate (bounded by the loop)
		}
		if errors.Is(err, storage.ErrConflict) {
			writeError(w, http.StatusBadRequest, "api_key_limit_reached", "active api key limit reached")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not create api key")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not create api key")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, createAPIKeyResponse{apiKeyDTO: toAPIKeyDTO(created), Key: secret})
}

func (s *Server) handleRevokeAPIKey(w http.ResponseWriter, r *http.Request) {
	if s.deps.APIKeys == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "api keys are not configured")
		return
	}
	userID, _ := userIDFrom(r.Context())
	id := r.PathValue("id")
	if _, err := uuid.Parse(id); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "api key not found")
		return
	}
	revoked, err := s.deps.APIKeys.Revoke(r.Context(), userID, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not revoke api key")
		return
	}
	if !revoked {
		writeError(w, http.StatusNotFound, "not_found", "api key not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- OpenAI error envelope ---

func writeOpenAIError(w http.ResponseWriter, status int, code, typ string, param any, message string) {
	if sw := findStatusWriter(w); sw != nil {
		sw.errCode = code
	}
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"message": message,
			"type":    typ,
			"param":   param,
			"code":    code,
		},
	})
}

// --- /v1 authentication ---

type apiKeyIdentity struct {
	KeyID  string
	UserID string
	Prefix string
	Scopes []string
}

func (id apiKeyIdentity) hasScope(scope string) bool {
	for _, s := range id.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

func withAPIKey(ctx context.Context, id apiKeyIdentity) context.Context {
	return context.WithValue(ctx, apiKeyKey, id)
}

func apiKeyFrom(ctx context.Context) (apiKeyIdentity, bool) {
	id, ok := ctx.Value(apiKeyKey).(apiKeyIdentity)
	return id, ok
}

func bearerToken(r *http.Request) (string, bool) {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	return token, token != ""
}

// requireAPIKey authenticates /v1 requests with an API key carrying ALL of
// the required scopes. Zero required scopes denies everyone — a bare mount
// must never fail open; endpoints that only need authentication use
// authenticateAPIKey directly.
func (s *Server) requireAPIKey(required []string, next http.Handler) http.Handler {
	return s.authenticateAPIKey(func(w http.ResponseWriter, r *http.Request, id apiKeyIdentity) bool {
		if len(required) == 0 {
			writeOpenAIError(w, http.StatusForbidden, "insufficient_scope", "invalid_request_error", nil, "this endpoint requires a scope")
			return false
		}
		for _, scope := range required {
			if !id.hasScope(scope) {
				writeOpenAIError(w, http.StatusForbidden, "insufficient_scope", "invalid_request_error", scope, "api key is missing required scope "+scope)
				return false
			}
		}
		return true
	}, next)
}

// authenticateAPIKey is the /v1 gate: flag → IP limiter → hash lookup →
// revoked/expired → suspended → authorize callback → last-used touch →
// next. authorize may be nil (any authenticated key).
func (s *Server) authenticateAPIKey(authorize func(http.ResponseWriter, *http.Request, apiKeyIdentity) bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.deps.Cfg.PublicAPIEnabled {
			writeOpenAIError(w, http.StatusNotFound, "public_api_disabled", "invalid_request_error", nil, "the public API is disabled")
			return
		}
		if s.deps.APIKeys == nil {
			writeOpenAIError(w, http.StatusServiceUnavailable, "api_error", "api_error", nil, "api keys are not configured")
			return
		}
		if ok, retry := s.apiAuthIPLimiter.Allow("api-key-auth|" + s.clientIP(r)); !ok {
			secs := int(retry.Seconds())
			if secs < 1 {
				secs = 1
			}
			w.Header().Set("Retry-After", fmt.Sprint(secs))
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeOpenAIError(w, http.StatusTooManyRequests, "rate_limit_exceeded", "rate_limit_error", nil, "too many authentication attempts; try again later")
			return
		}
		token, ok := bearerToken(r)
		if !ok || len(token) > maxAPIKeySecretLen {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeOpenAIError(w, http.StatusUnauthorized, "invalid_api_key", "authentication_error", nil, "invalid API key")
			return
		}
		key, err := s.deps.APIKeys.GetByHash(r.Context(), hashAPIKeySecret(token))
		now := s.now()
		if err != nil || !key.Active(now) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeOpenAIError(w, http.StatusUnauthorized, "invalid_api_key", "authentication_error", nil, "invalid API key")
			return
		}
		if s.budgetsEnabled() {
			row, err := s.budgetRow(r.Context(), key.UserID)
			if err != nil {
				writeOpenAIError(w, http.StatusServiceUnavailable, "api_error", "api_error", nil, "could not verify account status")
				return
			}
			if row.Suspended() {
				writeOpenAIError(w, http.StatusForbidden, "account_suspended", "invalid_request_error", nil, "this account is suspended")
				return
			}
		}
		identity := apiKeyIdentity{KeyID: key.ID, UserID: key.UserID, Prefix: key.Prefix, Scopes: key.Scopes}
		if authorize != nil && !authorize(w, r, identity) {
			return
		}
		if key.LastUsedAt == nil || now.Sub(*key.LastUsedAt) >= time.Minute {
			if err := s.deps.APIKeys.TouchUsed(r.Context(), key.ID); err != nil && s.deps.Log != nil {
				s.deps.Log.Warn("api key touch failed", "err", err, "key_id", key.ID)
			}
		}
		stateFrom(r.Context()).setUser(key.UserID)
		next.ServeHTTP(w, r.WithContext(withAPIKey(r.Context(), identity)))
	})
}
