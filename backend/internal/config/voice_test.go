package config

import (
	"strings"
	"testing"
)

func TestVoiceTranscriptionDefaults(t *testing.T) {
	imageEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	v := cfg.Voice
	if v.TranscribeDisabled || v.MediaMaxBytes != 100<<20 || v.MaxMediaMinutes != 240 || v.ChunkSeconds != 600 || v.FFmpegPath != "" || len(v.TTSVoices) != 0 {
		t.Fatalf("defaults: %+v", v)
	}
}

func TestVoiceTranscriptionOverrides(t *testing.T) {
	imageEnv(t)
	t.Setenv("OPENAI_API_KEY", "k")
	t.Setenv("VOICE_TTS_VOICES", "nova, echo,,")
	t.Setenv("TRANSCRIBE_ENABLED", "false")
	t.Setenv("TRANSCRIBE_MAX_BYTES", "1048576")
	t.Setenv("TRANSCRIBE_MAX_MINUTES", "30")
	t.Setenv("TRANSCRIBE_CHUNK_SECONDS", "120")
	t.Setenv("TRANSCRIBE_FFMPEG", "/opt/ffmpeg")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	v := cfg.Voice
	if !v.TranscribeDisabled || v.TranscribeEnabled() || v.MediaMaxBytes != 1<<20 || v.MaxMediaMinutes != 30 || v.ChunkSeconds != 120 || v.FFmpegPath != "/opt/ffmpeg" {
		t.Fatalf("overrides: %+v", v)
	}
	if strings.Join(v.TTSVoices, "|") != "nova|echo" {
		t.Fatalf("voices: %v", v.TTSVoices)
	}
}

func TestVoiceTranscriptionRejectsBadLimits(t *testing.T) {
	for _, kv := range [][2]string{{"TRANSCRIBE_MAX_MINUTES", "0"}, {"TRANSCRIBE_CHUNK_SECONDS", "5"}, {"TRANSCRIBE_MAX_BYTES", "0"}} {
		imageEnv(t)
		t.Setenv(kv[0], kv[1])
		if _, err := Load(); err == nil {
			t.Errorf("%s=%s must be rejected", kv[0], kv[1])
		}
	}
}
