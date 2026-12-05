package connectors

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func tok() TokenFunc {
	return func(context.Context) (string, error) { return "tok-123", nil }
}

func jsonHandler(t *testing.T, check func(r *http.Request), body any) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if check != nil {
			check(r)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}
}

func TestNotConnectedAndExpired(t *testing.T) {
	ctx := context.Background()
	d := &DriveClient{}
	if _, err := d.Search(ctx, "x", 5); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("nil token func: %v", err)
	}
	d = &DriveClient{Token: func(context.Context) (string, error) { return "", errors.New("no credential") }}
	if _, err := d.Search(ctx, "x", 5); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("token error: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer srv.Close()
	d = &DriveClient{BaseURL: srv.URL, Token: tok()}
	if _, err := d.Search(ctx, "x", 5); !errors.Is(err, ErrAuthExpired) {
		t.Fatalf("401: %v", err)
	}
	srv500 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(500)
		_, _ = w.Write([]byte("secret tok-123 leaked"))
	}))
	defer srv500.Close()
	_, err := (&DriveClient{BaseURL: srv500.URL, Token: tok()}).Search(ctx, "x", 5)
	if err == nil || strings.Contains(err.Error(), "tok-123") || strings.Contains(err.Error(), "leaked") {
		t.Fatalf("provider errors must carry the status only: %v", err)
	}
}

func TestDriveSearchRecentAndFetch(t *testing.T) {
	var gotQ string
	mux := http.NewServeMux()
	mux.HandleFunc("/drive/v3/files", jsonHandler(t, func(r *http.Request) { gotQ = r.URL.Query().Get("q") },
		map[string]any{"files": []DriveFile{{ID: "f1", Name: "Plan", MimeType: googleDoc, ModifiedTime: "2026-12-01T10:00:00Z"}}}))
	mux.HandleFunc("/drive/v3/files/f1/export", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("mimeType") != "text/plain" {
			t.Errorf("export mime: %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte("hello doc"))
	})
	mux.HandleFunc("/drive/v3/files/f2", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("alt") != "media" {
			t.Errorf("alt: %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(strings.Repeat("x", 50)))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := &DriveClient{BaseURL: srv.URL, Token: tok()}
	ctx := context.Background()

	files, err := c.Search(ctx, `it's "q"`, 5)
	if err != nil || len(files) != 1 || files[0].ID != "f1" {
		t.Fatalf("search: %+v %v", files, err)
	}
	if !strings.Contains(gotQ, `name contains 'it\'s "q"'`) || !strings.Contains(gotQ, "trashed=false") || !strings.Contains(gotQ, "fullText contains") {
		t.Fatalf("query must escape quotes and exclude trash: %s", gotQ)
	}
	if _, err := c.Recent(ctx, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), 5); err != nil || !strings.Contains(gotQ, "modifiedTime > '2026-12-01T00:00:00Z'") {
		t.Fatalf("recent: %v %s", err, gotQ)
	}

	got, err := c.Fetch(ctx, files[0], 1<<20)
	if err != nil || got.Filename != "Plan.txt" || got.Mime != "text/plain" || string(got.Data) != "hello doc" {
		t.Fatalf("export: %+v %v", got, err)
	}
	got, err = c.Fetch(ctx, DriveFile{ID: "f2", Name: "notes.md", MimeType: "text/markdown"}, 1<<20)
	if err != nil || got.Filename != "notes.md" || len(got.Data) != 50 {
		t.Fatalf("download: %+v %v", got, err)
	}
	if _, err := c.Fetch(ctx, DriveFile{ID: "f2", Name: "notes.md", MimeType: "text/markdown"}, 10); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("size cap: %v", err)
	}
	if _, err := c.Fetch(ctx, DriveFile{ID: "f3", MimeType: "application/vnd.google-apps.form"}, 10); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unsupported: %v", err)
	}
}

func b64(s string) string { return base64.URLEncoding.EncodeToString([]byte(s)) }

func TestGmailSearchAndRead(t *testing.T) {
	mux := http.NewServeMux()
	var listQuery string
	mux.HandleFunc("/gmail/v1/users/me/messages", jsonHandler(t, func(r *http.Request) { listQuery = r.URL.RawQuery },
		map[string]any{"messages": []map[string]string{{"id": "m1"}}}))
	mux.HandleFunc("/gmail/v1/users/me/messages/m1", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-123" {
			w.WriteHeader(401)
			return
		}
		msg := map[string]any{
			"id": "m1", "threadId": "t1", "snippet": "snip",
			"payload": map[string]any{
				"headers":  []map[string]string{{"name": "From", "value": "Ann <a@x.io>"}, {"name": "subject", "value": "Hi"}, {"name": "To", "value": "me@x.io"}},
				"mimeType": "multipart/alternative",
				"parts": []map[string]any{
					{"mimeType": "text/html", "body": map[string]string{"data": b64("<p>html body</p>")}},
					{"mimeType": "text/plain", "body": map[string]string{"data": b64("plain body")}},
				},
			},
		}
		if r.URL.Query().Get("format") == "metadata" {
			delete(msg["payload"].(map[string]any), "parts")
		}
		_ = json.NewEncoder(w).Encode(msg)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := &GmailClient{BaseURL: srv.URL, Token: tok()}
	ctx := context.Background()

	got, err := c.Search(ctx, "from:ann", 5)
	if err != nil || len(got) != 1 || got[0].Subject != "Hi" || got[0].From != "Ann <a@x.io>" || got[0].Snippet != "snip" {
		t.Fatalf("search: %+v %v", got, err)
	}
	if !strings.Contains(listQuery, "q=from%3Aann") {
		t.Fatalf("query: %s", listQuery)
	}
	if _, err := c.Search(ctx, "", 5); err != nil || !strings.Contains(listQuery, "labelIds=INBOX") {
		t.Fatalf("empty query lists the inbox: %v %s", err, listQuery)
	}
	m, err := c.Read(ctx, "m1")
	if err != nil || m.Body != "plain body" || m.To != "me@x.io" {
		t.Fatalf("read prefers text/plain: %+v %v", m, err)
	}
}

func TestHTMLFallback(t *testing.T) {
	p := gmailPart{MimeType: "text/html"}
	p.Body.Data = b64("<div>Hello&nbsp;<b>there</b><script>evil()</script></div><p>bye</p>")
	if got := bodyText(p); got != "Hello there\nbye" {
		t.Fatalf("html flatten: %q", got)
	}
}

func TestNotionSearchReadAndRecent(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/search", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Notion-Version") == "" || r.Header.Get("Authorization") != "Bearer tok-123" {
			w.WriteHeader(401)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req["query"] != "roadmap" && req["query"] != nil {
			t.Errorf("query: %v", req["query"])
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{
			{"id": "p1", "object": "page", "url": "https://notion.so/p1", "last_edited_time": "2026-12-04T10:00:00Z",
				"properties": map[string]any{"Name": map[string]any{"type": "title", "title": []map[string]string{{"plain_text": "Roadmap"}}}}},
			{"id": "d1", "object": "database", "url": "https://notion.so/d1", "last_edited_time": "2026-11-01T10:00:00Z",
				"title": []map[string]string{{"plain_text": "Tasks"}}},
		}})
	})
	mux.HandleFunc("/v1/blocks/p1/children", jsonHandler(t, nil, map[string]any{
		"results": []map[string]any{
			{"type": "heading_1", "heading_1": map[string]any{"rich_text": []map[string]string{{"plain_text": "Goals"}}}},
			{"type": "to_do", "to_do": map[string]any{"checked": true, "rich_text": []map[string]string{{"plain_text": "ship"}}}},
			{"type": "divider", "divider": map[string]any{}},
		},
		"has_more": false,
	}))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := &NotionClient{BaseURL: srv.URL, Token: "tok-123"}
	ctx := context.Background()

	pages, err := c.Search(ctx, "roadmap", 5)
	if err != nil || len(pages) != 2 || pages[0].Title != "Roadmap" || pages[1].Title != "Tasks" || pages[1].Kind != "database" {
		t.Fatalf("search: %+v %v", pages, err)
	}
	recent, err := c.Recent(ctx, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), 5)
	if err != nil || len(recent) != 1 || recent[0].ID != "p1" {
		t.Fatalf("recent: %+v %v", recent, err)
	}
	text, err := c.ReadPage(ctx, "p1", 50)
	if err != nil || text != "# Goals\n- [x] ship" {
		t.Fatalf("read: %q %v", text, err)
	}
	if _, err := (&NotionClient{BaseURL: srv.URL}).Search(ctx, "x", 1); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("no token: %v", err)
	}
}

func TestSlackClient(t *testing.T) {
	var posted map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/chat.postMessage", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&posted)
		if posted["channel"] == "bad" {
			_, _ = w.Write([]byte(`{"ok":false,"error":"channel_not_found"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("/conversations.list", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"channels":[{"id":"C1","name":"general","is_member":true}]}`))
	})
	mux.HandleFunc("/auth.test", func(w http.ResponseWriter, _ *http.Request) {})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := &SlackClient{BaseURL: srv.URL, Token: "xoxb-abc"}
	ctx := context.Background()

	if err := c.PostMessage(ctx, "C1", "hi", "123.4"); err != nil || posted["thread_ts"] != "123.4" || posted["text"] != "hi" {
		t.Fatalf("post: %v %+v", err, posted)
	}
	if err := c.PostMessage(ctx, "bad", "hi", ""); err == nil || !strings.Contains(err.Error(), "channel_not_found") {
		t.Fatalf("slack error surfaces: %v", err)
	}
	chans, err := c.ListChannels(ctx, 10)
	if err != nil || len(chans) != 1 || chans[0].Name != "general" || !chans[0].IsMember {
		t.Fatalf("channels: %+v %v", chans, err)
	}
	if err := (&SlackClient{BaseURL: srv.URL}).PostMessage(ctx, "C1", "x", ""); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("no token: %v", err)
	}
}

func TestVerifySlackSignature(t *testing.T) {
	secret := "shh"
	body := []byte(`{"type":"event_callback"}`)
	now := time.Unix(1_800_000_000, 0)
	sign := func(ts string) string {
		m := hmac.New(sha256.New, []byte(secret))
		m.Write([]byte("v0:" + ts + ":"))
		m.Write(body)
		return "v0=" + hex.EncodeToString(m.Sum(nil))
	}
	ts := "1800000000"
	if !VerifySlackSignature(secret, ts, sign(ts), body, now) {
		t.Fatal("valid signature rejected")
	}
	if VerifySlackSignature(secret, ts, sign(ts), []byte("tampered"), now) {
		t.Fatal("tampered body accepted")
	}
	if VerifySlackSignature("other", ts, sign(ts), body, now) {
		t.Fatal("wrong secret accepted")
	}
	old := "1799999000"
	if VerifySlackSignature(secret, old, sign(old), body, now) {
		t.Fatal("stale timestamp accepted (replay)")
	}
	if VerifySlackSignature("", ts, sign(ts), body, now) || VerifySlackSignature(secret, "", "", body, now) {
		t.Fatal("missing secret/headers accepted")
	}
}

func TestSlackEnvelopeAndMention(t *testing.T) {
	e, err := ParseSlackEnvelope([]byte(`{"type":"event_callback","team_id":"T1","event_id":"E1","event":{"type":"app_mention","user":"U1","text":"<@B1> hello","channel":"C1","ts":"1.2"}}`))
	if err != nil || e.TeamID != "T1" || e.Event.Type != "app_mention" || CleanMention(e.Event.Text, "B1") != "hello" {
		t.Fatalf("envelope: %+v %v", e, err)
	}
	if _, err := ParseSlackEnvelope([]byte("nope")); err == nil {
		t.Fatal("garbage must fail")
	}
}

func TestBuildDigestDegradesPerSource(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/drive/v3/files", jsonHandler(t, nil, map[string]any{"files": []DriveFile{{ID: "f1", Name: "Budget\nQ4", ModifiedTime: "2026-12-04T09:00:00Z", WebViewLink: "https://d/f1"}}}))
	mux.HandleFunc("/gmail/v1/users/me/messages", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	since := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)

	out := BuildDigest(context.Background(), DigestSources{
		Drive: &DriveClient{BaseURL: srv.URL, Token: tok()},
		Gmail: &GmailClient{BaseURL: srv.URL, Token: tok()},
	}, []string{"gmail", "drive", "notion", "bogus"}, since)

	for _, want := range []string{"Activity since 2026-12-04 00:00", "## Google Drive (1 changed)", "Budget Q4", "## Gmail\nCould not be read right now", "## Notion\nNot connected"} {
		if !strings.Contains(out, want) {
			t.Fatalf("digest missing %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "Google Drive") > strings.Index(out, "## Gmail") {
		t.Fatalf("sections keep display order:\n%s", out)
	}
	if empty := BuildDigest(context.Background(), DigestSources{}, nil, since); strings.Count(empty, "Not connected") != 3 {
		t.Fatalf("no sources: every connector reported as skipped:\n%s", empty)
	}
	if got := NormalizeSources([]string{"Notion", "notion", " gmail ", "x"}); strings.Join(got, ",") != "gmail,notion" {
		t.Fatalf("normalize: %v", got)
	}
}
