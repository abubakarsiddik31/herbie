package telemetry

import (
	"context"

	"github.com/abubakarsiddik31/golem"
	golemtel "github.com/abubakarsiddik31/golem/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// NewAgentTracer adapts an OpenTelemetry tracer provider to golem's
// dependency-free tracing port.
func NewAgentTracer(tp trace.TracerProvider) golemtel.Tracer {
	return otelTracer{tracer: tp.Tracer(instrumentationName)}
}

// AgentObserver turns a run's events into spans. Content is always
// excluded: prompts, tool arguments and results are user data, so spans
// carry sizes and error types only, never text. This is deliberately not
// configurable.
func AgentObserver(t golemtel.Tracer) func(golem.RunEvent) {
	return golemtel.ObserverWithOptions(t, golemtel.WithContentExcluded())
}

type otelTracer struct{ tracer trace.Tracer }

func (t otelTracer) Start(ctx context.Context, name string, opts ...golemtel.SpanOption) (context.Context, golemtel.Span) {
	cfg := golemtel.SpanConfig{}
	for _, opt := range opts {
		opt(&cfg)
	}
	kind := trace.SpanKindInternal
	if cfg.Kind == golemtel.SpanKindClient {
		kind = trace.SpanKindClient
	}
	ctx, span := t.tracer.Start(ctx, name,
		trace.WithSpanKind(kind),
		trace.WithAttributes(toAttributes(cfg.Attributes)...))
	return ctx, otelSpan{span: span}
}

type otelSpan struct{ span trace.Span }

func (s otelSpan) SetAttributes(attrs ...golemtel.Attribute) {
	s.span.SetAttributes(toAttributes(attrs)...)
}

func (s otelSpan) RecordError(err error) {
	s.span.RecordError(err)
	s.span.SetStatus(codes.Error, err.Error())
}

func (s otelSpan) End() { s.span.End() }

func toAttributes(in []golemtel.Attribute) []attribute.KeyValue {
	out := make([]attribute.KeyValue, 0, len(in))
	for _, a := range in {
		switch v := a.Value.(type) {
		case string:
			out = append(out, attribute.String(a.Key, v))
		case int:
			out = append(out, attribute.Int(a.Key, v))
		case bool:
			out = append(out, attribute.Bool(a.Key, v))
		}
	}
	return out
}
