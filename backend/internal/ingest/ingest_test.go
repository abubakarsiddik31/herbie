package ingest

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/rag"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

type fakeQueue struct {
	next      *storage.Document
	completed []int
	failed    []failCall
	deferred  []deferCall
}

type failCall struct {
	attempt int
	retryAt *time.Time
	msg     string
}

type deferCall struct {
	attempt int
	retryAt time.Time
}

func (q *fakeQueue) ClaimNext(context.Context) (*storage.Document, error) {
	d := q.next
	q.next = nil
	return d, nil
}
func (q *fakeQueue) CompleteIngest(_ context.Context, _ string, attempt, chunks int) (bool, error) {
	q.completed = append(q.completed, chunks)
	return true, nil
}
func (q *fakeQueue) FailIngest(_ context.Context, _ string, attempt int, msg string, at *time.Time) (bool, error) {
	q.failed = append(q.failed, failCall{attempt, at, msg})
	return true, nil
}
func (q *fakeQueue) DeferIngest(_ context.Context, _ string, attempt int, retryAt time.Time) (bool, error) {
	q.deferred = append(q.deferred, deferCall{attempt, retryAt})
	return true, nil
}
func (q *fakeQueue) RecoverProcessing(context.Context, int) (int, int, error) { return 0, 0, nil }
func (q *fakeQueue) ReapStale(context.Context, time.Duration, int) (int, int, error) {
	return 0, 0, nil
}

type fakeIndexer struct {
	chunks int
	usage  rag.EmbedUsage
	err    error
}

func (f fakeIndexer) IngestStored(context.Context, string, string, string, string, string) (int, rag.EmbedUsage, error) {
	return f.chunks, f.usage, f.err
}

func newW(q Queue, idx Indexer, usage UsageFunc) *Worker {
	return NewWorker(q, idx, usage, Config{MaxAttempts: 3, BackoffBase: time.Minute}, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestWorkerSuccess(t *testing.T) {
	q := &fakeQueue{next: &storage.Document{ID: "d", Attempts: 1}}
	var billed int
	w := newW(q, fakeIndexer{chunks: 3, usage: rag.EmbedUsage{InputTokens: 9}}, func(_ context.Context, _ storage.Document, u rag.EmbedUsage) { billed = u.InputTokens })
	if ok, _ := w.ProcessOne(context.Background()); !ok {
		t.Fatal("expected a claim")
	}
	if len(q.completed) != 1 || q.completed[0] != 3 || billed != 9 {
		t.Fatalf("completed=%v billed=%d", q.completed, billed)
	}
	if ok, _ := w.ProcessOne(context.Background()); ok {
		t.Fatal("empty queue must report no claim")
	}
}

func TestWorkerTransientFailureRetriesWithBackoff(t *testing.T) {
	q := &fakeQueue{next: &storage.Document{ID: "d", Attempts: 2}}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	w := newW(q, fakeIndexer{err: errors.New("embed: 503")}, nil)
	w.now = func() time.Time { return now }
	_, _ = w.ProcessOne(context.Background())
	if len(q.failed) != 1 || q.failed[0].retryAt == nil {
		t.Fatalf("want a retry, got %+v", q.failed)
	}
	if got := q.failed[0].retryAt.Sub(now); got != 2*time.Minute {
		t.Fatalf("attempt 2 backoff = %v, want 2m", got)
	}
}

func TestWorkerFailsWhenAttemptsExhausted(t *testing.T) {
	q := &fakeQueue{next: &storage.Document{ID: "d", Attempts: 3}}
	_, _ = newW(q, fakeIndexer{err: errors.New("embed: 503")}, nil).ProcessOne(context.Background())
	if len(q.failed) != 1 || q.failed[0].retryAt != nil {
		t.Fatalf("want a final failure, got %+v", q.failed)
	}
}

func TestWorkerPermanentErrorSkipsRetries(t *testing.T) {
	q := &fakeQueue{next: &storage.Document{ID: "d", Attempts: 1}}
	err := &rag.PermanentError{Err: errors.New("no text extracted")}
	_, _ = newW(q, fakeIndexer{err: err}, nil).ProcessOne(context.Background())
	if len(q.failed) != 1 || q.failed[0].retryAt != nil {
		t.Fatalf("permanent error must fail immediately, got %+v", q.failed)
	}
}

// A gated owner (suspended or over budget) must neither be extracted nor
// embedded: the document is deferred without consuming an attempt, and no
// usage is billed. Regression for the ingest-worker half of S-04.
func TestWorkerGatedOwnerIsDeferredWithoutSpending(t *testing.T) {
	q := &fakeQueue{next: &storage.Document{ID: "d", UserID: "u-1", Attempts: 1}}
	w := newW(q, fakeIndexer{chunks: 3, usage: rag.EmbedUsage{InputTokens: 9}}, nil)
	blocked := true
	w.SetGate(func(context.Context, string) bool { return blocked })
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return now }

	if ok, _ := w.ProcessOne(context.Background()); !ok {
		t.Fatal("expected the claim")
	}
	if len(q.deferred) != 1 {
		t.Fatalf("want a deferral, got %+v", q.deferred)
	}
	if q.deferred[0].attempt != 1 {
		t.Fatalf("defer must pass the claimed attempt for the fence, got %+v", q.deferred[0])
	}
	if got := q.deferred[0].retryAt.Sub(now); got != 5*time.Minute {
		t.Fatalf("defer retry = %v, want the 5m default", got)
	}
	if len(q.completed) != 0 || len(q.failed) != 0 {
		t.Fatalf("gated doc must not complete or fail: %+v %+v", q.completed, q.failed)
	}

	// Once the gate lifts, the same document processes normally.
	blocked = false
	q.next = &storage.Document{ID: "d", UserID: "u-1", Attempts: 1}
	if ok, _ := w.ProcessOne(context.Background()); !ok {
		t.Fatal("expected a claim after unsuspension")
	}
	if len(q.completed) != 1 || len(q.deferred) != 1 {
		t.Fatalf("post-gate processing = %+v %+v", q.completed, q.deferred)
	}
}

// A nil gate (or no gate at all) must never block ingestion.
func TestWorkerWithoutGateProcessesNormally(t *testing.T) {
	q := &fakeQueue{next: &storage.Document{ID: "d", UserID: "u-1", Attempts: 1}}
	w := newW(q, fakeIndexer{chunks: 1}, nil)
	if ok, _ := w.ProcessOne(context.Background()); !ok || len(q.completed) != 1 {
		t.Fatalf("ungated processing failed: ok=%v completed=%v", ok, q.completed)
	}
}

func TestBackoffCaps(t *testing.T) {
	if Backoff(30*time.Second, 1) != 30*time.Second || Backoff(30*time.Second, 3) != 2*time.Minute {
		t.Fatal("backoff doubles per attempt")
	}
	if Backoff(30*time.Second, 40) != time.Hour {
		t.Fatal("backoff must cap at an hour")
	}
}

// --- sweeper ---

type sweepDocs struct {
	have map[string]struct{}
	refs []storage.DocObjectRef
}

func (s sweepDocs) ExistingIDs(_ context.Context, ids []string) (map[string]struct{}, error) {
	out := map[string]struct{}{}
	for _, id := range ids {
		if _, ok := s.have[id]; ok {
			out[id] = struct{}{}
		}
	}
	return out, nil
}
func (s sweepDocs) ListReadyObjectRefs(context.Context) ([]storage.DocObjectRef, error) {
	return s.refs, nil
}

type sweepVectors struct{ ids, deleted []string }

func (s *sweepVectors) ListDocumentIDs(context.Context) ([]string, error) { return s.ids, nil }
func (s *sweepVectors) DeleteDocument(_ context.Context, id string) error {
	s.deleted = append(s.deleted, id)
	return nil
}

type sweepObjects struct {
	objs    []storage.ObjectInfo
	deleted []string
}

func (s *sweepObjects) List(context.Context, string) ([]storage.ObjectInfo, error) {
	return s.objs, nil
}
func (s *sweepObjects) Delete(_ context.Context, k string) error {
	s.deleted = append(s.deleted, k)
	return nil
}

func TestSweepRemovesOrphansOnly(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	old, fresh := now.Add(-48*time.Hour), now.Add(-time.Minute)
	docs := sweepDocs{
		have: map[string]struct{}{"live": {}},
		refs: []storage.DocObjectRef{{ID: "live", ObjectKey: "u/documents/live/gone.txt"}},
	}
	vs := &sweepVectors{ids: []string{"live", "ghost"}}
	os := &sweepObjects{objs: []storage.ObjectInfo{
		{Key: "u/documents/live/a.txt", LastModified: old},
		{Key: "u/documents/live/parsed.md", LastModified: old},
		{Key: "u/documents/dead/a.txt", LastModified: old},
		{Key: "u/projects/p1/dead2/a.txt", LastModified: old},
		{Key: "u/documents/new/a.txt", LastModified: fresh}, // upload in flight: inside grace
		{Key: "unrelated.txt", LastModified: old},           // not a document key
	}}
	sw := &Sweeper{Docs: docs, Vectors: vs, Objects: os, Grace: time.Hour, Now: func() time.Time { return now }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	res, err := sw.Sweep(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.OrphanVectors != 1 || len(vs.deleted) != 1 || vs.deleted[0] != "ghost" {
		t.Fatalf("vectors: %+v %v", res, vs.deleted)
	}
	if res.OrphanObjects != 2 || len(os.deleted) != 2 {
		t.Fatalf("objects: %+v %v", res, os.deleted)
	}
	if res.MissingObjects != 1 {
		t.Fatalf("missing: %+v", res)
	}
}

type sweepImages struct{ have map[string]struct{} }

func (s sweepImages) ExistingIDs(_ context.Context, ids []string) (map[string]struct{}, error) {
	out := map[string]struct{}{}
	for _, id := range ids {
		if _, ok := s.have[id]; ok {
			out[id] = struct{}{}
		}
	}
	return out, nil
}

// Conversation attachment and generated-image objects are reclaimed once
// their rows are gone; live ones and fresh ones stay.
func TestSweepReclaimsConversationAndImageObjects(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	old, fresh := now.Add(-48*time.Hour), now.Add(-time.Minute)
	os := &sweepObjects{objs: []storage.ObjectInfo{
		{Key: "u/conversations/c1/live/a.txt", LastModified: old},
		{Key: "u/conversations/c1/dead/a.txt", LastModified: old},
		{Key: "u/conversations/c1/dead/parsed.md", LastModified: old},
		{Key: "u/conversations/c1/new/a.txt", LastModified: fresh},
		{Key: "u/images/img-live.png", LastModified: old},
		{Key: "u/images/img-dead.png", LastModified: old},
		{Key: "u/images/img-new.webp", LastModified: fresh},
	}}
	sw := &Sweeper{
		Docs:    sweepDocs{have: map[string]struct{}{"live": {}}},
		Images:  sweepImages{have: map[string]struct{}{"img-live": {}}},
		Objects: os, Grace: time.Hour, Now: func() time.Time { return now },
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	res, err := sw.Sweep(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"u/conversations/c1/dead/a.txt": true, "u/conversations/c1/dead/parsed.md": true, "u/images/img-dead.png": true}
	if res.OrphanObjects != 3 || len(os.deleted) != 3 {
		t.Fatalf("res=%+v deleted=%v", res, os.deleted)
	}
	for _, k := range os.deleted {
		if !want[k] {
			t.Fatalf("unexpected delete %q", k)
		}
	}
	// Without an image store, image objects are never touched.
	os2 := &sweepObjects{objs: []storage.ObjectInfo{{Key: "u/images/x.png", LastModified: old}}}
	sw2 := &Sweeper{Docs: sweepDocs{}, Objects: os2, Grace: time.Hour, Now: func() time.Time { return now }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if _, err := sw2.Sweep(context.Background()); err != nil || len(os2.deleted) != 0 {
		t.Fatalf("image object deleted without image store: %v %v", err, os2.deleted)
	}
}

func TestDocIDFromKey(t *testing.T) {
	for key, want := range map[string]string{"u/documents/d1/f.txt": "d1", "u/projects/p/d2/f.txt": "d2", "u/conversations/c/d3/f.txt": "d3"} {
		if got, ok := DocIDFromKey(key); !ok || got != want {
			t.Fatalf("%s: %q %v", key, got, ok)
		}
	}
	if _, ok := DocIDFromKey("x.txt"); ok {
		t.Fatal("non-document key")
	}
}

type progressQueue struct {
	fakeQueue
	pcts []int
}

func (q *progressQueue) SetProgress(_ context.Context, id string, attempt, pct int) error {
	q.pcts = append(q.pcts, pct)
	return nil
}

type progressIndexer struct{ steps []int }

func (p progressIndexer) IngestStored(ctx context.Context, _, _, _, _, mime string) (int, rag.EmbedUsage, error) {
	for _, s := range p.steps {
		rag.ReportProgress(ctx, s)
	}
	return 1, rag.EmbedUsage{STTSeconds: 12, STTModel: "m"}, nil
}

func TestWorkerRecordsMediaProgressAndBillsSTT(t *testing.T) {
	q := &progressQueue{fakeQueue: fakeQueue{next: &storage.Document{ID: "d", Attempts: 1, Mime: "audio/mpeg"}}}
	var billed float64
	w := newW(q, progressIndexer{steps: []int{25, 100}}, func(_ context.Context, _ storage.Document, u rag.EmbedUsage) { billed = u.STTSeconds })
	if ok, _ := w.ProcessOne(context.Background()); !ok {
		t.Fatal("expected a claim")
	}
	if len(q.pcts) != 2 || q.pcts[0] != 25 || q.pcts[1] != 100 {
		t.Fatalf("progress: %v", q.pcts)
	}
	if billed != 12 {
		t.Fatalf("stt seconds must reach the ledger even with no tokens: %v", billed)
	}

	q2 := &progressQueue{fakeQueue: fakeQueue{next: &storage.Document{ID: "d", Attempts: 1, Mime: "application/pdf"}}}
	w2 := newW(q2, progressIndexer{steps: []int{50}}, nil)
	_, _ = w2.ProcessOne(context.Background())
	if len(q2.pcts) != 0 {
		t.Fatalf("non-media documents must not write progress: %v", q2.pcts)
	}
}

type sweepAudio struct{ keys []string }

func (a sweepAudio) ExpireUnattached(context.Context, time.Time) ([]string, error) {
	return a.keys, nil
}

func TestSweepExpiresUnsentClips(t *testing.T) {
	os := &sweepObjects{}
	sw := &Sweeper{Docs: sweepDocs{}, Objects: os, Audio: sweepAudio{keys: []string{"u/audio/a.webm", "u/audio/b.webm"}}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	res, err := sw.Sweep(context.Background())
	if err != nil || res.ExpiredClips != 2 || len(os.deleted) != 2 {
		t.Fatalf("%+v %v %v", res, err, os.deleted)
	}
}

// M8: a parser panic is converted to a permanent failure — the document
// fails without a retry and the worker lives on.
func TestWorkerRecoversParserPanic(t *testing.T) {
	q := &fakeQueue{next: &storage.Document{ID: "d", Attempts: 1}}
	idx := panicIndexer{}
	_, _ = newW(q, idx, nil).ProcessOne(context.Background())
	if len(q.failed) != 1 || q.failed[0].retryAt != nil {
		t.Fatalf("panic must fail permanently without retry, got %+v", q.failed)
	}
	if !strings.Contains(q.failed[0].msg, "ingest panic") {
		t.Fatalf("failure should carry the panic: %q", q.failed[0].msg)
	}
}

type panicIndexer struct{}

func (panicIndexer) IngestStored(context.Context, string, string, string, string, string) (int, rag.EmbedUsage, error) {
	panic("pdf parser exploded")
}

// M8: usage is billed on a detached context, so a shutdown-cancelled worker
// still records the interrupted attempt's embed/OCR spend.
func TestWorkerBillsUsageOnDetachedContext(t *testing.T) {
	q := &fakeQueue{next: &storage.Document{ID: "d", Attempts: 1}}
	detached := false
	w := newW(q, fakeIndexer{chunks: 1, usage: rag.EmbedUsage{InputTokens: 7}}, func(ctx context.Context, _ storage.Document, _ rag.EmbedUsage) {
		detached = ctx.Err() == nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = w.ProcessOne(ctx)
	if !detached {
		t.Fatal("usage was billed on the cancellable context; spend is lost on shutdown")
	}
}
