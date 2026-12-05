package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

type MemoryStore interface {
	List(ctx context.Context, userID string) ([]storage.Memory, error)
	ListActive(ctx context.Context, userID, projectID string) ([]storage.Memory, error)
	Create(ctx context.Context, userID string, in storage.NewMemory) (storage.Memory, bool, error)
	Update(ctx context.Context, userID, memoryID string, p storage.MemoryPatch) (storage.Memory, error)
	Delete(ctx context.Context, userID, memoryID string) error
	DeleteAll(ctx context.Context, userID string) error
}

var _ MemoryStore = (*storage.Memories)(nil)

const maxMemoryChars = 1000

func (s *Server) handleListMemories(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	if s.deps.Memories == nil {
		writeJSON(w, http.StatusOK, []storage.Memory{})
		return
	}
	memories, err := s.deps.Memories.List(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load memories")
		return
	}
	if memories == nil {
		memories = []storage.Memory{}
	}
	writeJSON(w, http.StatusOK, memories)
}

// memoryInput is the wire shape shared by create, patch and import.
type memoryInput struct {
	Content   string  `json:"content"`
	Pinned    *bool   `json:"pinned"`
	Scope     *string `json:"scope"`
	ProjectID *string `json:"projectId"`
	Status    *string `json:"status"`
}

// checkMemoryScope validates a scope/project pair and that the caller owns the
// project. It returns a user-facing message ("" = valid).
func (s *Server) checkMemoryScope(ctx context.Context, userID string, scope, projectID *string) string {
	if scope == nil {
		return ""
	}
	switch *scope {
	case storage.MemoryScopeGlobal:
		return ""
	case storage.MemoryScopeProject:
		if projectID == nil || *projectID == "" {
			return "projectId is required for project scope"
		}
		if s.deps.Projects == nil {
			return "projects are unavailable"
		}
		if _, err := s.deps.Projects.Get(ctx, *projectID, userID); err != nil {
			return "project not found"
		}
		return ""
	}
	return "scope must be global or project"
}

func cleanMemoryContent(raw string) (string, string) {
	content := strings.TrimSpace(raw)
	if content == "" {
		return "", "content is required"
	}
	if utf8.RuneCountInString(content) > maxMemoryChars {
		return "", "memory too long"
	}
	return content, ""
}

func (s *Server) handleCreateMemory(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	if s.deps.Memories == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "memory storage disabled")
		return
	}
	var req memoryInput
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "content is required")
		return
	}
	content, msg := cleanMemoryContent(req.Content)
	if msg != "" {
		writeError(w, http.StatusBadRequest, "validation_error", msg)
		return
	}
	if msg := s.checkMemoryScope(r.Context(), userID, req.Scope, req.ProjectID); msg != "" {
		writeError(w, http.StatusBadRequest, "validation_error", msg)
		return
	}
	in := storage.NewMemory{Content: content, ProjectID: req.ProjectID, Source: "user"}
	if req.Scope != nil {
		in.Scope = *req.Scope
	}
	if req.Pinned != nil {
		in.Pinned = *req.Pinned
	}
	mem, created, err := s.deps.Memories.Create(r.Context(), userID, in)
	switch {
	case errors.Is(err, storage.ErrInvalid):
		writeError(w, http.StatusBadRequest, "validation_error", "projectId is required for project scope")
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal", "could not create memory")
		return
	}
	status := http.StatusCreated
	if !created {
		status = http.StatusOK // merged into an existing duplicate
	}
	writeJSON(w, status, mem)
}

func (s *Server) handleUpdateMemory(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	if s.deps.Memories == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "memory storage disabled")
		return
	}
	var req struct {
		Content   *string `json:"content"`
		Pinned    *bool   `json:"pinned"`
		Scope     *string `json:"scope"`
		ProjectID *string `json:"projectId"`
		Status    *string `json:"status"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	patch := storage.MemoryPatch{Pinned: req.Pinned, Scope: req.Scope, ProjectID: req.ProjectID}
	if req.Content != nil {
		c, msg := cleanMemoryContent(*req.Content)
		if msg != "" {
			writeError(w, http.StatusBadRequest, "validation_error", msg)
			return
		}
		patch.Content = &c
	}
	if req.Status != nil {
		if *req.Status != storage.MemoryActive {
			writeError(w, http.StatusBadRequest, "validation_error", "status can only be set to active (reject by deleting)")
			return
		}
		patch.Status = req.Status
	}
	if msg := s.checkMemoryScope(r.Context(), userID, req.Scope, req.ProjectID); msg != "" {
		writeError(w, http.StatusBadRequest, "validation_error", msg)
		return
	}
	mem, err := s.deps.Memories.Update(r.Context(), userID, r.PathValue("id"), patch)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "memory not found")
	case errors.Is(err, storage.ErrDuplicate):
		writeError(w, http.StatusConflict, "duplicate", "an identical memory already exists in that scope")
	case errors.Is(err, storage.ErrInvalid):
		writeError(w, http.StatusBadRequest, "validation_error", "projectId is required for project scope")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal", "could not update memory")
	default:
		writeJSON(w, http.StatusOK, mem)
	}
}

const (
	memoryExportVersion = 1
	maxMemoryImport     = 500
)

type memoryExportItem struct {
	Content   string  `json:"content"`
	Pinned    bool    `json:"pinned"`
	Scope     string  `json:"scope"`
	ProjectID *string `json:"projectId,omitempty"`
}

// handleExportMemories returns the user's active memories as portable JSON.
func (s *Server) handleExportMemories(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	items := []memoryExportItem{}
	if s.deps.Memories != nil {
		mems, err := s.deps.Memories.List(r.Context(), userID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not load memories")
			return
		}
		for _, m := range mems {
			if m.Status == storage.MemoryActive {
				items = append(items, memoryExportItem{Content: m.Content, Pinned: m.Pinned, Scope: m.Scope, ProjectID: m.ProjectID})
			}
		}
	}
	w.Header().Set("Content-Disposition", `attachment; filename="memories.json"`)
	writeJSON(w, http.StatusOK, map[string]any{"version": memoryExportVersion, "memories": items})
}

// handleImportMemories merges exported memories: duplicates merge, invalid or
// foreign-project entries are skipped and counted.
func (s *Server) handleImportMemories(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	if s.deps.Memories == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "memory storage disabled")
		return
	}
	var req struct {
		Memories []memoryInput `json:"memories"`
	}
	if err := decodeJSON(r, &req); err != nil || len(req.Memories) == 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "memories are required")
		return
	}
	if len(req.Memories) > maxMemoryImport {
		writeError(w, http.StatusBadRequest, "validation_error", "too many memories")
		return
	}
	var created, merged, skipped int
	for _, it := range req.Memories {
		content, msg := cleanMemoryContent(it.Content)
		if msg != "" || s.checkMemoryScope(r.Context(), userID, it.Scope, it.ProjectID) != "" {
			skipped++
			continue
		}
		in := storage.NewMemory{Content: content, ProjectID: it.ProjectID, Source: "import"}
		if it.Scope != nil {
			in.Scope = *it.Scope
		}
		if it.Pinned != nil {
			in.Pinned = *it.Pinned
		}
		_, isNew, err := s.deps.Memories.Create(r.Context(), userID, in)
		switch {
		case err != nil:
			skipped++
		case isNew:
			created++
		default:
			merged++
		}
	}
	writeJSON(w, http.StatusOK, map[string]int{"created": created, "merged": merged, "skipped": skipped})
}

// memoryTokenBudget caps the injected [User memory] block.
const memoryTokenBudget = 1500

// memoryBlock renders the active memories visible to a run, pinned first (the
// store orders pinned-then-newest), stopping once the token budget is spent.
// Returns "" when nothing fits.
func memoryBlock(mems []storage.Memory, budgetTokens int) string {
	var sb strings.Builder
	used := 0
	for _, m := range mems {
		line := "- " + m.Content + "\n"
		cost := chat.EstimateTextTokens(line)
		if used+cost > budgetTokens {
			continue // a smaller later memory may still fit
		}
		used += cost
		sb.WriteString(line)
	}
	return sb.String()
}

func (s *Server) handleDeleteMemory(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	if s.deps.Memories == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "memory storage disabled")
		return
	}
	memoryID := r.PathValue("id")
	if memoryID == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "memory id required")
		return
	}
	if err := s.deps.Memories.Delete(r.Context(), userID, memoryID); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "memory not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not delete memory")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleClearMemories(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	if s.deps.Memories == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "memory storage disabled")
		return
	}
	if err := s.deps.Memories.DeleteAll(r.Context(), userID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not clear memories")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
