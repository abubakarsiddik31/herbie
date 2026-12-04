// Package telemetry holds Herbie's operational instrumentation: a private
// Prometheus registry and (see tracing.go) OpenTelemetry tracing. Every
// recording method is safe on a nil *Metrics so callers never branch on
// whether metrics are enabled.
package telemetry

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	dto "github.com/prometheus/client_model/go"

	"github.com/abubakarsiddik31/golem-chatbot/internal/health"
)

const (
	AgentKindChat = "chat"
	AgentKindBot  = "bot"

	ResultOK              = "ok"
	ResultError           = "error"
	ResultCanceled        = "canceled"
	ResultPendingApproval = "pending_approval"

	// OtherModel is the label for any model outside the curated catalog, so
	// a user-supplied model name can never mint a new time series.
	OtherModel = "other"
)

// Metrics owns the registry and the instruments. The registry is private:
// nothing is exposed that is not registered here deliberately.
type Metrics struct {
	registry *prometheus.Registry

	httpRequests  *prometheus.CounterVec
	httpDuration  *prometheus.HistogramVec
	httpInFlight  prometheus.Gauge
	panics        prometheus.Counter
	agentRuns     *prometheus.CounterVec
	agentDuration *prometheus.HistogramVec
	llmTokens     *prometheus.CounterVec
	auditFailures prometheus.Counter
}

func NewMetrics() *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		httpRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "herbie_http_requests_total",
			Help: "HTTP requests by matched route pattern and status code.",
		}, []string{"route", "code"}),
		httpDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "herbie_http_request_duration_seconds",
			Help:    "HTTP request duration by matched route pattern.",
			Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30, 60, 120},
		}, []string{"route"}),
		httpInFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "herbie_http_in_flight",
			Help: "HTTP requests currently being served.",
		}),
		panics: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "herbie_panics_total",
			Help: "Handler panics recovered into a 500.",
		}),
		agentRuns: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "herbie_agent_runs_total",
			Help: "Agent runs by kind (chat|bot) and result.",
		}, []string{"kind", "result"}),
		agentDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "herbie_agent_run_duration_seconds",
			Help:    "Agent run duration by kind.",
			Buckets: []float64{.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 600},
		}, []string{"kind"}),
		llmTokens: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "herbie_llm_tokens_total",
			Help: "Tokens metered into the usage ledger by catalog model and direction.",
		}, []string{"model", "direction"}),
		auditFailures: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "herbie_audit_write_failures_total",
			Help: "Audit rows that could not be written.",
		}),
	}
	m.registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.httpRequests, m.httpDuration, m.httpInFlight, m.panics,
		m.agentRuns, m.agentDuration, m.llmTokens, m.auditFailures,
	)
	return m
}

// Handler serves the registry in the Prometheus text format.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// Gather exposes the registry to tests.
func (m *Metrics) Gather() ([]*dto.MetricFamily, error) { return m.registry.Gather() }

func (m *Metrics) RequestStarted() {
	if m != nil {
		m.httpInFlight.Inc()
	}
}

// RequestEnded pairs with RequestStarted and is meant to be deferred so the
// gauge cannot leak when a handler aborts.
func (m *Metrics) RequestEnded() {
	if m != nil {
		m.httpInFlight.Dec()
	}
}

func (m *Metrics) RequestFinished(route string, status int, d time.Duration) {
	if m == nil {
		return
	}
	m.httpRequests.WithLabelValues(route, strconv.Itoa(status)).Inc()
	m.httpDuration.WithLabelValues(route).Observe(d.Seconds())
}

func (m *Metrics) Panic() {
	if m != nil {
		m.panics.Inc()
	}
}

func (m *Metrics) AuditWriteFailed() {
	if m != nil {
		m.auditFailures.Inc()
	}
}

func (m *Metrics) AgentRun(kind, result string, d time.Duration) {
	if m == nil {
		return
	}
	m.agentRuns.WithLabelValues(kind, result).Inc()
	m.agentDuration.WithLabelValues(kind).Observe(d.Seconds())
}

// Tokens records ledger tokens. model must already be bounded by the caller
// (see ModelLabel).
func (m *Metrics) Tokens(model string, input, output int) {
	if m == nil {
		return
	}
	if input > 0 {
		m.llmTokens.WithLabelValues(model, "input").Add(float64(input))
	}
	if output > 0 {
		m.llmTokens.WithLabelValues(model, "output").Add(float64(output))
	}
}

// ModelLabel maps a model ID to a bounded label value.
func ModelLabel(model string, known func(string) bool) string {
	if model != "" && known(model) {
		return model
	}
	return OtherModel
}

// RegisterQueueDepth exposes herbie_bot_runs_queued. count is queried at
// most once per ttl with a short deadline; on error the last good value is
// served, and nothing is emitted until one exists.
func (m *Metrics) RegisterQueueDepth(count func(context.Context) (int, error), ttl, timeout time.Duration) {
	if m == nil {
		return
	}
	m.registry.MustRegister(&queueCollector{
		desc:    prometheus.NewDesc("herbie_bot_runs_queued", "Bot runs waiting to be claimed by the runner.", nil, nil),
		count:   count,
		ttl:     ttl,
		timeout: timeout,
		now:     time.Now,
	})
}

type queueCollector struct {
	desc    *prometheus.Desc
	count   func(context.Context) (int, error)
	ttl     time.Duration
	timeout time.Duration
	now     func() time.Time

	mu    sync.Mutex
	value int
	have  bool
	at    time.Time
}

func (c *queueCollector) Describe(ch chan<- *prometheus.Desc) { ch <- c.desc }

func (c *queueCollector) Collect(ch chan<- prometheus.Metric) {
	if v, ok := c.snapshot(); ok {
		ch <- prometheus.MustNewConstMetric(c.desc, prometheus.GaugeValue, float64(v))
	}
}

func (c *queueCollector) snapshot() (int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.have || c.now().Sub(c.at) >= c.ttl {
		ctx, cancel := context.WithTimeout(context.Background(), c.timeout)
		n, err := c.count(ctx)
		cancel()
		c.at = c.now()
		if err == nil {
			c.value, c.have = n, true
		}
	}
	return c.value, c.have
}

// RegisterDependencies exposes herbie_dependency_up from the readiness
// checker's most recent round. It never probes: a scrape must not be able to
// load a struggling dependency.
func (m *Metrics) RegisterDependencies(checker *health.Checker) {
	if m == nil || checker == nil {
		return
	}
	m.registry.MustRegister(&dependencyCollector{
		desc:    prometheus.NewDesc("herbie_dependency_up", "1 when the dependency passed its last readiness probe.", []string{"dependency"}, nil),
		checker: checker,
	})
}

type dependencyCollector struct {
	desc    *prometheus.Desc
	checker *health.Checker
}

func (c *dependencyCollector) Describe(ch chan<- *prometheus.Desc) { ch <- c.desc }

func (c *dependencyCollector) Collect(ch chan<- prometheus.Metric) {
	rep, ok := c.checker.Last()
	if !ok {
		return
	}
	for _, name := range rep.Names() {
		switch rep.Checks[name].Status {
		case health.StatusOK:
			ch <- prometheus.MustNewConstMetric(c.desc, prometheus.GaugeValue, 1, name)
		case health.StatusDown:
			ch <- prometheus.MustNewConstMetric(c.desc, prometheus.GaugeValue, 0, name)
		}
	}
}
