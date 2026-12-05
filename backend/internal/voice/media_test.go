package voice

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeSTT struct {
	calls  int
	failAt int
	got    []string
}

func (f *fakeSTT) ModelName() string { return "fake" }
func (f *fakeSTT) Transcribe(_ context.Context, r io.Reader, name, _ string) (Transcript, error) {
	f.calls++
	b, _ := io.ReadAll(r)
	f.got = append(f.got, name+":"+string(b))
	if f.failAt == f.calls {
		return Transcript{}, ErrProvider
	}
	return Transcript{Text: "t" + string(b), Seconds: 10, Segments: []Segment{{Start: 1, End: 2, Text: "seg" + string(b)}}}, nil
}

func fakeSplit(n int) Splitter {
	return func(_ context.Context, _, dir string, _ int) ([]string, error) {
		var out []string
		for i := range n {
			p := filepath.Join(dir, "c"+string(rune('0'+i))+".mp3")
			_ = os.WriteFile(p, []byte{byte('a' + i)}, 0o600)
			out = append(out, p)
		}
		return out, nil
	}
}

func TestMediaChunksOffsetsAndProgress(t *testing.T) {
	stt := &fakeSTT{}
	m := NewMediaTranscriber(stt, MediaConfig{ChunkSeconds: 600}, nil).WithSplitter(fakeSplit(3))
	var done []int
	tr, err := m.TranscribeMedia(context.Background(), "u", strings.NewReader("data"), "../evil name.MP4", func(d, total int) {
		if total != 3 {
			t.Fatalf("total %d", total)
		}
		done = append(done, d)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.Segments) != 3 || tr.Segments[0].Start != 1 || tr.Segments[1].Start != 601 || tr.Segments[2].Start != 1201 || tr.Segments[2].End != 1202 {
		t.Fatalf("segments %+v", tr.Segments)
	}
	if tr.Seconds != 30 || len(done) != 3 || done[2] != 3 {
		t.Fatalf("seconds %v progress %v", tr.Seconds, done)
	}
}

func TestMediaPartialSecondsOnFailure(t *testing.T) {
	stt := &fakeSTT{failAt: 2}
	m := NewMediaTranscriber(stt, MediaConfig{}, nil).WithSplitter(fakeSplit(3))
	tr, err := m.TranscribeMedia(context.Background(), "u", strings.NewReader("data"), "a.mp3", nil)
	if !errors.Is(err, ErrProvider) || tr.Seconds != 10 || len(tr.Segments) != 1 {
		t.Fatalf("%+v %v", tr, err)
	}
}

func TestMediaGateStopsSpend(t *testing.T) {
	stt := &fakeSTT{}
	calls := 0
	gate := func(context.Context, string) error {
		calls++
		if calls == 2 {
			return ErrBudget
		}
		return nil
	}
	m := NewMediaTranscriber(stt, MediaConfig{}, gate).WithSplitter(fakeSplit(3))
	_, err := m.TranscribeMedia(context.Background(), "u", strings.NewReader("data"), "a.mp3", nil)
	if !errors.Is(err, ErrBudget) || stt.calls != 1 {
		t.Fatalf("err %v calls %d", err, stt.calls)
	}
}

func TestMediaTooLongAndEmpty(t *testing.T) {
	m := NewMediaTranscriber(&fakeSTT{}, MediaConfig{ChunkSeconds: 60, MaxSeconds: 120}, nil).WithSplitter(fakeSplit(5))
	if _, err := m.TranscribeMedia(context.Background(), "u", strings.NewReader("d"), "a.mp3", nil); !errors.Is(err, ErrTooLong) {
		t.Fatalf("want too long, got %v", err)
	}
	if _, err := m.TranscribeMedia(context.Background(), "u", strings.NewReader(""), "a.mp3", nil); !errors.Is(err, ErrRejected) {
		t.Fatalf("want rejected, got %v", err)
	}
	none := NewMediaTranscriber(&fakeSTT{}, MediaConfig{}, nil).WithSplitter(fakeSplit(0))
	if _, err := none.TranscribeMedia(context.Background(), "u", strings.NewReader("d"), "a.mp3", nil); !errors.Is(err, ErrRejected) {
		t.Fatalf("want rejected for no audio, got %v", err)
	}
}

func TestMediaWithoutSplitterSendsWholeFileWithinCap(t *testing.T) {
	stt := &fakeSTT{}
	m := NewMediaTranscriber(stt, MediaConfig{ProviderMaxBytes: 8}, nil)
	if m.ChunkingAvailable() {
		t.Fatal("no splitter expected")
	}
	tr, err := m.TranscribeMedia(context.Background(), "u", strings.NewReader("small"), "a.m4a", nil)
	if err != nil || len(tr.Segments) != 1 || !strings.HasPrefix(stt.got[0], "input.m4a:") {
		t.Fatalf("%+v %v %v", tr, err, stt.got)
	}
	if _, err := m.TranscribeMedia(context.Background(), "u", strings.NewReader("way too large"), "a.m4a", nil); !errors.Is(err, ErrRejected) {
		t.Fatalf("want rejected, got %v", err)
	}
}

func TestSafeExt(t *testing.T) {
	for in, want := range map[string]string{"a.MP3": ".mp3", "x/../y.mp4": ".mp4", "noext": ".bin", "a.we!rd": ".bin", "a.toolongext": ".bin"} {
		if got := safeExt(in); got != want {
			t.Errorf("%q: %q != %q", in, got, want)
		}
	}
}

func TestVoicesAndResolve(t *testing.T) {
	c := Config{TTSVoice: "alloy", TTSVoices: []string{"nova", "echo", "alloy"}}
	if v := c.Voices(); len(v) != 3 || v[0] != "alloy" {
		t.Fatalf("%v", v)
	}
	if c.ResolveVoice("nova") != "nova" || c.ResolveVoice("") != "alloy" || c.ResolveVoice("bogus") != "alloy" {
		t.Fatal("resolve")
	}
	open := Config{TTSVoice: "alloy"}
	if open.ResolveVoice("anything") != "anything" {
		t.Fatal("open list passes through")
	}
}

func fakeFFmpeg(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFFmpegSplitterRunsLockedDownAndSorts(t *testing.T) {
	log := filepath.Join(t.TempDir(), "args")
	bin := fakeFFmpeg(t, `echo "$@" > `+log+`
for last; do :; done
d=$(dirname "$last")
echo b > "$d/chunk_0001.mp3"
echo a > "$d/chunk_0000.mp3"
`)
	dir := t.TempDir()
	paths, err := ffmpegSplitter(bin)(context.Background(), "/in/input.mp4", dir, 300)
	if err != nil || len(paths) != 2 || !strings.HasSuffix(paths[0], "chunk_0000.mp3") {
		t.Fatalf("%v %v", paths, err)
	}
	args, _ := os.ReadFile(log)
	for _, want := range []string{"-protocol_whitelist file", "-map 0:a:0", "-segment_time 300", "-i /in/input.mp4"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("missing %q in %s", want, args)
		}
	}
}

func TestFFmpegSplitterFailureIsRejected(t *testing.T) {
	bin := fakeFFmpeg(t, "echo 'moov atom not found' >&2\nexit 1\n")
	_, err := ffmpegSplitter(bin)(context.Background(), "/in/x.mp4", t.TempDir(), 60)
	if !errors.Is(err, ErrRejected) || !strings.Contains(err.Error(), "moov atom") {
		t.Fatalf("%v", err)
	}
}

func TestLookFFmpeg(t *testing.T) {
	bin := fakeFFmpeg(t, "exit 0\n")
	if LookFFmpeg(bin) != bin {
		t.Fatal("configured path")
	}
	if LookFFmpeg("/no/such/ffmpeg") != "" {
		t.Fatal("missing configured binary must read as unavailable")
	}
}
