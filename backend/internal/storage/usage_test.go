package storage

import (
	"context"
	"errors"
	"testing"

	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
)

// M6: window sums are cast ::bigint, so a heavy window's token totals past
// the int4 range still load, and every secondary query's error propagates.
func TestUsageSummaryBigintTotals(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	user, err := NewUsers(pool).Create(ctx, "usage-bigint@test.dev", "hash")
	if errors.Is(err, auth.ErrEmailTaken) {
		user, err = NewUsers(pool).ByEmail(ctx, "usage-bigint@test.dev")
	}
	if err != nil {
		t.Fatalf("user setup: %v", err)
	}
	usage := NewUsage(pool)
	// The column itself is int4 (each event is in range); the window SUM is
	// what overflowed the old ::int cast. Two rows of 2B tokens each give a
	// 4B-token window: past the int4 maximum, fine as ::bigint.
	for i := 0; i < 2; i++ {
		if err := usage.Add(ctx, UsageEvent{
			UserID: user.ID, Kind: "chat", Model: "test-model",
			InputTokens: 2_000_000_000, OutputTokens: 500_000_000,
			Requests: 1, CostMicros: 4321,
		}); err != nil {
			t.Fatalf("add: %v", err)
		}
	}
	if err := usage.RecordSearch(ctx, SearchQuery{
		UserID: user.ID, Query: "q", Kind: "web_search", Provider: "wigolo",
	}); err != nil {
		t.Fatalf("record search: %v", err)
	}

	sum, err := usage.Summary(ctx, user.ID, 30)
	if err != nil {
		t.Fatalf("summary with a 4B-token window: %v", err)
	}
	if len(sum.Totals) != 1 {
		t.Fatalf("totals rows = %d, want 1", len(sum.Totals))
	}
	r := sum.Totals[0]
	if r.InputTokens != 4_000_000_000 || r.OutputTokens != 1_000_000_000 {
		t.Fatalf("totals = %+v, want the full bigint sums", r)
	}
	if sum.Searches.TotalQueries != 1 || len(sum.Searches.ByProvider) != 1 || len(sum.Searches.Daily) != 1 ||
		len(sum.Searches.Recent) != 1 || len(sum.Searches.TopQueries) != 1 {
		t.Fatalf("search analysis lost rows: %+v", sum.Searches)
	}
	if sum.Tools.TotalExecutions != 0 || len(sum.Tools.ByTool) != 0 {
		t.Fatalf("tools overview wrong: %+v", sum.Tools)
	}
	if len(sum.Daily) != 1 || sum.Daily[0].InputTokens != 4_000_000_000 {
		t.Fatalf("daily rows = %+v, want the bigint total", sum.Daily)
	}
}
