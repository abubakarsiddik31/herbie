package voice

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOpenAITranscribeAndSpeak(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/v1/audio/transcriptions":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				w.WriteHeader(400)
				return
			}
			if r.FormValue("model") != "whisper-1" || r.FormValue("language") != "en" {
				w.WriteHeader(400)
				return
			}
			_, _ = io.WriteString(w, `{"text":" hello world ","duration":30}`)
		case "/v1/audio/speech":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = io.WriteString(w, "MP3DATA")
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	cfg := Config{APIKey: "k", BaseURL: srv.URL + "/v1", STTModel: "whisper-1", TTSModel: "tts-1", TTSVoice: "alloy"}
	o := NewOpenAI(cfg, nil)
	tr, err := o.STT().Transcribe(context.Background(), strings.NewReader("x"), "a.webm", "en")
	if err != nil || tr.Text != "hello world" || tr.Seconds != 30 {
		t.Fatalf("transcribe: %+v %v", tr, err)
	}
	sp, err := o.TTS().Synthesize(context.Background(), "hi", "")
	if err != nil || string(sp.Audio) != "MP3DATA" || sp.ContentType != "audio/mpeg" {
		t.Fatalf("speak: %+v %v", sp, err)
	}
	bad := NewOpenAI(Config{APIKey: "nope", BaseURL: srv.URL + "/v1", STTModel: "m"}, nil)
	if _, err := bad.STT().Transcribe(context.Background(), strings.NewReader("x"), "", ""); err == nil {
		t.Fatal("want provider error")
	}
}

func TestCostAndTokens(t *testing.T) {
	c := Config{STTPerMinuteUSD: 0.006, TTSPerMCharsUSD: 15}
	if got := c.STTCostMicros(60); got != 6000 {
		t.Fatalf("stt: %d", got)
	}
	if got := c.TTSCostMicros(1000); got != 15000 {
		t.Fatalf("tts: %d", got)
	}
	if EstimateTokens("abcdefgh") != 2 || EstimateTokens("") != 0 {
		t.Fatal("tokens")
	}
	if (Config{APIKey: "k", Disabled: true}).Enabled() || !(Config{APIKey: "k"}).Enabled() {
		t.Fatal("enabled")
	}
}

func TestOpenAISegmentsAndRejected(t *testing.T) {
	status := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if status != 200 {
			w.WriteHeader(status)
			return
		}
		_, _ = io.WriteString(w, `{"text":"a b","duration":5,"segments":[{"start":0,"end":2.5,"text":" a "},{"start":2.5,"end":5,"text":""},{"start":2.5,"end":5,"text":"b"}]}`)
	}))
	defer srv.Close()
	o := NewOpenAI(Config{APIKey: "k", BaseURL: srv.URL, STTModel: "m"}, nil)
	tr, err := o.STT().Transcribe(context.Background(), strings.NewReader("x"), "a.mp3", "")
	if err != nil || len(tr.Segments) != 2 || tr.Segments[0].Text != "a" || tr.Segments[1].Start != 2.5 {
		t.Fatalf("%+v %v", tr, err)
	}
	status = 400
	_, err = o.STT().Transcribe(context.Background(), strings.NewReader("x"), "a.mp3", "")
	if !errors.Is(err, ErrRejected) || !errors.Is(err, ErrProvider) {
		t.Fatalf("400 should be rejected: %v", err)
	}
	status = 503
	_, err = o.STT().Transcribe(context.Background(), strings.NewReader("x"), "a.mp3", "")
	if errors.Is(err, ErrRejected) || !errors.Is(err, ErrProvider) {
		t.Fatalf("503 should stay retryable: %v", err)
	}
}
