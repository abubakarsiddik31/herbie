package httpapi

import (
	"net/http"

	"github.com/abubakarsiddik31/golem-chatbot/internal/health"
)

// handleReadyz reports per-dependency readiness. It is public and answers
// with kinds only, never error text, so it cannot leak hostnames or
// credentials. 503 only when a hard dependency is down; a soft failure is a
// 200 "degraded" so orchestrators keep routing traffic.
func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	rep := health.Report{Status: health.ReportReady, Checks: map[string]health.Result{}}
	if s.deps.Ready != nil {
		rep = s.deps.Ready.Report(r.Context())
	}
	w.Header().Set("Cache-Control", "no-store")
	status := http.StatusOK
	if !rep.Ready() {
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, rep)
}
