package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem"
	golemtel "github.com/abubakarsiddik31/golem/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func recorder() (*Tracing, *tracetest.SpanRecorder) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	return NewTracingForProvider(tp), rec
}

func attrMap(kv []attribute.KeyValue) map[string]any {
	out := map[string]any{}
	for _, a := range kv {
		out[string(a.Key)] = a.Value.AsInterface()
	}
	return out
}

func discardLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestSetupIsNoopWithoutEndpoint(t *testing.T) {
	tr, err := Setup(context.Background(), false, "test", discardLog())
	if err != nil {
		t.Fatal(err)
	}
	if tr.Enabled() || tr.Agent() != nil {
		t.Fatal("tracing active without an endpoint")
	}
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	ctx, span := tr.StartServer(context.Background(), req)
	if trace.SpanContextFromContext(ctx).IsValid() {
		t.Fatal("noop tracing produced a span context")
	}
	span.End("GET /x", 200, "id", "")
	if err := tr.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	var nilTracing *Tracing
	nilTracing.Shutdown(context.Background())
	if nilTracing.Enabled() || nilTracing.Agent() != nil {
		t.Fatal("nil Tracing is not inert")
	}
}

func TestSetupWithUnreachableCollectorNeverBlocks(t *testing.T) {
	release := make(chan struct{})
	collector := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer collector.Close()
	defer close(release)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", collector.URL)

	start := time.Now()
	tr, err := Setup(context.Background(), true, "test", discardLog())
	if err != nil {
		t.Fatal(err)
	}
	if !tr.Enabled() || tr.Agent() == nil {
		t.Fatal("tracing not enabled")
	}
	for i := 0; i < 20; i++ {
		_, span := tr.StartServer(context.Background(), httptest.NewRequest(http.MethodGet, "/x", nil))
		span.End("GET /x", 200, "id", "")
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("setup plus 20 spans took %s against a hanging collector", took)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	shutdownStart := time.Now()
	_ = tr.Shutdown(ctx)
	if took := time.Since(shutdownStart); took > 2*time.Second {
		t.Fatalf("Shutdown took %s with a 150ms deadline", took)
	}
}

func TestShutdownTimeoutIsBounded(t *testing.T) {
	if shutdownTimeout != 5*time.Second {
		t.Fatalf("shutdownTimeout = %s", shutdownTimeout)
	}
}

func TestServerSpanContinuesTraceparent(t *testing.T) {
	tr, rec := recorder()
	req := httptest.NewRequest(http.MethodGet, "/api/conversations/secret-id", nil)
	req.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")

	ctx, span := tr.StartServer(context.Background(), req)
	if !trace.SpanContextFromContext(ctx).IsValid() {
		t.Fatal("span context not on the returned ctx")
	}
	span.End("GET /api/conversations/{id}", 200, "req-0001-abc", "")

	ended := rec.Ended()
	if len(ended) != 1 {
		t.Fatalf("spans = %d", len(ended))
	}
	s := ended[0]
	if s.Parent().TraceID().String() != "4bf92f3577b34da6a3ce929d0e0e4736" || s.Parent().SpanID().String() != "00f067aa0ba902b7" {
		t.Fatalf("parent = %v", s.Parent())
	}
	if s.SpanContext().TraceID() != s.Parent().TraceID() {
		t.Fatal("span did not join the caller's trace")
	}
	if s.Name() != "GET /api/conversations/{id}" || s.SpanKind() != trace.SpanKindServer {
		t.Fatalf("name=%q kind=%v", s.Name(), s.SpanKind())
	}
	attrs := attrMap(s.Attributes())
	if attrs["http.route"] != "GET /api/conversations/{id}" || attrs["http.response.status_code"] != int64(200) || attrs["herbie.request_id"] != "req-0001-abc" {
		t.Fatalf("attributes = %v", attrs)
	}
	for k, v := range attrs {
		if strings.Contains(k, "path") || strings.Contains(toString(v), "secret-id") {
			t.Fatalf("raw path leaked onto the span: %s=%v", k, v)
		}
	}
}

func toString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestServerSpanMarksServerErrors(t *testing.T) {
	tr, rec := recorder()
	_, span := tr.StartServer(context.Background(), httptest.NewRequest(http.MethodGet, "/x", nil))
	span.End("GET /x", 500, "id", "internal")
	_, ok := tr.StartServer(context.Background(), httptest.NewRequest(http.MethodGet, "/y", nil))
	ok.End("GET /y", 404, "id", "not_found")

	ended := rec.Ended()
	if ended[0].Status().Code != codes.Error || ended[0].Status().Description != "internal" {
		t.Fatalf("5xx status = %+v", ended[0].Status())
	}
	if ended[1].Status().Code == codes.Error {
		t.Fatal("4xx marked as span error")
	}
}

func TestAdapterMapsAttributesKindAndErrors(t *testing.T) {
	tr, rec := recorder()
	agent := tr.Agent()
	_, span := agent.Start(context.Background(), "model request",
		golemtel.WithSpanKind(golemtel.SpanKindClient),
		golemtel.WithAttributes(golemtel.String("s", "v"), golemtel.Int("n", 3)))
	span.SetAttributes(golemtel.Bool("b", true))
	span.RecordError(errors.New("boom"))
	span.End()

	_, plain := agent.Start(context.Background(), "agent run")
	plain.End()

	ended := rec.Ended()
	if len(ended) != 2 {
		t.Fatalf("spans = %d", len(ended))
	}
	s := ended[0]
	if s.SpanKind() != trace.SpanKindClient {
		t.Fatalf("kind = %v", s.SpanKind())
	}
	attrs := attrMap(s.Attributes())
	if attrs["s"] != "v" || attrs["n"] != int64(3) || attrs["b"] != true {
		t.Fatalf("attributes = %v", attrs)
	}
	if s.Status().Code != codes.Error || len(s.Events()) != 1 || s.Events()[0].Name != "exception" {
		t.Fatalf("error not recorded: status=%+v events=%v", s.Status(), s.Events())
	}
	if ended[1].SpanKind() != trace.SpanKindInternal {
		t.Fatalf("default kind = %v", ended[1].SpanKind())
	}
}

func TestAgentObserverNeverRecordsContent(t *testing.T) {
	tr, rec := recorder()
	observer := AgentObserver(tr.Agent())

	const secretArgs = `{"query":"my-private-prompt-text"}`
	const secretResult = "private-document-contents"
	events := []golem.RunEvent{
		{Kind: golem.EventRunStart, RunID: "run-1", ConversationID: "conv-1"},
		{Kind: golem.EventModelStart, RunID: "run-1", Turn: 0, Attempt: 1},
		{Kind: golem.EventModelEnd, RunID: "run-1", Turn: 0, Attempt: 1},
		{Kind: golem.EventToolStart, RunID: "run-1", CallID: "c1", ToolName: "search_documents", Args: json.RawMessage(secretArgs)},
		{Kind: golem.EventToolEnd, RunID: "run-1", CallID: "c1", ToolName: "search_documents", Result: secretResult},
		{Kind: golem.EventToolStart, RunID: "run-1", CallID: "c2", ToolName: "web_search", Args: json.RawMessage(secretArgs)},
		{Kind: golem.EventToolEnd, RunID: "run-1", CallID: "c2", ToolName: "web_search", Err: errors.New("failed for my-private-prompt-text")},
		{Kind: golem.EventRunEnd, RunID: "run-1", Err: errors.New("run failed: private-document-contents")},
	}
	for _, e := range events {
		observer(e)
	}

	ended := rec.Ended()
	if len(ended) < 4 {
		t.Fatalf("spans = %d", len(ended))
	}
	for _, s := range ended {
		dump := s.Name() + " " + toString(attrMap(s.Attributes())) + " " + s.Status().Description
		for _, ev := range s.Events() {
			dump += " " + ev.Name + " " + toString(attrMap(ev.Attributes))
		}
		for _, secret := range []string{"my-private-prompt-text", "private-document-contents"} {
			if strings.Contains(dump, secret) {
				t.Fatalf("span %q leaks content %q: %s", s.Name(), secret, dump)
			}
		}
	}
	var sawSize bool
	for _, s := range ended {
		if _, ok := attrMap(s.Attributes())[golemtel.AttrToolArgsSize]; ok {
			sawSize = true
		}
	}
	if !sawSize {
		t.Fatal("tool spans carry no size attribute; observer not in content-excluded mode")
	}
}
