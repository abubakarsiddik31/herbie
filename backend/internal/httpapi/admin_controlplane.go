package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"

	"github.com/abubakarsiddik31/golem-chatbot/internal/budget"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

const budgetDefaultsKey = "budget_defaults"

type ProviderSettingsStore interface {
	List(ctx context.Context) ([]storage.ProviderSetting, error)
	SetEnabled(ctx context.Context, provider string, enabled bool, actorID string) error
	SetKey(ctx context.Context, provider string, encrypted []byte, actorID string) error
	ClearKey(ctx context.Context, provider, actorID string) error
}

type AppSettingsStore interface {
	Get(ctx context.Context, key string) ([]byte, error)
	Set(ctx context.Context, key string, value []byte, actorID string) error
}

var (
	_ ProviderSettingsStore = (*storage.ProviderSettings)(nil)
	_ AppSettingsStore      = (*storage.AppSettings)(nil)
)

// controlPlane is the admin-managed runtime layer over the environment
// config: effective provider keys and the global default-quota overrides.
type controlPlane struct {
	mu       sync.RWMutex
	keys     chat.ProviderKeys
	loaded   bool
	defaults budget.Overrides
}

func (c *controlPlane) defaultsOver(env budget.Limits) budget.Limits {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return budget.Resolve(c.defaults, env)
}

func (s *Server) modelKeys() chat.ProviderKeys {
	s.cp.mu.RLock()
	defer s.cp.mu.RUnlock()
	if !s.cp.loaded {
		return s.deps.ModelKeys
	}
	return s.cp.keys
}

func setProviderKey(keys *chat.ProviderKeys, provider, value string) {
	switch provider {
	case "gemini":
		keys.Gemini = value
	case "openai":
		keys.OpenAI = value
	case "anthropic":
		keys.Anthropic = value
	}
}

// reloadControlPlane recomputes the effective provider keys (environment,
// then admin keys, minus disabled providers) and default quotas from the
// database and pushes the keys into the live agent.
func (s *Server) reloadControlPlane(ctx context.Context) {
	keys := s.deps.ModelKeys
	if s.deps.ProviderSettings != nil {
		rows, err := s.deps.ProviderSettings.List(ctx)
		if err != nil {
			s.logWarn("could not load provider settings", "err", err)
		}
		for _, row := range rows {
			if !row.Enabled {
				setProviderKey(&keys, row.Provider, "")
				continue
			}
			if len(row.Encrypted) == 0 || s.deps.Vault == nil {
				continue
			}
			plain, err := s.deps.Vault.Decrypt(row.Encrypted)
			if err != nil {
				s.logWarn("could not decrypt admin provider key", "provider", row.Provider, "err", err)
				continue
			}
			setProviderKey(&keys, row.Provider, string(plain))
		}
	}
	var defaults budget.Overrides
	if s.deps.AppSettings != nil {
		raw, err := s.deps.AppSettings.Get(ctx, budgetDefaultsKey)
		switch {
		case errors.Is(err, storage.ErrNotFound):
		case err != nil:
			s.logWarn("could not load default quotas", "err", err)
		default:
			var dto budgetLimitsDTO
			if json.Unmarshal(raw, &dto) == nil {
				if l, problem := dto.toStorage(); problem == "" {
					defaults = overridesOf(l)
				}
			}
		}
	}
	s.cp.mu.Lock()
	s.cp.keys, s.cp.loaded = keys, true
	s.cp.defaults = defaults
	s.cp.mu.Unlock()
	s.deps.Agent.SetProviderKeys(keys)
}

func (s *Server) logWarn(msg string, args ...any) {
	if s.deps.Log != nil {
		s.deps.Log.Warn(msg, args...)
	}
}

type adminProviderDTO struct {
	Provider string `json:"provider"`
	Enabled  bool   `json:"enabled"`
	// KeySource is "admin" (stored via this API), "env" (bootstrap
	// environment) or "none". The key itself is never returned.
	KeySource string `json:"keySource"`
	Available bool   `json:"available"`
	Models    int    `json:"models"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

func (s *Server) providerViews(ctx context.Context) ([]adminProviderDTO, error) {
	settings := map[string]storage.ProviderSetting{}
	if s.deps.ProviderSettings != nil {
		rows, err := s.deps.ProviderSettings.List(ctx)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			settings[r.Provider] = r
		}
	}
	live := s.modelKeys()
	counts := map[string]int{}
	for _, m := range chat.Catalog() {
		counts[m.Provider]++
	}
	out := make([]adminProviderDTO, 0, len(byokProviders))
	for _, p := range byokProviders {
		row, hasRow := settings[p]
		dto := adminProviderDTO{Provider: p, Enabled: true, KeySource: "none", Models: counts[p], Available: chat.HasProvider(live, p)}
		if hasRow {
			dto.Enabled = row.Enabled
			dto.UpdatedAt = row.UpdatedAt.UTC().Format(timeRFC3339)
		}
		switch {
		case hasRow && len(row.Encrypted) > 0:
			dto.KeySource = "admin"
		case chat.HasProvider(s.deps.ModelKeys, p):
			dto.KeySource = "env"
		}
		out = append(out, dto)
	}
	return out, nil
}

func (s *Server) providerSettingsReady(w http.ResponseWriter) bool {
	if s.deps.ProviderSettings == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "provider settings not configured")
		return false
	}
	return true
}

func (s *Server) handleAdminListProviders(w http.ResponseWriter, r *http.Request) {
	if !s.providerSettingsReady(w) {
		return
	}
	out, err := s.providerViews(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load providers")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": out})
}

func (s *Server) handleAdminUpdateProvider(w http.ResponseWriter, r *http.Request) {
	if !s.providerSettingsReady(w) {
		return
	}
	provider := r.PathValue("provider")
	if !validProvider(provider) {
		writeError(w, http.StatusBadRequest, "bad_request", "unknown provider")
		return
	}
	var req struct {
		Enabled *bool   `json:"enabled"`
		APIKey  *string `json:"apiKey"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid json body")
		return
	}
	callerID, _ := userIDFrom(r.Context())
	if req.Enabled == nil && req.APIKey == nil {
		writeError(w, http.StatusBadRequest, "validation_error", "enabled or apiKey is required")
		return
	}
	if req.APIKey != nil {
		key := strings.TrimSpace(*req.APIKey)
		if key == "" || len(key) > 512 {
			writeError(w, http.StatusBadRequest, "validation_error", "apiKey must be 1-512 characters")
			return
		}
		if s.deps.Vault == nil {
			writeError(w, http.StatusNotImplemented, "not_implemented", "credential vault not configured")
			return
		}
		encrypted, err := s.deps.Vault.Encrypt([]byte(key))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not store provider key")
			return
		}
		if err := s.deps.ProviderSettings.SetKey(r.Context(), provider, encrypted, callerID); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not store provider key")
			return
		}
	}
	if req.Enabled != nil {
		if err := s.deps.ProviderSettings.SetEnabled(r.Context(), provider, *req.Enabled, callerID); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not update provider")
			return
		}
	}
	s.reloadControlPlane(r.Context())
	s.writeProviderView(w, r, provider)
}

func (s *Server) handleAdminClearProviderKey(w http.ResponseWriter, r *http.Request) {
	if !s.providerSettingsReady(w) {
		return
	}
	provider := r.PathValue("provider")
	if !validProvider(provider) {
		writeError(w, http.StatusBadRequest, "bad_request", "unknown provider")
		return
	}
	callerID, _ := userIDFrom(r.Context())
	if err := s.deps.ProviderSettings.ClearKey(r.Context(), provider, callerID); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "no stored key for this provider")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not clear provider key")
		return
	}
	s.reloadControlPlane(r.Context())
	s.writeProviderView(w, r, provider)
}

func (s *Server) writeProviderView(w http.ResponseWriter, r *http.Request, provider string) {
	views, err := s.providerViews(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load providers")
		return
	}
	for _, v := range views {
		if v.Provider == provider {
			writeJSON(w, http.StatusOK, v)
			return
		}
	}
}

type adminQuotasDTO struct {
	// Defaults are the admin overrides (null inherits the environment).
	Defaults    budgetLimitsDTO    `json:"defaults"`
	Effective   effectiveLimitsDTO `json:"effective"`
	Environment effectiveLimitsDTO `json:"environment"`
	WarnPercent int                `json:"warnPercent"`
}

func (s *Server) quotasView(ctx context.Context) (adminQuotasDTO, error) {
	var stored budgetLimitsDTO
	if s.deps.AppSettings != nil {
		raw, err := s.deps.AppSettings.Get(ctx, budgetDefaultsKey)
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			return adminQuotasDTO{}, err
		}
		if err == nil {
			_ = json.Unmarshal(raw, &stored)
		}
	}
	return adminQuotasDTO{
		Defaults: stored, Effective: effectiveDTO(s.defaultLimits()),
		Environment: effectiveDTO(s.envDefaultLimits()), WarnPercent: s.warnPercent(),
	}, nil
}

func (s *Server) handleAdminGetQuotas(w http.ResponseWriter, r *http.Request) {
	if s.deps.AppSettings == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "quota settings not configured")
		return
	}
	out, err := s.quotasView(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load quotas")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleAdminSetQuotas(w http.ResponseWriter, r *http.Request) {
	if s.deps.AppSettings == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "quota settings not configured")
		return
	}
	var req budgetLimitsDTO
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid json body")
		return
	}
	if _, problem := req.toStorage(); problem != "" {
		writeError(w, http.StatusBadRequest, "validation_error", problem)
		return
	}
	raw, _ := json.Marshal(req)
	callerID, _ := userIDFrom(r.Context())
	if err := s.deps.AppSettings.Set(r.Context(), budgetDefaultsKey, raw, callerID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not save quotas")
		return
	}
	s.reloadControlPlane(r.Context())
	out, err := s.quotasView(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load quotas")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleAdminUserUsage(w http.ResponseWriter, r *http.Request) {
	if s.deps.Usage == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "usage not configured")
		return
	}
	s.writeUsageSummary(w, r, r.PathValue("id"))
}
