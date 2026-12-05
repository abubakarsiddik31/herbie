package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/imagegen"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/testmodel"
)

var testPNG = append([]byte("\x89PNG\r\n\x1a\n"), []byte("generated-pixels")...)

type fakeImages struct {
	mu   sync.Mutex
	rows []storage.GeneratedImage
}

var _ ImageStore = (*fakeImages)(nil)

func (f *fakeImages) Create(_ context.Context, g storage.GeneratedImage) (storage.GeneratedImage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g.CreatedAt = time.Now().Add(time.Duration(len(f.rows)) * time.Second)
	f.rows = append(f.rows, g)
	return g, nil
}

func (f *fakeImages) Get(_ context.Context, id, userID string) (storage.GeneratedImage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, g := range f.rows {
		if g.ID == id && g.UserID == userID {
			return g, nil
		}
	}
	return storage.GeneratedImage{}, storage.ErrNotFound
}

func (f *fakeImages) List(_ context.Context, userID string, flt storage.ImageFilter) ([]storage.GeneratedImage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []storage.GeneratedImage
	for _, g := range f.rows {
		if g.UserID != userID {
			continue
		}
		if flt.ConversationID != "" && derefStr(g.ConversationID) != flt.ConversationID {
			continue
		}
		if flt.ProjectID != "" && derefStr(g.ProjectID) != flt.ProjectID {
			continue
		}
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (f *fakeImages) Delete(_ context.Context, id, userID string) (storage.GeneratedImage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, g := range f.rows {
		if g.ID == id && g.UserID == userID {
			f.rows = append(f.rows[:i], f.rows[i+1:]...)
			return g, nil
		}
	}
	return storage.GeneratedImage{}, storage.ErrNotFound
}

func (f *fakeImages) ObjectKeys(_ context.Context, userID, convID, projectID string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var keys []string
	for _, g := range f.rows {
		if g.UserID != userID {
			continue
		}
		if convID != "" && derefStr(g.ConversationID) != convID {
			continue
		}
		if projectID != "" && derefStr(g.ProjectID) != projectID {
			continue
		}
		keys = append(keys, g.ObjectKey)
	}
	return keys, nil
}

// imageProviderServer is an OpenAI-shaped images endpoint.
type imageProviderServer struct {
	*httptest.Server
	mu       sync.Mutex
	paths    []string
	prompts  []string
	sources  [][]byte
	failWith int
}

func newImageProviderServer(t *testing.T) *imageProviderServer {
	t.Helper()
	p := &imageProviderServer{}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.paths = append(p.paths, r.URL.Path)
		n := 1
		if strings.HasSuffix(r.URL.Path, "/edits") {
			_ = r.ParseMultipartForm(1 << 20)
			p.prompts = append(p.prompts, r.FormValue("prompt"))
			if fhs := r.MultipartForm.File["image[]"]; len(fhs) == 1 {
				f, _ := fhs[0].Open()
				b, _ := io.ReadAll(f)
				p.sources = append(p.sources, b)
			}
		} else {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			p.prompts = append(p.prompts, body["prompt"].(string))
			if c, ok := body["n"].(float64); ok {
				n = int(c)
			}
		}
		if p.failWith != 0 {
			w.WriteHeader(p.failWith)
			return
		}
		items := make([]string, n)
		for i := range items {
			items[i] = `{"b64_json":"` + base64.StdEncoding.EncodeToString(testPNG) + `"}`
		}
		_, _ = io.WriteString(w, `{"data":[`+strings.Join(items, ",")+`]}`)
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *imageProviderServer) calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.paths)
}

type imageEnv struct {
	*budgetEnv
	images   *fakeImages
	objects  *fakeObjects
	provider *imageProviderServer
}

func newImageEnv(t *testing.T, m model.StreamingModel, def config.BudgetConfig, tweak func(*ServerDeps)) *imageEnv {
	t.Helper()
	ie := &imageEnv{images: &fakeImages{}, objects: &fakeObjects{}, provider: newImageProviderServer(t)}
	ie.budgetEnv = newBudgetEnv(t, m, def, func(d *ServerDeps) {
		d.Images = ie.images
		d.Objects = ie.objects
		d.ModelKeys = chat.ProviderKeys{OpenAI: "sk-test", OpenAIBaseURL: ie.provider.URL + "/v1"}
		d.Cfg.Image = imagegen.Config{
			OpenAIModel: "gpt-image-1", OpenAIUSDPerImage: 0.04, MaxPerCall: 3, MaxBytes: 1 << 20, RequireApproval: true,
		}
		if tweak != nil {
			tweak(d)
		}
	})
	return ie
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
}

type galleryImage struct {
	ID             string `json:"id"`
	ConversationID string `json:"conversationId"`
	SourceImageID  string `json:"sourceImageId"`
	MediaType      string `json:"mediaType"`
	Prompt         string `json:"prompt"`
	Provider       string `json:"provider"`
}

func generateViaAPI(t *testing.T, e *imageEnv, body map[string]any) []galleryImage {
	t.Helper()
	rec := e.do(http.MethodPost, "/api/images/generate", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("generate: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Images []galleryImage `json:"images"`
	}
	decodeBody(t, rec, &out)
	return out.Images
}

func TestImageConfigFollowsKeysAndObjectStore(t *testing.T) {
	e := newImageEnv(t, testmodel.New(), config.BudgetConfig{}, nil)
	var cfg struct {
		Enabled         bool `json:"enabled"`
		MaxPerCall      int  `json:"maxPerCall"`
		RequireApproval bool `json:"requireApproval"`
		Providers       []struct{ Name, Model string }
	}
	decodeBody(t, e.do(http.MethodGet, "/api/images/config", nil), &cfg)
	if !cfg.Enabled || len(cfg.Providers) != 1 || cfg.Providers[0].Name != "openai" || cfg.Providers[0].Model != "gpt-image-1" ||
		cfg.MaxPerCall != 3 || !cfg.RequireApproval {
		t.Fatalf("config: %+v", cfg)
	}

	for name, tweak := range map[string]func(*ServerDeps){
		"no keys":      func(d *ServerDeps) { d.ModelKeys = chat.ProviderKeys{Gemini: "", OpenAI: ""} },
		"no objects":   func(d *ServerDeps) { d.Objects = nil },
		"no store":     func(d *ServerDeps) { d.Images = nil },
		"switched off": func(d *ServerDeps) { d.Cfg.Image.Disabled = true },
	} {
		off := newImageEnv(t, testmodel.New(), config.BudgetConfig{}, tweak)
		var got struct {
			Enabled bool `json:"enabled"`
		}
		decodeBody(t, off.do(http.MethodGet, "/api/images/config", nil), &got)
		if got.Enabled {
			t.Errorf("%s: want disabled", name)
		}
		if rec := off.do(http.MethodPost, "/api/images/generate", map[string]any{"prompt": "x"}); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s: generate %d", name, rec.Code)
		}
	}
}

func TestGalleryGenerateListContentDelete(t *testing.T) {
	e := newImageEnv(t, testmodel.New(), config.BudgetConfig{}, nil)
	conv := e.convs.mustCreate("u-1", "")
	imgs := generateViaAPI(t, e, map[string]any{"prompt": "a lighthouse", "count": 2, "conversationId": conv.ID})
	if len(imgs) != 2 || imgs[0].Provider != "openai" || imgs[0].ConversationID != conv.ID || imgs[0].MediaType != "image/png" {
		t.Fatalf("generated: %+v", imgs)
	}
	if len(e.objects.stored) != 2 {
		t.Fatalf("objects stored: %d", len(e.objects.stored))
	}
	for key := range e.objects.stored {
		if !strings.HasPrefix(key, "u-1/images/") || !strings.HasSuffix(key, ".png") {
			t.Fatalf("object key layout: %s", key)
		}
	}
	if len(e.usage.events) != 1 {
		t.Fatalf("usage events: %+v", e.usage.events)
	}
	ev := e.usage.events[0]
	if ev.Kind != "image" || ev.Model != "gpt-image-1" || ev.CostMicros != 80000 || ev.UserID != "u-1" || ev.ConversationID == nil {
		t.Fatalf("usage: %+v", ev)
	}

	var listed struct {
		Images []galleryImage `json:"images"`
	}
	decodeBody(t, e.do(http.MethodGet, "/api/images", nil), &listed)
	if len(listed.Images) != 2 {
		t.Fatalf("list: %+v", listed)
	}
	decodeBody(t, e.do(http.MethodGet, "/api/images?conversationId="+uuid.NewString(), nil), &listed)
	if len(listed.Images) != 0 {
		t.Fatalf("filter: %+v", listed)
	}
	if rec := e.do(http.MethodGet, "/api/images?conversationId=nope", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad filter: %d", rec.Code)
	}

	rec := e.do(http.MethodGet, "/api/images/"+imgs[0].ID+"/content", nil)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" || rec.Body.String() != string(testPNG) ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "inline") {
		t.Fatalf("content: %d %v", rec.Code, rec.Header())
	}
	if rec := e.do(http.MethodGet, "/api/images/"+imgs[0].ID+"/content?download=1", nil); !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("download disposition: %v", rec.Header())
	}

	other := mintToken(t, e.srv.deps.Tokens, "u-2")
	if rec := doJSON(e.h, http.MethodGet, "/api/images/"+imgs[0].ID+"/content", other, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("another user's content: %d", rec.Code)
	}
	if rec := doJSON(e.h, http.MethodDelete, "/api/images/"+imgs[0].ID, other, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("another user's delete: %d", rec.Code)
	}

	if rec := e.do(http.MethodDelete, "/api/images/"+imgs[0].ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	if len(e.objects.deleted) != 1 || len(e.objects.stored) != 1 {
		t.Fatalf("object not removed: deleted=%v stored=%d", e.objects.deleted, len(e.objects.stored))
	}
	if rec := e.do(http.MethodGet, "/api/images/"+imgs[0].ID+"/content", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("after delete: %d", rec.Code)
	}
	if rec := e.do(http.MethodDelete, "/api/images/not-a-uuid", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("bad id: %d", rec.Code)
	}
}

func TestGalleryEditUsesStoredSource(t *testing.T) {
	e := newImageEnv(t, testmodel.New(), config.BudgetConfig{}, nil)
	first := generateViaAPI(t, e, map[string]any{"prompt": "a fox"})[0]
	edited := generateViaAPI(t, e, map[string]any{"prompt": "add a hat", "sourceImageId": first.ID})[0]
	if edited.SourceImageID != first.ID {
		t.Fatalf("edit must link its source: %+v", edited)
	}
	if e.provider.paths[1] != "/v1/images/edits" || string(e.provider.sources[0]) != string(testPNG) || e.provider.prompts[1] != "add a hat" {
		t.Fatalf("provider saw: %v %q %v", e.provider.paths, e.provider.sources, e.provider.prompts)
	}
	if rec := e.do(http.MethodPost, "/api/images/generate", map[string]any{"prompt": "x", "sourceImageId": uuid.NewString()}); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown source: %d", rec.Code)
	}
}

func TestGalleryGenerateValidatesAndMapsProviderErrors(t *testing.T) {
	e := newImageEnv(t, testmodel.New(), config.BudgetConfig{}, nil)
	for name, body := range map[string]map[string]any{
		"empty":         {"prompt": "  "},
		"too long":      {"prompt": strings.Repeat("a", maxGalleryPrompt+1)},
		"bad provider":  {"prompt": "x", "provider": "gemini"},
		"unknown convo": {"prompt": "x", "conversationId": uuid.NewString()},
	} {
		rec := e.do(http.MethodPost, "/api/images/generate", body)
		if rec.Code < 400 || rec.Code == 500 {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	e.provider.failWith = http.StatusBadRequest
	if rec := e.do(http.MethodPost, "/api/images/generate", map[string]any{"prompt": "x"}); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("rejected: %d", rec.Code)
	}
	e.provider.failWith = http.StatusInternalServerError
	rec := e.do(http.MethodPost, "/api/images/generate", map[string]any{"prompt": "x"})
	if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "sk-test") {
		t.Fatalf("provider failure: %d %s", rec.Code, rec.Body.String())
	}
	if len(e.usage.events) != 0 || len(e.images.rows) != 0 {
		t.Fatalf("failed calls must not meter or store: %+v %d", e.usage.events, len(e.images.rows))
	}
}

func TestGalleryGenerateRedactsSecretsInPrompt(t *testing.T) {
	e := newImageEnv(t, testmodel.New(), config.BudgetConfig{}, nil)
	secret := "sk-abcdefghijklmnopqrstuvwxyz0123456789"
	generateViaAPI(t, e, map[string]any{"prompt": "poster with key " + secret})
	if strings.Contains(e.provider.prompts[0], secret) || strings.Contains(e.images.rows[0].Prompt, secret) {
		t.Fatalf("secret leaked: %q / %q", e.provider.prompts[0], e.images.rows[0].Prompt)
	}
}

func TestGalleryGenerateRespectsBudget(t *testing.T) {
	e := newImageEnv(t, testmodel.New(), config.BudgetConfig{DailyMicroUSD: 1000}, nil)
	e.usage.events = append(e.usage.events, storage.UsageEvent{UserID: "u-1", Kind: "chat", CostMicros: 5000})
	e.invalidate()
	rec := e.do(http.MethodPost, "/api/images/generate", map[string]any{"prompt": "x"})
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("budget: %d %s", rec.Code, rec.Body.String())
	}
	if e.provider.calls() != 0 {
		t.Fatal("provider must not be called over budget")
	}
}

func TestGalleryOversizedImageIsDropped(t *testing.T) {
	e := newImageEnv(t, testmodel.New(), config.BudgetConfig{}, func(d *ServerDeps) { d.Cfg.Image.MaxBytes = 10 })
	rec := e.do(http.MethodPost, "/api/images/generate", map[string]any{"prompt": "x"})
	if rec.Code != http.StatusBadGateway || len(e.objects.stored) != 0 || len(e.images.rows) != 0 {
		t.Fatalf("oversized: %d stored=%d rows=%d", rec.Code, len(e.objects.stored), len(e.images.rows))
	}
}

func TestDeletingConversationPurgesItsImages(t *testing.T) {
	e := newImageEnv(t, testmodel.New(), config.BudgetConfig{}, nil)
	conv := e.convs.mustCreate("u-1", "")
	generateViaAPI(t, e, map[string]any{"prompt": "x", "conversationId": conv.ID})
	generateViaAPI(t, e, map[string]any{"prompt": "unscoped"})
	if rec := e.do(http.MethodDelete, "/api/conversations/"+conv.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete conversation: %d", rec.Code)
	}
	if len(e.objects.deleted) != 1 || len(e.objects.stored) != 1 {
		t.Fatalf("only the conversation's object should go: deleted=%v stored=%d", e.objects.deleted, len(e.objects.stored))
	}
}

func TestImageToolsRegisterOnlyWithAProvider(t *testing.T) {
	e := newImageEnv(t, testmodel.New(), config.BudgetConfig{}, nil)
	has := func(s *Server) bool {
		tools, err := s.userTools(context.Background(), "u-1", false, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tl := range tools {
			if tl.Name == chat.GenerateImageToolName {
				return true
			}
		}
		return false
	}
	if !has(e.srv) {
		t.Fatal("generate_image must register with a provider key")
	}
	off := newImageEnv(t, testmodel.New(), config.BudgetConfig{}, func(d *ServerDeps) { d.ModelKeys = chat.ProviderKeys{Gemini: "", OpenAI: ""} })
	if has(off.srv) {
		t.Fatal("generate_image must stay off without a provider key")
	}
}

func toolCall(id, name, args string) model.Response {
	return model.Response{
		Message: model.Message{Role: model.RoleAssistant, ToolCalls: []model.ToolCall{{ID: id, Name: name, Args: json.RawMessage(args)}}},
		Usage:   model.Usage{InputTokens: 10, OutputTokens: 5},
	}
}

func answer(text string) model.Response {
	return model.Response{Message: model.Message{Role: model.RoleAssistant, Content: text}, Usage: model.Usage{InputTokens: 20, OutputTokens: 10}}
}

func conversationMessages(t *testing.T, e *imageEnv, convID string) []struct {
	Role            string `json:"role"`
	Content         string `json:"content"`
	GeneratedImages []struct {
		ID string `json:"id"`
	} `json:"generatedImages"`
} {
	t.Helper()
	var detail struct {
		Messages []struct {
			Role            string `json:"role"`
			Content         string `json:"content"`
			GeneratedImages []struct {
				ID string `json:"id"`
			} `json:"generatedImages"`
		} `json:"messages"`
	}
	decodeBody(t, e.do(http.MethodGet, "/api/conversations/"+convID, nil), &detail)
	return detail.Messages
}

func TestChatGenerateImageNeedsApprovalThenFlowsBackAsVision(t *testing.T) {
	scripted := testmodel.New().
		Respond(toolCall("c1", chat.GenerateImageToolName, `{"prompt":"a red fox in snow"}`)).
		Respond(answer("Here is your fox."))
	e := newImageEnv(t, scripted, config.BudgetConfig{}, nil)
	conv := e.convs.mustCreate("u-1", "")

	rec := e.post(conv.ID, "draw a fox")
	if !strings.Contains(rec.Body.String(), "event: approval_request") || !strings.Contains(rec.Body.String(), "Generate 1 image(s)") {
		t.Fatalf("expected an approval request naming the action:\n%s", rec.Body.String())
	}
	if e.provider.calls() != 0 || len(e.images.rows) != 0 {
		t.Fatal("nothing may be generated before approval")
	}
	callID := announcedCallID(t, rec.Body.String())

	appr := e.do(http.MethodPost, "/api/conversations/"+conv.ID+"/approvals", map[string]any{
		"decisions": []map[string]any{{"callId": callID, "approved": true}},
	})
	if appr.Code != http.StatusOK || !strings.Contains(appr.Body.String(), "Here is your fox.") {
		t.Fatalf("approve: %d %s", appr.Code, appr.Body.String())
	}
	if e.provider.calls() != 1 || len(e.images.rows) != 1 || e.images.rows[0].ConversationID == nil || *e.images.rows[0].ConversationID != conv.ID {
		t.Fatalf("generation after approval: calls=%d rows=%+v", e.provider.calls(), e.images.rows)
	}
	if len(e.usage.events) < 2 || !hasUsageKind(e.usage.events, "image") {
		t.Fatalf("image spend must be metered: %+v", e.usage.events)
	}

	reqs := scripted.Requests()
	last := reqs[len(reqs)-1]
	var sawImage bool
	for _, m := range last.Messages {
		if m.Role == model.RoleTool && len(m.Parts) == 1 && m.Parts[0].Kind == model.PartImage {
			sawImage = true
		}
	}
	if !sawImage {
		t.Fatalf("the model must see the generated image as tool vision input: %+v", last.Messages)
	}

	for _, row := range e.msgs.rows {
		if row.Role == string(model.RoleTool) {
			var m model.Message
			_ = json.Unmarshal(row.Data, &m)
			if len(m.Parts) != 0 {
				t.Fatalf("stored tool rows must not carry pixel bytes: %s", row.Data)
			}
			if !strings.Contains(row.Content, e.images.rows[0].ID) {
				t.Fatalf("stored tool result must keep the image id: %q", row.Content)
			}
		}
	}

	msgs := conversationMessages(t, e, conv.ID)
	var ids []string
	for _, m := range msgs {
		if m.Role == "assistant" && m.Content == "Here is your fox." {
			for _, g := range m.GeneratedImages {
				ids = append(ids, g.ID)
			}
		}
	}
	if len(ids) != 1 || ids[0] != e.images.rows[0].ID {
		t.Fatalf("transcript must attach the image to the answer: %+v", msgs)
	}
}

func TestChatDeniedImageApprovalGeneratesNothing(t *testing.T) {
	scripted := testmodel.New().
		Respond(toolCall("c1", chat.GenerateImageToolName, `{"prompt":"a red fox"}`)).
		Respond(answer("Okay, no image."))
	e := newImageEnv(t, scripted, config.BudgetConfig{}, nil)
	conv := e.convs.mustCreate("u-1", "")
	callID := announcedCallID(t, e.post(conv.ID, "draw a fox").Body.String())
	appr := e.do(http.MethodPost, "/api/conversations/"+conv.ID+"/approvals", map[string]any{
		"decisions": []map[string]any{{"callId": callID, "approved": false}},
	})
	if appr.Code != http.StatusOK || e.provider.calls() != 0 || len(e.images.rows) != 0 || hasUsageKind(e.usage.events, "image") {
		t.Fatalf("denied: %d calls=%d rows=%d", appr.Code, e.provider.calls(), len(e.images.rows))
	}
}

func TestChatEditsAttachedImageWithoutApprovalWhenConfigured(t *testing.T) {
	scripted := testmodel.New().
		Respond(toolCall("c1", chat.EditImageToolName, `{"prompt":"make it night","use_attachment":true}`)).
		Respond(answer("Night version ready."))
	e := newImageEnv(t, scripted, config.BudgetConfig{}, func(d *ServerDeps) { d.Cfg.Image.RequireApproval = false })
	conv := e.convs.mustCreate("u-1", "")
	attached := base64.StdEncoding.EncodeToString(testPNG)
	rec := e.do(http.MethodPost, "/api/conversations/"+conv.ID+"/messages", map[string]any{
		"content": "turn this into night",
		"images":  []map[string]string{{"mediaType": "image/png", "data": attached}},
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Night version ready.") {
		t.Fatalf("send: %d %s", rec.Code, rec.Body.String())
	}
	if len(e.provider.sources) != 1 || string(e.provider.sources[0]) != string(testPNG) || e.provider.prompts[0] != "make it night" {
		t.Fatalf("the attachment must reach the edit endpoint: %v %v", e.provider.sources, e.provider.prompts)
	}
	if len(e.images.rows) != 1 || e.images.rows[0].SourceImageID != nil {
		t.Fatalf("an attachment edit has no gallery source: %+v", e.images.rows)
	}
}

func TestChatViewAndEditGeneratedImageAcrossTurns(t *testing.T) {
	scripted := testmodel.New().
		Respond(toolCall("c1", chat.GenerateImageToolName, `{"prompt":"a barn"}`)).
		Respond(answer("Barn done."))
	e := newImageEnv(t, scripted, config.BudgetConfig{}, func(d *ServerDeps) { d.Cfg.Image.RequireApproval = false })
	conv := e.convs.mustCreate("u-1", "")
	if rec := e.post(conv.ID, "draw a barn"); rec.Code != 200 {
		t.Fatalf("first turn: %d %s", rec.Code, rec.Body.String())
	}
	id := e.images.rows[0].ID

	scripted2 := testmodel.New().
		Respond(toolCall("c2", chat.ViewImageToolName, `{"image_id":"`+id+`"}`)).
		Respond(answer("It is red."))
	e.srv.deps.Agent = newTestAgent(t, scripted2)
	if rec := e.post(conv.ID, "what colour is the barn?"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "It is red.") {
		t.Fatalf("second turn: %d %s", rec.Code, rec.Body.String())
	}
	reqs := scripted2.Requests()
	var sawPixels bool
	for _, m := range reqs[len(reqs)-1].Messages {
		if m.Role == model.RoleTool && len(m.Parts) == 1 && string(m.Parts[0].Data) == string(testPNG) {
			sawPixels = true
		}
	}
	if !sawPixels {
		t.Fatalf("view_image must hand the stored pixels back to the model: %+v", reqs[len(reqs)-1].Messages)
	}
	history := reqs[0].Messages
	for _, m := range history {
		if m.Role == model.RoleTool && len(m.Parts) != 0 {
			t.Fatal("earlier turns must replay without pixel bytes")
		}
	}
}

func TestSharedTranscriptsDoNotExposeGeneratedImages(t *testing.T) {
	id := uuid.NewString()
	rows := []storage.Message{
		{ID: "m1", Role: "user", Content: "draw", Data: json.RawMessage(`{"role":"user","content":"draw"}`)},
		{ID: "m2", ParentID: "m1", Role: "tool", Content: "Created 1 image(s) " + chat.ImageMarker(id), Data: json.RawMessage(`{"role":"tool"}`)},
		{ID: "m3", ParentID: "m2", Role: "assistant", Content: "done", Data: json.RawMessage(`{"role":"assistant","content":"done"}`)},
	}
	private := transcriptMessages(rows, "m3", true, nil)
	public := transcriptMessages(rows, "m3", false, nil)
	last := func(ms []msgDTO) msgDTO { return ms[len(ms)-1] }
	if len(last(private).GeneratedImages) != 1 || last(private).GeneratedImages[0].ID != id {
		t.Fatalf("private view: %+v", last(private))
	}
	if len(last(public).GeneratedImages) != 0 {
		t.Fatalf("public view leaked image ids: %+v", last(public))
	}
}

func hasUsageKind(events []storage.UsageEvent, kind string) bool {
	for _, ev := range events {
		if ev.Kind == kind {
			return true
		}
	}
	return false
}

func TestDeletingProjectPurgesItsImages(t *testing.T) {
	projects := newFakeProjects()
	e := newImageEnv(t, testmodel.New(), config.BudgetConfig{}, func(d *ServerDeps) { d.Projects = projects })
	project, _ := projects.Create(context.Background(), storage.Project{UserID: "u-1", Name: "art"})
	inProject, err := e.convs.Create(context.Background(), "u-1", "", storage.ConversationPatch{ProjectID: &project.ID})
	if err != nil {
		t.Fatal(err)
	}
	imgs := generateViaAPI(t, e, map[string]any{"prompt": "x", "conversationId": inProject.ID})
	generateViaAPI(t, e, map[string]any{"prompt": "elsewhere"})
	if row, _ := e.images.Get(context.Background(), imgs[0].ID, "u-1"); derefStr(row.ProjectID) != project.ID {
		t.Fatalf("image must inherit the conversation's project: %+v", row)
	}
	if rec := e.do(http.MethodDelete, "/api/projects/"+project.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete project: %d %s", rec.Code, rec.Body.String())
	}
	if len(e.objects.deleted) != 1 || len(e.objects.stored) != 1 {
		t.Fatalf("only the project's object should go: deleted=%v stored=%d", e.objects.deleted, len(e.objects.stored))
	}
}

func TestAccountDeletePurgesGeneratedImages(t *testing.T) {
	images := &fakeImages{}
	objs := &fakeObjects{stored: map[string][]byte{"u-acct@test.dev/images/a.png": []byte("x")}}
	h, token, userID := newAccountHandler(t, &fakeAccount{}, &fakeDocs{}, &fakeVectors{}, objs, func(d *ServerDeps) { d.Images = images })
	if _, err := images.Create(context.Background(), storage.GeneratedImage{
		ID: uuid.NewString(), UserID: userID, ObjectKey: "u-acct@test.dev/images/a.png", MediaType: "image/png",
	}); err != nil {
		t.Fatal(err)
	}
	rec := doJSON(h, http.MethodPost, "/api/account/delete", token, map[string]string{"confirm": "DELETE", "password": "pw"})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	if len(objs.deleted) != 1 || objs.deleted[0] != "u-acct@test.dev/images/a.png" {
		t.Fatalf("image objects not cleaned: %v", objs.deleted)
	}
}
