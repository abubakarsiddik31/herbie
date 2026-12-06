package httpapi

import (
	"context"
	"net/http"
	"strings"
)

type statusResponseWriter struct {
	http.ResponseWriter
	status    int
	wrote     bool
	requestID string
	errCode   string
}

func (w *statusResponseWriter) WriteHeader(status int) {
	if !w.wrote {
		w.status = status
		w.wrote = true
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w *statusResponseWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusResponseWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *statusResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// findStatusWriter walks the Unwrap chain to the instrumented writer, so
// writeError can reach the request ID and record the error code without any
// handler passing the request through.
func findStatusWriter(w http.ResponseWriter) *statusResponseWriter {
	for w != nil {
		if sw, ok := w.(*statusResponseWriter); ok {
			return sw
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return nil
		}
		w = u.Unwrap()
	}
	return nil
}

type ctxKey int

const (
	userKey    ctxKey = 1
	roleKey    ctxKey = 2
	sessionKey ctxKey = 3
	stateKey   ctxKey = 4
	// apiKeyKey carries the /v1 API-key identity. It is deliberately NOT
	// set via withUser, so API keys never authenticate the JWT surface.
	apiKeyKey ctxKey = 5
)

func withUser(ctx context.Context, userID string, role ...string) context.Context {
	r := "user"
	if len(role) > 0 && role[0] != "" {
		r = role[0]
	}
	ctx = context.WithValue(ctx, userKey, userID)
	return context.WithValue(ctx, roleKey, r)
}

func userIDFrom(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(userKey).(string)
	return id, ok
}

func withSession(ctx context.Context, sessionID string) context.Context {
	return context.WithValue(ctx, sessionKey, sessionID)
}

// sessionIDFrom returns the refresh-token session bound to the access token
// (empty for tokens minted before sessions existed).
func sessionIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(sessionKey).(string)
	return id
}

func userRoleFrom(ctx context.Context) string {
	role, ok := ctx.Value(roleKey).(string)
	if !ok || role == "" {
		return "user"
	}
	return role
}

// requireAuth validates the bearer token and puts the user ID and role on the
// request context for downstream handlers. Tokens carrying a session are
// rejected once that session has been revoked, so "sign out everywhere" and
// password reset take effect immediately rather than waiting out the access
// token TTL.
func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stateFrom(r.Context()).setRoute(patternOf(next, r))
		header := r.Header.Get("Authorization")
		token, ok := strings.CutPrefix(header, "Bearer ")
		token = strings.TrimSpace(token)
		if !ok || token == "" {
			writeError(w, http.StatusUnauthorized, "unauthorized", "missing bearer token")
			return
		}
		userID, role, sessionID, err := s.deps.Tokens.VerifySession(token)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", "invalid token")
			return
		}
		if sessionID != "" && s.deps.Auth != nil {
			live, liveErr := s.deps.Auth.SessionLive(r.Context(), userID, sessionID)
			if liveErr != nil || !live {
				writeError(w, http.StatusUnauthorized, "unauthorized", "session revoked")
				return
			}
		}
		stateFrom(r.Context()).setUser(userID)
		ctx := withUser(r.Context(), userID, role)
		next.ServeHTTP(w, r.WithContext(withSession(ctx, sessionID)))
	})
}

// requireRole enforces that the authenticated caller has the required role (e.g. "admin").
func requireRole(role string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userRole := userRoleFrom(r.Context())
		if userRole != role {
			writeError(w, http.StatusForbidden, "forbidden", role+" role required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// withCORS is the outermost wrapper: it stamps CORS headers on every
// response (including error paths deeper in the stack) and answers
// preflights directly.
func withCORS(origin string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Credentials", "true")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Request-ID")
		w.Header().Set("Access-Control-Expose-Headers", "X-Request-ID")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
