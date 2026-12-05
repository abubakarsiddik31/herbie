package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/imagegen"
	"github.com/abubakarsiddik31/golem-chatbot/internal/rag"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/vault"
	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/tool"
)

// ImageStore is the gallery persistence the image tools and API need.
type ImageStore interface {
	Create(ctx context.Context, g storage.GeneratedImage) (storage.GeneratedImage, error)
	Get(ctx context.Context, id, userID string) (storage.GeneratedImage, error)
	List(ctx context.Context, userID string, f storage.ImageFilter) ([]storage.GeneratedImage, error)
	Delete(ctx context.Context, id, userID string) (storage.GeneratedImage, error)
	ObjectKeys(ctx context.Context, userID, conversationID, projectID string) ([]string, error)
}

var _ ImageStore = (*storage.Images)(nil)

const (
	maxGalleryPrompt  = 4000
	defaultImageBytes = 20 << 20
)

// imageKey is the object-store key of a generated image. The second path
// segment keeps it clear of the document sweeper's layouts.
func imageKey(userID, id, mediaType string) string {
	return userID + "/images/" + id + "." + imagegen.Ext(mediaType)
}

func (s *Server) imageMaxBytes() int64 {
	if n := s.deps.Cfg.Image.MaxBytes; n > 0 {
		return n
	}
	return defaultImageBytes
}

func (s *Server) imageMaxPerCall() int {
	if n := s.deps.Cfg.Image.MaxPerCall; n > 0 {
		return n
	}
	return 1
}

// imagesWired reports whether the gallery has somewhere to keep bytes.
func (s *Server) imagesWired() bool {
	return s.deps.Images != nil && s.deps.Objects != nil && !s.deps.Cfg.Image.Disabled
}

// imageProviders lists the providers the user's effective provider keys
// (environment, admin, BYOK) enable. It is empty when images are unwired, so
// a missing key or object store degrades to "feature off" everywhere.
func (s *Server) imageProviders(ctx context.Context, userID string) []imagegen.Provider {
	if !s.imagesWired() {
		return nil
	}
	keys := s.providerKeysFor(ctx, userID)
	return s.deps.Cfg.Image.Providers(imagegen.Keys{
		OpenAI: keys.OpenAI, OpenAIBaseURL: keys.OpenAIBaseURL,
		Gemini: keys.Gemini, GeminiBaseURL: keys.GeminiBaseURL,
	}, s.deps.ImageHTTP)
}

func providerNames(ps []imagegen.Provider) []string {
	names := make([]string, len(ps))
	for i, p := range ps {
		names[i] = p.Name()
	}
	return names
}

// imageTools registers the image tools when a provider is available.
func (s *Server) imageTools(ctx context.Context, userID string) []tool.Tool[chat.Deps] {
	providers := s.imageProviders(ctx, userID)
	if len(providers) == 0 {
		return nil
	}
	return chat.ImageTools(chat.ImageToolOptions{
		Providers:       providerNames(providers),
		MaxPerCall:      s.imageMaxPerCall(),
		RequireApproval: s.deps.Cfg.Image.RequireApproval,
	})
}

// imageOps builds the run-scoped image backend for one conversation.
func (s *Server) imageOps(userID, convID, projectID string) *chat.ImageOps {
	if !s.imagesWired() {
		return nil
	}
	return &chat.ImageOps{
		Generate: func(ctx context.Context, req chat.ImageRequest) ([]chat.StoredImage, error) {
			return s.generateImages(ctx, userID, convID, projectID, req)
		},
		Load: func(ctx context.Context, id string) (chat.ImageFile, error) {
			return s.loadImage(ctx, userID, id)
		},
		LatestAttachment: func(ctx context.Context) (chat.ImageFile, error) {
			return s.latestAttachment(ctx, userID, convID)
		},
		Audit: func(ctx context.Context, name, input, status, errText string, dur time.Duration) {
			if s.deps.Audits == nil {
				return
			}
			var errPtr *string
			if errText != "" {
				errPtr = &errText
			}
			_ = s.deps.Audits.RecordToolAudit(ctx, storage.ToolAuditLog{
				UserID: userID, CallerType: "chat_agent", CallerID: convID, ToolName: name,
				Action: "execute", InputSummary: input, Status: status, Error: errPtr,
				DurationMs: dur.Milliseconds(), CreatedAt: time.Now(),
			})
		},
	}
}

// loadImage reads one of the user's stored images.
func (s *Server) loadImage(ctx context.Context, userID, id string) (chat.ImageFile, error) {
	if _, err := uuid.Parse(id); err != nil {
		return chat.ImageFile{}, chat.ErrImageNotFound
	}
	g, err := s.deps.Images.Get(ctx, id, userID)
	if errors.Is(err, storage.ErrNotFound) {
		return chat.ImageFile{}, chat.ErrImageNotFound
	}
	if err != nil {
		return chat.ImageFile{}, err
	}
	data, err := s.readImageObject(ctx, g)
	if err != nil {
		return chat.ImageFile{}, err
	}
	return chat.ImageFile{ID: g.ID, Data: data, MediaType: g.MediaType, Prompt: g.Prompt}, nil
}

func (s *Server) readImageObject(ctx context.Context, g storage.GeneratedImage) ([]byte, error) {
	rc, err := s.deps.Objects.Get(ctx, g.ObjectKey)
	if err != nil {
		return nil, fmt.Errorf("read image object: %w", err)
	}
	if rc == nil {
		return nil, fmt.Errorf("read image object: %w", rag.ErrObjectNotFound)
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, s.imageMaxBytes()+1))
	if err != nil {
		return nil, fmt.Errorf("read image object: %w", err)
	}
	return data, nil
}

// latestAttachment returns the most recent image the user attached on the
// conversation's active path.
func (s *Server) latestAttachment(ctx context.Context, userID, convID string) (chat.ImageFile, error) {
	rows, err := s.pathRows(ctx, convID, userID)
	if err != nil {
		return chat.ImageFile{}, err
	}
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].Role != string(model.RoleUser) {
			continue
		}
		var m model.Message
		if json.Unmarshal(rows[i].Data, &m) != nil {
			continue
		}
		for j := len(m.Parts) - 1; j >= 0; j-- {
			if p := m.Parts[j]; p.Kind == model.PartImage && len(p.Data) > 0 {
				return chat.ImageFile{Data: p.Data, MediaType: p.MediaType}, nil
			}
		}
	}
	return chat.ImageFile{}, chat.ErrNoAttachment
}

// imageBudgetBlocked reports whether the user's budget refuses new spend.
func (s *Server) imageBudgetBlocked(ctx context.Context, userID string) bool {
	return s.budgetDenialFor(ctx, userID) != nil
}

// generateImages runs one provider call, stores every result in the object
// store and gallery, and meters the spend. Partial storage failures roll the
// stored objects back so the gallery never holds rows without bytes.
func (s *Server) generateImages(ctx context.Context, userID, convID, projectID string, req chat.ImageRequest) ([]chat.StoredImage, error) {
	if s.imageBudgetBlocked(ctx, userID) {
		return nil, chat.ErrImageBudget
	}
	provider, err := imagegen.Pick(s.imageProviders(ctx, userID), req.Provider)
	if err != nil {
		return nil, err
	}
	count := req.Count
	if count < 1 {
		count = 1
	}
	if max := s.imageMaxPerCall(); count > max {
		count = max
	}
	greq := imagegen.Request{Prompt: req.Prompt, Size: req.Size, Count: count}
	var sourceID *string
	if req.Source != nil {
		if int64(len(req.Source.Data)) > s.imageMaxBytes() {
			return nil, fmt.Errorf("%w: the source image is too large to edit", imagegen.ErrRejected)
		}
		mt, ok := imagegen.SniffMediaType(req.Source.Data)
		if !ok {
			return nil, fmt.Errorf("%w: the source image format is not supported", imagegen.ErrRejected)
		}
		greq.Source = &imagegen.Source{Data: req.Source.Data, MediaType: mt}
		if req.Source.ID != "" {
			id := req.Source.ID
			sourceID = &id
		}
	}

	results, err := provider.Generate(ctx, greq)
	if err != nil {
		return nil, err
	}
	// The provider already charged for every returned image, so meter before
	// storage can fail.
	s.meterImages(ctx, userID, convID, provider, len(results))

	var convPtr, projPtr *string
	if convID != "" {
		convPtr = &convID
	}
	if projectID != "" {
		projPtr = &projectID
	}
	stored := make([]chat.StoredImage, 0, len(results))
	var keys []string
	rollback := func() {
		for _, k := range keys {
			_ = s.deps.Objects.Delete(context.WithoutCancel(ctx), k)
		}
	}
	for _, img := range results {
		if int64(len(img.Data)) > s.imageMaxBytes() {
			continue
		}
		id := uuid.NewString()
		key := imageKey(userID, id, img.MediaType)
		if err := s.deps.Objects.Put(ctx, key, img.MediaType, bytes.NewReader(img.Data), int64(len(img.Data))); err != nil {
			rollback()
			return nil, fmt.Errorf("store image: %w", err)
		}
		keys = append(keys, key)
		row, err := s.deps.Images.Create(ctx, storage.GeneratedImage{
			ID: id, UserID: userID, ConversationID: convPtr, ProjectID: projPtr, SourceImageID: sourceID,
			ObjectKey: key, MediaType: img.MediaType, SizeBytes: int64(len(img.Data)),
			Prompt: req.Prompt, RevisedPrompt: img.RevisedPrompt, Provider: provider.Name(), Model: provider.Model(),
		})
		if err != nil {
			rollback()
			return nil, fmt.Errorf("record image: %w", err)
		}
		stored = append(stored, chat.StoredImage{
			ID: row.ID, MediaType: row.MediaType, Data: img.Data, Prompt: row.Prompt,
			RevisedPrompt: row.RevisedPrompt, Provider: row.Provider, Model: row.Model,
		})
	}
	if len(stored) == 0 {
		return nil, fmt.Errorf("%w: no usable image was returned", imagegen.ErrProvider)
	}
	return stored, nil
}

// meterImages writes the ledger row so image spend counts toward budgets.
// Tokens stay zero (images are priced per image), hence Estimated.
func (s *Server) meterImages(ctx context.Context, userID, convID string, p imagegen.Provider, n int) {
	if s.deps.Usage == nil {
		return
	}
	ev := storage.UsageEvent{
		UserID: userID, Kind: "image", Model: p.Model(), Requests: 1, Estimated: true, CostMicros: p.CostMicros(n),
	}
	if convID != "" {
		ev.ConversationID = &convID
	}
	if err := s.deps.Usage.Add(context.WithoutCancel(ctx), ev); err != nil {
		s.deps.Log.Error("meter image", "err", err, "user_id", userID)
	}
}

type galleryImageDTO struct {
	ID             string `json:"id"`
	ConversationID string `json:"conversationId,omitempty"`
	ProjectID      string `json:"projectId,omitempty"`
	SourceImageID  string `json:"sourceImageId,omitempty"`
	MediaType      string `json:"mediaType"`
	SizeBytes      int64  `json:"sizeBytes"`
	Prompt         string `json:"prompt"`
	RevisedPrompt  string `json:"revisedPrompt,omitempty"`
	Provider       string `json:"provider"`
	Model          string `json:"model"`
	CreatedAt      string `json:"createdAt"`
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func toImageDTO(g storage.GeneratedImage) galleryImageDTO {
	return galleryImageDTO{
		ID: g.ID, ConversationID: derefStr(g.ConversationID), ProjectID: derefStr(g.ProjectID),
		SourceImageID: derefStr(g.SourceImageID), MediaType: g.MediaType, SizeBytes: g.SizeBytes,
		Prompt: g.Prompt, RevisedPrompt: g.RevisedPrompt, Provider: g.Provider, Model: g.Model,
		CreatedAt: g.CreatedAt.UTC().Format(timeRFC3339),
	}
}

func (s *Server) handleImageConfig(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	providers := s.imageProviders(r.Context(), userID)
	type providerDTO struct {
		Name  string `json:"name"`
		Model string `json:"model"`
	}
	out := make([]providerDTO, len(providers))
	for i, p := range providers {
		out[i] = providerDTO{Name: p.Name(), Model: p.Model()}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":         len(providers) > 0,
		"providers":       out,
		"maxPerCall":      s.imageMaxPerCall(),
		"requireApproval": s.deps.Cfg.Image.RequireApproval,
	})
}

func (s *Server) handleListImages(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	if s.deps.Images == nil {
		writeJSON(w, http.StatusOK, map[string]any{"images": []galleryImageDTO{}})
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	f := storage.ImageFilter{
		ConversationID: validUUID(q.Get("conversationId")), ProjectID: validUUID(q.Get("projectId")),
		Before: validUUID(q.Get("before")), Limit: limit,
	}
	if (q.Get("conversationId") != "" && f.ConversationID == "") || (q.Get("projectId") != "" && f.ProjectID == "") ||
		(q.Get("before") != "" && f.Before == "") {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid filter")
		return
	}
	rows, err := s.deps.Images.List(r.Context(), userID, f)
	if err != nil {
		s.deps.Log.Error("list images", "err", err, "user_id", userID)
		writeError(w, http.StatusInternalServerError, "internal", "could not list images")
		return
	}
	out := make([]galleryImageDTO, len(rows))
	for i, g := range rows {
		out[i] = toImageDTO(g)
	}
	writeJSON(w, http.StatusOK, map[string]any{"images": out})
}

// validUUID returns s when it parses as a UUID, else "".
func validUUID(s string) string {
	if _, err := uuid.Parse(s); err != nil {
		return ""
	}
	return s
}

func (s *Server) handleImageContent(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	id := validUUID(r.PathValue("id"))
	if s.deps.Images == nil || s.deps.Objects == nil || id == "" {
		writeError(w, http.StatusNotFound, "not_found", "image not found")
		return
	}
	g, err := s.deps.Images.Get(r.Context(), id, userID)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "image not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load image")
		return
	}
	data, err := s.readImageObject(r.Context(), g)
	if err != nil {
		s.deps.Log.Error("read image", "err", err, "image_id", id)
		writeError(w, http.StatusNotFound, "not_found", "image not found")
		return
	}
	disposition := "inline"
	if r.URL.Query().Get("download") == "1" {
		disposition = "attachment"
	}
	w.Header().Set("Content-Type", g.MediaType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`%s; filename="herbie-%s.%s"`, disposition, g.ID[:8], imagegen.Ext(g.MediaType)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(data)
}

func (s *Server) handleDeleteImage(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	id := validUUID(r.PathValue("id"))
	if s.deps.Images == nil || id == "" {
		writeError(w, http.StatusNotFound, "not_found", "image not found")
		return
	}
	g, err := s.deps.Images.Delete(r.Context(), id, userID)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "image not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not delete image")
		return
	}
	if s.deps.Objects != nil {
		if err := s.deps.Objects.Delete(r.Context(), g.ObjectKey); err != nil {
			s.deps.Log.Warn("delete image object", "err", err, "key", g.ObjectKey)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

type generateImageRequest struct {
	Prompt         string `json:"prompt"`
	Provider       string `json:"provider"`
	Size           string `json:"size"`
	Count          int    `json:"count"`
	SourceImageID  string `json:"sourceImageId"`
	ConversationID string `json:"conversationId"`
}

// handleGenerateImage serves the gallery's own create/edit box. The caller
// asked for the image directly, so no approval step applies; the budget gate
// and ledger still do.
func (s *Server) handleGenerateImage(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	if len(s.imageProviders(r.Context(), userID)) == 0 {
		writeError(w, http.StatusServiceUnavailable, "images_unavailable", "image generation is not configured")
		return
	}
	var req generateImageRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request body")
		return
	}
	prompt := strings.TrimSpace(vault.RedactSecrets(storage.SanitizeText(req.Prompt), nil))
	if prompt == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "prompt is required")
		return
	}
	if utf8.RuneCountInString(prompt) > maxGalleryPrompt {
		writeError(w, http.StatusBadRequest, "bad_request", "prompt is too long")
		return
	}
	var convID, projectID string
	if req.ConversationID != "" {
		conv, err := s.deps.Convos.ByID(r.Context(), req.ConversationID, userID)
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "conversation not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not load conversation")
			return
		}
		convID, projectID = conv.ID, projectScope(conv)
	}
	if d := s.budgetDenialFor(r.Context(), userID); d != nil {
		writeBudgetDenial(w, d)
		return
	}
	greq := chat.ImageRequest{Prompt: prompt, Size: req.Size, Provider: req.Provider, Count: req.Count}
	if req.SourceImageID != "" {
		src, err := s.loadImage(r.Context(), userID, req.SourceImageID)
		if errors.Is(err, chat.ErrImageNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "source image not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not load source image")
			return
		}
		greq.Source = &src
	}
	images, err := s.generateImages(r.Context(), userID, convID, projectID, greq)
	if err != nil {
		s.deps.Log.Error("generate image", "err", vault.RedactSecrets(err.Error(), nil), "user_id", userID)
		switch {
		case errors.Is(err, imagegen.ErrUnavailable):
			writeError(w, http.StatusBadRequest, "image_provider_unavailable", "that image provider is not available")
		case errors.Is(err, imagegen.ErrRejected):
			writeError(w, http.StatusUnprocessableEntity, "image_rejected", "the provider refused this request")
		case errors.Is(err, chat.ErrImageBudget):
			writeError(w, http.StatusTooManyRequests, "budget_exceeded", "usage budget reached")
		case errors.Is(err, imagegen.ErrProvider):
			writeError(w, http.StatusBadGateway, "image_provider_error", "could not generate the image")
		default:
			writeError(w, http.StatusInternalServerError, "internal", "could not generate the image")
		}
		return
	}
	out := make([]galleryImageDTO, 0, len(images))
	for _, img := range images {
		g, gerr := s.deps.Images.Get(r.Context(), img.ID, userID)
		if gerr != nil {
			continue
		}
		out = append(out, toImageDTO(g))
	}
	writeJSON(w, http.StatusCreated, map[string]any{"images": out})
}

// purgeImageObjects removes the stored bytes of the user's images in a
// conversation or project (both empty = every image of the user) ahead of the
// row deletion that cascades the gallery rows. Best effort, like documents.
func (s *Server) purgeImageObjects(ctx context.Context, userID, convID, projectID string) {
	if s.deps.Images == nil || s.deps.Objects == nil {
		return
	}
	keys, err := s.deps.Images.ObjectKeys(ctx, userID, convID, projectID)
	if err != nil {
		s.deps.Log.Error("list image objects failed", "err", err)
		return
	}
	for _, k := range keys {
		if err := s.deps.Objects.Delete(ctx, k); err != nil {
			s.deps.Log.Warn("delete image object failed", "key", k, "err", err)
		}
	}
}
