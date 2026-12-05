package chat

import (
	"testing"

	"github.com/abubakarsiddik31/golem"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/abubakarsiddik31/golem-chatbot/internal/telemetry"
)

type countingSink struct{ modelStarts, modelEnds int }

func (*countingSink) Delta(string) error   { return nil }
func (s *countingSink) ModelStart()        { s.modelStarts++ }
func (s *countingSink) ModelEnd(_, _ int)  { s.modelEnds++ }
func (*countingSink) ToolStart(string)     {}
func (*countingSink) ToolEnd(string, bool) {}

func TestObserverFansOutToSinkAndTracer(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tracing := telemetry.NewTracingForProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	agent := (&Agent{}).WithTracer(tracing.Agent())

	sink := &countingSink{}
	var requests int
	observe := agent.observer(sink, &requests)
	for _, e := range []golem.RunEvent{
		{Kind: golem.EventRunStart, RunID: "r1"},
		{Kind: golem.EventModelStart, RunID: "r1", Attempt: 1},
		{Kind: golem.EventModelEnd, RunID: "r1", Attempt: 1},
		{Kind: golem.EventRunEnd, RunID: "r1"},
	} {
		observe(e)
	}
	if sink.modelStarts != 1 || sink.modelEnds != 1 || requests != 1 {
		t.Fatalf("sink saw starts=%d ends=%d requests=%d", sink.modelStarts, sink.modelEnds, requests)
	}
	if got := len(rec.Ended()); got != 2 {
		t.Fatalf("spans = %d, want run + model request", got)
	}
}

func TestObserverWithoutTracerOnlyFeedsSink(t *testing.T) {
	agent := &Agent{}
	sink := &countingSink{}
	var requests int
	agent.observer(sink, &requests)(golem.RunEvent{Kind: golem.EventModelEnd})
	if sink.modelEnds != 1 || requests != 1 {
		t.Fatalf("sink ends=%d requests=%d", sink.modelEnds, requests)
	}
}

func TestWithRegistryKeepsTracer(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tracing := telemetry.NewTracingForProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	agent := (&Agent{}).WithTracer(tracing.Agent())
	byok := agent.WithRegistry(&ModelRegistry{})
	if byok.tracer == nil {
		t.Fatal("BYOK agent copy lost its tracer")
	}
}
