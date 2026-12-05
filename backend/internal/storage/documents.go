package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Document status values. A document moves pending → processing → ready,
// or back to pending for a retry, or to failed once its attempts are spent
// or the error is permanent. Only a retry moves failed back to pending.
const (
	DocPending    = "pending"
	DocProcessing = "processing"
	DocReady      = "ready"
	DocFailed     = "failed"
)

// ErrNotRetryable is returned by Retry for a document that is not failed.
var ErrNotRetryable = errors.New("storage: document is not retryable")

// Document is one uploaded file and its ingestion state. The original object
// stays in the object store whatever the status, so re-ingestion never needs a
// re-upload. Attempts counts claims of the current ingestion cycle;
// NextAttemptAt gates a pending document's next claim; LockedAt is set while
// a worker holds the document in processing.
type Document struct {
	ID        string
	UserID    string
	ProjectID *string
	// ConversationID scopes an attachment to one conversation: it is searched
	// only there and removed with it. Never set together with ProjectID.
	ConversationID  *string
	ObjectKey       string
	Filename        string
	Mime            string
	SizeBytes       int64
	Status          string
	Error           string
	ChunkCount      int
	CreatedAt       time.Time
	ContentHash     string
	Attempts        int
	NextAttemptAt   time.Time
	LockedAt        *time.Time
	StatusChangedAt time.Time
	// Progress is 0-100 while a media document is being transcribed.
	Progress int
}

// DocQuota bounds one user's stored documents. Zero means unlimited.
type DocQuota struct {
	MaxCount int
	MaxBytes int64
	// AttachMaxCount/AttachMaxBytes additionally bound the user's
	// conversation-scoped attachments, and apply only to a document that is one.
	AttachMaxCount int
	AttachMaxBytes int64
}

// DocUsage is what a user currently holds, across every status and scope.
type DocUsage struct {
	Count int
	Bytes int64
}

// DuplicateDocumentError reports an upload whose content hash already exists
// in the same scope (the user's library or one project). Existing is always
// the caller's own document.
type DuplicateDocumentError struct{ Existing Document }

func (e *DuplicateDocumentError) Error() string { return "storage: duplicate document" }

// QuotaExceededError reports an upload that would push the user past a quota.
type QuotaExceededError struct {
	Usage DocUsage
	Quota DocQuota
	// Attachments marks the conversation-attachment quota (Usage and Quota
	// then describe attachments only) rather than the overall document quota.
	Attachments bool
}

func (e *QuotaExceededError) Error() string { return "storage: document quota exceeded" }

// DocStats summarizes the queue for operators.
type DocStats struct {
	Counts          map[string]int
	OldestPendingAt *time.Time
}

// DocObjectRef is the slice of a ready row the orphan sweeper compares
// against the object store listing.
type DocObjectRef struct {
	ID              string
	UserID          string
	ObjectKey       string
	StatusChangedAt time.Time
}

type Documents struct{ pool *pgxpool.Pool }

func NewDocuments(pool *pgxpool.Pool) *Documents { return &Documents{pool: pool} }

const documentColumns = `id, user_id::text, object_key, filename, mime, size_bytes, status, COALESCE(error, ''), chunk_count, created_at, project_id::text,
	COALESCE(content_hash, ''), attempts, next_attempt_at, locked_at, status_changed_at, conversation_id::text, progress`

const zeroUUID = `'00000000-0000-0000-0000-000000000000'::uuid`

func scanDocument(row pgx.Row) (Document, error) {
	var d Document
	err := row.Scan(&d.ID, &d.UserID, &d.ObjectKey, &d.Filename, &d.Mime, &d.SizeBytes,
		&d.Status, &d.Error, &d.ChunkCount, &d.CreatedAt, &d.ProjectID,
		&d.ContentHash, &d.Attempts, &d.NextAttemptAt, &d.LockedAt, &d.StatusChangedAt, &d.ConversationID, &d.Progress)
	return d, err
}

func scanDocuments(rows pgx.Rows) ([]Document, error) {
	defer rows.Close()
	var out []Document
	for rows.Next() {
		doc, err := scanDocument(rows)
		if err != nil {
			return nil, fmt.Errorf("scan document: %w", err)
		}
		out = append(out, doc)
	}
	return out, rows.Err()
}

type docQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func insertDocument(ctx context.Context, q docQuerier, doc Document) (Document, error) {
	if doc.ID == "" {
		doc.ID = uuid.NewString()
	}
	// A non-zero NextAttemptAt holds the row back from the ingest worker
	// (see ReleaseHold); zero means claimable immediately.
	var holdUntil any
	if !doc.NextAttemptAt.IsZero() {
		holdUntil = doc.NextAttemptAt
	}
	row := q.QueryRow(ctx,
		`INSERT INTO documents (id, user_id, object_key, filename, mime, size_bytes, project_id, content_hash, conversation_id, next_attempt_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''), $9, COALESCE($10::timestamptz, now()))
		 RETURNING `+documentColumns,
		doc.ID, doc.UserID, doc.ObjectKey, doc.Filename, doc.Mime, doc.SizeBytes, doc.ProjectID, doc.ContentHash, doc.ConversationID, holdUntil)
	return scanDocument(row)
}

// Create inserts a pending document without dedupe or quota checks.
func (d *Documents) Create(ctx context.Context, doc Document) (Document, error) {
	out, err := insertDocument(ctx, d.pool, doc)
	if err != nil {
		return Document{}, fmt.Errorf("create document: %w", err)
	}
	return out, nil
}

// CreateChecked inserts a pending document after enforcing content-hash
// dedupe and the user's quota. Everything runs in one transaction behind a
// per-user advisory lock, so concurrent uploads cannot both slip under a
// quota or both insert the same hash. Duplicates win over quota: re-uploading
// a file you already have never reports a quota error.
func (d *Documents) CreateChecked(ctx context.Context, doc Document, quota DocQuota) (Document, error) {
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return Document{}, fmt.Errorf("create document: %w", err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('docquota:' || $1::text))`, doc.UserID); err != nil {
		return Document{}, fmt.Errorf("create document: lock: %w", err)
	}
	if doc.ContentHash != "" {
		existing, found, err := lookupByHash(ctx, tx, doc.UserID, doc.ProjectID, doc.ConversationID, doc.ContentHash)
		if err != nil {
			return Document{}, err
		}
		if found {
			return Document{}, &DuplicateDocumentError{Existing: existing}
		}
	}
	if quota.MaxCount > 0 || quota.MaxBytes > 0 {
		usage, err := usageOf(ctx, tx, doc.UserID)
		if err != nil {
			return Document{}, err
		}
		if (quota.MaxCount > 0 && usage.Count+1 > quota.MaxCount) ||
			(quota.MaxBytes > 0 && usage.Bytes+doc.SizeBytes > quota.MaxBytes) {
			return Document{}, &QuotaExceededError{Usage: usage, Quota: quota}
		}
	}
	if doc.ConversationID != nil && (quota.AttachMaxCount > 0 || quota.AttachMaxBytes > 0) {
		usage, err := attachmentUsageOf(ctx, tx, doc.UserID)
		if err != nil {
			return Document{}, err
		}
		if (quota.AttachMaxCount > 0 && usage.Count+1 > quota.AttachMaxCount) ||
			(quota.AttachMaxBytes > 0 && usage.Bytes+doc.SizeBytes > quota.AttachMaxBytes) {
			return Document{}, &QuotaExceededError{Usage: usage, Quota: DocQuota{MaxCount: quota.AttachMaxCount, MaxBytes: quota.AttachMaxBytes}, Attachments: true}
		}
	}
	out, err := insertDocument(ctx, tx, doc)
	if err != nil {
		if isDuplicate(err) {
			return Document{}, ErrDuplicate
		}
		return Document{}, fmt.Errorf("create document: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Document{}, fmt.Errorf("create document: commit: %w", err)
	}
	return out, nil
}

func lookupByHash(ctx context.Context, q docQuerier, userID string, projectID, conversationID *string, hash string) (Document, bool, error) {
	row := q.QueryRow(ctx,
		`SELECT `+documentColumns+` FROM documents
		 WHERE user_id = $1 AND COALESCE(project_id, `+zeroUUID+`) = COALESCE($2::uuid, `+zeroUUID+`)
		   AND COALESCE(conversation_id, `+zeroUUID+`) = COALESCE($3::uuid, `+zeroUUID+`) AND content_hash = $4`,
		userID, projectID, conversationID, hash)
	doc, err := scanDocument(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Document{}, false, nil
	}
	if err != nil {
		return Document{}, false, fmt.Errorf("lookup document by hash: %w", err)
	}
	return doc, true, nil
}

func usageOf(ctx context.Context, q docQuerier, userID string) (DocUsage, error) {
	var u DocUsage
	err := q.QueryRow(ctx,
		`SELECT count(*), COALESCE(sum(size_bytes), 0)::bigint FROM documents WHERE user_id = $1`, userID).
		Scan(&u.Count, &u.Bytes)
	if err != nil {
		return DocUsage{}, fmt.Errorf("document usage: %w", err)
	}
	return u, nil
}

func attachmentUsageOf(ctx context.Context, q docQuerier, userID string) (DocUsage, error) {
	var u DocUsage
	err := q.QueryRow(ctx,
		`SELECT count(*), COALESCE(sum(size_bytes), 0)::bigint FROM documents WHERE user_id = $1 AND conversation_id IS NOT NULL`, userID).
		Scan(&u.Count, &u.Bytes)
	if err != nil {
		return DocUsage{}, fmt.Errorf("attachment usage: %w", err)
	}
	return u, nil
}

// AttachmentUsage reports the user's conversation-scoped attachment count and bytes.
func (d *Documents) AttachmentUsage(ctx context.Context, userID string) (DocUsage, error) {
	return attachmentUsageOf(ctx, d.pool, userID)
}

// Usage reports the user's stored document count and bytes.
func (d *Documents) Usage(ctx context.Context, userID string) (DocUsage, error) {
	return usageOf(ctx, d.pool, userID)
}

func (d *Documents) Get(ctx context.Context, id, userID string) (Document, error) {
	row := d.pool.QueryRow(ctx,
		`SELECT `+documentColumns+` FROM documents WHERE id = $1 AND user_id = $2`, id, userID)
	doc, err := scanDocument(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Document{}, ErrNotFound
	}
	if err != nil {
		return Document{}, fmt.Errorf("get document: %w", err)
	}
	return doc, nil
}

// List returns every document of the user, library and projects alike.
func (d *Documents) List(ctx context.Context, userID string) ([]Document, error) {
	rows, err := d.pool.Query(ctx,
		`SELECT `+documentColumns+` FROM documents WHERE user_id = $1 ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("list documents: %w", err)
	}
	return scanDocuments(rows)
}

// ListLibrary returns the user's documents that belong to no project.
func (d *Documents) ListLibrary(ctx context.Context, userID string) ([]Document, error) {
	rows, err := d.pool.Query(ctx,
		`SELECT `+documentColumns+` FROM documents WHERE user_id = $1 AND project_id IS NULL AND conversation_id IS NULL ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("list library documents: %w", err)
	}
	return scanDocuments(rows)
}

func (d *Documents) ListByProject(ctx context.Context, projectID, userID string) ([]Document, error) {
	rows, err := d.pool.Query(ctx,
		`SELECT `+documentColumns+` FROM documents WHERE user_id = $1 AND project_id = $2 ORDER BY created_at DESC`,
		userID, projectID)
	if err != nil {
		return nil, fmt.Errorf("list project documents: %w", err)
	}
	return scanDocuments(rows)
}

func (d *Documents) readyIDs(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := d.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list document ids: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan document id: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ReadyIDsByProject lists the IDs of a project's indexed documents. Retrieval
// scoping uses it so a project conversation can never search outside its
// project; non-ready rows have no vectors and are excluded.
func (d *Documents) ReadyIDsByProject(ctx context.Context, projectID, userID string) ([]string, error) {
	return d.readyIDs(ctx,
		`SELECT id FROM documents WHERE user_id = $1 AND project_id = $2 AND status = 'ready' ORDER BY created_at, id`,
		userID, projectID)
}

// ReadyIDsLibrary lists the IDs of the user's indexed documents outside any
// project. A non-project conversation searches only these.
func (d *Documents) ReadyIDsLibrary(ctx context.Context, userID string) ([]string, error) {
	return d.readyIDs(ctx,
		`SELECT id FROM documents WHERE user_id = $1 AND project_id IS NULL AND conversation_id IS NULL AND status = 'ready' ORDER BY created_at, id`,
		userID)
}

// ListByConversation returns the attachments persisted for one conversation.
func (d *Documents) ListByConversation(ctx context.Context, conversationID, userID string) ([]Document, error) {
	rows, err := d.pool.Query(ctx,
		`SELECT `+documentColumns+` FROM documents WHERE user_id = $1 AND conversation_id = $2 ORDER BY created_at DESC`,
		userID, conversationID)
	if err != nil {
		return nil, fmt.Errorf("list conversation documents: %w", err)
	}
	return scanDocuments(rows)
}

// ListConversationAttachmentsByProject returns the attachments of every
// conversation inside a project (rows whose own project_id is NULL), so a
// project delete can purge their stored files before the cascade removes
// the rows.
func (d *Documents) ListConversationAttachmentsByProject(ctx context.Context, projectID, userID string) ([]Document, error) {
	rows, err := d.pool.Query(ctx,
		`SELECT `+documentColumns+` FROM documents
		 WHERE user_id = $1
		   AND conversation_id IN (SELECT id FROM conversations WHERE user_id = $1 AND project_id = $2)
		 ORDER BY created_at DESC`,
		userID, projectID)
	if err != nil {
		return nil, fmt.Errorf("list project conversation attachments: %w", err)
	}
	return scanDocuments(rows)
}

// ReadyIDsByConversation lists the IDs of a conversation's indexed
// attachments; a chat searches them in addition to its library or project.
func (d *Documents) ReadyIDsByConversation(ctx context.Context, conversationID, userID string) ([]string, error) {
	return d.readyIDs(ctx,
		`SELECT id FROM documents WHERE user_id = $1 AND conversation_id = $2 AND status = 'ready' ORDER BY created_at, id`,
		userID, conversationID)
}

// ClaimNext atomically takes the oldest due pending document, marks it
// processing, stamps the lease and counts the attempt. FOR UPDATE SKIP LOCKED
// keeps concurrent workers on distinct documents; an empty queue returns
// (nil, nil).
func (d *Documents) ClaimNext(ctx context.Context) (*Document, error) {
	row := d.pool.QueryRow(ctx,
		`UPDATE documents SET status = 'processing', locked_at = now(), attempts = attempts + 1, status_changed_at = now(), progress = 0
		 WHERE id = (
		   SELECT id FROM documents
		   WHERE status = 'pending' AND next_attempt_at <= now()
		   ORDER BY next_attempt_at, created_at
		   FOR UPDATE SKIP LOCKED LIMIT 1)
		 RETURNING `+documentColumns)
	doc, err := scanDocument(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claim document: %w", err)
	}
	return &doc, nil
}

// CompleteIngest marks the claimed attempt ready. The attempt fence makes a
// stale worker (one that outlived its lease and was requeued) a no-op: it
// reports false instead of overwriting a newer attempt or a deleted row.
func (d *Documents) CompleteIngest(ctx context.Context, id string, attempt, chunks int) (bool, error) {
	tag, err := d.pool.Exec(ctx,
		`UPDATE documents SET status = 'ready', error = NULL, chunk_count = $3, locked_at = NULL, status_changed_at = now(), progress = 100
		 WHERE id = $1 AND status = 'processing' AND attempts = $2`,
		id, attempt, chunks)
	if err != nil {
		return false, fmt.Errorf("complete ingest: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// SetProgress records transcription progress (0-100) for the claimed attempt,
// behind the same fence as CompleteIngest.
func (d *Documents) SetProgress(ctx context.Context, id string, attempt, pct int) error {
	pct = min(max(pct, 0), 100)
	_, err := d.pool.Exec(ctx,
		`UPDATE documents SET progress = $3 WHERE id = $1 AND status = 'processing' AND attempts = $2`,
		id, attempt, pct)
	if err != nil {
		return fmt.Errorf("set progress: %w", err)
	}
	return nil
}

// FailIngest records a failed attempt behind the same fence as CompleteIngest.
// A non-nil retryAt requeues the document as pending, due at that time; nil
// makes the failure final.
func (d *Documents) FailIngest(ctx context.Context, id string, attempt int, msg string, retryAt *time.Time) (bool, error) {
	tag, err := d.pool.Exec(ctx,
		`UPDATE documents SET
		   status = CASE WHEN $4::timestamptz IS NULL THEN 'failed' ELSE 'pending' END,
		   next_attempt_at = COALESCE($4::timestamptz, next_attempt_at),
		   error = NULLIF($3, ''), chunk_count = 0, locked_at = NULL, status_changed_at = now()
		 WHERE id = $1 AND status = 'processing' AND attempts = $2`,
		id, attempt, msg, retryAt)
	if err != nil {
		return false, fmt.Errorf("fail ingest: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// DeferIngest requeues the claimed document as pending, due at retryAt,
// behind the same attempt fence as CompleteIngest. The claim's attempts
// increment is rolled back so gating (suspended owner, exhausted budget)
// never burns the retry budget: the document waits out the gate instead of
// failing after MaxAttempts defers. No error is recorded — a deferral is not
// a failure.
func (d *Documents) DeferIngest(ctx context.Context, id string, attempt int, retryAt time.Time) (bool, error) {
	tag, err := d.pool.Exec(ctx,
		`UPDATE documents SET
		   status = 'pending', next_attempt_at = $3::timestamptz, locked_at = NULL,
		   attempts = GREATEST(attempts - 1, 0), status_changed_at = now(), progress = 0, error = NULL
		 WHERE id = $1 AND status = 'processing' AND attempts = $2`,
		id, attempt, retryAt)
	if err != nil {
		return false, fmt.Errorf("defer document: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// ReleaseHold makes a pending document claimable now. Uploads insert the row
// held back (NextAttemptAt in the future) and release it once the original
// is in the object store, so the worker can never claim a row whose bytes
// are not there yet.
func (d *Documents) ReleaseHold(ctx context.Context, id string) error {
	if _, err := d.pool.Exec(ctx,
		`UPDATE documents SET next_attempt_at = now() WHERE id = $1 AND status = 'pending'`, id); err != nil {
		return fmt.Errorf("release document hold: %w", err)
	}
	return nil
}

// Retry restarts a failed document with a fresh attempt budget. Any other
// status is ErrNotRetryable; an unknown or foreign id is ErrNotFound.
func (d *Documents) Retry(ctx context.Context, id, userID string) (Document, error) {
	row := d.pool.QueryRow(ctx,
		`UPDATE documents SET status = 'pending', attempts = 0, next_attempt_at = now(), error = NULL, locked_at = NULL, status_changed_at = now(), progress = 0
		 WHERE id = $1 AND user_id = $2 AND status = 'failed'
		 RETURNING `+documentColumns, id, userID)
	doc, err := scanDocument(row)
	if err == nil {
		return doc, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Document{}, fmt.Errorf("retry document: %w", err)
	}
	if _, gerr := d.Get(ctx, id, userID); gerr != nil {
		return Document{}, gerr
	}
	return Document{}, ErrNotRetryable
}

func (d *Documents) requeue(ctx context.Context, staleSQL string, maxAttempts int, args ...any) (requeued, failed int, err error) {
	args = append([]any{maxAttempts}, args...)
	rows, err := d.pool.Query(ctx,
		`UPDATE documents SET
		   status = CASE WHEN attempts >= $1 THEN 'failed' ELSE 'pending' END,
		   error = CASE WHEN attempts >= $1 THEN 'ingestion was interrupted and ran out of attempts' ELSE error END,
		   next_attempt_at = now(), locked_at = NULL, status_changed_at = now()
		 WHERE status = 'processing'`+staleSQL+`
		 RETURNING status`, args...)
	if err != nil {
		return 0, 0, fmt.Errorf("requeue documents: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		if err := rows.Scan(&st); err != nil {
			return 0, 0, fmt.Errorf("requeue documents: %w", err)
		}
		if st == DocFailed {
			failed++
		} else {
			requeued++
		}
	}
	return requeued, failed, rows.Err()
}

// RecoverProcessing requeues every document left processing by a previous
// run. It assumes a single server instance owns the queue (as the bot runner
// does): another live instance's in-flight documents would be requeued too.
// Documents whose attempts are already spent fail instead, so a file that
// crashes the process cannot loop forever.
func (d *Documents) RecoverProcessing(ctx context.Context, maxAttempts int) (requeued, failed int, err error) {
	return d.requeue(ctx, "", maxAttempts)
}

// ReapStale requeues documents whose processing lease expired, the same way
// RecoverProcessing does but only for rows older than the lease.
func (d *Documents) ReapStale(ctx context.Context, lease time.Duration, maxAttempts int) (requeued, failed int, err error) {
	return d.requeue(ctx, ` AND locked_at < now() - make_interval(secs => $2)`, maxAttempts, lease.Seconds())
}

// SetStatus force-sets a document's status. The ingestion queue uses the
// fenced CompleteIngest/FailIngest instead.
func (d *Documents) SetStatus(ctx context.Context, id, userID, status, errMsg string, chunkCount int) error {
	tag, err := d.pool.Exec(ctx,
		`UPDATE documents SET status = $3, error = NULLIF($4, ''), chunk_count = $5, status_changed_at = now()
		 WHERE id = $1 AND user_id = $2`,
		id, userID, status, errMsg, chunkCount)
	if err != nil {
		return fmt.Errorf("set document status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (d *Documents) Delete(ctx context.Context, id, userID string) error {
	tag, err := d.pool.Exec(ctx,
		`DELETE FROM documents WHERE id = $1 AND user_id = $2`, id, userID)
	if err != nil {
		return fmt.Errorf("delete document: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Stats counts documents per status and finds the oldest pending one.
func (d *Documents) Stats(ctx context.Context) (DocStats, error) {
	st := DocStats{Counts: map[string]int{DocPending: 0, DocProcessing: 0, DocReady: 0, DocFailed: 0}}
	rows, err := d.pool.Query(ctx, `SELECT status, count(*) FROM documents GROUP BY status`)
	if err != nil {
		return DocStats{}, fmt.Errorf("document stats: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			return DocStats{}, fmt.Errorf("document stats: %w", err)
		}
		st.Counts[status] = n
	}
	if err := rows.Err(); err != nil {
		return DocStats{}, err
	}
	rows.Close()
	if err := d.pool.QueryRow(ctx, `SELECT min(next_attempt_at) FROM documents WHERE status = 'pending'`).Scan(&st.OldestPendingAt); err != nil {
		return DocStats{}, fmt.Errorf("document stats: %w", err)
	}
	return st, nil
}

// ListByStatus lists documents of every user in one status (all statuses when
// empty), newest status change first. It exists for operators.
func (d *Documents) ListByStatus(ctx context.Context, status string, limit int) ([]Document, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := d.pool.Query(ctx,
		`SELECT `+documentColumns+` FROM documents WHERE ($1 = '' OR status = $1) ORDER BY status_changed_at DESC, id LIMIT $2`,
		status, limit)
	if err != nil {
		return nil, fmt.Errorf("list documents by status: %w", err)
	}
	return scanDocuments(rows)
}

// ExistingIDs returns which of the given ids have a row, for any user.
// Non-UUID ids are never reported as existing.
func (d *Documents) ExistingIDs(ctx context.Context, ids []string) (map[string]struct{}, error) {
	valid := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, err := uuid.Parse(id); err == nil {
			valid = append(valid, id)
		}
	}
	out := make(map[string]struct{}, len(valid))
	for start := 0; start < len(valid); start += 1000 {
		end := min(start+1000, len(valid))
		rows, err := d.pool.Query(ctx, `SELECT id::text FROM documents WHERE id = ANY($1::uuid[])`, valid[start:end])
		if err != nil {
			return nil, fmt.Errorf("existing document ids: %w", err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, fmt.Errorf("existing document ids: %w", err)
			}
			out[id] = struct{}{}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ListReadyObjectRefs returns every ready row's object key, so the sweeper can
// report indexed documents whose original has gone missing.
func (d *Documents) ListReadyObjectRefs(ctx context.Context) ([]DocObjectRef, error) {
	rows, err := d.pool.Query(ctx,
		`SELECT id::text, user_id::text, object_key, status_changed_at FROM documents WHERE status = 'ready'`)
	if err != nil {
		return nil, fmt.Errorf("list ready object refs: %w", err)
	}
	defer rows.Close()
	var out []DocObjectRef
	for rows.Next() {
		var r DocObjectRef
		if err := rows.Scan(&r.ID, &r.UserID, &r.ObjectKey, &r.StatusChangedAt); err != nil {
			return nil, fmt.Errorf("list ready object refs: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
