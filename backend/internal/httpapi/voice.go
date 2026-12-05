package httpapi

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/voice"
)

const (
	defaultVoiceAudioBytes = 10 << 20
	defaultVoiceTTSChars   = 4000
)

// handleVoiceConfig tells the client which halves of voice the server can
// serve, so the UI hides controls instead of failing.
func (s *Server) handleVoiceConfig(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"stt":           s.deps.STT != nil,
		"tts":           s.deps.TTS != nil,
		"maxTTSChars":   s.voiceMaxChars(),
		"voices":        s.ttsVoices(),
		"defaultVoice":  s.deps.Cfg.Voice.ResolveVoice(""),
		"audioMessages": s.audioWired(),
		"transcribe":    s.mediaTranscribable(),
		"maxMediaBytes": s.mediaMaxBytes(),
	})
}

// ttsVoices lists the voices a user can pick; empty when TTS is off.
func (s *Server) ttsVoices() []string {
	if s.deps.TTS == nil {
		return []string{}
	}
	return s.deps.Cfg.Voice.Voices()
}

func (s *Server) voiceMaxChars() int {
	if n := s.deps.Cfg.Voice.MaxTTSChars; n > 0 {
		return n
	}
	return defaultVoiceTTSChars
}

func (s *Server) voiceMaxAudio() int64 {
	if n := s.deps.Cfg.Voice.MaxAudioBytes; n > 0 {
		return n
	}
	return defaultVoiceAudioBytes
}

// voiceGate refuses a suspended account or one whose cap is reached before
// any provider call is made.
func (s *Server) voiceGate(w http.ResponseWriter, r *http.Request, userID string) bool {
	if d := s.budgetDenialFor(r.Context(), userID); d != nil {
		writeBudgetDenial(w, d)
		return false
	}
	return true
}

func (s *Server) handleVoiceTranscribe(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	if s.deps.STT == nil {
		writeError(w, http.StatusServiceUnavailable, "voice_unavailable", "speech-to-text is not configured")
		return
	}
	limit := s.voiceMaxAudio()
	r.Body = http.MaxBytesReader(w, r.Body, limit+(64<<10))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "audio too large or invalid multipart form")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "missing audio file")
		return
	}
	defer file.Close()
	if header.Size <= 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "empty audio")
		return
	}
	if header.Size > limit {
		writeError(w, http.StatusRequestEntityTooLarge, "audio_too_large", "audio recording is too large")
		return
	}
	if !s.voiceGate(w, r, userID) {
		return
	}
	tr, err := s.deps.STT.Transcribe(r.Context(), file, filepath.Base(header.Filename), voiceLang(r.FormValue("lang")))
	if err != nil {
		s.deps.Log.Error("voice transcribe", "err", err, "user_id", userID)
		status, code := http.StatusInternalServerError, "internal"
		if errors.Is(err, voice.ErrProvider) {
			status, code = http.StatusBadGateway, "voice_provider_error"
		}
		writeError(w, status, code, "could not transcribe audio")
		return
	}
	s.meterVoice(r, userID, "stt", s.deps.STT.ModelName(), 0, voice.EstimateTokens(tr.Text),
		s.deps.Cfg.Voice.STTCostMicros(tr.Seconds))
	writeJSON(w, http.StatusOK, map[string]any{"text": tr.Text})
}

type speechRequest struct {
	Text  string `json:"text"`
	Voice string `json:"voice"`
}

func (s *Server) handleVoiceSpeech(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	if s.deps.TTS == nil {
		writeError(w, http.StatusServiceUnavailable, "voice_unavailable", "text-to-speech is not configured")
		return
	}
	var req speechRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request body")
		return
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "text is required")
		return
	}
	if utf8.RuneCountInString(text) > s.voiceMaxChars() {
		writeError(w, http.StatusRequestEntityTooLarge, "text_too_long", "text is too long to read in one request")
		return
	}
	if !s.voiceGate(w, r, userID) {
		return
	}
	sp, err := s.deps.TTS.Synthesize(r.Context(), text, s.deps.Cfg.Voice.ResolveVoice(voiceName(req.Voice)))
	if err != nil {
		s.deps.Log.Error("voice speech", "err", err, "user_id", userID)
		status, code := http.StatusInternalServerError, "internal"
		if errors.Is(err, voice.ErrProvider) {
			status, code = http.StatusBadGateway, "voice_provider_error"
		}
		writeError(w, status, code, "could not synthesize speech")
		return
	}
	s.meterVoice(r, userID, "tts", s.deps.TTS.ModelName(), voice.EstimateTokens(text), 0,
		s.deps.Cfg.Voice.TTSCostMicros(utf8.RuneCountInString(text)))
	ct := sp.ContentType
	if ct == "" {
		ct = "audio/mpeg"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(sp.Audio)
}

// voiceName keeps the voice to a plain identifier; empty means the default.
func voiceName(v string) string {
	v = strings.TrimSpace(v)
	if len(v) > 32 {
		return ""
	}
	for _, c := range v {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return ""
		}
	}
	return v
}

// meterVoice writes one ledger row so voice counts toward budgets. Tokens
// are an estimate (Estimated is set); the micro-USD cost comes from the
// configured per-minute / per-character rates.
func (s *Server) meterVoice(r *http.Request, userID, kind, model string, in, out int, micros int64) {
	if s.deps.Usage == nil {
		return
	}
	if err := s.deps.Usage.Add(r.Context(), storage.UsageEvent{
		UserID: userID, Kind: kind, Model: model,
		InputTokens: in, OutputTokens: out, Requests: 1, Estimated: true, CostMicros: micros,
	}); err != nil {
		s.deps.Log.Error("meter voice", "err", err, "user_id", userID)
	}
}
