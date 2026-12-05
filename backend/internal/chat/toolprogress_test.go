package chat

import (
	"context"
	"testing"
)

type progressSink struct {
	Sink
	got []ToolProgress
}

func (p *progressSink) ToolProgress(tp ToolProgress) { p.got = append(p.got, tp) }

func TestSinkProgressReachesContext(t *testing.T) {
	ps := &progressSink{}
	ctx := withSinkProgress(context.Background(), ps)
	if !ToolProgressEnabled(ctx) {
		t.Fatal("progress should be enabled for a ToolProgressSink")
	}
	ReportToolProgress(ctx, ToolProgress{Tool: "t", Completed: 1, Total: 2})
	if len(ps.got) != 1 || ps.got[0].Total != 2 {
		t.Fatalf("got %+v", ps.got)
	}
	if ToolProgressEnabled(withSinkProgress(context.Background(), nil)) {
		t.Fatal("plain sink must not enable progress")
	}
	ReportToolProgress(context.Background(), ToolProgress{}) // no-op, no panic
}
