package weaviate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/health"
	"github.com/abubakarsiddik31/golem-chatbot/internal/rag"
)

// recorder captures method+path+body per request and replies from a queue.
type recorder struct {
	t       *testing.T
	bodies  []string
	methods []string
	paths   []string
	reply   func(call int, w http.ResponseWriter, r *http.Request)
}

func (rec *recorder) server() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		rec.bodies = append(rec.bodies, string(b))
		rec.methods = append(rec.methods, r.Method)
		rec.paths = append(rec.paths, r.URL.Path)
		rec.reply(len(rec.bodies), w, r)
	}))
}

func TestEnsureCollectionCreatesWhenMissing(t *testing.T) {
	rec := &recorder{t: t}
	rec.reply = func(call int, w http.ResponseWriter, _ *http.Request) {
		// call 1: GET schema → 404 (missing), call 2: POST schema → 200
		if call == 1 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}
	srv := rec.server()
	defer srv.Close()

	c := New(srv.URL, 768, srv.Client())
	if err := c.EnsureCollection(context.Background()); err != nil {
		t.Fatalf("EnsureCollection: %v", err)
	}
	if rec.methods[0] != "GET" || !strings.HasSuffix(rec.paths[0], "/v1/schema/DocumentChunk") {
		t.Fatalf("probe: %s %s", rec.methods[0], rec.paths[0])
	}
	if rec.methods[1] != "POST" || rec.paths[1] != "/v1/schema" {
		t.Fatalf("create: %s %s", rec.methods[1], rec.paths[1])
	}
	body := rec.bodies[1]
	for _, want := range []string{`"class":"DocumentChunk"`, `"vectorizer":"none"`, `"user_id"`, `"document_id"`, `"content"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("schema body missing %s: %s", want, body)
		}
	}
}

func TestEnsureCollectionNoopWhenExists(t *testing.T) {
	rec := &recorder{t: t}
	rec.reply = func(_ int, w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}
	srv := rec.server()
	defer srv.Close()

	c := New(srv.URL, 768, srv.Client())
	if err := c.EnsureCollection(context.Background()); err != nil {
		t.Fatalf("EnsureCollection: %v", err)
	}
	if len(rec.methods) != 1 || rec.methods[0] != "GET" {
		t.Fatalf("existing collection must not POST; calls: %v", rec.methods)
	}
}

func TestUpsertChunks(t *testing.T) {
	rec := &recorder{t: t}
	rec.reply = func(_ int, w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`[{"result":{}},{"result":{}}]`))
	}
	srv := rec.server()
	defer srv.Close()

	c := New(srv.URL, 4, srv.Client())
	chunks := []rag.Chunk{
		{DocumentID: "d1", DocTitle: "a.txt", Index: 0, Content: "one"},
		{DocumentID: "d1", DocTitle: "a.txt", Index: 1, Content: "two"},
	}
	vectors := [][]float32{{1, 0, 0, 0}, {0, 1, 0, 0}}
	if err := c.UpsertChunks(context.Background(), "u1", "d1", "a.txt", chunks, vectors); err != nil {
		t.Fatalf("UpsertChunks: %v", err)
	}
	// The request body carries the objects wrapper; assert what we sent.
	var sent struct {
		Objects []struct {
			Class  string         `json:"class"`
			ID     string         `json:"id"`
			Vector []float32      `json:"vector"`
			Props  map[string]any `json:"properties"`
		} `json:"objects"`
	}
	if err := json.Unmarshal([]byte(rec.bodies[0]), &sent); err != nil {
		t.Fatal(err)
	}
	if len(sent.Objects) != 2 {
		t.Fatalf("objects: %d", len(sent.Objects))
	}
	o := sent.Objects[0]
	if o.Class != "DocumentChunk" || len(o.Vector) != 4 {
		t.Fatalf("object 0: %+v", o)
	}
	if o.ID == sent.Objects[1].ID {
		t.Fatal("chunk ids must be deterministic but distinct")
	}
	// deterministic: same id on a second run
	o2id := sent.Objects[0].ID
	c2 := New(srv.URL, 4, srv.Client())
	_ = c2.UpsertChunks(context.Background(), "u1", "d1", "a.txt", chunks, vectors)
	var again struct {
		Objects []struct {
			ID string `json:"id"`
		} `json:"objects"`
	}
	_ = json.Unmarshal([]byte(rec.bodies[1]), &again)
	if again.Objects[0].ID != o2id {
		t.Fatalf("id not deterministic: %s vs %s", o2id, again.Objects[0].ID)
	}
	if o.Props["user_id"] != "u1" || o.Props["document_id"] != "d1" || o.Props["doc_title"] != "a.txt" {
		t.Fatalf("properties: %+v", o.Props)
	}
}

func TestUpsertChunksSurfacesObjectErrors(t *testing.T) {
	rec := &recorder{t: t}
	rec.reply = func(_ int, w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`[{"result":{}},{"result":{"errors":{"error":[{"message":"vector width mismatch"}]}}}]`))
	}
	srv := rec.server()
	defer srv.Close()

	c := New(srv.URL, 4, srv.Client())
	err := c.UpsertChunks(context.Background(), "u1", "d1", "a.txt",
		[]rag.Chunk{{Index: 0}, {Index: 1}}, [][]float32{{1}, {0}})
	if err == nil || !strings.Contains(err.Error(), "vector width mismatch") {
		t.Fatalf("want per-object error surfaced, got %v", err)
	}
}

func TestUpsertChunksLengthMismatch(t *testing.T) {
	c := New("http://unused", 4, nil)
	if err := c.UpsertChunks(context.Background(), "u", "d", "t",
		[]rag.Chunk{{Index: 0}}, nil); err == nil {
		t.Fatal("want mismatch error")
	}
}

func TestDeleteDocument(t *testing.T) {
	rec := &recorder{t: t}
	rec.reply = func(call int, w http.ResponseWriter, r *http.Request) {
		switch {
		case call == 1: // GraphQL id lookup
			w.Write([]byte(`{"data":{"Get":{"DocumentChunk":[{"_additional":{"id":"id-a"}},{"_additional":{"id":"id-b"}}]}}}`))
		default: // per-object deletes
			w.WriteHeader(http.StatusNoContent)
		}
	}
	srv := rec.server()
	defer srv.Close()

	c := New(srv.URL, 768, srv.Client())
	if err := c.DeleteDocument(context.Background(), "d1"); err != nil {
		t.Fatalf("DeleteDocument: %v", err)
	}
	var gql struct {
		Query string
	}
	if err := json.Unmarshal([]byte(rec.bodies[0]), &gql); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`path:["document_id"] operator:Equal valueText:"d1"`} {
		if !strings.Contains(gql.Query, want) {
			t.Fatalf("lookup missing %s: %s", want, gql.Query)
		}
	}
	if rec.paths[1] != "/v1/objects/DocumentChunk/id-a" || rec.paths[2] != "/v1/objects/DocumentChunk/id-b" {
		t.Fatalf("delete paths: %v", rec.paths[1:])
	}
	if rec.methods[1] != "DELETE" || rec.methods[2] != "DELETE" {
		t.Fatalf("delete methods: %v", rec.methods)
	}
}

func TestHybridSearch(t *testing.T) {
	rec := &recorder{t: t}
	rec.reply = func(_ int, w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"data":{"Get":{"DocumentChunk":[
			{"content":"alpha","doc_title":"T","document_id":"d1","chunk_index":0,"_additional":{"score":"0.87"}},
			{"content":"beta","doc_title":"T","document_id":"d1","chunk_index":1,"_additional":{"score":"0.10"}}
		]}}}`))
	}
	srv := rec.server()
	defer srv.Close()

	c := New(srv.URL, 768, srv.Client())
	got, err := c.HybridSearch(context.Background(), "u1", `say "hello" world`, []float32{0.25, -1.5}, 0.5, 5, nil)
	if err != nil {
		t.Fatalf("HybridSearch: %v", err)
	}
	if len(got) != 2 || got[0].Chunk.Content != "alpha" || got[0].Score != 0.87 || got[1].Score != 0.10 {
		t.Fatalf("rows: %+v", got)
	}
	var sent struct{ Query string }
	if err := json.Unmarshal([]byte(rec.bodies[0]), &sent); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`hybrid:{query:"say \"hello\" world" vector:[0.25,-1.5] alpha:0.5 fusionType: rankedFusion}`,
		`path:["user_id"] operator:Equal valueText:"u1"`,
		`limit:5`,
	} {
		if !strings.Contains(sent.Query, want) {
			t.Fatalf("graphql missing %q: %s", want, sent.Query)
		}
	}
}

func TestHybridSearchGraphQLError(t *testing.T) {
	rec := &recorder{t: t}
	rec.reply = func(_ int, w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"errors":[{"message":"unknown class"}]}`))
	}
	srv := rec.server()
	defer srv.Close()

	c := New(srv.URL, 768, srv.Client())
	if _, err := c.HybridSearch(context.Background(), "u1", "q", nil, 0.5, 5, nil); err == nil {
		t.Fatal("want graphql error surfaced")
	}
}

func TestEnsureCollectionAddsMissingProps(t *testing.T) {
	var posts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/schema/DocumentChunk" {
			fmt.Fprint(w, `{"class":"DocumentChunk","properties":[{"name":"content"}]}`)
			return
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/properties") {
			body, _ := io.ReadAll(r.Body)
			posts = append(posts, string(body))
			w.WriteHeader(http.StatusOK)
			return
		}
		t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
	}))
	defer srv.Close()
	if err := New(srv.URL, 4, srv.Client()).EnsureCollection(context.Background()); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(posts, "\n")
	for _, want := range []string{`"heading"`, `"page"`, `"token_count"`} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing property %s in %v", want, posts)
		}
	}
}

func TestHybridSearchAlphaFusionLimit(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gotBody = string(body)
		fmt.Fprint(w, `{"data":{"Get":{"DocumentChunk":[
			{"content":"alpha","doc_title":"T","document_id":"d1","chunk_index":0,"heading":"H","page":2,"token_count":100,"_additional":{"score":"0.87"}}]}}}`)
	}))
	defer srv.Close()
	got, err := New(srv.URL, 4, srv.Client()).HybridSearch(context.Background(), "u1", "hello world", []float32{0.1, 0.2}, 0.7, 25, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`alpha:0.7`, `fusionType: rankedFusion`, `limit:25`, `user_id`} {
		if !strings.Contains(gotBody, want) {
			t.Fatalf("missing %q in %s", want, gotBody)
		}
	}
	if len(got) != 1 || got[0].Score != 0.87 || got[0].Chunk.Heading != "H" || got[0].Chunk.Page != 2 {
		t.Fatalf("scored: %+v", got)
	}
}

func TestHybridSearchDocFilter(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gotBody = string(body)
		fmt.Fprint(w, `{"data":{"Get":{"DocumentChunk":[]}}}`)
	}))
	defer srv.Close()
	if _, err := New(srv.URL, 4, srv.Client()).HybridSearch(context.Background(), "u1", "q", []float32{0.1}, 0.5, 5, []string{"d1", "d2"}); err != nil {
		t.Fatal(err)
	}
	var sent struct{ Query string }
	if err := json.Unmarshal([]byte(gotBody), &sent); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`document_id`, `valueText:"d1"`, `valueText:"d2"`, `user_id`} {
		if !strings.Contains(sent.Query, want) {
			t.Fatalf("missing %q in %s", want, sent.Query)
		}
	}
}

func TestExpandRange(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gotBody = string(body)
		fmt.Fprint(w, `{"data":{"Get":{"DocumentChunk":[
			{"content":"c1","doc_title":"T","document_id":"d1","chunk_index":1,"heading":"","page":0,"token_count":10},
			{"content":"c2","doc_title":"T","document_id":"d1","chunk_index":2,"heading":"","page":0,"token_count":10}]}}}`)
	}))
	defer srv.Close()
	got, err := New(srv.URL, 4, srv.Client()).ExpandRange(context.Background(), "u1", "d1", 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	var sent struct{ Query string }
	if err := json.Unmarshal([]byte(gotBody), &sent); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`chunk_index`, `valueInt:1`, `valueInt:2`, `valueText:"d1"`} {
		if !strings.Contains(sent.Query, want) {
			t.Fatalf("missing %q in %s", want, sent.Query)
		}
	}
	if len(got) != 2 || got[0].Content != "c1" || got[1].Content != "c2" {
		t.Fatalf("range: %+v", got)
	}
}

func TestReady(t *testing.T) {
	t.Run("ok", func(t *testing.T) {
		rec := &recorder{t: t}
		rec.reply = func(_ int, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
		srv := rec.server()
		defer srv.Close()
		if err := New(srv.URL, 768, srv.Client()).Ready(context.Background()); err != nil {
			t.Fatalf("Ready: %v", err)
		}
		if rec.methods[0] != "GET" || rec.paths[0] != "/v1/.well-known/ready" {
			t.Fatalf("probe: %s %s", rec.methods[0], rec.paths[0])
		}
	})
	t.Run("not ready reports only the status", func(t *testing.T) {
		rec := &recorder{t: t}
		rec.reply = func(_ int, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }
		srv := rec.server()
		defer srv.Close()
		err := New(srv.URL, 768, srv.Client()).Ready(context.Background())
		if err == nil || health.Kind(err) != "http_503" {
			t.Fatalf("Ready = %v kind %q", err, health.Kind(err))
		}
		if strings.Contains(err.Error(), srv.URL) {
			t.Fatalf("error leaks the url: %v", err)
		}
	})
	t.Run("deadline bounds a hanging server", func(t *testing.T) {
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
		defer srv.Close()
		defer close(release)
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		start := time.Now()
		err := New(srv.URL, 768, srv.Client()).Ready(ctx)
		if health.Kind(err) != "timeout" || time.Since(start) > 2*time.Second {
			t.Fatalf("Ready = %v kind %q after %s", err, health.Kind(err), time.Since(start))
		}
	})
}
