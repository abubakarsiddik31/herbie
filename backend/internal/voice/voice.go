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

// Segment is one timed span of a transcript. Start and End are seconds from
// the beginning of the audio.
type Segment struct {
	Start, End float64
	Text       string
}

// Transcript is the result of one transcription.
type Transcript struct {
	Text string
	// Seconds is the audio duration the provider billed for.
	Seconds float64
	// Segments carries per-span timing when the provider reports it.
	Segments []Segment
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

// ErrRejected marks audio the provider or the decoder refuses (corrupt,
// unsupported, too large): retrying the same bytes cannot help.
var ErrRejected = errors.New("audio rejected")

// ErrBudget is returned by a media gate when the user's budget refuses more
// spend part-way through a long transcription.
var ErrBudget = errors.New("usage budget reached")

// Config configures the voice feature. It is enabled when a key is set.
type Config struct {
	APIKey  string
	BaseURL string
	// Disabled turns the feature off even when a key is present.
	Disabled bool

	STTModel string
	TTSModel string
	TTSVoice string
	// TTSVoices is the allow-list users can pick from; empty means any
	// plain identifier is passed through to the provider.
	TTSVoices []string

	// STTPerMinuteUSD and TTSPerMCharsUSD price the ledger rows.
	STTPerMinuteUSD float64
	TTSPerMCharsUSD float64

	MaxAudioBytes int64
	MaxTTSChars   int

	// Media transcription (podcasts, meetings, video) runs in the document
	// ingestion queue. TranscribeDisabled turns it off while keeping
	// dictation and read-aloud; FFmpegPath overrides the PATH lookup.
	TranscribeDisabled bool
	MediaMaxBytes      int64
	MaxMediaMinutes    int
	ChunkSeconds       int
	FFmpegPath         string
}

// TranscribeEnabled reports whether media uploads can be transcribed.
func (c Config) TranscribeEnabled() bool { return c.Enabled() && !c.TranscribeDisabled }

// Enabled reports whether the provider can be called.
func (c Config) Enabled() bool { return !c.Disabled && strings.TrimSpace(c.APIKey) != "" }

// Voices returns the selectable TTS voices, always including the default.
func (c Config) Voices() []string {
	out := make([]string, 0, len(c.TTSVoices)+1)
	seen := map[string]bool{}
	for _, v := range append([]string{c.TTSVoice}, c.TTSVoices...) {
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// ResolveVoice maps a requested voice to one the server allows: the default
// for an empty or unknown request. With no allow-list configured, any name
// is passed through.
func (c Config) ResolveVoice(v string) string {
	if v == "" {
		return c.TTSVoice
	}
	if len(c.TTSVoices) == 0 {
		return v
	}
	for _, a := range c.Voices() {
		if a == v {
			return v
		}
	}
	return c.TTSVoice
}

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
