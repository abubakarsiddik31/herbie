package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/voice"
)

// AudioStore is the voice-message persistence the handlers need;
// *storage.AudioClips satisfies it.
type AudioStore interface {
	Create(ctx context.Context, c storage.AudioClip) (storage.AudioClip, error)
	Get(ctx context.Context, id, userID string) (storage.AudioClip, error)
	Unattached(ctx context.Context, userID string, ids []string) ([]storage.AudioClip, error)
	Attach(ctx context.Context, userID, conversationID, messageID string, ids []string) error
	ByMessages(ctx context.Context, userID string, messageIDs []string) (map[string][]storage.AudioClip, error)
	Delete(ctx context.Context, id, userID string) (storage.AudioClip, error)
	ObjectKeys(ctx context.Context, userID, conversationID, projectID string) ([]string, error)
}

var _ AudioStore = (*storage.AudioClips)(nil)

const maxAudioPerMessage = 3

// audioClipTypes are the recording formats browsers produce, by extension.
var audioClipTypes = map[string]string{
	".webm": "audio/webm", ".ogg": "audio/ogg", ".oga": "audio/ogg", ".opus": "audio/ogg",
	".mp4": "audio/mp4", ".m4a": "audio/mp4", ".mp3": "audio/mpeg", ".wav": "audio/wav", ".aac": "audio/aac",
}

// mediaUploadTypes are the audio and video files accepted for transcription.
var mediaUploadTypes = map[string]string{
	".mp3": "audio/mpeg", ".mpga": "audio/mpeg", ".m4a": "audio/mp4", ".wav": "audio/wav",
	".ogg": "audio/ogg", ".oga": "audio/ogg", ".opus": "audio/ogg", ".flac": "audio/flac", ".aac": "audio/aac",
	".mp4": "video/mp4", ".m4v": "video/mp4", ".mov": "video/quicktime", ".webm": "video/webm",
	".mkv": "video/x-matroska", ".mpeg": "video/mpeg", ".avi": "video/x-msvideo",
}

const defaultMediaBytes = 100 << 20

// audioWired reports whether voice messages can be stored and transcribed.
func (s *Server) audioWired() bool {
	return s.deps.Audio != nil && s.deps.Objects != nil && s.deps.STT != nil
}

// mediaTranscribable reports whether audio/video uploads are accepted into
// the ingestion queue.
func (s *Server) mediaTranscribable() bool {
	return s.deps.STT != nil && s.deps.Cfg.Voice.TranscribeEnabled() && !s.ragDisabled() && s.deps.Objects != nil
}

func (s *Server) mediaMaxBytes() int64 {
	if n := s.deps.Cfg.Voice.MediaMaxBytes; n > 0 {
		return n
	}
	return defaultMediaBytes
}

// uploadBodyCap is the request-body cap for an upload endpoint whose usual
// limit is docMax: audio and video may be larger when transcription is on.
func (s *Server) uploadBodyCap(docMax int64) int64 {
	if s.mediaTranscribable() && s.mediaMaxBytes() > docMax {
		return s.mediaMaxBytes()
	}
	return docMax
}

// mediaUploadType resolves a filename extension to a transcribable media
// mime. ok is false for non-media extensions; for media the upload is refused
// (refusal set) when transcription is not available.
func (s *Server) mediaUploadType(ext string) (mime string, ok bool, refusal string) {
	mime, ok = mediaUploadTypes[ext]
	if !ok {
		return "", false, ""
	}
	if !s.mediaTranscribable() {
		return "", true, "audio and video uploads need speech-to-text: set VOICE_API_KEY (or OPENAI_API_KEY) with RAG enabled"
	}
	return mime, true, ""
}

// MediaBudgetGate refuses further transcription spend for a user whose
// account is suspended or whose cap is reached. The ingestion worker calls it
// before each provider request of a long file.
func (s *Server) MediaBudgetGate(ctx context.Context, userID string) error {
	if s.budgetDenialFor(ctx, userID) != nil {
		return voice.ErrBudget
	}
	return nil
}

func audioKey(userID, id, mime string) string {
	return userID + "/audio/" + id + audioExt(mime)
}

func audioExt(mime string) string {
	switch mime {
	case "audio/ogg":
		return ".ogg"
	case "audio/mp4":
		return ".m4a"
	case "audio/mpeg":
		return ".mp3"
	case "audio/wav":
		return ".wav"
	case "audio/aac":
		return ".aac"
	}
	return ".webm"
}

// clipMime picks the stored mime for an uploaded recording from its filename,
// falling back to the declared type, and rejects anything that is not audio.
func clipMime(filename, declared string) (string, bool) {
	if m, ok := audioClipTypes[strings.ToLower(filepath.Ext(filename))]; ok {
		return m, true
	}
	d := strings.ToLower(strings.TrimSpace(strings.SplitN(declared, ";", 2)[0]))
	for _, m := range audioClipTypes {
		if m == d {
			return m, true
		}
	}
	return "", false
}

type audioClipDTO struct {
	ID         string `json:"id"`
	Mime       string `json:"mime"`
	DurationMs int    `json:"durationMs"`
	Transcript string `json:"transcript"`
	SizeBytes  int64  `json:"sizeBytes"`
}

func toAudioDTO(c storage.AudioClip) audioClipDTO {
	return audioClipDTO{ID: c.ID, Mime: c.Mime, DurationMs: c.DurationMs, Transcript: c.Transcript, SizeBytes: c.SizeBytes}
}

// handleUploadAudio stores a recorded voice message, transcribes it right
// away and returns the clip for the composer to attach to the next send.
func (s *Server) handleUploadAudio(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	if !s.audioWired() {
		writeError(w, http.StatusServiceUnavailable, "voice_unavailable", "voice messages are not configured")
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
	mime, ok := clipMime(header.Filename, header.Header.Get("Content-Type"))
	if !ok {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_type", "unsupported audio format")
		return
	}
	content, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(content)) > limit {
		writeError(w, http.StatusBadRequest, "bad_request", "could not read audio")
		return
	}
	if !s.voiceGate(w, r, userID) {
		return
	}
	tr, err := s.deps.STT.Transcribe(r.Context(), bytes.NewReader(content), filepath.Base(header.Filename), voiceLang(r.FormValue("lang")))
	if err != nil {
		s.deps.Log.Error("voice message transcribe", "err", err, "user_id", userID)
		status, code, msg := http.StatusInternalServerError, "internal", "could not transcribe audio"
		switch {
		case errors.Is(err, voice.ErrRejected):
			status, code, msg = http.StatusUnprocessableEntity, "audio_rejected", "this recording could not be read"
		case errors.Is(err, voice.ErrProvider):
			status, code = http.StatusBadGateway, "voice_provider_error"
		}
		writeError(w, status, code, msg)
		return
	}
	s.meterVoice(r, userID, "stt", s.deps.STT.ModelName(), 0, voice.EstimateTokens(tr.Text),
		s.deps.Cfg.Voice.STTCostMicros(tr.Seconds))
	if strings.TrimSpace(tr.Text) == "" {
		writeError(w, http.StatusUnprocessableEntity, "no_speech", "no speech was detected in the recording")
		return
	}

	id := uuid.NewString()
	key := audioKey(userID, id, mime)
	if err := s.deps.Objects.Put(r.Context(), key, mime, bytes.NewReader(content), int64(len(content))); err != nil {
		s.deps.Log.Error("store voice message", "err", err, "user_id", userID)
		writeError(w, http.StatusInternalServerError, "internal", "could not store recording")
		return
	}
	durationMs := int(tr.Seconds * 1000)
	if durationMs <= 0 {
		durationMs = clientDurationMs(r.FormValue("durationMs"))
	}
	clip, err := s.deps.Audio.Create(r.Context(), storage.AudioClip{
		ID: id, UserID: userID, ObjectKey: key, Mime: mime, SizeBytes: int64(len(content)),
		DurationMs: durationMs, Transcript: tr.Text,
	})
	if err != nil {
		_ = s.deps.Objects.Delete(context.WithoutCancel(r.Context()), key)
		s.deps.Log.Error("record voice message", "err", err, "user_id", userID)
		writeError(w, http.StatusInternalServerError, "internal", "could not store recording")
		return
	}
	writeJSON(w, http.StatusCreated, toAudioDTO(clip))
}

func clientDurationMs(raw string) int {
	var n int
	if _, err := fmt.Sscanf(raw, "%d", &n); err != nil || n < 0 {
		return 0
	}
	return min(n, 4*3600*1000)
}

func voiceLang(lang string) string {
	lang = strings.TrimSpace(lang)
	if i := strings.IndexAny(lang, "-_"); i > 0 {
		lang = lang[:i]
	}
	if len(lang) > 8 {
		return ""
	}
	return lang
}

// handleAudioContent streams a clip with Range support so the player can seek.
func (s *Server) handleAudioContent(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	id := validUUID(r.PathValue("id"))
	if s.deps.Audio == nil || s.deps.Objects == nil || id == "" {
		writeError(w, http.StatusNotFound, "not_found", "recording not found")
		return
	}
	clip, err := s.deps.Audio.Get(r.Context(), id, userID)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "recording not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load recording")
		return
	}
	rc, err := s.deps.Objects.Get(r.Context(), clip.ObjectKey)
	if err != nil || rc == nil {
		writeError(w, http.StatusNotFound, "not_found", "recording not found")
		return
	}
	defer rc.Close()
	w.Header().Set("Content-Type", clip.Mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, "", clip.CreatedAt, rc)
}

// handleDeleteAudio discards a recording that was never sent.
func (s *Server) handleDeleteAudio(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	id := validUUID(r.PathValue("id"))
	if s.deps.Audio == nil || id == "" {
		writeError(w, http.StatusNotFound, "not_found", "recording not found")
		return
	}
	clip, err := s.deps.Audio.Delete(r.Context(), id, userID)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "recording not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not delete recording")
		return
	}
	if s.deps.Objects != nil {
		_ = s.deps.Objects.Delete(context.WithoutCancel(r.Context()), clip.ObjectKey)
	}
	w.WriteHeader(http.StatusNoContent)
}

// composeAudioContent appends the clips' transcripts to the typed text. The
// stored copy marks them with a microphone; the model copy labels them so it
// knows the words were spoken.
func composeAudioContent(text string, clips []storage.AudioClip, forModel bool) string {
	parts := make([]string, 0, len(clips)+1)
	if strings.TrimSpace(text) != "" {
		parts = append(parts, text)
	}
	for _, c := range clips {
		if forModel {
			parts = append(parts, "[Voice message transcript] "+c.Transcript)
		} else {
			parts = append(parts, "🎙️ "+c.Transcript)
		}
	}
	return strings.Join(parts, "\n\n")
}

func composeAudioContentIf(text string, clips []storage.AudioClip) string {
	if len(clips) == 0 {
		return text
	}
	return composeAudioContent(text, clips, true)
}

func userMessageIDs(rows []msgDTO) []string {
	var ids []string
	for _, m := range rows {
		if m.Role == "user" {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

// audioForMessages loads the clips of a transcript's messages, keyed by id.
func (s *Server) audioForMessages(ctx context.Context, userID string, ids []string) map[string][]audioClipDTO {
	if s.deps.Audio == nil || len(ids) == 0 {
		return nil
	}
	by, err := s.deps.Audio.ByMessages(ctx, userID, ids)
	if err != nil {
		s.deps.Log.Error("load voice messages", "err", err)
		return nil
	}
	out := make(map[string][]audioClipDTO, len(by))
	for id, clips := range by {
		for _, c := range clips {
			out[id] = append(out[id], toAudioDTO(c))
		}
	}
	return out
}

// purgeAudioObjects removes the recordings of a conversation or project (both
// empty = every clip of the user) ahead of the deletion that cascades the
// clip rows. Best effort, like documents and images.
func (s *Server) purgeAudioObjects(ctx context.Context, userID, convID, projectID string) {
	if s.deps.Audio == nil || s.deps.Objects == nil {
		return
	}
	keys, err := s.deps.Audio.ObjectKeys(ctx, userID, convID, projectID)
	if err != nil {
		s.deps.Log.Error("list audio objects failed", "err", err)
		return
	}
	for _, k := range keys {
		if err := s.deps.Objects.Delete(ctx, k); err != nil {
			s.deps.Log.Warn("delete audio object failed", "key", k, "err", err)
		}
	}
}
