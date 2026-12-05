package rag

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/abubakarsiddik31/golem-chatbot/internal/voice"
)

// MediaTranscriber turns an audio or video file into a timed transcript.
// *voice.MediaTranscriber satisfies it.
type MediaTranscriber interface {
	TranscribeMedia(ctx context.Context, userID string, r io.Reader, filename string, progress func(done, total int)) (voice.MediaTranscript, error)
	ModelName() string
}

// ProgressFunc reports ingestion progress as a percentage (0-100).
type ProgressFunc func(pct int)

type progressKey struct{}

// WithProgress attaches a progress sink to ctx; ingestion steps that can
// measure their progress (media transcription) report through it.
func WithProgress(ctx context.Context, fn ProgressFunc) context.Context {
	return context.WithValue(ctx, progressKey{}, fn)
}

// ReportProgress sends a percentage to the sink attached with WithProgress.
func ReportProgress(ctx context.Context, pct int) {
	if fn, ok := ctx.Value(progressKey{}).(ProgressFunc); ok && fn != nil {
		fn(min(max(pct, 0), 100))
	}
}

// IsMediaMime reports whether the mime names audio or video that is
// transcribed instead of text-extracted.
func IsMediaMime(mime string) bool {
	return strings.HasPrefix(mime, "audio/") || strings.HasPrefix(mime, "video/")
}

// WithTranscriber attaches the speech-to-text engine for audio and video
// uploads. Nil (the default) leaves media unsupported: such a document fails
// with a message naming speech-to-text as the missing piece.
func (s *Service) WithTranscriber(t MediaTranscriber) *Service {
	s.media = t
	return s
}

// transcribeSections transcribes a stored media original into timed sections.
// Usage is returned even on failure because finished chunks were billed.
func (s *Service) transcribeSections(ctx context.Context, userID, docTitle string, r io.Reader) ([]Section, EmbedUsage, error) {
	var usage EmbedUsage
	if s.media == nil {
		return nil, usage, permanent(fmt.Errorf("%q is audio or video and speech-to-text is unavailable: set VOICE_API_KEY (or OPENAI_API_KEY) to transcribe media", docTitle))
	}
	tr, err := s.media.TranscribeMedia(ctx, userID, r, docTitle, func(done, total int) {
		if total > 0 {
			ReportProgress(ctx, done*100/total)
		}
	})
	usage.STTSeconds, usage.STTModel = tr.Seconds, tr.Model
	if err != nil {
		if errors.Is(err, voice.ErrRejected) || errors.Is(err, voice.ErrTooLong) || errors.Is(err, voice.ErrBudget) {
			return nil, usage, permanent(err)
		}
		return nil, usage, err
	}
	secs := SegmentSections(tr.Segments)
	if len(secs) == 0 {
		return nil, usage, permanent(fmt.Errorf("no speech detected in %q", docTitle))
	}
	return secs, usage, nil
}

// transcriptWindowSeconds is how much speech one transcript section spans.
const transcriptWindowSeconds = 60.0

// SegmentSections groups timed speech segments into roughly one-minute
// sections headed by their start timestamp, so retrieval and citations can
// point at "12:30" in the recording.
func SegmentSections(segs []voice.Segment) []Section {
	var out []Section
	var cur []string
	start := 0.0
	flush := func() {
		if len(cur) > 0 {
			out = append(out, Section{Heading: FormatTimestamp(start), Text: strings.Join(cur, " ")})
			cur = nil
		}
	}
	for _, sg := range segs {
		text := strings.TrimSpace(sg.Text)
		if text == "" {
			continue
		}
		if len(cur) > 0 && sg.Start-start >= transcriptWindowSeconds {
			flush()
		}
		if len(cur) == 0 {
			start = sg.Start
		}
		cur = append(cur, text)
	}
	flush()
	return out
}

// FormatTimestamp renders seconds as m:ss, or h:mm:ss from one hour on.
func FormatTimestamp(sec float64) string {
	total := int(sec)
	if total < 0 {
		total = 0
	}
	h, m, s := total/3600, total%3600/60, total%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}
