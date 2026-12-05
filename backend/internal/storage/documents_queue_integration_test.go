package storage

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"
)

func queueFixture(t *testing.T) (*pgxpool.Pool, *Documents, string) {
	t.Helper()
	pool, _ := newTempTestDatabase(t)
	ctx := context.Background()
	if err := Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	user, err := NewUsers(pool).Create(ctx, "queue@test.dev", "hash")
	if err != nil {
		t.Fatal(err)
	}
	return pool, NewDocuments(pool), user.ID
}

var queueSeq atomic.Int64

func newDoc(userID string, projectID *string, hash string, size int64) Document {
	n := queueSeq.Add(1)
	return Document{
		UserID: userID, ProjectID: projectID, ObjectKey: fmt.Sprintf("%s/documents/%d/a.txt", userID, n),
		Filename: fmt.Sprintf("a-%d.txt", n), Mime: "text/plain", SizeBytes: size, ContentHash: hash,
	}
}

func TestClaimNextConcurrentWorkersGetDistinctDocuments(t *testing.T) {
	pool, repo, userID := queueFixture(t)
	ctx := context.Background()
	const n = 8
	for i := 0; i < n; i++ {
		if _, err := repo.Create(ctx, newDoc(userID, nil, "", 1)); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	got := map[string]int{}
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			doc, err := repo.ClaimNext(ctx)
			if err != nil || doc == nil {
				t.Errorf("claim: %v %v", doc, err)
				return
			}
			if doc.Status != "processing" || doc.Attempts != 1 || doc.LockedAt == nil {
				t.Errorf("claimed row = %+v", doc)
			}
			mu.Lock()
			got[doc.ID]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	if len(got) != n {
		t.Fatalf("workers claimed %d distinct docs, want %d: %v", len(got), n, got)
	}
	if doc, err := repo.ClaimNext(ctx); err != nil || doc != nil {
		t.Fatalf("empty queue claim = %v %v", doc, err)
	}

	future, _ := repo.Create(ctx, newDoc(userID, nil, "", 1))
	if _, err := pool.Exec(ctx, `UPDATE documents SET next_attempt_at = now() + interval '1 hour' WHERE id = $1`, future.ID); err != nil {
		t.Fatal(err)
	}
	if doc, err := repo.ClaimNext(ctx); err != nil || doc != nil {
		t.Fatalf("not-yet-due doc was claimed: %v %v", doc, err)
	}
}

func TestIngestFenceRejectsStaleAttempt(t *testing.T) {
	_, repo, userID := queueFixture(t)
	ctx := context.Background()
	created, _ := repo.Create(ctx, newDoc(userID, nil, "", 1))
	doc, _ := repo.ClaimNext(ctx)
	if doc == nil || doc.ID != created.ID {
		t.Fatalf("claim = %+v", doc)
	}

	if ok, err := repo.CompleteIngest(ctx, doc.ID, doc.Attempts+1, 3); err != nil || ok {
		t.Fatalf("wrong attempt completed: ok=%v err=%v", ok, err)
	}
	retryAt := time.Now().Add(-time.Second)
	if ok, err := repo.FailIngest(ctx, doc.ID, doc.Attempts, "transient", &retryAt); err != nil || !ok {
		t.Fatalf("fail with retry: ok=%v err=%v", ok, err)
	}
	if ok, _ := repo.CompleteIngest(ctx, doc.ID, doc.Attempts, 3); ok {
		t.Fatal("completed a document that is no longer processing")
	}
	got, _ := repo.Get(ctx, doc.ID, userID)
	if got.Status != "pending" || got.Error != "transient" || got.LockedAt != nil {
		t.Fatalf("after retryable failure: %+v", got)
	}

	second, _ := repo.ClaimNext(ctx)
	if second == nil || second.Attempts != 2 {
		t.Fatalf("second claim = %+v", second)
	}
	if ok, _ := repo.CompleteIngest(ctx, doc.ID, 1, 9); ok {
		t.Fatal("zombie attempt 1 overwrote attempt 2")
	}
	if ok, err := repo.CompleteIngest(ctx, doc.ID, 2, 4); err != nil || !ok {
		t.Fatalf("current attempt rejected: ok=%v err=%v", ok, err)
	}
	got, _ = repo.Get(ctx, doc.ID, userID)
	if got.Status != "ready" || got.ChunkCount != 4 || got.Error != "" {
		t.Fatalf("ready row = %+v", got)
	}

	failed, _ := repo.Create(ctx, newDoc(userID, nil, "", 1))
	c, _ := repo.ClaimNext(ctx)
	if c == nil || c.ID != failed.ID {
		t.Fatalf("claim = %+v", c)
	}
	if ok, err := repo.FailIngest(ctx, c.ID, c.Attempts, "permanent", nil); err != nil || !ok {
		t.Fatalf("final fail: ok=%v err=%v", ok, err)
	}
	if got, _ := repo.Get(ctx, c.ID, userID); got.Status != "failed" || got.Error != "permanent" {
		t.Fatalf("failed row = %+v", got)
	}
}

func TestRecoverProcessingAndReapStale(t *testing.T) {
	pool, repo, userID := queueFixture(t)
	ctx := context.Background()
	mk := func(attempts int, lockedAgo time.Duration) string {
		d, err := repo.Create(ctx, newDoc(userID, nil, "", 1))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx,
			`UPDATE documents SET status = 'processing', attempts = $2, locked_at = now() - make_interval(secs => $3) WHERE id = $1`,
			d.ID, attempts, lockedAgo.Seconds()); err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	fresh := mk(1, time.Minute)
	stale := mk(1, time.Hour)
	spent := mk(3, time.Hour)

	requeued, failed, err := repo.ReapStale(ctx, 15*time.Minute, 3)
	if err != nil || requeued != 1 || failed != 1 {
		t.Fatalf("reap = %d requeued, %d failed, err %v", requeued, failed, err)
	}
	status := func(id string) string {
		var st string
		if err := pool.QueryRow(ctx, `SELECT status FROM documents WHERE id = $1`, id).Scan(&st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	if status(fresh) != "processing" || status(stale) != "pending" || status(spent) != "failed" {
		t.Fatalf("after reap: fresh=%s stale=%s spent=%s", status(fresh), status(stale), status(spent))
	}

	requeued, failed, err = repo.RecoverProcessing(ctx, 3)
	if err != nil || requeued != 1 || failed != 0 {
		t.Fatalf("recover = %d requeued, %d failed, err %v", requeued, failed, err)
	}
	if status(fresh) != "pending" {
		t.Fatalf("recover left fresh doc %s", status(fresh))
	}
	claimed, _ := repo.ClaimNext(ctx)
	if claimed == nil {
		t.Fatal("recovered document is not claimable")
	}
}

func TestRetryOnlyFromFailed(t *testing.T) {
	pool, repo, userID := queueFixture(t)
	ctx := context.Background()
	other, err := NewUsers(pool).Create(ctx, "queue-other@test.dev", "hash")
	if err != nil {
		t.Fatal(err)
	}
	d, _ := repo.Create(ctx, newDoc(userID, nil, "", 1))
	if _, err := repo.Retry(ctx, d.ID, userID); !errors.Is(err, ErrNotRetryable) {
		t.Fatalf("retry pending = %v, want ErrNotRetryable", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE documents SET status = 'failed', attempts = 3, error = 'boom' WHERE id = $1`, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Retry(ctx, d.ID, other.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-user retry = %v, want ErrNotFound", err)
	}
	got, err := repo.Retry(ctx, d.ID, userID)
	if err != nil || got.Status != "pending" || got.Attempts != 0 || got.Error != "" {
		t.Fatalf("retry = %+v %v", got, err)
	}
	if _, err := repo.Retry(ctx, d.ID, userID); !errors.Is(err, ErrNotRetryable) {
		t.Fatalf("second retry = %v, want ErrNotRetryable", err)
	}
	if _, err := repo.Retry(ctx, "00000000-0000-0000-0000-0000000000ff", userID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown retry = %v, want ErrNotFound", err)
	}
}

func TestCreateCheckedQuotaRace(t *testing.T) {
	_, repo, userID := queueFixture(t)
	ctx := context.Background()
	const attempts = 12
	var created, over atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := repo.CreateChecked(ctx, newDoc(userID, nil, fmt.Sprintf("hash-%d", i), 10), DocQuota{MaxCount: 3})
			var qe *QuotaExceededError
			switch {
			case err == nil:
				created.Add(1)
			case errors.As(err, &qe):
				over.Add(1)
				if qe.Usage.Count != 3 || qe.Quota.MaxCount != 3 {
					t.Errorf("quota error = %+v", qe)
				}
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if created.Load() != 3 || over.Load() != attempts-3 {
		t.Fatalf("created=%d over=%d, want 3 and %d", created.Load(), over.Load(), attempts-3)
	}
	if u, _ := repo.Usage(ctx, userID); u.Count != 3 || u.Bytes != 30 {
		t.Fatalf("usage = %+v", u)
	}
}

func TestCreateCheckedByteQuota(t *testing.T) {
	_, repo, userID := queueFixture(t)
	ctx := context.Background()
	q := DocQuota{MaxBytes: 100}
	if _, err := repo.CreateChecked(ctx, newDoc(userID, nil, "a", 60), q); err != nil {
		t.Fatal(err)
	}
	var qe *QuotaExceededError
	if _, err := repo.CreateChecked(ctx, newDoc(userID, nil, "b", 41), q); !errors.As(err, &qe) || qe.Usage.Bytes != 60 {
		t.Fatalf("over-bytes = %v", err)
	}
	if _, err := repo.CreateChecked(ctx, newDoc(userID, nil, "c", 40), q); err != nil {
		t.Fatalf("exactly at the cap must fit: %v", err)
	}
	if _, err := repo.CreateChecked(ctx, newDoc(userID, nil, "d", 1), DocQuota{}); err != nil {
		t.Fatalf("zero quota means unlimited: %v", err)
	}
}

func TestCreateCheckedDedupeScope(t *testing.T) {
	pool, repo, userID := queueFixture(t)
	ctx := context.Background()
	other, err := NewUsers(pool).Create(ctx, "queue-dedupe-other@test.dev", "hash")
	if err != nil {
		t.Fatal(err)
	}
	projects := NewProjects(pool)
	p1, _ := projects.Create(ctx, Project{UserID: userID, Name: "P1"})
	p2, _ := projects.Create(ctx, Project{UserID: userID, Name: "P2"})

	first, err := repo.CreateChecked(ctx, newDoc(userID, nil, "same", 5), DocQuota{})
	if err != nil {
		t.Fatal(err)
	}
	var dup *DuplicateDocumentError
	if _, err := repo.CreateChecked(ctx, newDoc(userID, nil, "same", 5), DocQuota{}); !errors.As(err, &dup) || dup.Existing.ID != first.ID {
		t.Fatalf("same library hash = %v", err)
	}
	for name, d := range map[string]Document{
		"project 1":  newDoc(userID, &p1.ID, "same", 5),
		"project 2":  newDoc(userID, &p2.ID, "same", 5),
		"other user": newDoc(other.ID, nil, "same", 5),
	} {
		if _, err := repo.CreateChecked(ctx, d, DocQuota{}); err != nil {
			t.Fatalf("%s: same file in another scope must be allowed: %v", name, err)
		}
	}
	if _, err := repo.CreateChecked(ctx, newDoc(userID, &p1.ID, "same", 5), DocQuota{}); !errors.As(err, &dup) || dup.Existing.ProjectID == nil || *dup.Existing.ProjectID != p1.ID {
		t.Fatalf("same project hash = %v", err)
	}
	if _, err := repo.CreateChecked(ctx, newDoc(userID, nil, "", 5), DocQuota{}); err != nil {
		t.Fatalf("legacy/no-hash rows never dedupe: %v", err)
	}
	if _, err := repo.CreateChecked(ctx, newDoc(userID, nil, "", 5), DocQuota{}); err != nil {
		t.Fatalf("legacy/no-hash rows never dedupe: %v", err)
	}
}

func TestCreateCheckedConcurrentSameHashInsertsOnce(t *testing.T) {
	_, repo, userID := queueFixture(t)
	ctx := context.Background()
	var created, dups atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := repo.CreateChecked(ctx, newDoc(userID, nil, "race", 1), DocQuota{})
			var dup *DuplicateDocumentError
			switch {
			case err == nil:
				created.Add(1)
			case errors.As(err, &dup):
				dups.Add(1)
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()
	if created.Load() != 1 || dups.Load() != 9 {
		t.Fatalf("created=%d dups=%d, want 1 and 9", created.Load(), dups.Load())
	}
}

func TestLibraryScopeAndStats(t *testing.T) {
	pool, repo, userID := queueFixture(t)
	ctx := context.Background()
	p, _ := NewProjects(pool).Create(ctx, Project{UserID: userID, Name: "P"})
	lib, _ := repo.Create(ctx, newDoc(userID, nil, "", 1))
	proj, _ := repo.Create(ctx, newDoc(userID, &p.ID, "", 1))
	for _, id := range []string{lib.ID, proj.ID} {
		if err := setDocStatus(ctx, pool, id, "ready", "", 1); err != nil {
			t.Fatal(err)
		}
	}
	list, err := repo.ListLibrary(ctx, userID)
	if err != nil || len(list) != 1 || list[0].ID != lib.ID {
		t.Fatalf("library list = %v %v", list, err)
	}
	ids, err := repo.ReadyIDsLibrary(ctx, userID)
	if err != nil || len(ids) != 1 || ids[0] != lib.ID {
		t.Fatalf("library ready ids = %v %v", ids, err)
	}
	if all, _ := repo.List(ctx, userID); len(all) != 2 {
		t.Fatalf("List must still include project documents: %v", all)
	}

	pending, _ := repo.Create(ctx, newDoc(userID, nil, "", 1))
	st, err := repo.Stats(ctx)
	if err != nil || st.Counts["ready"] != 2 || st.Counts["pending"] != 1 || st.Counts["failed"] != 0 || st.OldestPendingAt == nil {
		t.Fatalf("stats = %+v %v", st, err)
	}
	failedList, err := repo.ListByStatus(ctx, "failed", 10)
	if err != nil || len(failedList) != 0 {
		t.Fatalf("failed list = %v %v", failedList, err)
	}
	existing, err := repo.ExistingIDs(ctx, []string{pending.ID, "not-a-uuid", "00000000-0000-0000-0000-0000000000aa"})
	if err != nil || len(existing) != 1 {
		t.Fatalf("existing ids = %v %v", existing, err)
	}
	refs, err := repo.ListReadyObjectRefs(ctx)
	if err != nil || len(refs) != 2 {
		t.Fatalf("ready refs = %v %v", refs, err)
	}
}

func TestRagReliabilityMigrationUpDown(t *testing.T) {
	pool, dsn := newTempTestDatabase(t)
	ctx := context.Background()
	if err := Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	db := openGoose(t, dsn)
	defer db.Close()
	const before = int64(20261205090000)
	if err := goose.DownToContext(ctx, db, "migrations", before); err != nil {
		t.Fatalf("down: %v", err)
	}
	var cols int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name='documents' AND column_name='content_hash'`).Scan(&cols); err != nil || cols != 0 {
		t.Fatalf("content_hash after down: %d %v", cols, err)
	}

	var userID string
	if err := pool.QueryRow(ctx, `INSERT INTO users (email, password_hash) VALUES ('mig-docs@test.dev', 'h') RETURNING id`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	for _, st := range []string{"processing", "ready", "failed"} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO documents (user_id, object_key, filename, mime, size_bytes, status) VALUES ($1, $2, 'f', 'text/plain', 1, $3)`,
			userID, userID+"/"+st, st); err != nil {
			t.Fatal(err)
		}
	}

	if err := goose.UpContext(ctx, db, "migrations"); err != nil {
		t.Fatalf("up: %v", err)
	}
	counts := map[string]int{}
	rows, err := pool.Query(ctx, `SELECT status, count(*) FROM documents GROUP BY status`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			t.Fatal(err)
		}
		counts[st] = n
	}
	rows.Close()
	if counts["pending"] != 1 || counts["ready"] != 1 || counts["failed"] != 1 || counts["processing"] != 0 {
		t.Fatalf("status after up = %v", counts)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO documents (user_id, object_key, filename, mime, size_bytes, status) VALUES ($1, 'k', 'f', 'text/plain', 1, 'bogus')`, userID); err == nil {
		t.Fatal("status CHECK did not reject an unknown status")
	}
	for i := 0; i < 2; i++ {
		_, err := pool.Exec(ctx,
			`INSERT INTO documents (user_id, object_key, filename, mime, size_bytes, content_hash) VALUES ($1, $2, 'f', 'text/plain', 1, 'h')`,
			userID, fmt.Sprintf("k%d", i))
		if (i == 0) != (err == nil) {
			t.Fatalf("insert %d with same hash: err=%v", i, err)
		}
	}

	if err := goose.DownToContext(ctx, db, "migrations", before); err != nil {
		t.Fatalf("second down: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM documents WHERE status = 'processing'`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("pending rows must go back to processing: %d %v", n, err)
	}
}

// A held row (upload still storing its original) is not claimable until
// ReleaseHold; claim ignores it meanwhile.
func TestHeldDocumentNotClaimableUntilReleased(t *testing.T) {
	_, repo, userID := queueFixture(t)
	ctx := context.Background()
	d := newDoc(userID, nil, "hold-hash", 10)
	d.NextAttemptAt = time.Now().Add(10 * time.Minute)
	created, err := repo.CreateChecked(ctx, d, DocQuota{})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := repo.ClaimNext(ctx); err != nil || (got != nil && got.ID == created.ID) {
		t.Fatalf("held document was claimed: %v %+v", err, got)
	}
	if err := repo.ReleaseHold(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ { // other tests' pending rows may be claimed first
		got, err := repo.ClaimNext(ctx)
		if err != nil || got == nil {
			t.Fatalf("released document not claimable: %v %+v", err, got)
		}
		if got.ID == created.ID {
			return
		}
	}
	t.Fatal("released document never claimed")
}
