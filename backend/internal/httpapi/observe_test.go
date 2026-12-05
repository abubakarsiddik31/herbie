package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth/authtest"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/telemetry"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) lines() []map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []map[string]any
	for _, raw := range bytes.Split(bytes.TrimSpace(b.buf.Bytes()), []byte("\n")) {
		if len(raw) == 0 {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err == nil {
			out = append(out, m)
		}
	}
	return out
}

func (b *syncBuffer) find(msg string) map[string]any {
	lines := b.lines()
	for i := len(lines) - 1; i >= 0; i-- {
		if lines[i]["msg"] == msg {
			return lines[i]
		}
	}
	return nil
}

func newObservedServer(t *testing.T, mutate func(*ServerDeps)) (*Server, http.Handler, *syncBuffer, *auth.TokenMaker) {
	t.Helper()
	secret := "0123456789abcdef0123456789abcdef"
	tm, err := auth.NewTokenMaker(secret)
	if err != nil {
		t.Fatal(err)
	}
	fakeUsers := authtest.NewFakeUsers()
	svc, err := auth.NewService(fakeUsers, authtest.NewFakeRefreshStore(), authtest.NewFakeOAuthStore(fakeUsers), secret)
	if err != nil {
		t.Fatal(err)
	}
	buf := &syncBuffer{}
	deps := ServerDeps{
		Cfg:    config.Config{FrontendOrigin: "http://localhost:5173"},
		Log:    slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Auth:   svc,
		Tokens: tm,
	}
	if mutate != nil {
		mutate(&deps)
	}
	s, h := newServer(deps)
	return s, h, buf, tm
}

var uuidLike = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func TestRequestIDGeneratedAndEchoed(t *testing.T) {
	_, h, _, _ := newObservedServer(t, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if id := rec.Header().Get("X-Request-ID"); !uuidLike.MatchString(id) {
		t.Fatalf("generated request id = %q", id)
	}
	if !strings.Contains(rec.Header().Get("Access-Control-Expose-Headers"), "X-Request-ID") ||
		!strings.Contains(rec.Header().Get("Access-Control-Allow-Headers"), "X-Request-ID") {
		t.Fatalf("CORS does not advertise X-Request-ID: %v", rec.Header())
	}
}

func TestRequestIDInboundSanitised(t *testing.T) {
	_, h, buf, _ := newObservedServer(t, nil)
	cases := []struct {
		name, in string
		kept     bool
	}{
		{"valid", "client-req_0001.a", true},
		{"short", "abc", false},
		{"long", strings.Repeat("x", 65), false},
		{"log injection", "abcdefgh\\n{\"msg\":\"forged\"}", false},
		{"spaces", "abcdefgh ijkl", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
			req.Header.Set("X-Request-ID", c.in)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			got := rec.Header().Get("X-Request-ID")
			if c.kept && got != c.in {
				t.Fatalf("id = %q, want %q", got, c.in)
			}
			if !c.kept && !uuidLike.MatchString(got) {
				t.Fatalf("hostile id %q was not replaced: %q", c.in, got)
			}
		})
	}
	if buf.find("forged") != nil {
		t.Fatal("inbound id forged a log line")
	}
}

func TestErrorEnvelopeIncludesRequestID(t *testing.T) {
	_, h, _, _ := newObservedServer(t, nil)
	req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	req.Header.Set("X-Request-ID", "trace-me-0001")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var body struct {
		Error struct {
			Code      string `json:"code"`
			Message   string `json:"message"`
			RequestID string `json:"requestId"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusUnauthorized || body.Error.Code != "unauthorized" || body.Error.Message == "" {
		t.Fatalf("envelope changed: %d %s", rec.Code, rec.Body.String())
	}
	if body.Error.RequestID != "trace-me-0001" {
		t.Fatalf("requestId = %q", body.Error.RequestID)
	}
}

func TestPanicRecoveredAs500WithRequestID(t *testing.T) {
	s, h, buf, _ := newObservedServer(t, nil)
	s.mux.HandleFunc("GET /boom", func(http.ResponseWriter, *http.Request) { panic("kaboom") })

	req := httptest.NewRequest(http.MethodGet, "/boom", nil)
	req.Header.Set("X-Request-ID", "panic-req-0001")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", rec.Code)
	}
	if rec.Header().Get("X-Request-ID") != "panic-req-0001" {
		t.Fatalf("header id = %q", rec.Header().Get("X-Request-ID"))
	}
	if strings.Contains(rec.Body.String(), "kaboom") || !strings.Contains(rec.Body.String(), "panic-req-0001") {
		t.Fatalf("body leaks panic or lacks id: %s", rec.Body.String())
	}
	pl := buf.find("panic recovered")
	if pl == nil || pl["level"] != "ERROR" || pl["request_id"] != "panic-req-0001" || pl["stack"] == "" {
		t.Fatalf("panic log = %v", pl)
	}
	rl := buf.find("request")
	if rl == nil || rl["level"] != "ERROR" || rl["status"] != float64(500) || rl["route"] != "GET /boom" {
		t.Fatalf("request log = %v", rl)
	}
}

func TestPanicAfterResponseStartedKeepsStatus(t *testing.T) {
	s, h, _, _ := newObservedServer(t, nil)
	s.mux.HandleFunc("GET /half", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("partial"))
		panic("late")
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/half", nil))
	if rec.Code != http.StatusAccepted || rec.Body.String() != "partial" {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
}

// L-06: a mid-stream panic cannot change the already-sent status, but the
// metrics and logs must record the failure (500), not the stale 200/2xx.
func TestPanicAfterResponseStartedRecords500(t *testing.T) {
	s, h, buf, _ := newObservedServer(t, nil)
	s.mux.HandleFunc("GET /half-fail", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial"))
		panic("mid-stream")
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/half-fail", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("wire status = %d, want the already-sent 200", rec.Code)
	}
	rl := buf.find("request")
	if rl == nil || rl["status"] != float64(500) || rl["err_code"] != "internal" || rl["level"] != "ERROR" {
		t.Fatalf("mid-stream panic request log = %v, want status 500", rl)
	}
}

func TestServerErrorLoggedAtErrorWithCode(t *testing.T) {
	s, h, buf, _ := newObservedServer(t, nil)
	s.mux.HandleFunc("GET /fail", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusInternalServerError, "internal", "boom")
	})
	s.mux.HandleFunc("GET /missing", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "nope")
	})
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/fail", nil))
	line := buf.find("request")
	if line["level"] != "ERROR" || line["err_code"] != "internal" || line["request_id"] == "" {
		t.Fatalf("5xx log = %v", line)
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/missing", nil))
	line = buf.find("request")
	if line["level"] != "INFO" || line["err_code"] != "not_found" {
		t.Fatalf("4xx log = %v", line)
	}
}

func TestProbeRequestsLogAtDebug(t *testing.T) {
	_, h, buf, _ := newObservedServer(t, nil)
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if line := buf.find("request"); line["level"] != "DEBUG" {
		t.Fatalf("healthz log = %v", line)
	}
}

func TestRequestLogRouteAndUser(t *testing.T) {
	_, h, buf, tm := newObservedServer(t, nil)

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/me", nil))
	if line := buf.find("request"); line["route"] != "GET /api/me" || line["status"] != float64(401) {
		t.Fatalf("unauthenticated log = %v", line)
	}

	token, _, _ := tm.IssueWithRole("user-42", "user", time.Now())
	req := httptest.NewRequest(http.MethodGet, "/api/definitely-not-a-route/123", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	h.ServeHTTP(httptest.NewRecorder(), req)
	line := buf.find("request")
	if line["route"] != "unmatched" || line["user_id"] != "user-42" {
		t.Fatalf("unmatched log = %v", line)
	}
}

func TestLoggablePathHidesBearerSecrets(t *testing.T) {
	if got := loggablePath("/api/shared/s3cret", "GET /api/shared/{token}"); got != "GET /api/shared/{token}" {
		t.Fatalf("share token logged: %q", got)
	}
	if got := loggablePath("/api/webhooks/hook-slug", "POST /api/webhooks/{slug}"); strings.Contains(got, "hook-slug") {
		t.Fatalf("webhook slug logged: %q", got)
	}
	if got := loggablePath("/api/conversations/abc", "GET /api/conversations/{id}"); got != "/api/conversations/abc" {
		t.Fatalf("ordinary path changed: %q", got)
	}
}

func TestSSEFlushesThroughInstrumentedWriter(t *testing.T) {
	s, h, _, _ := newObservedServer(t, nil)
	release := make(chan struct{})
	s.mux.HandleFunc("GET /stream", func(w http.ResponseWriter, _ *http.Request) {
		sink, ok := newSSESink(w)
		if !ok {
			http.Error(w, "no flusher", http.StatusInternalServerError)
			return
		}
		_ = sink.event("hello", map[string]string{"n": "1"})
		<-release
	})
	srv := httptest.NewServer(h)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	got := make(chan string, 1)
	go func() {
		buf := make([]byte, 128)
		n, _ := resp.Body.Read(buf)
		got <- string(buf[:n])
	}()
	select {
	case first := <-got:
		if !strings.Contains(first, "event: hello") {
			t.Fatalf("first chunk = %q", first)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("event was not flushed before the handler returned")
	}
	close(release)
	_, _ = io.Copy(io.Discard, resp.Body)
}

func TestHTTPServerSpanJoinsInboundTrace(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tracing := telemetry.NewTracingForProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	_, h, _, _ := newObservedServer(t, func(d *ServerDeps) { d.Tracing = tracing })

	req := httptest.NewRequest(http.MethodGet, "/api/conversations/some-secret-id", nil)
	req.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	req.Header.Set("X-Request-ID", "trace-req-0001")
	h.ServeHTTP(httptest.NewRecorder(), req)

	ended := rec.Ended()
	if len(ended) != 1 {
		t.Fatalf("spans = %d", len(ended))
	}
	s := ended[0]
	if s.Parent().TraceID().String() != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("trace not propagated: parent=%v", s.Parent())
	}
	if s.Name() != "GET /api/conversations/{id}" {
		t.Fatalf("span name = %q", s.Name())
	}
	for _, a := range s.Attributes() {
		if string(a.Key) == "herbie.request_id" && a.Value.AsString() != "trace-req-0001" {
			t.Fatalf("request id attr = %v", a.Value)
		}
		if strings.Contains(a.Value.Emit(), "some-secret-id") {
			t.Fatalf("raw id on span attribute %s", a.Key)
		}
	}
}

func TestHTTPWithoutTracingAddsNoSpans(t *testing.T) {
	_, h, _, _ := newObservedServer(t, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz = %d", rec.Code)
	}
}
