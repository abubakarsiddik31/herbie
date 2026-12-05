package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/telemetry"
)

// mountMetrics registers /metrics only when explicitly enabled; otherwise the
// path is simply unmatched (404). It lives outside /api so it is not behind
// user auth, which is why an optional bearer token guards it.
func (s *Server) mountMetrics() {
	cfg := s.deps.Cfg
	if !cfg.MetricsEnabled || s.metrics == nil {
		return
	}
	if cfg.MetricsToken == "" {
		s.deps.Log.Warn("METRICS_ENABLED without METRICS_TOKEN: /metrics is served without authentication")
	}
	s.mux.Handle("GET /metrics", metricsAuth(cfg.MetricsToken, s.metrics.Handler()))
}

// metricsAuth compares SHA-256 digests in constant time so neither the token
// content nor its length leaks through timing.
func metricsAuth(token string, next http.Handler) http.Handler {
	if token == "" {
		return next
	}
	want := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		digest := sha256.Sum256([]byte(strings.TrimSpace(got)))
		if !ok || subtle.ConstantTimeCompare(digest[:], want[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="metrics"`)
			writeError(w, http.StatusUnauthorized, "unauthorized", "metrics token required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// observeRun records one agent invocation. A run that paused on approvals is
// its own result so success rate is not inflated by half-finished work.
func (s *Server) observeRun(kind string, start time.Time, outcome chat.Outcome, err error) {
	if s.metrics == nil {
		return
	}
	result := telemetry.ResultOK
	switch {
	case errors.Is(err, context.Canceled):
		result = telemetry.ResultCanceled
	case err != nil:
		result = telemetry.ResultError
	case len(outcome.Pending) > 0:
		result = telemetry.ResultPendingApproval
	}
	s.metrics.AgentRun(kind, result, time.Since(start))
}

func isCatalogModel(id string) bool {
	_, ok := chat.FindModel(id)
	return ok
}

// meteredUsage mirrors every ledger write into the token counters, so the
// metric and the ledger cannot drift apart and no call site needs to know.
type meteredUsage struct {
	UsageStore
	metrics *telemetry.Metrics
}

func (u meteredUsage) Add(ctx context.Context, e storage.UsageEvent) error {
	err := u.UsageStore.Add(ctx, e)
	if err == nil {
		u.metrics.Tokens(telemetry.ModelLabel(e.Model, isCatalogModel), e.InputTokens, e.OutputTokens)
	}
	return err
}
