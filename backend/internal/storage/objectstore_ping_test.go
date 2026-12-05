package storage

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/health"
)

func pingStore(t *testing.T, handler http.HandlerFunc) error {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	store, err := NewMinIOStore(strings.TrimPrefix(srv.URL, "http://"), "ak", "sk-secret-value", "documents", false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return store.Ping(ctx)
}

func TestMinIOPing(t *testing.T) {
	t.Run("bucket present", func(t *testing.T) {
		err := pingStore(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Query().Has("location") {
				_, _ = w.Write([]byte(`<?xml version="1.0"?><LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">us-east-1</LocationConstraint>`))
				return
			}
			w.WriteHeader(http.StatusOK)
		})
		if err != nil {
			t.Fatalf("Ping = %v", err)
		}
	})
	t.Run("bucket missing", func(t *testing.T) {
		err := pingStore(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Query().Has("location") {
				_, _ = w.Write([]byte(`<?xml version="1.0"?><LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">us-east-1</LocationConstraint>`))
				return
			}
			w.WriteHeader(http.StatusNotFound)
		})
		if err == nil || health.Kind(err) != "bucket_missing" {
			t.Fatalf("Ping = %v kind %q", err, health.Kind(err))
		}
	})
	t.Run("access denied is sanitised", func(t *testing.T) {
		err := pingStore(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Query().Has("location") {
				_, _ = w.Write([]byte(`<?xml version="1.0"?><LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">us-east-1</LocationConstraint>`))
				return
			}
			w.WriteHeader(http.StatusForbidden)
		})
		if err == nil {
			t.Fatal("Ping succeeded on 403")
		}
		kind := health.Kind(err)
		if strings.Contains(kind, "sk-secret-value") || kind == "error" {
			t.Fatalf("kind = %q", kind)
		}
	})
}
