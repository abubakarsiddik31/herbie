package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSecurityHeaders(t *testing.T) {
	h := securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/x", nil))
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "default-src 'none'") || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("headers: %v", rec.Header())
	}
}

func TestAuditTargetAttributesResetPassword(t *testing.T) {
	var got string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setAuditTarget(r, "user-42")
		_ = got
	})
	r := httptest.NewRequest("POST", "/", nil)
	tgt := &auditTarget{}
	r = r.WithContext(context.WithValue(r.Context(), auditTargetKey{}, tgt))
	h.ServeHTTP(httptest.NewRecorder(), r)
	if tgt.userID != "user-42" {
		t.Fatalf("target = %q", tgt.userID)
	}
}
