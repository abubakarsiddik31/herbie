package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/health"
)

type readyBody struct {
	Status string `json:"status"`
	Checks map[string]struct {
		Status    string `json:"status"`
		Hard      bool   `json:"hard"`
		LatencyMs int64  `json:"latencyMs"`
		Error     string `json:"error"`
	} `json:"checks"`
}

func getReady(t *testing.T, h http.Handler) (*httptest.ResponseRecorder, readyBody) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	var body readyBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("readyz body %q: %v", rec.Body.String(), err)
	}
	return rec, body
}

func readyServer(t *testing.T, checks []health.Check, ttl time.Duration) http.Handler {
	t.Helper()
	_, h, _, _ := newObservedServer(t, func(d *ServerDeps) {
		d.Ready = health.NewChecker(checks, 200*time.Millisecond, ttl)
	})
	return h
}

func okPing(context.Context) error { return nil }

func TestReadyzAllOK(t *testing.T) {
	h := readyServer(t, []health.Check{
		{Name: "postgres", Hard: true, Ping: okPing},
		{Name: "weaviate", Hard: true, Ping: okPing},
		{Name: "minio", Hard: true},
	}, 0)
	rec, body := getReady(t, h)
	if rec.Code != http.StatusOK || body.Status != "ready" {
		t.Fatalf("readyz = %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
	if pg := body.Checks["postgres"]; pg.Status != "ok" || !pg.Hard {
		t.Fatalf("postgres = %+v", pg)
	}
	if mc := body.Checks["minio"]; mc.Status != "disabled" {
		t.Fatalf("minio = %+v", mc)
	}
}

func TestReadyzSoftDownIsDegradedAndStill200(t *testing.T) {
	h := readyServer(t, []health.Check{
		{Name: "postgres", Hard: true, Ping: okPing},
		{Name: "weaviate", Hard: false, Ping: func(context.Context) error { return errors.New("down") }},
	}, 0)
	rec, body := getReady(t, h)
	if rec.Code != http.StatusOK || body.Status != "degraded" || body.Checks["weaviate"].Status != "down" {
		t.Fatalf("readyz = %d %s", rec.Code, rec.Body.String())
	}
}

func TestReadyzHardDownIs503(t *testing.T) {
	h := readyServer(t, []health.Check{
		{Name: "postgres", Hard: true, Ping: func(context.Context) error { return context.DeadlineExceeded }},
		{Name: "weaviate", Hard: false, Ping: okPing},
	}, 0)
	rec, body := getReady(t, h)
	if rec.Code != http.StatusServiceUnavailable || body.Status != "unready" {
		t.Fatalf("readyz = %d %s", rec.Code, rec.Body.String())
	}
	if pg := body.Checks["postgres"]; pg.Status != "down" || pg.Error != "timeout" {
		t.Fatalf("postgres = %+v", pg)
	}
}

func TestReadyzHangingDependencyReturnsUnderTimeout(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	h := readyServer(t, []health.Check{
		{Name: "postgres", Hard: true, Ping: okPing},
		{Name: "weaviate", Hard: false, Ping: func(context.Context) error { <-release; return nil }},
	}, 0)
	start := time.Now()
	rec, body := getReady(t, h)
	if took := time.Since(start); took > time.Second {
		t.Fatalf("readyz took %s against a 200ms probe timeout", took)
	}
	if rec.Code != http.StatusOK || body.Checks["weaviate"].Error != "timeout" {
		t.Fatalf("readyz = %d %s", rec.Code, rec.Body.String())
	}
}

func TestReadyzErrorsAreSanitised(t *testing.T) {
	leak := "dial tcp 10.1.2.3:5432: password authentication failed for user herbie password=hunter2 http://weaviate.internal:8081"
	h := readyServer(t, []health.Check{
		{Name: "postgres", Hard: true, Ping: func(context.Context) error { return errors.New(leak) }},
		{Name: "minio", Hard: false, Ping: func(context.Context) error {
			return health.WithKind("bucket_missing", errors.New(leak))
		}},
	}, 0)
	rec, body := getReady(t, h)
	for _, secret := range []string{"hunter2", "10.1.2.3", "weaviate.internal", "herbie"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("readyz leaks %q: %s", secret, rec.Body.String())
		}
	}
	if body.Checks["postgres"].Error != "error" || body.Checks["minio"].Error != "bucket_missing" {
		t.Fatalf("kinds = %+v", body.Checks)
	}
}

func TestReadyzCoalescesAndCaches(t *testing.T) {
	var pings atomic.Int32
	h := readyServer(t, []health.Check{{Name: "postgres", Hard: true, Ping: func(context.Context) error {
		pings.Add(1)
		return nil
	}}}, time.Minute)
	for i := 0; i < 20; i++ {
		getReady(t, h)
	}
	if n := pings.Load(); n != 1 {
		t.Fatalf("pings = %d across 20 readyz calls, want 1", n)
	}
}

func TestHealthzIgnoresDependencies(t *testing.T) {
	var pings atomic.Int32
	h := readyServer(t, []health.Check{{Name: "postgres", Hard: true, Ping: func(context.Context) error {
		pings.Add(1)
		return errors.New("down")
	}}}, 0)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "ok" || pings.Load() != 0 {
		t.Fatalf("healthz = %d %q after %d pings", rec.Code, rec.Body.String(), pings.Load())
	}
}

func TestReadyzWithoutCheckerIsReady(t *testing.T) {
	_, h, _, _ := newObservedServer(t, nil)
	rec, body := getReady(t, h)
	if rec.Code != http.StatusOK || body.Status != "ready" {
		t.Fatalf("readyz = %d %s", rec.Code, rec.Body.String())
	}
}
