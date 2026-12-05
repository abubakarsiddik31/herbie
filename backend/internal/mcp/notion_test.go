package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

type rewriteTransport struct{ target *url.URL }

func (r rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host = r.target.Scheme, r.target.Host
	return http.DefaultTransport.RoundTrip(req)
}

func notionClient(t *testing.T) *http.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret_abc" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/v1/search":
			_, _ = w.Write([]byte(`{"results":[{"id":"p1","object":"page","url":"https://notion.so/p1","last_edited_time":"2026-12-01T00:00:00Z","properties":{"Name":{"type":"title","title":[{"plain_text":"Spec"}]}}}]}`))
		case strings.HasPrefix(r.URL.Path, "/v1/blocks/p1/children"):
			_, _ = w.Write([]byte(`{"results":[{"type":"paragraph","paragraph":{"rich_text":[{"plain_text":"Body text"}]}}],"has_more":false}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	return &http.Client{Transport: rewriteTransport{target: u}}
}

func TestNotionBuiltinTools(t *testing.T) {
	ctx := context.Background()
	client := notionClient(t)
	headers := map[string]string{"Authorization": "Bearer secret_abc", "token": "secret_abc"}

	out, err := ExecuteBuiltinTool(ctx, client, "notion_search", json.RawMessage(`{"query":"spec"}`), headers)
	if err != nil || !strings.Contains(out, "Spec") || !strings.Contains(out, "id=p1") || !strings.Contains(out, "untrusted data") {
		t.Fatalf("search: %q %v", out, err)
	}
	out, err = ExecuteBuiltinTool(ctx, client, "notion_read_page", json.RawMessage(`{"page_id":"p1"}`), headers)
	if err != nil || !strings.HasSuffix(out, "Body text") {
		t.Fatalf("read: %q %v", out, err)
	}
	if _, err := ExecuteBuiltinTool(ctx, client, "notion_read_page", json.RawMessage(`{}`), headers); err == nil {
		t.Fatal("page_id is required")
	}
	if _, err := ExecuteBuiltinTool(ctx, client, "notion_search", json.RawMessage(`{}`), nil); err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Fatalf("missing token must report not connected: %v", err)
	}
	_, err = ExecuteBuiltinTool(ctx, client, "notion_search", json.RawMessage(`{}`), map[string]string{"token": "wrong"})
	if err == nil || !strings.Contains(err.Error(), "rejected the token") || strings.Contains(err.Error(), "wrong") {
		t.Fatalf("bad token: %v", err)
	}
}

func TestNotionCatalogEntryIsReadOnlyAndNeedsToken(t *testing.T) {
	app, ok := GetCatalogApp("notion")
	if !ok || !app.RequiresAuth || app.AuthType != "token" || len(app.Tools) != 2 {
		t.Fatalf("catalog entry: %+v %v", app, ok)
	}
	for _, tl := range app.Tools {
		if tl.Annotations == nil || tl.Annotations.NeedsApproval() {
			t.Fatalf("%s must be an ungated read-only tool", tl.Name)
		}
	}
}
