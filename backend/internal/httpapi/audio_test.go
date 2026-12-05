package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/voice"
	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/testmodel"
)

type fakeAudio struct {
	mu   sync.Mutex
	rows []storage.AudioClip
}

var _ AudioStore = (*fakeAudio)(nil)

func (f *fakeAudio) Create(_ context.Context, c storage.AudioClip) (storage.AudioClip, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c.CreatedAt = time.Now()
	f.rows = append(f.rows, c)
	return c, nil
}

func (f *fakeAudio) find(id, userID string) (int, bool) {
	for i, c := range f.rows {
		if c.ID == id && c.UserID == userID {
			return i, true
		}
	}
	return 0, false
}

func (f *fakeAudio) Get(_ context.Context, id, userID string) (storage.AudioClip, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i, ok := f.find(id, userID); ok {
		return f.rows[i], nil
	}
	return storage.AudioClip{}, storage.ErrNotFound
}

func (f *fakeAudio) Unattached(ctx context.Context, userID string, ids []string) ([]storage.AudioClip, error) {
	var out []storage.AudioClip
	for _, id := range ids {
		c, err := f.Get(ctx, id, userID)
		if err != nil || c.MessageID != nil {
			return nil, storage.ErrNotFound
		}
		out = append(out, c)
	}
	return out, nil
}

func (f *fakeAudio) Attach(_ context.Context, userID, convID, msgID string, ids []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, id := range ids {
		i, ok := f.find(id, userID)
		if !ok || f.rows[i].MessageID != nil {
			return storage.ErrNotFound
		}
		f.rows[i].MessageID, f.rows[i].ConversationID = &msgID, &convID
	}
	return nil
}

func (f *fakeAudio) ByMessages(_ context.Context, userID string, ids []string) (map[string][]storage.AudioClip, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string][]storage.AudioClip{}
	for _, c := range f.rows {
		if c.UserID != userID || c.MessageID == nil {
			continue
		}
		for _, id := range ids {
			if id == *c.MessageID {
				out[id] = append(out[id], c)
			}
		}
	}
	return out, nil
}

func (f *fakeAudio) Delete(_ context.Context, id, userID string) (storage.AudioClip, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i, ok := f.find(id, userID)
	if !ok || f.rows[i].MessageID != nil {
		return storage.AudioClip{}, storage.ErrNotFound
	}
	c := f.rows[i]
	f.rows = append(f.rows[:i], f.rows[i+1:]...)
	return c, nil
}

func (f *fakeAudio) ObjectKeys(_ context.Context, userID, convID, _ string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.rows {
		if c.UserID == userID && (convID == "" || (c.ConversationID != nil && *c.ConversationID == convID)) {
			out = append(out, c.ObjectKey)
		}
	}
	return out, nil
}

type audioEnv struct {
	*budgetEnv
	audio *fakeAudio
	objs  *fakeObjects
	stt   *fakeSTT
	m     *testmodel.Scripted
}

func newAudioEnv(t *testing.T, stt *fakeSTT, tweak func(*ServerDeps)) *audioEnv {
	t.Helper()
	ae := &audioEnv{audio: &fakeAudio{}, objs: &fakeObjects{}, stt: stt, m: testmodel.New()}
	ae.budgetEnv = newBudgetEnv(t, ae.m, config.BudgetConfig{}, func(d *ServerDeps) {
		d.Cfg.Voice = voice.Config{STTPerMinuteUSD: 0.006, MaxAudioBytes: 1 << 20, TTSVoice: "alloy", TTSVoices: []string{"nova"}}
		d.Audio, d.Objects, d.STT = ae.audio, ae.objs, stt
		if tweak != nil {
			tweak(d)
		}
	})
	return ae
}

func (e *audioEnv) record(filename, ctype string, size int) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := make(map[string][]string)
	h["Content-Disposition"] = []string{fmt.Sprintf(`form-data; name="file"; filename=%q`, filename)}
	h["Content-Type"] = []string{ctype}
	fw, _ := mw.CreatePart(h)
	_, _ = fw.Write(bytes.Repeat([]byte("a"), size))
	_ = mw.WriteField("durationMs", "2500")
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/audio", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+e.token)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func decodeClip(t *testing.T, rec *httptest.ResponseRecorder) audioClipDTO {
	t.Helper()
	var c audioClipDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &c); err != nil {
		t.Fatalf("decode clip: %v %s", err, rec.Body.String())
	}
	return c
}

func TestUploadAudioStoresTranscribesAndMeters(t *testing.T) {
	e := newAudioEnv(t, &fakeSTT{text: "remind me to call Sam", seconds: 30}, nil)
	rec := e.record("rec.webm", "audio/webm;codecs=opus", 100)
	if rec.Code != http.StatusCreated {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	clip := decodeClip(t, rec)
	if clip.Transcript != "remind me to call Sam" || clip.Mime != "audio/webm" || clip.DurationMs != 30000 || clip.SizeBytes != 100 {
		t.Fatalf("clip: %+v", clip)
	}
	key := "u-1/audio/" + clip.ID + ".webm"
	if len(e.objs.stored[key]) != 100 || len(e.audio.rows) != 1 || e.audio.rows[0].ObjectKey != key {
		t.Fatalf("stored: %v rows=%+v", e.objs.stored, e.audio.rows)
	}
	ev := e.usage.events[0]
	if ev.Kind != "stt" || ev.CostMicros != 3000 || ev.UserID != "u-1" {
		t.Fatalf("metering: %+v", e.usage.events)
	}

	content := e.do(http.MethodGet, "/api/audio/"+clip.ID+"/content", nil)
	if content.Code != 200 || content.Header().Get("Content-Type") != "audio/webm" || content.Header().Get("X-Content-Type-Options") != "nosniff" || content.Body.Len() != 100 {
		t.Fatalf("content: %d %v", content.Code, content.Header())
	}
}

func TestUploadAudioFallsBackToClientDuration(t *testing.T) {
	e := newAudioEnv(t, &fakeSTT{text: "hi", seconds: 0}, nil)
	clip := decodeClip(t, e.record("rec.mp4", "audio/mp4", 10))
	if clip.DurationMs != 2500 || clip.Mime != "audio/mp4" {
		t.Fatalf("%+v", clip)
	}
}

func TestUploadAudioRejections(t *testing.T) {
	stt := &fakeSTT{text: "hi", seconds: 1}
	e := newAudioEnv(t, stt, nil)
	if rec := e.record("rec.webm", "audio/webm", 2<<20); rec.Code != http.StatusRequestEntityTooLarge && rec.Code != http.StatusBadRequest {
		t.Fatalf("too large: %d", rec.Code)
	}
	if rec := e.record("evil.exe", "application/octet-stream", 10); rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("type: %d", rec.Code)
	}
	if rec := e.record("rec.webm", "audio/webm", 0); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty: %d", rec.Code)
	}
	if stt.calls != 0 || len(e.audio.rows) != 0 {
		t.Fatal("rejected uploads must not reach the provider or store")
	}

	silent := newAudioEnv(t, &fakeSTT{text: "  ", seconds: 5}, nil)
	rec := silent.record("rec.webm", "audio/webm", 10)
	if rec.Code != http.StatusUnprocessableEntity || decodeErr(t, rec).Code != "no_speech" {
		t.Fatalf("silence: %d %s", rec.Code, rec.Body.String())
	}
	if len(silent.audio.rows) != 0 || len(silent.objs.stored) != 0 {
		t.Fatal("a silent recording must not be stored")
	}
	if len(silent.usage.events) != 1 {
		t.Fatal("the provider call was made, so it must be metered")
	}

	rejected := newAudioEnv(t, &fakeSTT{err: fmt.Errorf("%w: %w", voice.ErrProvider, voice.ErrRejected)}, nil)
	if rec := rejected.record("rec.webm", "audio/webm", 10); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("rejected: %d", rec.Code)
	}
}

func TestAudioMessagesGating(t *testing.T) {
	for name, tweak := range map[string]func(*ServerDeps){
		"no store":   func(d *ServerDeps) { d.Audio = nil },
		"no objects": func(d *ServerDeps) { d.Objects = nil },
		"no stt":     func(d *ServerDeps) { d.STT = nil },
	} {
		e := newAudioEnv(t, &fakeSTT{text: "x"}, tweak)
		if rec := e.record("rec.webm", "audio/webm", 10); rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s: %d", name, rec.Code)
		}
		var cfg struct {
			AudioMessages bool `json:"audioMessages"`
		}
		_ = json.Unmarshal(e.do(http.MethodGet, "/api/voice/config", nil).Body.Bytes(), &cfg)
		if cfg.AudioMessages {
			t.Fatalf("%s: config must hide voice messages", name)
		}
	}
}

func TestUploadAudioRespectsBudget(t *testing.T) {
	stt := &fakeSTT{text: "x"}
	e := newAudioEnv(t, stt, nil)
	_ = e.budgets.Suspend(context.Background(), "u-1", "abuse", "admin")
	e.invalidate()
	if rec := e.record("rec.webm", "audio/webm", 10); rec.Code != http.StatusForbidden || stt.calls != 0 {
		t.Fatalf("%d calls=%d", rec.Code, stt.calls)
	}
}

func sendWithAudio(e *audioEnv, convID, content string, ids ...string) *httptest.ResponseRecorder {
	return e.do(http.MethodPost, "/api/conversations/"+convID+"/messages", map[string]any{"content": content, "audioIds": ids})
}

func TestAudioMessageReachesModelStorageAndTranscript(t *testing.T) {
	e := newAudioEnv(t, &fakeSTT{text: "what is the capital of France", seconds: 4}, nil)
	e.m.Respond(model.Response{Message: model.Message{Role: model.RoleAssistant, Content: "Paris."}, Usage: model.Usage{InputTokens: 5, OutputTokens: 2}})
	conv := e.convs.mustCreate("u-1", "")
	clip := decodeClip(t, e.record("rec.webm", "audio/webm", 10))

	rec := sendWithAudio(e, conv.ID, "", clip.ID)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Paris.") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	reqs := e.m.Requests()
	last := reqs[0].Messages[len(reqs[0].Messages)-1]
	if !strings.Contains(last.Content, "[Voice message transcript] what is the capital of France") {
		t.Fatalf("model must see the transcript, got %q", last.Content)
	}
	stored := e.msgs.rows[0]
	if stored.Content != "🎙️ what is the capital of France" {
		t.Fatalf("stored content (searchable) = %q", stored.Content)
	}
	if e.convs.convs[conv.ID].Title != "what is the capital of France" {
		t.Fatalf("title = %q", e.convs.convs[conv.ID].Title)
	}
	if e.audio.rows[0].MessageID == nil || *e.audio.rows[0].MessageID != stored.ID {
		t.Fatalf("clip must attach to the prompt row: %+v", e.audio.rows[0])
	}

	got := e.do(http.MethodGet, "/api/conversations/"+conv.ID, nil)
	var body struct {
		Messages []msgDTO `json:"messages"`
	}
	_ = json.Unmarshal(got.Body.Bytes(), &body)
	if len(body.Messages) != 2 || len(body.Messages[0].Audio) != 1 || body.Messages[0].Audio[0].ID != clip.ID || body.Messages[0].Audio[0].Transcript == "" {
		t.Fatalf("transcript must carry the clip: %s", got.Body.String())
	}
	if len(body.Messages[1].Audio) != 0 {
		t.Fatal("assistant rows carry no clips")
	}

	// A clip can ride one message only.
	if rec := sendWithAudio(e, conv.ID, "again", clip.ID); rec.Code != http.StatusBadRequest {
		t.Fatalf("reuse: %d %s", rec.Code, rec.Body.String())
	}
}

func TestAudioMessageWithTypedTextKeepsBoth(t *testing.T) {
	e := newAudioEnv(t, &fakeSTT{text: "and this part", seconds: 1}, nil)
	e.m.Respond(model.Response{Message: model.Message{Role: model.RoleAssistant, Content: "ok"}})
	conv := e.convs.mustCreate("u-1", "")
	clip := decodeClip(t, e.record("rec.webm", "audio/webm", 10))
	sendWithAudio(e, conv.ID, "Please summarise", clip.ID)
	if got := e.msgs.rows[0].Content; got != "Please summarise\n\n🎙️ and this part" {
		t.Fatalf("content = %q", got)
	}
}

func TestAudioMessageValidation(t *testing.T) {
	e := newAudioEnv(t, &fakeSTT{text: "x", seconds: 1}, nil)
	conv := e.convs.mustCreate("u-1", "")
	clip := decodeClip(t, e.record("rec.webm", "audio/webm", 10))
	cases := map[string][]string{
		"unknown id":     {uuid.NewString()},
		"malformed id":   {"nope"},
		"too many":       {clip.ID, clip.ID, clip.ID, clip.ID},
		"another user's": {clip.ID},
	}
	for name, ids := range cases {
		path := "/api/conversations/" + conv.ID + "/messages"
		tok := e.token
		if name == "another user's" {
			tok = mintToken(t, mustTokenMaker(t), "u-2")
			other := e.convs.mustCreate("u-2", "")
			path = "/api/conversations/" + other.ID + "/messages"
		}
		rec := doJSON(e.h, http.MethodPost, path, tok, map[string]any{"content": "hi", "audioIds": ids})
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if len(e.msgs.rows) != 0 {
		t.Fatal("no message may be stored for a bad clip reference")
	}
	if rec := e.do(http.MethodPost, "/api/conversations/"+conv.ID+"/messages", map[string]any{"content": "  "}); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty: %d", rec.Code)
	}
}

func TestAudioContentIsOwnerOnlyAndDeleteOnlyUnsent(t *testing.T) {
	e := newAudioEnv(t, &fakeSTT{text: "x", seconds: 1}, nil)
	clip := decodeClip(t, e.record("rec.webm", "audio/webm", 10))
	other := mintToken(t, mustTokenMaker(t), "u-2")
	if rec := doJSON(e.h, http.MethodGet, "/api/audio/"+clip.ID+"/content", other, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("foreign content: %d", rec.Code)
	}
	if rec := doJSON(e.h, http.MethodDelete, "/api/audio/"+clip.ID, other, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("foreign delete: %d", rec.Code)
	}
	if rec := e.do(http.MethodGet, "/api/audio/not-a-uuid/content", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("bad id: %d", rec.Code)
	}
	if rec := e.do(http.MethodDelete, "/api/audio/"+clip.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	if len(e.audio.rows) != 0 || len(e.objs.deleted) != 1 {
		t.Fatalf("delete must drop the row and object: %v", e.objs.deleted)
	}
}

func TestDeleteConversationPurgesAudioObjects(t *testing.T) {
	e := newAudioEnv(t, &fakeSTT{text: "x", seconds: 1}, nil)
	e.m.Respond(model.Response{Message: model.Message{Role: model.RoleAssistant, Content: "ok"}})
	conv := e.convs.mustCreate("u-1", "")
	clip := decodeClip(t, e.record("rec.webm", "audio/webm", 10))
	sendWithAudio(e, conv.ID, "", clip.ID)
	if rec := e.do(http.MethodDelete, "/api/conversations/"+conv.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("%d", rec.Code)
	}
	if len(e.objs.deleted) != 1 || !strings.HasSuffix(e.objs.deleted[0], clip.ID+".webm") {
		t.Fatalf("objects deleted: %v", e.objs.deleted)
	}
}

func TestVoiceConfigListsVoicesAndSpeechHonoursAllowList(t *testing.T) {
	tts := &fakeTTS{}
	e := newAudioEnv(t, &fakeSTT{}, func(d *ServerDeps) { d.TTS = tts })
	var cfg struct {
		Voices        []string `json:"voices"`
		DefaultVoice  string   `json:"defaultVoice"`
		AudioMessages bool     `json:"audioMessages"`
	}
	_ = json.Unmarshal(e.do(http.MethodGet, "/api/voice/config", nil).Body.Bytes(), &cfg)
	if strings.Join(cfg.Voices, ",") != "alloy,nova" || cfg.DefaultVoice != "alloy" || !cfg.AudioMessages {
		t.Fatalf("config: %+v", cfg)
	}
	e.do(http.MethodPost, "/api/voice/speech", map[string]string{"text": "hi", "voice": "nova"})
	if tts.voice != "nova" {
		t.Fatalf("voice = %q", tts.voice)
	}
	e.do(http.MethodPost, "/api/voice/speech", map[string]string{"text": "hi", "voice": "shimmer"})
	if tts.voice != "alloy" {
		t.Fatalf("off-list voice must fall back to the default, got %q", tts.voice)
	}
	e.do(http.MethodPost, "/api/voice/speech", map[string]string{"text": "hi"})
	if tts.voice != "alloy" {
		t.Fatalf("no voice = default, got %q", tts.voice)
	}

	off := newAudioEnv(t, &fakeSTT{}, nil)
	var offCfg struct {
		Voices []string `json:"voices"`
	}
	_ = json.Unmarshal(off.do(http.MethodGet, "/api/voice/config", nil).Body.Bytes(), &offCfg)
	if offCfg.Voices == nil || len(offCfg.Voices) != 0 {
		t.Fatalf("no TTS = empty voice list, got %v", offCfg.Voices)
	}
}

func TestComposeAudioContent(t *testing.T) {
	clips := []storage.AudioClip{{Transcript: "one"}, {Transcript: "two"}}
	if got := composeAudioContent("", clips, false); got != "🎙️ one\n\n🎙️ two" {
		t.Fatalf("%q", got)
	}
	if got := composeAudioContent("hi", clips[:1], true); got != "hi\n\n[Voice message transcript] one" {
		t.Fatalf("%q", got)
	}
	if composeAudioContentIf("plain", nil) != "plain" {
		t.Fatal("no clips = text unchanged")
	}
	if m, ok := clipMime("x.WEBM", ""); !ok || m != "audio/webm" {
		t.Fatal("ext mime")
	}
	if m, ok := clipMime("blob", "audio/ogg; codecs=opus"); !ok || m != "audio/ogg" {
		t.Fatal("declared mime")
	}
	if _, ok := clipMime("blob", "text/html"); ok {
		t.Fatal("html must be refused")
	}
}

func (e *attachEnv) uploadTo(path, filename string, size int) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", filename)
	_, _ = fw.Write(bytes.Repeat([]byte("a"), size))
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, path, &buf)
	req.Header.Set("Authorization", "Bearer "+e.token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func mediaEnv(t *testing.T, stt voice.Transcriber, vc voice.Config) *attachEnv {
	t.Helper()
	return newAttachEnv(t, func(c *config.Config) {
		c.Voice = vc
		c.RAG.AttachmentMaxBytes = 50
		c.RAG.MaxUploadBytes = 50
	}, func(d *ServerDeps) { d.STT = stt })
}

func TestMediaUploadsQueueForTranscriptionWithTheirOwnSizeCap(t *testing.T) {
	e := mediaEnv(t, &fakeSTT{}, voice.Config{APIKey: "k", MediaMaxBytes: 200})
	conv := e.convs.mustCreate("u-1", "")
	attach := "/api/conversations/" + conv.ID + "/attachments"

	rec := e.uploadTo(attach, "standup.MP3", 150)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("media above the document cap but under the media cap: %d %s", rec.Code, rec.Body.String())
	}
	d := decodeDoc(t, rec)
	if d.Mime != "audio/mpeg" || d.ConversationID != conv.ID || d.Status != "pending" {
		t.Fatalf("doc: %+v", d)
	}
	if rec := e.uploadTo(attach, "huge.mp4", 250); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("over the media cap: %d", rec.Code)
	}
	if rec := e.uploadTo(attach, "notes.txt", 150); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("documents keep their own cap: %d", rec.Code)
	}

	lib := e.uploadTo("/api/documents", "podcast.m4a", 120)
	if lib.Code != http.StatusAccepted || decodeDoc(t, lib).Mime != "audio/mp4" {
		t.Fatalf("library: %d %s", lib.Code, lib.Body.String())
	}
	proj := e.uploadTo("/api/projects/p-1/files", "call.mov", 120)
	if proj.Code != http.StatusAccepted || decodeDoc(t, proj).Mime != "video/quicktime" {
		t.Fatalf("project: %d %s", proj.Code, proj.Body.String())
	}
	if rec := e.uploadTo("/api/projects/p-1/files", "call2.mov", 250); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("project over media cap: %d", rec.Code)
	}
}

func TestMediaUploadRefusedWhenTranscriptionIsOff(t *testing.T) {
	for name, e := range map[string]*attachEnv{
		"no stt key":        mediaEnv(t, nil, voice.Config{}),
		"transcribe off":    mediaEnv(t, &fakeSTT{}, voice.Config{APIKey: "k", TranscribeDisabled: true}),
		"voice fully off":   mediaEnv(t, &fakeSTT{}, voice.Config{APIKey: "k", Disabled: true}),
		"stt without a key": mediaEnv(t, &fakeSTT{}, voice.Config{}),
	} {
		conv := e.convs.mustCreate("u-1", "")
		for _, path := range []string{"/api/conversations/" + conv.ID + "/attachments", "/api/documents", "/api/projects/p-1/files"} {
			rec := e.uploadTo(path, "talk.mp3", 10)
			if rec.Code != http.StatusUnprocessableEntity || decodeErr(t, rec).Code != "transcription_disabled" {
				t.Errorf("%s %s: %d %s", name, path, rec.Code, rec.Body.String())
			}
		}
		if len(e.docs.rows) != 0 || len(e.objs.stored) != 0 {
			t.Errorf("%s: nothing may be stored", name)
		}
	}
}

func TestMediaUploadDoesNotOpenOtherTypes(t *testing.T) {
	e := mediaEnv(t, &fakeSTT{}, voice.Config{APIKey: "k"})
	if rec := e.uploadTo("/api/documents", "payload.exe", 10); rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("exe: %d", rec.Code)
	}
}

func TestProgressShownOnlyWhileTranscribing(t *testing.T) {
	media := storage.Document{Mime: "audio/mpeg", Status: storage.DocProcessing, Progress: 40}
	if progressOf(media) != 40 {
		t.Fatal("processing media shows progress")
	}
	media.Status = storage.DocReady
	if progressOf(media) != 0 {
		t.Fatal("finished media hides progress")
	}
	if progressOf(storage.Document{Mime: "application/pdf", Status: storage.DocProcessing, Progress: 40}) != 0 {
		t.Fatal("documents show no progress")
	}
	b, _ := json.Marshal(documentToJSON(storage.Document{Mime: "video/mp4", Status: storage.DocProcessing, Progress: 70, CreatedAt: time.Now()}))
	if !strings.Contains(string(b), `"progress":70`) {
		t.Fatalf("%s", b)
	}
}

func TestMediaBudgetGateStopsSuspendedAccounts(t *testing.T) {
	e := newAudioEnv(t, &fakeSTT{}, nil)
	if err := e.srv.MediaBudgetGate(context.Background(), "u-1"); err != nil {
		t.Fatalf("open account: %v", err)
	}
	_ = e.budgets.Suspend(context.Background(), "u-1", "abuse", "admin")
	e.invalidate()
	if err := e.srv.MediaBudgetGate(context.Background(), "u-1"); err != voice.ErrBudget {
		t.Fatalf("want ErrBudget, got %v", err)
	}
}
