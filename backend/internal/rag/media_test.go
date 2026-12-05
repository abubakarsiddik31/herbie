package rag

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/abubakarsiddik31/golem-chatbot/internal/voice"
)

type fakeMedia struct {
	tr    voice.MediaTranscript
	err   error
	steps [][2]int
	user  string
}

func (f *fakeMedia) ModelName() string { return "stt-model" }
func (f *fakeMedia) TranscribeMedia(_ context.Context, userID string, r io.Reader, _ string, progress func(int, int)) (voice.MediaTranscript, error) {
	f.user = userID
	_, _ = io.Copy(io.Discard, r)
	for _, s := range f.steps {
		progress(s[0], s[1])
	}
	return f.tr, f.err
}

func ingestMedia(t *testing.T, svc *Service, objs *fakeObjects, ctx context.Context) (int, EmbedUsage, error) {
	t.Helper()
	key := "u1/documents/d1/talk.mp3"
	_ = objs.Put(ctx, key, "audio/mpeg", bytes.NewReader([]byte("audio")), 5)
	return svc.IngestStored(ctx, key, "u1", "d1", "talk.mp3", "audio/mpeg")
}

func TestMediaIngestIndexesTimestampedTranscript(t *testing.T) {
	vs, objs := &fakeVS{}, &fakeObjects{}
	fm := &fakeMedia{
		tr: voice.MediaTranscript{Seconds: 125, Model: "stt-model", Segments: []voice.Segment{
			{Start: 0, End: 30, Text: "Welcome everyone."},
			{Start: 30, End: 59, Text: "Today we discuss budgets."},
			{Start: 61, End: 120, Text: "Next the roadmap."},
		}},
		steps: [][2]int{{1, 2}, {2, 2}},
	}
	svc := newTestService(vs, objs).WithTranscriber(fm)
	var pcts []int
	ctx := WithProgress(context.Background(), func(p int) { pcts = append(pcts, p) })
	n, usage, err := ingestMedia(t, svc, objs, ctx)
	if err != nil || n == 0 {
		t.Fatalf("ingest: %d %v", n, err)
	}
	if usage.STTSeconds != 125 || usage.STTModel != "stt-model" || usage.InputTokens == 0 {
		t.Fatalf("usage: %+v", usage)
	}
	if len(pcts) != 2 || pcts[0] != 50 || pcts[1] != 100 {
		t.Fatalf("progress: %v", pcts)
	}
	if fm.user != "u1" {
		t.Fatalf("transcriber must see the owner, got %q", fm.user)
	}
	chunks := vs.upserts[0].Chunks
	if chunks[0].Heading != "0:00" || chunks[len(chunks)-1].Heading != "1:01" {
		t.Fatalf("headings: %+v", chunks)
	}
	parsed := string(objs.data[ParsedObjectKey("u1/documents/d1/talk.mp3")])
	if !strings.Contains(parsed, "## 1:01") || !strings.Contains(parsed, "Next the roadmap.") {
		t.Fatalf("parsed transcript: %q", parsed)
	}
}

func TestMediaIngestFailuresArePermanentOrRetryable(t *testing.T) {
	cases := []struct {
		name      string
		svc       func() *Service
		permanent bool
		wantMsg   string
	}{
		{"no transcriber", func() *Service { return newTestService(&fakeVS{}, &fakeObjects{}) }, true, "VOICE_API_KEY"},
		{"rejected", func() *Service {
			return newTestService(&fakeVS{}, &fakeObjects{}).WithTranscriber(&fakeMedia{err: voice.ErrRejected})
		}, true, "rejected"},
		{"budget", func() *Service {
			return newTestService(&fakeVS{}, &fakeObjects{}).WithTranscriber(&fakeMedia{err: voice.ErrBudget})
		}, true, "budget"},
		{"silence", func() *Service {
			return newTestService(&fakeVS{}, &fakeObjects{}).WithTranscriber(&fakeMedia{tr: voice.MediaTranscript{Segments: []voice.Segment{{Text: "  "}}}})
		}, true, "no speech"},
		{"provider outage", func() *Service {
			return newTestService(&fakeVS{}, &fakeObjects{}).WithTranscriber(&fakeMedia{err: voice.ErrProvider})
		}, false, "provider"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := c.svc()
			objs := &fakeObjects{}
			svc.objects = objs
			_, _, err := ingestMedia(t, svc, objs, context.Background())
			if err == nil || IsPermanent(err) != c.permanent || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(c.wantMsg)) {
				t.Fatalf("permanent=%v msg=%v", IsPermanent(err), err)
			}
		})
	}
}

func TestMediaFailureStillReportsBilledSeconds(t *testing.T) {
	objs := &fakeObjects{}
	svc := newTestService(&fakeVS{}, objs).WithTranscriber(&fakeMedia{err: errors.New("net"), tr: voice.MediaTranscript{Seconds: 600, Model: "m"}})
	_, usage, err := ingestMedia(t, svc, objs, context.Background())
	if err == nil || usage.STTSeconds != 600 {
		t.Fatalf("usage %+v err %v", usage, err)
	}
}

func TestFormatTimestampAndSections(t *testing.T) {
	for in, want := range map[float64]string{0: "0:00", 75.9: "1:15", 3600: "1:00:00", 3725: "1:02:05", -3: "0:00"} {
		if got := FormatTimestamp(in); got != want {
			t.Errorf("%v: %q != %q", in, got, want)
		}
	}
	secs := SegmentSections([]voice.Segment{{Start: 10, Text: "a"}, {Start: 50, Text: "b"}, {Start: 70, Text: "c"}})
	if len(secs) != 2 || secs[0].Heading != "0:10" || secs[0].Text != "a b" || secs[1].Heading != "1:10" {
		t.Fatalf("%+v", secs)
	}
	if !IsMediaMime("video/mp4") || !IsMediaMime("audio/ogg") || IsMediaMime("text/plain") {
		t.Fatal("media mime")
	}
}
