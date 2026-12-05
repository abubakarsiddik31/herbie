package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth/authtest"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/cost"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/websearch"
)

type fakeMCPWebSearch struct {
	hits    int
	results []websearch.Result
}

func (f *fakeMCPWebSearch) Search(_ context.Context, _ string) ([]websearch.Result, error) {
	f.hits++
	return f.results, nil
}

// newMCPEndpointServer wires the JSON-RPC endpoint with a searcher, usage
// ledger and budget stores, the way production runs.
func newMCPEndpointServer(t *testing.T, searcher websearch.Searcher, usage *fakeUsage, budgets *fakeBudgets, spend *fakeSpend, budget config.BudgetConfig) (http.Handler, string) {
	t.Helper()
	secret := "0123456789abcdef0123456789abcdef"
	tm, err := auth.NewTokenMaker(secret)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{JWTSecret: secret, FrontendOrigin: "http://localhost:5173", Budget: budget}
	h := NewServer(ServerDeps{
		Cfg:       cfg,
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:      authtest.NewService(secret),
		Tokens:    tm,
		Profiles:  newFakeProfiles(),
		WebSearch: searcher,
		Usage:     usage,
		Budgets:   budgets,
		Spend:     spend,
		ModelKeys: chat.ProviderKeys{Gemini: "test"},
		Rates:     cost.Table{Default: cost.Rates{ChatInputPerM: 0.3, ChatOutputPerM: 2.5}},
	})
	token, _, err := tm.Issue("u-1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return h, token
}

func mcpSearchRequest(query string) *http.Request {
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "web_search", "arguments": map[string]any{"query": query}},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/mcp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}

// S-13: POST /api/mcp web search must be metered — every successful search
// lands a ledger event and a search-queries row.
func TestMCPEndpointWebSearchMetered(t *testing.T) {
	searcher := &fakeMCPWebSearch{results: []websearch.Result{{Title: "t", URL: "https://x", Snippet: "s"}}}
	usage := newFakeUsage()
	h, token := newMCPEndpointServer(t, searcher, usage, newFakeBudgets(), nil, config.BudgetConfig{})

	req := mcpSearchRequest("golang release")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if searcher.hits != 1 {
		t.Fatalf("search hits = %d, want 1", searcher.hits)
	}
	if len(usage.events) != 1 || usage.events[0].Kind != "web_search" || usage.events[0].Requests != 1 {
		t.Fatalf("usage events = %+v, want one web_search request", usage.events)
	}
	if len(usage.searches) != 1 || usage.searches[0].Query != "golang release" {
		t.Fatalf("search ledger = %+v", usage.searches)
	}
}

// S-13: a capped account's web search is budget-gated before the paid call.
func TestMCPEndpointWebSearchBudgetGated(t *testing.T) {
	searcher := &fakeMCPWebSearch{}
	usage := newFakeUsage()
	budgets := newFakeBudgets()
	spend := &fakeSpend{usage: usage, base: storage.WindowSpend{DayTokens: 100}}
	h, token := newMCPEndpointServer(t, searcher, usage, budgets, spend, overDaily)

	req := mcpSearchRequest("golang release")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status %d, want 429: %s", rec.Code, rec.Body.String())
	}
	if searcher.hits != 0 {
		t.Fatalf("search ran %d times despite the cap", searcher.hits)
	}
}

// S-13: the endpoint caps its body instead of buffering unbounded input.
func TestMCPEndpointBodyCapped(t *testing.T) {
	searcher := &fakeMCPWebSearch{}
	usage := newFakeUsage()
	h, token := newMCPEndpointServer(t, searcher, usage, newFakeBudgets(), nil, config.BudgetConfig{})

	req := httptest.NewRequest(http.MethodPost, "/api/mcp", strings.NewReader(`{"junk":"`+strings.Repeat("a", 2<<20)+`"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d, want 413", rec.Code)
	}
}
