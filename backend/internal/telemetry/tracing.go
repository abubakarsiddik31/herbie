package telemetry

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	golemtel "github.com/abubakarsiddik31/golem/telemetry"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

const (
	instrumentationName = "github.com/abubakarsiddik31/golem-chatbot"
	serviceName         = "herbie"
	shutdownTimeout     = 5 * time.Second
)

// Tracing owns the tracer provider. The zero-cost default (Setup without an
// endpoint) is a no-op provider: nothing is exported, nothing allocates per
// span, and Agent() returns nil so callers skip observer wiring.
type Tracing struct {
	provider   trace.TracerProvider
	tracer     trace.Tracer
	enabled    bool
	shutdownFn func(context.Context) error
}

var propagator = propagation.TraceContext{}

// Setup builds the tracing pipeline. It is off unless enabled (the caller
// derives that from OTEL_EXPORTER_OTLP_ENDPOINT /
// OTEL_EXPORTER_OTLP_TRACES_ENDPOINT); the exporter itself reads the standard
// OTEL_EXPORTER_OTLP_* variables for endpoint, headers and TLS. It never dials
// at startup: spans are batched and exported asynchronously, so an
// unreachable collector can neither delay boot nor stall a request. The
// endpoint is never logged because it may embed credentials.
func Setup(ctx context.Context, enabled bool, version string, log *slog.Logger) (*Tracing, error) {
	if !enabled {
		return newTracing(noop.NewTracerProvider(), false, nil), nil
	}
	exporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, err
	}
	res, err := resource.New(ctx,
		resource.WithAttributes(attribute.String("service.name", serviceName), attribute.String("service.version", version)),
		resource.WithFromEnv(),
	)
	if err != nil {
		return nil, err
	}
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithResource(res),
		sdktrace.WithBatcher(exporter,
			sdktrace.WithBatchTimeout(5*time.Second),
			sdktrace.WithExportTimeout(10*time.Second),
			sdktrace.WithMaxQueueSize(2048),
		),
	)
	otel.SetErrorHandler(rateLimitedErrorHandler(log, time.Minute))
	return newTracing(tp, true, tp.Shutdown), nil
}

func newTracing(tp trace.TracerProvider, enabled bool, shutdown func(context.Context) error) *Tracing {
	return &Tracing{provider: tp, tracer: tp.Tracer(instrumentationName), enabled: enabled, shutdownFn: shutdown}
}

// NewTracingForProvider wraps an existing provider; tests use it with an
// in-memory span recorder.
func NewTracingForProvider(tp trace.TracerProvider) *Tracing { return newTracing(tp, true, nil) }

func (t *Tracing) Enabled() bool { return t != nil && t.enabled }

// Agent returns the golem tracing port, or nil when tracing is off.
func (t *Tracing) Agent() golemtel.Tracer {
	if !t.Enabled() {
		return nil
	}
	return NewAgentTracer(t.provider)
}

// Shutdown flushes pending spans, bounded so a dead collector cannot hold up
// process exit.
func (t *Tracing) Shutdown(ctx context.Context) error {
	if t == nil || t.shutdownFn == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, shutdownTimeout)
	defer cancel()
	return t.shutdownFn(ctx)
}

// ServerSpan is an in-flight HTTP server span.
type ServerSpan struct{ span trace.Span }

// StartServer continues the caller's trace from a W3C traceparent header, or
// starts a new one. A nil or disabled Tracing returns ctx unchanged and a
// no-op span.
func (t *Tracing) StartServer(ctx context.Context, r *http.Request) (context.Context, ServerSpan) {
	if !t.Enabled() {
		return ctx, ServerSpan{}
	}
	ctx = propagator.Extract(ctx, propagation.HeaderCarrier(r.Header))
	ctx, span := t.tracer.Start(ctx, "HTTP "+r.Method, trace.WithSpanKind(trace.SpanKindServer),
		trace.WithAttributes(attribute.String("http.request.method", r.Method)))
	return ctx, ServerSpan{span: span}
}

// End names and closes the span. route is the mux pattern, never the raw
// path, so span names stay low-cardinality and carry no secrets.
func (s ServerSpan) End(route string, status int, requestID, errCode string) {
	if s.span == nil {
		return
	}
	s.span.SetName(route)
	s.span.SetAttributes(
		attribute.String("http.route", route),
		attribute.Int("http.response.status_code", status),
		attribute.String("herbie.request_id", requestID),
	)
	if status >= 500 {
		desc := errCode
		if desc == "" {
			desc = "server error"
		}
		s.span.SetStatus(codes.Error, desc)
	}
	s.span.End()
}

func rateLimitedErrorHandler(log *slog.Logger, every time.Duration) otel.ErrorHandlerFunc {
	var mu sync.Mutex
	var last time.Time
	return func(error) {
		mu.Lock()
		defer mu.Unlock()
		if time.Since(last) < every {
			return
		}
		last = time.Now()
		log.Warn("trace export failing; spans are being dropped")
	}
}
