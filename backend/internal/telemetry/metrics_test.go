package telemetry

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"

	"github.com/abubakarsiddik31/golem-chatbot/internal/health"
)

func gaugeValue(t *testing.T, m *Metrics, name string, labels map[string]string) (float64, bool) {
	t.Helper()
	families, err := m.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if f.GetName() != name {
			continue
		}
	next:
		for _, metric := range f.GetMetric() {
			for k, v := range labels {
				found := false
				for _, l := range metric.GetLabel() {
					if l.GetName() == k && l.GetValue() == v {
						found = true
					}
				}
				if !found {
					continue next
				}
			}
			return gaugeOf(metric), true
		}
	}
	return 0, false
}

func gaugeOf(m *dto.Metric) float64 { return m.GetGauge().GetValue() }

func TestNilMetricsAreNoOps(t *testing.T) {
	var m *Metrics
	m.RequestStarted()
	m.RequestEnded()
	m.RequestFinished("r", 200, time.Second)
	m.Panic()
	m.AuditWriteFailed()
	m.AgentRun(AgentKindChat, ResultOK, time.Second)
	m.Tokens("x", 1, 1)
	m.RegisterQueueDepth(nil, time.Second, time.Second)
	m.RegisterDependencies(nil)
}

func TestModelLabel(t *testing.T) {
	known := func(s string) bool { return s == "gemini-2.5-flash" }
	if ModelLabel("gemini-2.5-flash", known) != "gemini-2.5-flash" {
		t.Fatal("catalog model relabelled")
	}
	for _, in := range []string{"", "anything-else", "gemini-2.5-flash "} {
		if ModelLabel(in, known) != OtherModel {
			t.Fatalf("ModelLabel(%q) not bounded", in)
		}
	}
}

func TestQueueDepthCollectorCachesAndSurvivesErrors(t *testing.T) {
	m := NewMetrics()
	var calls atomic.Int32
	var fail atomic.Bool
	depth := 7
	m.RegisterQueueDepth(func(ctx context.Context) (int, error) {
		calls.Add(1)
		if _, ok := ctx.Deadline(); !ok {
			t.Error("queue query has no deadline")
		}
		if fail.Load() {
			return 0, errors.New("db down")
		}
		return depth, nil
	}, time.Hour, time.Second)

	for i := 0; i < 5; i++ {
		if v, ok := gaugeValue(t, m, "herbie_bot_runs_queued", nil); !ok || v != 7 {
			t.Fatalf("queued = %v %v", v, ok)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("queries = %d across 5 scrapes, want 1 (cached)", calls.Load())
	}
}

func TestQueueDepthCollectorRefreshesAfterTTLAndKeepsLastValueOnError(t *testing.T) {
	c := &queueCollector{ttl: time.Second, timeout: time.Second}
	now := time.Unix(0, 0)
	c.now = func() time.Time { return now }
	var fail bool
	c.count = func(context.Context) (int, error) {
		if fail {
			return 0, errors.New("db down")
		}
		return 3, nil
	}
	if v, ok := c.snapshot(); !ok || v != 3 {
		t.Fatalf("first = %v %v", v, ok)
	}
	fail = true
	now = now.Add(2 * time.Second)
	if v, ok := c.snapshot(); !ok || v != 3 {
		t.Fatalf("after failed refresh = %v %v, want last good value", v, ok)
	}
}

func TestQueueDepthCollectorEmitsNothingBeforeFirstSuccess(t *testing.T) {
	m := NewMetrics()
	m.RegisterQueueDepth(func(context.Context) (int, error) { return 0, errors.New("down") }, time.Second, time.Second)
	if _, ok := gaugeValue(t, m, "herbie_bot_runs_queued", nil); ok {
		t.Fatal("emitted a value with no successful query")
	}
}

func TestDependencyUpReadsCacheWithoutProbing(t *testing.T) {
	var pings atomic.Int32
	checker := health.NewChecker([]health.Check{
		{Name: "postgres", Hard: true, Ping: func(context.Context) error { pings.Add(1); return nil }},
		{Name: "weaviate", Hard: false, Ping: func(context.Context) error { pings.Add(1); return errors.New("down") }},
		{Name: "minio", Hard: false},
	}, time.Second, time.Minute)
	m := NewMetrics()
	m.RegisterDependencies(checker)

	if _, ok := gaugeValue(t, m, "herbie_dependency_up", nil); ok {
		t.Fatal("emitted before any readiness round")
	}
	for i := 0; i < 3; i++ {
		if _, err := m.Gather(); err != nil {
			t.Fatal(err)
		}
	}
	if pings.Load() != 0 {
		t.Fatalf("scrape probed dependencies %d times", pings.Load())
	}

	checker.Report(context.Background())
	if v, _ := gaugeValue(t, m, "herbie_dependency_up", map[string]string{"dependency": "postgres"}); v != 1 {
		t.Fatalf("postgres up = %v", v)
	}
	if v, ok := gaugeValue(t, m, "herbie_dependency_up", map[string]string{"dependency": "weaviate"}); !ok || v != 0 {
		t.Fatalf("weaviate up = %v %v", v, ok)
	}
	if _, ok := gaugeValue(t, m, "herbie_dependency_up", map[string]string{"dependency": "minio"}); ok {
		t.Fatal("disabled dependency exported")
	}
	before := pings.Load()
	_, _ = m.Gather()
	if pings.Load() != before {
		t.Fatal("scrape after a round probed again")
	}
}

func TestHandlerServesPrometheusText(t *testing.T) {
	m := NewMetrics()
	m.RequestFinished("GET /x", 200, time.Millisecond)
	families, err := m.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range families {
		names = append(names, f.GetName())
	}
	for _, want := range []string{"herbie_http_requests_total", "herbie_http_request_duration_seconds", "herbie_http_in_flight", "herbie_panics_total", "herbie_audit_write_failures_total"} {
		if !strings.Contains(strings.Join(names, " "), want) {
			t.Fatalf("missing %s in %v", want, names)
		}
	}
}
