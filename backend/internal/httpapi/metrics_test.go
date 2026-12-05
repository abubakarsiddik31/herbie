package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"

	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/telemetry"
)

func metricsServer(t *testing.T, token string, enabled bool) (*Server, http.Handler, *syncBuffer, *telemetry.Metrics, *auth.TokenMaker) {
	t.Helper()
	m := telemetry.NewMetrics()
	var s *Server
	var h http.Handler
	var buf *syncBuffer
	var tm *auth.TokenMaker
	s, h, buf, tm = newObservedServer(t, func(d *ServerDeps) {
		d.Cfg.MetricsEnabled = enabled
		d.Cfg.MetricsToken = token
		d.Metrics = m
		d.Users = &fakeAdminUsersStore{users: []auth.UserRecord{{ID: "admin-1", Role: "admin"}}}
	})
	return s, h, buf, m, tm
}

func series(t *testing.T, m *telemetry.Metrics, name string) map[string]float64 {
	t.Helper()
	families, err := m.Gather()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]float64{}
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
		for _, metric := range f.GetMetric() {
			var parts []string
			for _, l := range metric.GetLabel() {
				parts = append(parts, l.GetName()+"="+l.GetValue())
			}
			sort.Strings(parts)
			out[strings.Join(parts, ",")] = metricValue(f.GetType(), metric)
		}
	}
	return out
}

func metricValue(typ dto.MetricType, m *dto.Metric) float64 {
	switch typ {
	case dto.MetricType_COUNTER:
		return m.GetCounter().GetValue()
	case dto.MetricType_GAUGE:
		return m.GetGauge().GetValue()
	case dto.MetricType_HISTOGRAM:
		return float64(m.GetHistogram().GetSampleCount())
	}
	return 0
}

func scrape(h http.Handler, authz string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestMetricsDisabledIs404(t *testing.T) {
	_, h, _, _, _ := metricsServer(t, "tok", false)
	if rec := scrape(h, "Bearer tok"); rec.Code != http.StatusNotFound {
		t.Fatalf("disabled /metrics = %d", rec.Code)
	}
}

func TestMetricsRequiresTokenWhenConfigured(t *testing.T) {
	_, h, _, _, _ := metricsServer(t, "s3cret-token", true)
	for name, authz := range map[string]string{
		"missing":      "",
		"wrong":        "Bearer nope",
		"wrong scheme": "Basic s3cret-token",
		"prefix only":  "Bearer s3cret",
		"empty bearer": "Bearer ",
	} {
		rec := scrape(h, authz)
		if rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") == "" {
			t.Fatalf("%s: %d %v", name, rec.Code, rec.Header())
		}
	}
	rec := scrape(h, "Bearer s3cret-token")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "herbie_http_requests_total") {
		t.Fatalf("authorised scrape = %d", rec.Code)
	}
}

func TestMetricsOpenWithoutTokenAndWarns(t *testing.T) {
	_, h, buf, _, _ := metricsServer(t, "", true)
	if rec := scrape(h, ""); rec.Code != http.StatusOK {
		t.Fatalf("open /metrics = %d", rec.Code)
	}
	var warned bool
	for _, l := range buf.lines() {
		if l["level"] == "WARN" && strings.Contains(fmt.Sprint(l["msg"]), "METRICS_TOKEN") {
			warned = true
		}
	}
	if !warned {
		t.Fatal("no boot warning for an unauthenticated /metrics")
	}
}

func TestMetricsRouteLabelIsPatternNotPath(t *testing.T) {
	_, h, _, m, _ := metricsServer(t, "", true)
	for i := 0; i < 50; i++ {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/conversations/conv-%d", i), nil))
	}
	got := series(t, m, "herbie_http_requests_total")
	key := "code=401,route=GET /api/conversations/{id}"
	if got[key] != 50 {
		t.Fatalf("series = %v", got)
	}
	for k := range got {
		if strings.Contains(k, "conv-") {
			t.Fatalf("raw id leaked into a label: %s", k)
		}
	}
}

func TestMetricsAuthedMuxRouteLabel(t *testing.T) {
	_, h, _, m, tm := metricsServer(t, "", true)
	token, _, _ := tm.IssueWithRole("admin-1", "admin", time.Now())
	req := httptest.NewRequest(http.MethodGet, "/api/admin/stats", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("stats = %d", rec.Code)
	}
	got := series(t, m, "herbie_http_requests_total")
	if got["code=200,route=GET /api/admin/stats"] != 1 {
		t.Fatalf("series = %v", got)
	}
	if _, bad := got["code=200,route=/api/"]; bad {
		t.Fatalf("authed request labelled with the outer catch-all: %v", got)
	}
}

func TestMetricsUnmatchedRoutesShareOneSeries(t *testing.T) {
	_, h, _, m, tm := metricsServer(t, "", true)
	token, _, _ := tm.IssueWithRole("admin-1", "admin", time.Now())
	for i := 0; i < 30; i++ {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, fmt.Sprintf("/totally/unknown/%d", i), nil))
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/nope/%d", i), nil)
		req.Header.Set("Authorization", "Bearer "+token)
		h.ServeHTTP(httptest.NewRecorder(), req)
	}
	got := series(t, m, "herbie_http_requests_total")
	if got["code=404,route=unmatched"] != 60 || len(got) != 1 {
		t.Fatalf("series = %v", got)
	}
	if n := series(t, m, "herbie_http_request_duration_seconds")["route=unmatched"]; n != 60 {
		t.Fatalf("duration samples = %v", n)
	}
}

func TestMetricsInFlightReturnsToZeroAndPanicsCounted(t *testing.T) {
	s, h, _, m, _ := metricsServer(t, "", true)
	s.mux.HandleFunc("GET /boom", func(http.ResponseWriter, *http.Request) { panic("x") })
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/boom", nil))
	if got := series(t, m, "herbie_panics_total")[""]; got != 1 {
		t.Fatalf("panics = %v", got)
	}
	if got := series(t, m, "herbie_http_in_flight")[""]; got != 0 {
		t.Fatalf("in flight = %v", got)
	}
	if got := series(t, m, "herbie_http_requests_total")["code=500,route=GET /boom"]; got != 1 {
		t.Fatalf("500 not counted: %v", series(t, m, "herbie_http_requests_total"))
	}
}

type recordingUsage struct{ events []storage.UsageEvent }

func (r *recordingUsage) Add(_ context.Context, e storage.UsageEvent) error {
	r.events = append(r.events, e)
	return nil
}
func (*recordingUsage) Summary(context.Context, string, int) (storage.Summary, error) {
	return storage.Summary{}, nil
}
func (*recordingUsage) RecordSearch(context.Context, storage.SearchQuery) error { return nil }

type failingUsage struct{ recordingUsage }

func (*failingUsage) Add(context.Context, storage.UsageEvent) error { return errors.New("db down") }

func TestTokenModelLabelIsBounded(t *testing.T) {
	m := telemetry.NewMetrics()
	inner := &recordingUsage{}
	usage := meteredUsage{UsageStore: inner, metrics: m}
	known := chat.Catalog()[0].ID

	_ = usage.Add(context.Background(), storage.UsageEvent{Model: known, InputTokens: 10, OutputTokens: 4})
	for i := 0; i < 50; i++ {
		_ = usage.Add(context.Background(), storage.UsageEvent{Model: fmt.Sprintf("user-supplied-%d", i), InputTokens: 1})
	}
	_ = usage.Add(context.Background(), storage.UsageEvent{Model: "", OutputTokens: 2})

	got := series(t, m, "herbie_llm_tokens_total")
	if got["direction=input,model="+known] != 10 || got["direction=output,model="+known] != 4 {
		t.Fatalf("known model series = %v", got)
	}
	if got["direction=input,model=other"] != 50 || got["direction=output,model=other"] != 2 {
		t.Fatalf("other series = %v", got)
	}
	if len(got) != 4 {
		t.Fatalf("unbounded model labels: %v", got)
	}
	if len(inner.events) != 52 {
		t.Fatalf("ledger writes = %d, want every event passed through", len(inner.events))
	}
}

func TestTokensNotCountedWhenLedgerWriteFails(t *testing.T) {
	m := telemetry.NewMetrics()
	usage := meteredUsage{UsageStore: &failingUsage{}, metrics: m}
	if err := usage.Add(context.Background(), storage.UsageEvent{Model: chat.Catalog()[0].ID, InputTokens: 5}); err == nil {
		t.Fatal("error swallowed")
	}
	if got := series(t, m, "herbie_llm_tokens_total"); len(got) != 0 {
		t.Fatalf("counted tokens for a failed ledger write: %v", got)
	}
}

func TestObserveRunResults(t *testing.T) {
	m := telemetry.NewMetrics()
	s := &Server{metrics: m}
	start := time.Now()
	s.observeRun("chat", start, chat.Outcome{}, nil)
	s.observeRun("chat", start, chat.Outcome{Pending: []chat.PendingApproval{{}}}, nil)
	s.observeRun("chat", start, chat.Outcome{}, context.Canceled)
	s.observeRun("bot", start, chat.Outcome{}, fmt.Errorf("wrapped: %w", context.Canceled))
	s.observeRun("bot", start, chat.Outcome{}, errors.New("provider failed"))

	got := series(t, m, "herbie_agent_runs_total")
	want := map[string]float64{
		"kind=chat,result=ok":               1,
		"kind=chat,result=pending_approval": 1,
		"kind=chat,result=canceled":         1,
		"kind=bot,result=canceled":          1,
		"kind=bot,result=error":             1,
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %v, want %v (all: %v)", k, got[k], v, got)
		}
	}
	if series(t, m, "herbie_agent_run_duration_seconds")["kind=chat"] != 3 {
		t.Fatalf("duration samples = %v", series(t, m, "herbie_agent_run_duration_seconds"))
	}
	(&Server{}).observeRun("chat", start, chat.Outcome{}, nil)
}
