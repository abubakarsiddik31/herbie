package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/voice"
	"github.com/abubakarsiddik31/golem/testmodel"
)

type fakeSTT struct {
	text    string
	seconds float64
	err     error
	calls   int
	lang    string
}

func (f *fakeSTT) Transcribe(_ context.Context, a io.Reader, _ string, lang string) (voice.Transcript, error) {
	f.calls++
	f.lang = lang
	_, _ = io.Copy(io.Discard, a)
	return voice.Transcript{Text: f.text, Seconds: f.seconds}, f.err
}
func (f *fakeSTT) ModelName() string { return "fake-stt" }

type fakeTTS struct {
	err   error
	calls int
	voice string
}

func (f *fakeTTS) Synthesize(_ context.Context, text, v string) (voice.Speech, error) {
	f.calls++
	f.voice = v
	return voice.Speech{Audio: []byte("AUDIO:" + text), ContentType: "audio/mpeg"}, f.err
}
func (f *fakeTTS) ModelName() string { return "fake-tts" }

func voiceEnv(t *testing.T, def config.BudgetConfig, stt *fakeSTT, tts *fakeTTS) *budgetEnv {
	t.Helper()
	return newBudgetEnv(t, testmodel.New(), def, func(d *ServerDeps) {
		d.Cfg.Voice = voice.Config{STTPerMinuteUSD: 0.006, TTSPerMCharsUSD: 15, MaxAudioBytes: 1024, MaxTTSChars: 50}
		if stt != nil {
			d.STT = stt
		}
		if tts != nil {
			d.TTS = tts
		}
	})
}

func (e *budgetEnv) upload(size int, lang string) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "rec.webm")
	_, _ = fw.Write(bytes.Repeat([]byte("a"), size))
	if lang != "" {
		_ = mw.WriteField("lang", lang)
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/voice/transcribe", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+e.token)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func TestVoiceConfigReportsProviders(t *testing.T) {
	e := voiceEnv(t, config.BudgetConfig{}, &fakeSTT{}, nil)
	rec := e.do(http.MethodGet, "/api/voice/config", nil)
	var got struct {
		STT, TTS    bool
		MaxTTSChars int `json:"maxTTSChars"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if rec.Code != 200 || !got.STT || got.TTS || got.MaxTTSChars != 50 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

func TestVoiceUnconfigured503(t *testing.T) {
	e := voiceEnv(t, config.BudgetConfig{}, nil, nil)
	if rec := e.upload(10, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("stt: %d", rec.Code)
	}
	if rec := e.do(http.MethodPost, "/api/voice/speech", map[string]string{"text": "hi"}); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("tts: %d", rec.Code)
	}
}

func TestTranscribeMetersLedger(t *testing.T) {
	stt := &fakeSTT{text: "hello there friend", seconds: 60}
	e := voiceEnv(t, config.BudgetConfig{}, stt, nil)
	rec := e.upload(100, "en-US")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "hello there friend") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if stt.lang != "en" {
		t.Fatalf("lang = %q", stt.lang)
	}
	if len(e.usage.events) != 1 {
		t.Fatalf("events: %+v", e.usage.events)
	}
	ev := e.usage.events[0]
	if ev.Kind != "stt" || ev.Model != "fake-stt" || ev.CostMicros != 6000 || ev.OutputTokens != 5 || !ev.Estimated || ev.UserID != "u-1" {
		t.Fatalf("event: %+v", ev)
	}
}

func TestTranscribeValidation(t *testing.T) {
	stt := &fakeSTT{text: "x"}
	e := voiceEnv(t, config.BudgetConfig{}, stt, nil)
	if rec := e.upload(2048, ""); rec.Code != http.StatusRequestEntityTooLarge && rec.Code != http.StatusBadRequest {
		t.Fatalf("too large: %d", rec.Code)
	}
	if rec := e.upload(0, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty: %d", rec.Code)
	}
	if stt.calls != 0 || len(e.usage.events) != 0 {
		t.Fatal("rejected uploads must not reach the provider or ledger")
	}
}

func TestTranscribeProviderErrorNotMetered(t *testing.T) {
	stt := &fakeSTT{err: fmt.Errorf("%w: boom", voice.ErrProvider)}
	e := voiceEnv(t, config.BudgetConfig{}, stt, nil)
	rec := e.upload(10, "")
	if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "boom") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if len(e.usage.events) != 0 {
		t.Fatal("failed call must not be metered")
	}
	stt.err = errors.New("other")
	if rec := e.upload(10, ""); rec.Code != http.StatusInternalServerError {
		t.Fatalf("%d", rec.Code)
	}
}

func TestSpeechMetersAndReturnsAudio(t *testing.T) {
	tts := &fakeTTS{}
	e := voiceEnv(t, config.BudgetConfig{}, nil, tts)
	rec := e.do(http.MethodPost, "/api/voice/speech", map[string]string{"text": "read this aloud", "voice": "nova"})
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "audio/mpeg" || rec.Body.String() != "AUDIO:read this aloud" {
		t.Fatalf("%d %q", rec.Code, rec.Body.String())
	}
	if tts.voice != "nova" {
		t.Fatalf("voice = %q", tts.voice)
	}
	ev := e.usage.events[0]
	if ev.Kind != "tts" || ev.InputTokens != 4 || ev.CostMicros != 225 {
		t.Fatalf("event: %+v", ev)
	}
	// A hostile voice name falls back to the provider default.
	e.do(http.MethodPost, "/api/voice/speech", map[string]string{"text": "x", "voice": "../etc"})
	if tts.voice != "" {
		t.Fatalf("voice = %q", tts.voice)
	}
}

func TestSpeechValidation(t *testing.T) {
	tts := &fakeTTS{}
	e := voiceEnv(t, config.BudgetConfig{}, nil, tts)
	if rec := e.do(http.MethodPost, "/api/voice/speech", map[string]string{"text": "  "}); rec.Code != 400 {
		t.Fatalf("empty: %d", rec.Code)
	}
	if rec := e.do(http.MethodPost, "/api/voice/speech", map[string]string{"text": strings.Repeat("a", 51)}); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("long: %d", rec.Code)
	}
	if tts.calls != 0 {
		t.Fatal("provider called")
	}
}

func TestVoiceRespectsBudget(t *testing.T) {
	stt, tts := &fakeSTT{text: "x"}, &fakeTTS{}
	e := voiceEnv(t, config.BudgetConfig{DailyTokens: 100}, stt, tts)
	e.spend.base.DayTokens = 100
	e.spend.base.MonthTokens = 100
	rec := e.upload(10, "")
	if rec.Code != http.StatusTooManyRequests || decodeErr(t, rec).Code != "budget_exceeded" {
		t.Fatalf("stt: %d %s", rec.Code, rec.Body.String())
	}
	rec = e.do(http.MethodPost, "/api/voice/speech", map[string]string{"text": "hi"})
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("tts: %d", rec.Code)
	}
	if stt.calls+tts.calls != 0 {
		t.Fatal("provider called past the cap")
	}
}

func TestVoiceSuspendedAccountRefused(t *testing.T) {
	tts := &fakeTTS{}
	e := voiceEnv(t, config.BudgetConfig{}, nil, tts)
	_ = e.budgets.Suspend(context.Background(), "u-1", "abuse", "admin")
	e.invalidate()
	rec := e.do(http.MethodPost, "/api/voice/speech", map[string]string{"text": "hi"})
	if rec.Code != http.StatusForbidden || tts.calls != 0 {
		t.Fatalf("%d calls=%d", rec.Code, tts.calls)
	}
}
