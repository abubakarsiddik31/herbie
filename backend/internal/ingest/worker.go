// Package ingest runs the durable document ingestion queue and the orphan
// sweeper. The upload handlers only record a pending row and the original;
// everything slow (extract, embed, index) happens here, with bounded retries.
package ingest

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/rag"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

// Queue is the documents-table slice the worker needs; *storage.Documents
// satisfies it.
type Queue interface {
	ClaimNext(ctx context.Context) (*storage.Document, error)
	CompleteIngest(ctx context.Context, id string, attempt, chunks int) (bool, error)
	FailIngest(ctx context.Context, id string, attempt int, msg string, retryAt *time.Time) (bool, error)
	RecoverProcessing(ctx context.Context, maxAttempts int) (requeued, failed int, err error)
	ReapStale(ctx context.Context, lease time.Duration, maxAttempts int) (requeued, failed int, err error)
}

// ProgressQueue is the optional queue side that records transcription
// progress; *storage.Documents satisfies it.
type ProgressQueue interface {
	SetProgress(ctx context.Context, id string, attempt, pct int) error
}

// Indexer indexes a stored original; *rag.Service satisfies it.
type Indexer interface {
	IngestStored(ctx context.Context, key, userID, documentID, docTitle, mime string) (int, rag.EmbedUsage, error)
}

// UsageFunc records embedding spend for a document. Optional.
type UsageFunc func(ctx context.Context, doc storage.Document, u rag.EmbedUsage)

type Config struct {
	MaxAttempts int           // total tries per ingestion cycle (default 4)
	Workers     int           // concurrent workers (default 2)
	BackoffBase time.Duration // first retry delay, doubled per attempt (default 30s)
	Poll        time.Duration // idle poll interval (default 5s)
	Lease       time.Duration // processing lease before a stuck doc is reaped (default 15m)
}

func (c Config) withDefaults() Config {
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = 4
	}
	if c.Workers <= 0 {
		c.Workers = 2
	}
	if c.BackoffBase <= 0 {
		c.BackoffBase = 30 * time.Second
	}
	if c.Poll <= 0 {
		c.Poll = 5 * time.Second
	}
	if c.Lease <= 0 {
		c.Lease = 15 * time.Minute
	}
	return c
}

const maxBackoff = time.Hour

// Backoff is the delay before retrying after the given (1-based) attempt.
func Backoff(base time.Duration, attempt int) time.Duration {
	d := base
	for i := 1; i < attempt && d < maxBackoff; i++ {
		d *= 2
	}
	return min(d, maxBackoff)
}

type Worker struct {
	q     Queue
	idx   Indexer
	usage UsageFunc
	cfg   Config
	log   *slog.Logger
	wake  chan struct{}
	now   func() time.Time
}

func NewWorker(q Queue, idx Indexer, usage UsageFunc, cfg Config, log *slog.Logger) *Worker {
	return &Worker{q: q, idx: idx, usage: usage, cfg: cfg.withDefaults(), log: log, wake: make(chan struct{}, 1), now: time.Now}
}

// Wake nudges idle workers to poll now (called after an upload or retry).
func (w *Worker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Run recovers documents a previous run left processing, then works the queue
// until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	if rq, f, err := w.q.RecoverProcessing(ctx, w.cfg.MaxAttempts); err != nil {
		w.log.Error("ingest recover", "err", err)
	} else if rq+f > 0 {
		w.log.Info("ingest recovered interrupted documents", "requeued", rq, "failed", f)
	}
	var wg sync.WaitGroup
	for range w.cfg.Workers {
		wg.Add(1)
		go func() { defer wg.Done(); w.loop(ctx) }()
	}
	wg.Add(1)
	go func() { defer wg.Done(); w.reap(ctx) }()
	wg.Wait()
}

func (w *Worker) loop(ctx context.Context) {
	for ctx.Err() == nil {
		claimed, err := w.ProcessOne(ctx)
		if err != nil {
			w.log.Error("ingest claim", "err", err)
		}
		if claimed {
			continue
		}
		select {
		case <-ctx.Done():
		case <-w.wake:
		case <-time.After(w.cfg.Poll):
		}
	}
}

func (w *Worker) reap(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if rq, f, err := w.q.ReapStale(ctx, w.cfg.Lease, w.cfg.MaxAttempts); err != nil {
				w.log.Error("ingest reap", "err", err)
			} else if rq+f > 0 {
				w.log.Warn("ingest reaped stale documents", "requeued", rq, "failed", f)
			}
		}
	}
}

// ProcessOne claims and processes at most one due document. It reports
// whether a document was claimed.
func (w *Worker) ProcessOne(ctx context.Context) (bool, error) {
	doc, err := w.q.ClaimNext(ctx)
	if err != nil || doc == nil {
		return false, err
	}
	w.process(ctx, doc)
	return true, nil
}

// process ingests one claimed document. A panic in a parser (pdf/docx/xlsx)
// is converted to a permanent failure: without the recover, a poison file
// takes down the whole API process — and after recovery it would do so again
// for every retry (M8).
func (w *Worker) process(ctx context.Context, doc *storage.Document) {
	ictx := ctx
	if pq, ok := w.q.(ProgressQueue); ok && rag.IsMediaMime(doc.Mime) {
		ictx = rag.WithProgress(ctx, func(pct int) {
			pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if err := pq.SetProgress(pctx, doc.ID, doc.Attempts, pct); err != nil {
				w.log.Warn("ingest progress", "document", doc.ID, "err", err)
			}
		})
	}
	var (
		chunks int
		usage  rag.EmbedUsage
		ierr   error
	)
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				w.log.Error("ingest panic", "document", doc.ID, "attempt", doc.Attempts, "panic", rec)
				ierr = rag.Permanent(fmt.Errorf("ingest panic: %v", rec))
			}
		}()
		chunks, usage, ierr = w.idx.IngestStored(ictx, doc.ObjectKey, doc.UserID, doc.ID, doc.Filename, doc.Mime)
	}()
	// Finish (and record spend) with a context that survives shutdown so a
	// claimed document is never left to wait for the lease, and the
	// interrupted attempt's embed/OCR cost still lands in the ledger (M8).
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if w.usage != nil && (usage.InputTokens > 0 || usage.OCRIn > 0 || usage.OCROut > 0 || usage.STTSeconds > 0) {
		w.usage(fctx, *doc, usage)
	}
	if ierr == nil {
		if _, err := w.q.CompleteIngest(fctx, doc.ID, doc.Attempts, chunks); err != nil {
			w.log.Error("ingest complete", "document", doc.ID, "err", err)
		}
		return
	}
	var retryAt *time.Time
	if !rag.IsPermanent(ierr) && doc.Attempts < w.cfg.MaxAttempts {
		t := w.now().Add(Backoff(w.cfg.BackoffBase, doc.Attempts))
		retryAt = &t
	}
	w.log.Warn("ingest failed", "document", doc.ID, "attempt", doc.Attempts, "willRetry", retryAt != nil, "err", ierr)
	if _, err := w.q.FailIngest(fctx, doc.ID, doc.Attempts, ierr.Error(), retryAt); err != nil {
		w.log.Error("ingest fail-record", "document", doc.ID, "err", err)
	}
}
