package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/google/uuid"

	"github.com/abubakarsiddik31/golem-chatbot/internal/rag"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

// attachmentImageTypes maps image extensions to their mime. Images are only
// accepted when an OCR model is configured, since indexing one means
// transcribing it.
var attachmentImageTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif",
}

// handleUploadAttachment persists a chat attachment as a document and queues
// it for ingestion, so it stays retrievable in later turns instead of living
// only in one message. The scope form field picks where it lands: "auto"
// (default) is the conversation's project when it has one and the
// conversation itself otherwise; "conversation" keeps it private to the
// chat; "library" adds it to the user's library (not for project chats).
func (s *Server) handleUploadAttachment(w http.ResponseWriter, r *http.Request) {
	if s.ragDisabled() {
		writeError(w, http.StatusServiceUnavailable, "rag_disabled", "attachments require RAG_ENABLED=true and the rag compose profile")
		return
	}
	userID, ok := userIDFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing bearer token")
		return
	}
	// Indexing spends embedding/OCR tokens, so a suspended or capped account
	// cannot grow its corpus.
	if d := s.budgetDenialFor(r.Context(), userID); d != nil {
		writeBudgetDenial(w, d)
		return
	}
	conv, err := s.deps.Convos.ByID(r.Context(), r.PathValue("id"), userID)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "conversation not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load conversation")
		return
	}

	max := s.deps.Cfg.RAG.AttachmentMaxBytes
	if max <= 0 {
		max = 50 << 20
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.uploadBodyCap(max)+(1<<20)) // headroom for multipart framing
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "attachment exceeds the size cap")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", `multipart field "file" required`)
		return
	}
	defer file.Close()

	ext := strings.ToLower(filepath.Ext(header.Filename))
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
			if mime, ok = attachmentImageTypes[ext]; !ok {
				writeError(w, http.StatusUnsupportedMediaType, "unsupported_type", "allowed types: pdf, docx, xlsx, pptx, txt, md, csv, tsv, json, images, audio, video, code files")
				return
			}
			if s.deps.Cfg.RAG.OCRModel == "" {
				writeError(w, http.StatusUnprocessableEntity, "ocr_disabled", "indexing images requires OCR_MODEL to be set")
				return
			}
		}
	}
	content, err := io.ReadAll(io.LimitReader(file, max+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "could not read upload")
		return
	}
	if int64(len(content)) > max {
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "attachment exceeds the size cap")
		return
	}

	docID := uuid.NewString()
	doc := storage.Document{ID: docID, UserID: userID, Filename: header.Filename, Mime: mime}
	switch scope := r.FormValue("scope"); scope {
	case "", "auto":
		if conv.ProjectID != nil {
			pid := *conv.ProjectID
			doc.ProjectID = &pid
			doc.ObjectKey = rag.ProjectObjectKey(userID, pid, docID, header.Filename)
		} else {
			cid := conv.ID
			doc.ConversationID = &cid
			doc.ObjectKey = rag.ConversationObjectKey(userID, cid, docID, header.Filename)
		}
	case "conversation":
		cid := conv.ID
		doc.ConversationID = &cid
		doc.ObjectKey = rag.ConversationObjectKey(userID, cid, docID, header.Filename)
	case "library":
		if conv.ProjectID != nil {
			writeError(w, http.StatusBadRequest, "bad_request", `scope "library" is not available in a project chat`)
			return
		}
		doc.ObjectKey = rag.DocumentObjectKey(userID, docID, header.Filename)
	default:
		writeError(w, http.StatusBadRequest, "bad_request", `scope must be "auto", "conversation" or "library"`)
		return
	}
	s.queueUpload(w, r, doc, content)
}

func (s *Server) handleListAttachments(w http.ResponseWriter, r *http.Request) {
	if s.ragDisabled() {
		writeJSON(w, http.StatusOK, map[string]any{"attachments": []documentJSON{}})
		return
	}
	userID, _ := userIDFrom(r.Context())
	convID := r.PathValue("id")
	if _, err := s.deps.Convos.ByID(r.Context(), convID, userID); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "conversation not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not load conversation")
		return
	}
	docs, err := s.deps.Docs.ListByConversation(r.Context(), convID, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not list attachments")
		return
	}
	out := make([]documentJSON, 0, len(docs))
	for _, d := range docs {
		out = append(out, documentToJSON(d))
	}
	writeJSON(w, http.StatusOK, map[string]any{"attachments": out})
}

// purgeConversationDocs removes the derived data (vectors, originals) of a
// conversation's attachments before the conversation row — and with it the
// document rows — is deleted. Best effort: leftovers are orphans, not leaks,
// because retrieval is scoped by document id.
func (s *Server) purgeConversationDocs(ctx context.Context, convID, userID string) {
	if s.ragDisabled() {
		return
	}
	docs, err := s.deps.Docs.ListByConversation(ctx, convID, userID)
	if err != nil {
		s.deps.Log.Error("list conversation attachments failed", "conversation", convID, "err", err)
		return
	}
	for _, d := range docs {
		if s.deps.Vectors != nil {
			if err := s.deps.Vectors.DeleteDocument(ctx, d.ID); err != nil {
				s.deps.Log.Error("weaviate delete failed", "document", d.ID, "err", err)
			}
		}
		if s.deps.Objects != nil {
			_ = s.deps.Objects.Delete(ctx, d.ObjectKey)
			_ = s.deps.Objects.Delete(ctx, rag.ParsedObjectKey(d.ObjectKey))
			_ = s.deps.Objects.Delete(ctx, rag.PagesObjectKey(d.ObjectKey))
		}
	}
}
