package voice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

const (
	defaultChunkSeconds = 600
	defaultMaxSeconds   = 4 * 3600
	// providerMaxBytes is the upload cap of the OpenAI audio endpoint.
	providerMaxBytes = 25 << 20
	stderrTail       = 400
)

// ErrTooLong marks media longer than the configured transcription cap.
var ErrTooLong = errors.New("media is longer than the transcription limit")

// MediaTranscript is the timed transcript of a whole file.
type MediaTranscript struct {
	Segments []Segment
	// Seconds is the audio duration billed across all provider calls, set
	// even when the transcription fails part-way.
	Seconds float64
	Model   string
}

// Splitter cuts a media file into audio-only chunks of chunkSeconds each,
// written into dir, and returns their paths in playback order.
type Splitter func(ctx context.Context, inPath, dir string, chunkSeconds int) ([]string, error)

// MediaConfig tunes long-media transcription.
type MediaConfig struct {
	// FFmpeg is the ffmpeg binary. Empty disables chunking: files are sent
	// whole and must fit the provider's upload cap.
	FFmpeg       string
	ChunkSeconds int
	MaxSeconds   int
	// ProviderMaxBytes caps a single provider upload.
	ProviderMaxBytes int64
}

// MediaTranscriber transcribes audio and video of any length by splitting it
// into provider-sized chunks, transcribing each and stitching the timed
// segments back together.
type MediaTranscriber struct {
	stt   Transcriber
	cfg   MediaConfig
	split Splitter
	gate  func(ctx context.Context, userID string) error
}

// NewMediaTranscriber builds the transcriber. gate, when set, is consulted
// before each provider call so a user who hits a budget cap mid-file stops
// spending.
func NewMediaTranscriber(stt Transcriber, cfg MediaConfig, gate func(ctx context.Context, userID string) error) *MediaTranscriber {
	if cfg.ChunkSeconds <= 0 {
		cfg.ChunkSeconds = defaultChunkSeconds
	}
	if cfg.MaxSeconds <= 0 {
		cfg.MaxSeconds = defaultMaxSeconds
	}
	if cfg.ProviderMaxBytes <= 0 {
		cfg.ProviderMaxBytes = providerMaxBytes
	}
	m := &MediaTranscriber{stt: stt, cfg: cfg, gate: gate}
	if cfg.FFmpeg != "" {
		m.split = ffmpegSplitter(cfg.FFmpeg)
	}
	return m
}

// WithSplitter replaces the chunker (tests).
func (m *MediaTranscriber) WithSplitter(s Splitter) *MediaTranscriber {
	m.split = s
	return m
}

// ModelName is the STT model, for the ledger.
func (m *MediaTranscriber) ModelName() string { return m.stt.ModelName() }

// ChunkingAvailable reports whether files beyond the provider cap can be handled.
func (m *MediaTranscriber) ChunkingAvailable() bool { return m.split != nil }

// TranscribeMedia reads the media from r, transcribes it and reports
// progress as (chunks done, chunks total). The partial transcript's billed
// seconds are returned alongside any error.
func (m *MediaTranscriber) TranscribeMedia(ctx context.Context, userID string, r io.Reader, filename string, progress func(done, total int)) (MediaTranscript, error) {
	out := MediaTranscript{Model: m.stt.ModelName()}
	dir, err := os.MkdirTemp("", "herbie-media-*")
	if err != nil {
		return out, err
	}
	defer os.RemoveAll(dir)

	// The original name never reaches the filesystem: only a vetted extension.
	ext := safeExt(filename)
	in := filepath.Join(dir, "input"+ext)
	f, err := os.Create(in)
	if err != nil {
		return out, err
	}
	n, err := io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return out, fmt.Errorf("stage media: %w", err)
	}
	if n == 0 {
		return out, fmt.Errorf("%w: empty file", ErrRejected)
	}

	chunks := []string{in}
	chunkLen := 0
	if m.split != nil {
		chunkDir := filepath.Join(dir, "chunks")
		if err := os.Mkdir(chunkDir, 0o700); err != nil {
			return out, err
		}
		chunkLen = m.cfg.ChunkSeconds
		chunks, err = m.split(ctx, in, chunkDir, chunkLen)
		if err != nil {
			return out, err
		}
		if len(chunks) == 0 {
			return out, fmt.Errorf("%w: no audio track found", ErrRejected)
		}
		if len(chunks)*chunkLen > m.cfg.MaxSeconds+chunkLen {
			return out, fmt.Errorf("%w: limit is %d minutes", ErrTooLong, m.cfg.MaxSeconds/60)
		}
	} else if n > m.cfg.ProviderMaxBytes {
		return out, fmt.Errorf("%w: files over %d MB need ffmpeg on the server to be split", ErrRejected, m.cfg.ProviderMaxBytes>>20)
	}

	for i, path := range chunks {
		if m.gate != nil {
			if err := m.gate(ctx, userID); err != nil {
				return out, err
			}
		}
		tr, err := m.transcribeFile(ctx, path, filepath.Base(path))
		out.Seconds += tr.Seconds
		if err != nil {
			return out, err
		}
		offset := float64(i * chunkLen)
		for _, sg := range tr.Segments {
			out.Segments = append(out.Segments, Segment{Start: sg.Start + offset, End: sg.End + offset, Text: sg.Text})
		}
		if progress != nil {
			progress(i+1, len(chunks))
		}
	}
	return out, nil
}

func (m *MediaTranscriber) transcribeFile(ctx context.Context, path, name string) (Transcript, error) {
	f, err := os.Open(path)
	if err != nil {
		return Transcript{}, err
	}
	defer f.Close()
	tr, err := m.stt.Transcribe(ctx, f, name, "")
	if err != nil {
		return tr, err
	}
	if len(tr.Segments) == 0 && strings.TrimSpace(tr.Text) != "" {
		tr.Segments = []Segment{{Start: 0, End: tr.Seconds, Text: strings.TrimSpace(tr.Text)}}
	}
	return tr, nil
}

// safeExt keeps a short alphanumeric extension from the client's filename.
func safeExt(name string) string {
	ext := strings.ToLower(filepath.Ext(filepath.Base(name)))
	if len(ext) < 2 || len(ext) > 6 {
		return ".bin"
	}
	for _, c := range ext[1:] {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return ".bin"
		}
	}
	return ext
}

// ffmpegSplitter re-encodes to small mono mp3 chunks. Network protocols are
// disabled so a crafted playlist inside an upload cannot make ffmpeg fetch
// URLs from the server's network.
func ffmpegSplitter(bin string) Splitter {
	return func(ctx context.Context, inPath, dir string, chunkSeconds int) ([]string, error) {
		cmd := exec.CommandContext(ctx, bin,
			"-nostdin", "-hide_banner", "-loglevel", "error",
			"-protocol_whitelist", "file",
			"-i", inPath,
			"-vn", "-sn", "-dn", "-map", "0:a:0",
			"-ac", "1", "-ar", "16000", "-c:a", "libmp3lame", "-b:a", "48k",
			"-f", "segment", "-segment_time", fmt.Sprint(chunkSeconds), "-reset_timestamps", "1",
			filepath.Join(dir, "chunk_%04d.mp3"),
		)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			msg := strings.TrimSpace(stderr.String())
			if len(msg) > stderrTail {
				msg = msg[len(msg)-stderrTail:]
			}
			return nil, fmt.Errorf("%w: could not decode audio: %s", ErrRejected, msg)
		}
		paths, err := filepath.Glob(filepath.Join(dir, "chunk_*.mp3"))
		if err != nil {
			return nil, err
		}
		sort.Strings(paths)
		return paths, nil
	}
}

// LookFFmpeg resolves the ffmpeg binary: the configured path, else PATH.
// Empty means unavailable.
func LookFFmpeg(configured string) string {
	if configured != "" {
		if p, err := exec.LookPath(configured); err == nil {
			return p
		}
		return ""
	}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		return p
	}
	return ""
}
