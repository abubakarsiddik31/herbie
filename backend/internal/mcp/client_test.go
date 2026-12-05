package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/abubakarsiddik31/golem-chatbot/internal/mcp/mcptest"
)

func newTestClient(t *testing.T, srv *mcptest.Server, headers map[string]string) *Client {
	t.Helper()
	c := NewClient(srv.URL, nil, headers)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestClientToolsAndAnnotations(t *testing.T) {
	for _, modern := range []bool{false, true} {
		srv := mcptest.New(t)
		srv.Modern = modern
		tools, err := newTestClient(t, srv, nil).ListTools(context.Background())
		if err != nil {
			t.Fatalf("modern=%v ListTools: %v", modern, err)
		}
		by := map[string]Tool{}
		for _, tl := range tools {
			by[tl.Name] = tl
		}
		if !by["read_note"].Annotations.ReadOnly() || by["read_note"].Annotations.NeedsApproval() {
			t.Errorf("read_note must be read-only and ungated")
		}
		if !by["delete_note"].Annotations.Destructive() || !by["delete_note"].Annotations.NeedsApproval() {
			t.Errorf("delete_note must be destructive and gated")
		}
		if by["append_note"].Annotations.NeedsApproval() {
			t.Errorf("append_note (destructiveHint=false) must not be gated")
		}
		if by["plain"].Annotations != nil || by["plain"].Annotations.NeedsApproval() {
			t.Errorf("unannotated tool keeps legacy ungated behaviour")
		}
		if d := by["delete_note"].Annotations.Describe(); !strings.Contains(d, "destructive") {
			t.Errorf("Describe = %q", d)
		}
	}
}

func TestClientCallTool(t *testing.T) {
	srv := mcptest.New(t)
	out, err := newTestClient(t, srv, nil).CallTool(context.Background(), "plain", json.RawMessage(`{}`))
	if err != nil || out != "ran plain" {
		t.Fatalf("CallTool = %q, %v", out, err)
	}
}

func TestClientResourcesAndPrompts(t *testing.T) {
	srv := mcptest.New(t)
	c := newTestClient(t, srv, nil)
	ctx := context.Background()

	res, err := c.ListResources(ctx)
	if err != nil || len(res) != 1 || res[0].URI != "note://a" {
		t.Fatalf("ListResources = %+v, %v", res, err)
	}
	tpls, err := c.ListResourceTemplates(ctx)
	if err != nil || len(tpls) != 1 || tpls[0].URITemplate != "note://{id}" {
		t.Fatalf("ListResourceTemplates = %+v, %v", tpls, err)
	}
	contents, err := c.ReadResource(ctx, "note://a")
	if err != nil || len(contents) != 1 || contents[0].Text != "hello from note a" {
		t.Fatalf("ReadResource = %+v, %v", contents, err)
	}
	if _, err := c.ReadResource(ctx, "note://missing"); err == nil {
		t.Fatal("reading an unknown resource must fail")
	}
	prompts, err := c.ListPrompts(ctx)
	if err != nil || len(prompts) != 1 || prompts[0].Name != "summarize" || !prompts[0].Arguments[0].Required {
		t.Fatalf("ListPrompts = %+v, %v", prompts, err)
	}
	pr, err := c.GetPrompt(ctx, "summarize", map[string]string{"note": "A"})
	if err != nil || len(pr.Messages) != 1 || pr.Messages[0].Text() != "Please summarize A" {
		t.Fatalf("GetPrompt = %+v, %v", pr, err)
	}
}

func TestClientDiscover(t *testing.T) {
	srv := mcptest.New(t)
	d, err := newTestClient(t, srv, nil).Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Tools) != 6 || len(d.Resources) != 1 || len(d.Templates) != 1 || len(d.Prompts) != 1 || len(d.Skipped) != 0 {
		t.Fatalf("Discover = %+v", d)
	}
}

func TestClientProgress(t *testing.T) {
	for _, modern := range []bool{false, true} {
		srv := mcptest.New(t)
		srv.Modern = modern
		c := newTestClient(t, srv, nil)
		var got []Progress
		out, err := c.CallToolProgress(context.Background(), "slow", nil, func(p Progress) { got = append(got, p) })
		if err != nil || out != "done" {
			t.Fatalf("modern=%v CallToolProgress = %q, %v", modern, out, err)
		}
		if len(got) != 2 || got[0].Message != "fetching" || got[1].Completed != 2 || got[1].Total != 3 {
			t.Fatalf("modern=%v progress = %+v", modern, got)
		}
		// Without a handler the server is not asked for progress.
		out, err = c.CallTool(context.Background(), "slow", nil)
		if err != nil || out != "done (no progress requested)" {
			t.Fatalf("modern=%v CallTool = %q, %v", modern, out, err)
		}
	}
}

func TestClientElicitation(t *testing.T) {
	srv := mcptest.New(t)
	srv.Modern = true
	c := newTestClient(t, srv, nil)
	var seen []Elicitation
	c.Elicit = func(_ context.Context, e Elicitation) (ElicitationResult, error) {
		seen = append(seen, e)
		return ElicitationResult{Action: ElicitationAccept, Content: json.RawMessage(`{"id":"a"}`)}, nil
	}
	out, err := c.CallTool(context.Background(), "ask", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0].Message != "Which note?" || seen[0].Mode != ElicitationModeForm {
		t.Fatalf("elicitation = %+v", seen)
	}
	if out != `elicitation accept {"id":"a"}` {
		t.Fatalf("out = %q", out)
	}
}

func TestClientElicitationDeclineAndMissingHandler(t *testing.T) {
	srv := mcptest.New(t)
	srv.Modern = true

	c := newTestClient(t, srv, nil)
	c.Elicit = func(context.Context, Elicitation) (ElicitationResult, error) {
		return ElicitationResult{Action: ElicitationDecline}, nil
	}
	out, err := c.CallTool(context.Background(), "ask", nil)
	if err != nil || strings.TrimSpace(out) != "elicitation decline" {
		t.Fatalf("decline: %q, %v", out, err)
	}

	// No handler: the server's input request cannot be answered, which
	// surfaces as an error rather than a hang or a silent accept.
	c2 := newTestClient(t, srv, nil)
	if _, err := c2.CallTool(context.Background(), "ask", nil); err == nil {
		t.Fatal("expected an error when no elicitation handler is installed")
	}
}

func TestClientAuthChallenge(t *testing.T) {
	srv := mcptest.New(t)
	srv.Token = "good"
	c := newTestClient(t, srv, map[string]string{"Authorization": "Bearer stale"})
	_, err := c.ListTools(context.Background())
	ae, ok := AsAuthError(err)
	if !ok {
		t.Fatalf("want AuthError, got %v", err)
	}
	if ae.Status.StatusCode != 401 || ae.Challenge.Error != "invalid_token" || ae.Challenge.Scope != "mcp:read mcp:write" {
		t.Fatalf("challenge = %+v", ae)
	}
}

func TestClientReauthRetriesOnceWithFreshCredentials(t *testing.T) {
	srv := mcptest.New(t)
	srv.Token = "good"
	c := newTestClient(t, srv, map[string]string{"Authorization": "Bearer stale"})
	var calls int
	var mu sync.Mutex
	c.Reauth = func(_ context.Context, ch Challenge) (map[string]string, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		if ch.Error != "invalid_token" {
			t.Errorf("challenge not forwarded: %+v", ch)
		}
		return map[string]string{"Authorization": "Bearer good"}, nil
	}
	tools, err := c.ListTools(context.Background())
	if err != nil || len(tools) == 0 {
		t.Fatalf("ListTools after reauth = %v, %v", tools, err)
	}
	if calls != 1 {
		t.Fatalf("reauth called %d times, want 1", calls)
	}
}

func TestClientReauthFailureAndNoLoop(t *testing.T) {
	srv := mcptest.New(t)
	srv.Token = "good"
	c := newTestClient(t, srv, map[string]string{"Authorization": "Bearer stale"})
	var calls int
	c.Reauth = func(context.Context, Challenge) (map[string]string, error) {
		calls++
		return map[string]string{"Authorization": "Bearer still-bad"}, nil // retry fails too
	}
	_, err := c.ListTools(context.Background())
	if _, ok := AsAuthError(err); !ok {
		t.Fatalf("want AuthError after failed retry, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("must retry at most once, reauth ran %d times", calls)
	}

	c2 := newTestClient(t, srv, nil)
	c2.Reauth = func(context.Context, Challenge) (map[string]string, error) { return nil, errors.New("no creds") }
	if _, err := c2.ListTools(context.Background()); err == nil {
		t.Fatal("reauth error must surface the auth failure")
	}
}

func TestInternalTokenAliasIsNotSentAsHeader(t *testing.T) {
	srv := mcptest.New(t)
	c := newTestClient(t, srv, map[string]string{"token": "secret", "X-Other": "1"})
	if h := c.header(); h.Get("token") != "" || h.Get("X-Other") != "1" {
		t.Fatalf("header = %v", h)
	}
}
