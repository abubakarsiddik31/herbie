package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/abubakarsiddik31/golem-chatbot/internal/rag"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

// DocStore is the documents-table slice the handlers need; *storage.Documents
// satisfies it.
type DocStore interface {
	CreateChecked(ctx context.Context, d storage.Document, q storage.DocQuota) (storage.Document, error)
	ReleaseHold(ctx context.Context, id string) error
	Retry(ctx context.Context, id, userID string) (storage.Document, error)
	ListLibrary(ctx context.Context, userID string) ([]storage.Document, error)
	ReadyIDsLibrary(ctx context.Context, userID string) ([]string, error)
	Get(ctx context.Context, id, userID string) (storage.Document, error)
	List(ctx context.Context, userID string) ([]storage.Document, error)
	ListByProject(ctx context.Context, projectID, userID string) ([]storage.Document, error)
	ReadyIDsByProject(ctx context.Context, projectID, userID string) ([]string, error)
	ListByConversation(ctx context.Context, conversationID, userID string) ([]storage.Document, error)
	ListConversationAttachmentsByProject(ctx context.Context, projectID, userID string) ([]storage.Document, error)
	ReadyIDsByConversation(ctx context.Context, conversationID, userID string) ([]string, error)
	Delete(ctx context.Context, id, userID string) error
}

// RagRunner is the ingestion entry point; *rag.Service satisfies it.
// Nil ServerDeps fields of this shape mean RAG is disabled.
type RagRunner interface {
	Ingest(ctx context.Context, userID, documentID, docTitle, mime string, content []byte, contentType string) (int, rag.EmbedUsage, error)
	IngestWithKey(ctx context.Context, key, userID, documentID, docTitle, mime string, content []byte, contentType string) (int, rag.EmbedUsage, error)
}

// allowedUploadTypes maps the filename extension to the extraction mime.
var allowedUploadTypes = map[string]string{
	".txt":      "text/plain",
	".md":       "text/markdown",
	".markdown": "text/markdown",
	".pdf":      "application/pdf",
	".docx":     "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xlsx":     "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".pptx":     "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".csv":      "text/csv",
	".tsv":      "text/tab-separated-values",
	".json":     "application/json",
	".yaml":     "application/x-yaml",
	".yml":      "application/x-yaml",
	".xml":      "application/xml",
	".html":     "text/html",
	".py":       "text/x-python",
	".js":       "text/javascript",
	".ts":       "text/typescript",
	".tsx":      "text/typescript-jsx",
	".jsx":      "text/javascript-jsx",
	".go":       "text/x-go",
	".rs":       "text/x-rust",
	".sh":       "text/x-shellscript",
	".sql":      "text/x-sql",
}

type documentJSON struct {
	ID             string `json:"id"`
	ProjectID      string `json:"projectId,omitempty"`
	ConversationID string `json:"conversationId,omitempty"`
	Attempts       int    `json:"attempts"`
	Filename       string `json:"filename"`
	Mime           string `json:"mime"`
	SizeBytes      int64  `json:"sizeBytes"`
	Status         string `json:"status"`
	Error          string `json:"error,omitempty"`
	ChunkCount     int    `json:"chunkCount"`
	// Progress is the 0-100 transcription progress of a media document.
	Progress  int    `json:"progress,omitempty"`
	CreatedAt string `json:"createdAt"`
}

func documentToJSON(d storage.Document) documentJSON {
	pid := ""
	if d.ProjectID != nil {
		pid = *d.ProjectID
	}
	cid := ""
	if d.ConversationID != nil {
		cid = *d.ConversationID
	}
	return documentJSON{
		ProjectID: pid, ConversationID: cid, Attempts: d.Attempts,
		ID: d.ID, Filename: d.Filename, Mime: d.Mime, SizeBytes: d.SizeBytes,
		Status: d.Status, Error: d.Error, ChunkCount: d.ChunkCount, Progress: progressOf(d), CreatedAt: d.CreatedAt.UTC().Format(timeRFC3339),
	}
}

// progressOf exposes transcription progress only while a media document is
// being processed.
func progressOf(d storage.Document) int {
	if d.Status == storage.DocProcessing && rag.IsMediaMime(d.Mime) {
		return d.Progress
	}
	return 0
}

// ragDisabled reports whether the retrieval stack (and with it the
// documents API) is switched off.
func (s *Server) ragDisabled() bool { return s.deps.RAG == nil || s.deps.Docs == nil }

func (s *Server) handleUploadDocument(w http.ResponseWriter, r *http.Request) {
	if s.ragDisabled() {
		writeError(w, http.StatusServiceUnavailable, "rag_disabled", "document upload requires RAG_ENABLED=true and the rag compose profile")
		return
	}
	userID, ok := userIDFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing bearer token")
		return
	}
	// Indexing spends OCR/embedding tokens, so a suspended or capped account
	// cannot grow its corpus (same gate as attachments).
	if d := s.budgetDenialFor(r.Context(), userID); d != nil {
		writeBudgetDenial(w, d)
		return
	}
	// Cap the whole body before parsing: an uncapped multipart spills
	// multi-GB bodies into temp files before the size check ever runs.
	maxBytes := s.deps.Cfg.RAG.MaxUploadBytes
	if maxBytes <= 0 {
		maxBytes = 20 << 20
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.uploadBodyCap(maxBytes)+(1<<20)) // headroom for multipart framing
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, "too_large", "upload exceeds the size cap")
			return
		}
		writeError(w, http.StatusBadRequest, "bad_request", "multipart form required")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", `multipart field "file" required`)
		return
	}
	defer file.Close()

	ext := strings.ToLower(filepath.Ext(header.Filename))
	max := s.deps.Cfg.RAG.MaxUploadBytes
	if max <= 0 {
		max = 20 << 20
	}
	mime, ok := allowedUploadTypes[ext]
	if !ok {
		mm, isMedia, refusal := s.mediaUploadType(ext)
		switch {
		case refusal != "":
			writeError(w, http.StatusUnprocessableEntity, "transcription_disabled", refusal)
			return
		case isMedia:
			mime, max = mm, s.mediaMaxBytes()
		default:
			writeError(w, http.StatusUnsupportedMediaType, "unsupported_type", "allowed types: pdf, docx, xlsx, pptx, txt, md, csv, tsv, json, code files, audio and video")
			return
		}
	}
	content, err := io.ReadAll(io.LimitReader(file, max+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "could not read upload")
		return
	}
	if int64(len(content)) > max {
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "upload exceeds the size cap")
		return
	}

	docID := uuid.NewString()
	objectKey := rag.DocumentObjectKey(userID, docID, header.Filename)
	s.queueUpload(w, r, storage.Document{
		ID: docID, UserID: userID, ObjectKey: objectKey,
		Filename: header.Filename, Mime: mime,
	}, content)
}

// uploadHoldGrace bounds how long a fresh upload's row stays unclaimable
// while its original is being stored.
const uploadHoldGrace = 10 * time.Minute

// errStoreOriginal marks a failure to put the original into the object store.
var errStoreOriginal = errors.New("store original")

// storeDocument is the shared core of every ingestion entry point (uploads and
// connector imports): dedupe and quota check in one transaction, the original
// into the object store, then a pending row for the queue worker.
func (s *Server) storeDocument(ctx context.Context, doc storage.Document, content []byte) (storage.Document, error) {
	if s.deps.Objects == nil {
		return storage.Document{}, errors.New("object storage is not configured")
	}
	sum := sha256.Sum256(content)
	doc.ContentHash = hex.EncodeToString(sum[:])
	doc.SizeBytes = int64(len(content))
	doc.Status = storage.DocPending
	// The row is inserted held back from the ingest worker and released only
	// once the original is stored, so a worker poll landing mid-Put can't
	// claim it and fail the document permanently as "original missing".
	doc.NextAttemptAt = time.Now().Add(uploadHoldGrace)
	rc := s.deps.Cfg.RAG
	created, err := s.deps.Docs.CreateChecked(ctx, doc, storage.DocQuota{
		MaxCount: rc.MaxDocsPerUser, MaxBytes: rc.MaxDocBytesPerUser,
		AttachMaxCount: rc.AttachmentMaxPerUser, AttachMaxBytes: rc.AttachmentMaxBytesPerUser,
	})
	if err != nil {
		return storage.Document{}, err
	}
	// Row first (held), original second, release third: if the put fails the
	// row is dropped so no pending document points at nothing. A crash in
	// between leaves a row that becomes claimable after uploadHoldGrace and
	// then fails ("original is missing"), which the user can delete.
	if err := s.deps.Objects.Put(ctx, doc.ObjectKey, doc.Mime, bytes.NewReader(content), int64(len(content))); err != nil {
		s.deps.Log.Error("store original failed", "document", doc.ID, "err", err)
		_ = s.deps.Docs.Delete(context.WithoutCancel(ctx), doc.ID, doc.UserID)
		return storage.Document{}, errStoreOriginal
	}
	if err := s.deps.Docs.ReleaseHold(context.WithoutCancel(ctx), doc.ID); err != nil {
		// Not fatal: the hold lapses on its own after uploadHoldGrace.
		s.deps.Log.Error("release document hold failed", "document", doc.ID, "err", err)
	} else if s.deps.IngestWake != nil {
		s.deps.IngestWake()
	}
	return created, nil
}

// queueUpload is the shared tail of the library and project uploads. The
// client gets 202 and polls the status; nothing slow runs in the request.
func (s *Server) queueUpload(w http.ResponseWriter, r *http.Request, doc storage.Document, content []byte) {
	if s.deps.Objects == nil {
		writeError(w, http.StatusServiceUnavailable, "rag_disabled", "object storage is not configured")
		return
	}
	created, err := s.storeDocument(r.Context(), doc, content)
	var dup *storage.DuplicateDocumentError
	var quota *storage.QuotaExceededError
	switch {
	case errors.As(err, &dup):
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":    map[string]any{"code": "duplicate_document", "message": "this file is already uploaded as " + dup.Existing.Filename},
			"existing": documentToJSON(dup.Existing),
		})
		return
	case errors.Is(err, storage.ErrDuplicate):
		writeError(w, http.StatusConflict, "duplicate_document", "this file is already uploaded")
		return
	case errors.As(err, &quota) && quota.Attachments:
		writeError(w, http.StatusForbidden, "quota_exceeded", fmt.Sprintf(
			"attachment quota reached (%d of %s files, %s of %s used)", quota.Usage.Count, limitStr(int64(quota.Quota.MaxCount)),
			bytesStr(quota.Usage.Bytes), limitBytesStr(quota.Quota.MaxBytes)))
		return
	case errors.As(err, &quota):
		writeError(w, http.StatusForbidden, "quota_exceeded", fmt.Sprintf(
			"document quota reached (%d of %s files, %s of %s used)", quota.Usage.Count, limitStr(int64(quota.Quota.MaxCount)),
			bytesStr(quota.Usage.Bytes), limitBytesStr(quota.Quota.MaxBytes)))
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal", "could not store document")
		return
	}
	writeJSON(w, http.StatusAccepted, documentToJSON(created))
}

func limitStr(n int64) string {
	if n <= 0 {
		return "unlimited"
	}
	return strconv.FormatInt(n, 10)
}

func limitBytesStr(n int64) string {
	if n <= 0 {
		return "unlimited"
	}
	return bytesStr(n)
}

func bytesStr(n int64) string { return strconv.FormatInt(n>>20, 10) + " MB" }

// handleRetryDocument requeues a failed document with a fresh attempt budget.
func (s *Server) handleRetryDocument(w http.ResponseWriter, r *http.Request) {
	if s.ragDisabled() {
		writeError(w, http.StatusServiceUnavailable, "rag_disabled", "documents require RAG_ENABLED=true and the rag compose profile")
		return
	}
	userID, ok := userIDFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing bearer token")
		return
	}
	doc, err := s.deps.Docs.Retry(r.Context(), r.PathValue("id"), userID)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "no such document")
	case errors.Is(err, storage.ErrNotRetryable):
		writeError(w, http.StatusConflict, "not_retryable", "only failed documents can be retried")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal", "could not retry document")
	default:
		if s.deps.IngestWake != nil {
			s.deps.IngestWake()
		}
		writeJSON(w, http.StatusAccepted, documentToJSON(doc))
	}
}

func (s *Server) handleListDocuments(w http.ResponseWriter, r *http.Request) {
	if s.ragDisabled() {
		writeError(w, http.StatusServiceUnavailable, "rag_disabled", "documents require RAG_ENABLED=true and the rag compose profile")
		return
	}
	userID, ok := userIDFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing bearer token")
		return
	}
	// The library lists only documents outside projects; project files
	// live under /api/projects/{id}/files.
	docs, err := s.deps.Docs.ListLibrary(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not list documents")
		return
	}
	out := make([]documentJSON, 0, len(docs))
	for _, d := range docs {
		out = append(out, documentToJSON(d))
	}
	writeJSON(w, http.StatusOK, map[string]any{"documents": out})
}

func (s *Server) handleDeleteDocument(w http.ResponseWriter, r *http.Request) {
	if s.ragDisabled() {
		writeError(w, http.StatusServiceUnavailable, "rag_disabled", "documents require RAG_ENABLED=true and the rag compose profile")
		return
	}
	userID, ok := userIDFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing bearer token")
		return
	}
	docID := r.PathValue("id")
	doc, err := s.deps.Docs.Get(r.Context(), docID, userID)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "no such document")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load document")
		return
	}
	if err := s.removeDocument(r.Context(), doc); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not delete document")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// removeDocument deletes a document's derived data (vectors, parsed and
// original objects) best-effort, then its row; the row is removed either way
// so the document disappears from the UI.
func (s *Server) removeDocument(ctx context.Context, doc storage.Document) error {
	if s.deps.Vectors != nil {
		if err := s.deps.Vectors.DeleteDocument(ctx, doc.ID); err != nil {
			s.deps.Log.Error("weaviate delete failed", "document", doc.ID, "err", err)
		}
	}
	if s.deps.Objects != nil {
		if err := s.deps.Objects.Delete(ctx, doc.ObjectKey); err != nil {
			s.deps.Log.Error("object delete failed", "key", doc.ObjectKey, "err", err)
		}
		_ = s.deps.Objects.Delete(ctx, rag.ParsedObjectKey(doc.ObjectKey))
	}
	return s.deps.Docs.Delete(ctx, doc.ID, doc.UserID)
}

func (s *Server) handleGetDocumentContent(w http.ResponseWriter, r *http.Request) {
	if s.ragDisabled() {
		writeError(w, http.StatusServiceUnavailable, "rag_disabled", "documents require RAG_ENABLED=true and the rag compose profile")
		return
	}
	userID, ok := userIDFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing bearer token")
		return
	}
	docID := r.PathValue("id")
	doc, err := s.deps.Docs.Get(r.Context(), docID, userID)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "document not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load document")
		return
	}

	var text string
	if s.deps.Objects != nil && doc.ObjectKey != "" {
		// 1. Check MinIO bucket for cached parsed markdown in the same document/project folder
		parsedKey := rag.ParsedObjectKey(doc.ObjectKey)
		if obj, err := s.deps.Objects.Get(r.Context(), parsedKey); err == nil && obj != nil {
			b, readErr := io.ReadAll(obj)
			_ = obj.Close()
			if readErr == nil && len(b) > 0 {
				text = string(b)
			}
		}

		// 2. If not yet in MinIO, extract from original file and save parsed.md to MinIO in the same folder
		if text == "" {
			obj, err := s.deps.Objects.Get(r.Context(), doc.ObjectKey)
			if err == nil && obj != nil {
				defer obj.Close()
				extracted, err := rag.ExtractTextWithFilename(doc.Mime, doc.Filename, obj)
				if err == nil && extracted != "" {
					text = extracted
					_ = s.deps.Objects.Put(r.Context(), parsedKey, "text/markdown", strings.NewReader(text), int64(len(text)))
				}
			}
		}
	}

	if text == "" && s.deps.Vectors != nil && doc.ChunkCount > 0 {
		chunks, err := s.deps.Vectors.ExpandRange(r.Context(), userID, docID, 0, doc.ChunkCount)
		if err == nil && len(chunks) > 0 {
			sort.Slice(chunks, func(i, j int) bool {
				return chunks[i].Index < chunks[j].Index
			})
			var sb strings.Builder
			for i, c := range chunks {
				if i > 0 {
					sb.WriteString("\n\n")
				}
				sb.WriteString(c.Content)
			}
			text = sb.String()
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id":         doc.ID,
		"filename":   doc.Filename,
		"mime":       doc.Mime,
		"sizeBytes":  doc.SizeBytes,
		"status":     doc.Status,
		"error":      doc.Error,
		"chunkCount": doc.ChunkCount,
		"createdAt":  doc.CreatedAt.UTC().Format(timeRFC3339),
		"text":       text,
	})
}

// handleGetDocumentPage serves the text of one page of a paged document so a
// citation can show what it points at. It reads the per-page cache written at
// ingest (which holds OCR'd text); documents ingested before that cache existed
// fall back to re-reading the text layer of the original.
func (s *Server) handleGetDocumentPage(w http.ResponseWriter, r *http.Request) {
	if s.ragDisabled() {
		writeError(w, http.StatusServiceUnavailable, "rag_disabled", "documents require RAG_ENABLED=true and the rag compose profile")
		return
	}
	userID, ok := userIDFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing bearer token")
		return
	}
	n, err := strconv.Atoi(r.PathValue("page"))
	if err != nil || n < 1 {
		writeError(w, http.StatusBadRequest, "bad_request", "page must be a positive integer")
		return
	}
	doc, err := s.deps.Docs.Get(r.Context(), r.PathValue("id"), userID)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "document not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load document")
		return
	}
	if s.deps.Objects == nil || doc.ObjectKey == "" {
		writeError(w, http.StatusNotFound, "not_found", "page not found")
		return
	}

	var pages []rag.PageText
	if obj, err := s.deps.Objects.Get(r.Context(), rag.PagesObjectKey(doc.ObjectKey)); err == nil && obj != nil {
		b, readErr := io.ReadAll(obj)
		_ = obj.Close()
		if readErr == nil {
			_ = json.Unmarshal(b, &pages)
		}
	}
	if len(pages) == 0 {
		if obj, err := s.deps.Objects.Get(r.Context(), doc.ObjectKey); err == nil && obj != nil {
			secs, _, exErr := rag.ExtractSectionsOCR(doc.Mime, doc.Filename, obj, nil)
			_ = obj.Close()
			if exErr == nil {
				pages = rag.BuildPages(secs)
			}
		}
	}
	page, found := rag.FindPage(pages, n)
	if !found {
		writeError(w, http.StatusNotFound, "not_found", "page not found")
		return
	}
	pageCount := 0
	for _, p := range pages {
		pageCount = max(pageCount, p.Page)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"documentId": doc.ID,
		"filename":   doc.Filename,
		"page":       page.Page,
		"pageCount":  pageCount,
		"text":       page.Text,
		"ocr":        page.OCR,
	})
}

func (s *Server) handleExtractText(w http.ResponseWriter, r *http.Request) {
	// The form cap is 10 MiB; give the multipart framing headroom so an
	// oversized body is refused up front instead of spilling to temp files.
	r.Body = http.MaxBytesReader(w, r.Body, (11 << 20))
	if err := r.ParseMultipartForm(10 << 20); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, "too_large", "file exceeds the 10 MiB extract limit")
			return
		}
		writeError(w, http.StatusBadRequest, "bad_request", "file too large or invalid multipart form")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "missing file")
		return
	}
	defer file.Close()

	ext := strings.ToLower(filepath.Ext(header.Filename))
	mime := allowedUploadTypes[ext]
	if mime == "" {
		mime = "text/plain"
	}
	text, err := rag.ExtractTextWithFilename(mime, header.Filename, file)
	if err != nil {
		writeError(w, http.StatusBadRequest, "extract_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"filename": header.Filename,
		"text":     text,
		"size":     header.Size,
	})
}
