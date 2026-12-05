package httpapi

import (
	"context"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/reqid"
)

// reqState is the request-scoped holder that lets inner layers report what
// they learned (matched route, authenticated user) to the instrumentation
// layer that wraps them. The nested authed mux does not set Pattern on the
// outer request, so the route cannot be read back from the request itself.
type reqState struct {
	mu     sync.Mutex
	route  string
	userID string
}

func stateFrom(ctx context.Context) *reqState {
	st, _ := ctx.Value(stateKey).(*reqState)
	return st
}

func (st *reqState) setRoute(route string) {
	if st == nil {
		return
	}
	st.mu.Lock()
	st.route = route
	st.mu.Unlock()
}

func (st *reqState) setUser(id string) {
	if st == nil {
		return
	}
	st.mu.Lock()
	st.userID = id
	st.mu.Unlock()
}

func (st *reqState) snapshot() (route, userID string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.route, st.userID
}

type patterned interface {
	Handler(*http.Request) (http.Handler, string)
}

// patternOf resolves the mux pattern a request will dispatch to without
// serving it, so the label is known even when the request is rejected before
// reaching the handler.
func patternOf(h http.Handler, r *http.Request) string {
	if m, ok := h.(patterned); ok {
		_, pattern := m.Handler(r)
		return pattern
	}
	return ""
}

const unmatchedRoute = "unmatched"

// routeLabel keeps metric and log labels bounded: only registered mux
// patterns, never raw paths. The outer "/api/" catch-all means the nested
// mux did not match either.
func routeLabel(st *reqState, outer string) string {
	route, _ := st.snapshot()
	if route == "" && outer != "/api/" {
		route = outer
	}
	if route == "" {
		return unmatchedRoute
	}
	return route
}

// requestID adopts a well-formed inbound X-Request-ID or mints one, echoes
// it on the response and puts it on the context.
func requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := reqid.Sanitize(r.Header.Get("X-Request-ID"))
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, r.WithContext(reqid.With(r.Context(), id)))
	})
}

func quietPath(path string) bool {
	return path == "/healthz" || path == "/readyz" || path == "/metrics"
}

// instrument is the request envelope: it owns the status-capturing writer
// and the request-scoped state, and emits one structured log line per
// request.
func (s *Server) instrument(next http.Handler) http.Handler {
	log := s.deps.Log
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		s.metrics.RequestStarted()
		defer s.metrics.RequestEnded()
		id := reqid.From(r.Context())
		ctx, span := s.deps.Tracing.StartServer(r.Context(), r)
		st := &reqState{}
		r = r.WithContext(context.WithValue(ctx, stateKey, st))
		sw := &statusResponseWriter{ResponseWriter: w, status: http.StatusOK, requestID: id}

		defer func() {
			route := routeLabel(st, r.Pattern)
			s.metrics.RequestFinished(route, sw.status, time.Since(start))
			span.End(route, sw.status, id, sw.errCode)
			_, userID := st.snapshot()
			attrs := []any{
				"request_id", id,
				"method", r.Method,
				"route", route,
				"path", loggablePath(r.URL.Path, route),
				"status", sw.status,
				"dur", time.Since(start).String(),
			}
			if userID != "" {
				attrs = append(attrs, "user_id", userID)
			}
			if sw.errCode != "" {
				attrs = append(attrs, "err_code", sw.errCode)
			}
			switch {
			case sw.status >= 500:
				log.Error("request", attrs...)
			case quietPath(r.URL.Path):
				log.Debug("request", attrs...)
			default:
				log.Info("request", attrs...)
			}
		}()

		next.ServeHTTP(sw, r)
	})
}

// loggablePath returns the raw path except where it carries a bearer
// secret (share tokens, webhook slugs); those log the route pattern.
func loggablePath(path, route string) string {
	if strings.Contains(route, "{token}") || strings.Contains(route, "{slug}") {
		return route
	}
	return path
}

// recoverPanics turns a handler panic into a 500 with the request ID,
// logs it with a stack trace, and keeps the process alive. It sits
// innermost so the surrounding instrumentation sees the 500.
func (s *Server) recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			if rec == http.ErrAbortHandler {
				panic(rec)
			}
			s.metrics.Panic()
			s.deps.Log.Error("panic recovered",
				"request_id", reqid.From(r.Context()),
				"method", r.Method,
				"route", routeLabel(stateFrom(r.Context()), r.Pattern),
				"path", loggablePath(r.URL.Path, routeLabel(stateFrom(r.Context()), r.Pattern)),
				"panic", rec,
				"stack", string(debug.Stack()),
			)
			sw := findStatusWriter(w)
			if sw != nil && sw.wrote {
				// Headers are gone — the client keeps whatever status was
				// sent — but the request genuinely failed, so metrics and
				// logs must record the 500 instead of the stale 200 (L-06).
				sw.status = http.StatusInternalServerError
				if sw.errCode == "" {
					sw.errCode = "internal"
				}
				return
			}
			writeError(w, http.StatusInternalServerError, "internal", "internal server error")
		}()
		next.ServeHTTP(w, r)
	})
}
