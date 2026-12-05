// Package voice holds the speech providers behind server-side dictation
// (STT) and read-aloud (TTS). The interfaces are tiny so handlers can be
// tested with fakes; the OpenAI implementation speaks the audio endpoints
// of OpenAI and any compatible server.
package voice

import (
	"context"
	"errors"
	"io"
	"math"
	"strings"
)

// Transcript is the result of one transcription.
type Transcript struct {
	Text string
	// Seconds is the audio duration the provider billed for.
	Seconds float64
}

// Transcriber turns recorded audio into text.
type Transcriber interface {
	Transcribe(ctx context.Context, audio io.Reader, filename, lang string) (Transcript, error)
	ModelName() string
}

// Speech is synthesized audio.
type Speech struct {
	Audio       []byte
	ContentType string
}

// Synthesizer turns text into spoken audio.
type Synthesizer interface {
	Synthesize(ctx context.Context, text, voice string) (Speech, error)
	ModelName() string
}

// ErrProvider wraps an upstream failure so handlers answer 502 without
// leaking provider detail to the client.
var ErrProvider = errors.New("voice provider error")

// Config configures the voice feature. It is enabled when a key is set.
type Config struct {
	APIKey  string
	BaseURL string
	// Disabled turns the feature off even when a key is present.
	Disabled bool

	STTModel string
	TTSModel string
	TTSVoice string

	// STTPerMinuteUSD and TTSPerMCharsUSD price the ledger rows.
	STTPerMinuteUSD float64
	TTSPerMCharsUSD float64

	MaxAudioBytes int64
	MaxTTSChars   int
}

// Enabled reports whether the provider can be called.
func (c Config) Enabled() bool { return !c.Disabled && strings.TrimSpace(c.APIKey) != "" }

// STTCostMicros prices seconds of audio in micro-USD.
func (c Config) STTCostMicros(seconds float64) int64 {
	return int64(math.Round(seconds / 60 * c.STTPerMinuteUSD * 1e6))
}

// TTSCostMicros prices synthesized characters in micro-USD.
func (c Config) TTSCostMicros(chars int) int64 {
	return int64(math.Round(float64(chars) / 1e6 * c.TTSPerMCharsUSD * 1e6))
}

// EstimateTokens is the ledger's token stand-in for audio work (about four
// characters per token) so token caps still bound voice spend.
func EstimateTokens(text string) int {
	n := len([]rune(text))
	if n == 0 {
		return 0
	}
	return (n + 3) / 4
}
