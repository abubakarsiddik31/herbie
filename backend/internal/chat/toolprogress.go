package chat

import "context"

// ToolProgress is one progress update from a long-running tool (for MCP
// tools, a server's notifications/progress).
type ToolProgress struct {
	Tool      string  `json:"name"`
	Completed float64 `json:"completed"`
	Total     float64 `json:"total,omitempty"`
	Message   string  `json:"message,omitempty"`
}

// ToolProgressSink is optionally implemented by a Sink to receive tool
// progress. Sinks that do not implement it simply never see progress.
type ToolProgressSink interface {
	ToolProgress(p ToolProgress)
}

type toolProgressKey struct{}

// WithToolProgress attaches a progress callback to ctx for tools to use.
func WithToolProgress(ctx context.Context, fn func(ToolProgress)) context.Context {
	return context.WithValue(ctx, toolProgressKey{}, fn)
}

// ReportToolProgress delivers p to the callback on ctx, if any.
func ReportToolProgress(ctx context.Context, p ToolProgress) {
	if fn, ok := ctx.Value(toolProgressKey{}).(func(ToolProgress)); ok && fn != nil {
		fn(p)
	}
}

// ToolProgressEnabled reports whether a progress callback is attached.
func ToolProgressEnabled(ctx context.Context) bool {
	fn, ok := ctx.Value(toolProgressKey{}).(func(ToolProgress))
	return ok && fn != nil
}

func withSinkProgress(ctx context.Context, sink Sink) context.Context {
	if ps, ok := sink.(ToolProgressSink); ok {
		return WithToolProgress(ctx, ps.ToolProgress)
	}
	return ctx
}
