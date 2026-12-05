package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

// SkillStore is the skills library surface; *storage.Skills satisfies it.
type SkillStore interface {
	Create(ctx context.Context, sk storage.Skill, limit int) (storage.Skill, error)
	List(ctx context.Context, userID string) ([]storage.Skill, error)
	ListEnabled(ctx context.Context, userID string) ([]storage.Skill, error)
	Get(ctx context.Context, id, userID string) (storage.Skill, error)
	Update(ctx context.Context, id, userID string, p storage.SkillPatch) (storage.Skill, error)
	Delete(ctx context.Context, id, userID string) error
	Count(ctx context.Context, userID string) (int, error)
}

var _ SkillStore = (*storage.Skills)(nil)

type skillDTO struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Steps       string `json:"steps"`
	Source      string `json:"source"`
	Enabled     bool   `json:"enabled"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
}

func toSkillDTO(sk storage.Skill) skillDTO {
	return skillDTO{
		ID: sk.ID, Name: sk.Name, Description: sk.Description, Steps: sk.Steps,
		Source: sk.Source, Enabled: sk.Enabled,
		CreatedAt: sk.CreatedAt.UTC().Format(timeRFC3339),
		UpdatedAt: sk.UpdatedAt.UTC().Format(timeRFC3339),
	}
}

func (s *Server) skillsAvailable(w http.ResponseWriter) bool {
	if s.deps.Skills == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "skills are not available")
		return false
	}
	return true
}

func (s *Server) handleListSkills(w http.ResponseWriter, r *http.Request) {
	if !s.skillsAvailable(w) {
		return
	}
	userID, _ := userIDFrom(r.Context())
	skills, err := s.deps.Skills.List(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not list skills")
		return
	}
	out := make([]skillDTO, len(skills))
	for i, sk := range skills {
		out[i] = toSkillDTO(sk)
	}
	writeJSON(w, http.StatusOK, map[string]any{"skills": out, "limit": chat.MaxSkillsPerUser})
}

func (s *Server) handleCreateSkill(w http.ResponseWriter, r *http.Request) {
	if !s.skillsAvailable(w) {
		return
	}
	userID, _ := userIDFrom(r.Context())
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Steps       string `json:"steps"`
		Enabled     *bool  `json:"enabled"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	name := chat.NormalizeSkillName(storage.SanitizeText(req.Name))
	if err := chat.ValidateSkill(name, req.Description, req.Steps); err != nil {
		writeError(w, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	enabled := req.Enabled == nil || *req.Enabled
	sk, err := s.deps.Skills.Create(r.Context(), storage.Skill{
		UserID: userID, Name: name, Description: strings.TrimSpace(req.Description),
		Steps: strings.TrimSpace(req.Steps), Source: storage.SkillSourceUser, Enabled: enabled,
	}, chat.MaxSkillsPerUser)
	switch {
	case errors.Is(err, storage.ErrSkillLimit):
		writeError(w, http.StatusConflict, "skill_limit", "skill limit reached")
	case errors.Is(err, storage.ErrDuplicate):
		writeError(w, http.StatusConflict, "duplicate", "you already have a skill with that name")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal", "could not create skill")
	default:
		writeJSON(w, http.StatusCreated, toSkillDTO(sk))
	}
}

func (s *Server) handlePatchSkill(w http.ResponseWriter, r *http.Request) {
	if !s.skillsAvailable(w) {
		return
	}
	userID, _ := userIDFrom(r.Context())
	var req struct {
		Name        *string `json:"name"`
		Description *string `json:"description"`
		Steps       *string `json:"steps"`
		Enabled     *bool   `json:"enabled"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	if req.Name == nil && req.Description == nil && req.Steps == nil && req.Enabled == nil {
		writeError(w, http.StatusBadRequest, "bad_request", "nothing to update")
		return
	}
	// Validate each present field with the shared rules by substituting valid
	// placeholders for the absent ones.
	name, desc, steps := "ok", "ok", "ok"
	patch := storage.SkillPatch{Enabled: req.Enabled}
	if req.Name != nil {
		name = chat.NormalizeSkillName(storage.SanitizeText(*req.Name))
		patch.Name = &name
	}
	if req.Description != nil {
		desc = strings.TrimSpace(*req.Description)
		patch.Description = &desc
	}
	if req.Steps != nil {
		steps = strings.TrimSpace(*req.Steps)
		patch.Steps = &steps
	}
	if err := chat.ValidateSkill(name, desc, steps); err != nil {
		writeError(w, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	sk, err := s.deps.Skills.Update(r.Context(), r.PathValue("id"), userID, patch)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "skill not found")
	case errors.Is(err, storage.ErrDuplicate):
		writeError(w, http.StatusConflict, "duplicate", "you already have a skill with that name")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal", "could not update skill")
	default:
		writeJSON(w, http.StatusOK, toSkillDTO(sk))
	}
}

func (s *Server) handleDeleteSkill(w http.ResponseWriter, r *http.Request) {
	if !s.skillsAvailable(w) {
		return
	}
	userID, _ := userIDFrom(r.Context())
	err := s.deps.Skills.Delete(r.Context(), r.PathValue("id"), userID)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "skill not found")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "internal", "could not delete skill")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// withSkills injects the skills relevant to prompt into the run's system
// prompt: skills the prompt references as /name, plus — for bot runs (auto) —
// enabled skills whose name/description match the prompt by keyword. The block
// is delimited and sits after the existing prompt. Fail-open: a store error
// or no match leaves the spec unchanged.
func (s *Server) withSkills(ctx context.Context, userID string, spec chat.RunSpec, prompt string, auto bool) chat.RunSpec {
	if s.deps.Skills == nil || (!auto && !strings.Contains(prompt, "/")) {
		return spec
	}
	skills, err := s.deps.Skills.ListEnabled(ctx, userID)
	if err != nil {
		s.deps.Log.Error("load skills", "err", err)
		return spec
	}
	block := chat.SkillsBlock(chat.SelectSkills(prompt, skills, auto))
	if block == "" {
		return spec
	}
	if spec.SystemPrompt != "" {
		spec.SystemPrompt += "\n\n"
	}
	spec.SystemPrompt += block
	return spec
}

// saveSkillFor is the save_skill wiring for a bot run: it stores a bot-source
// skill for the user. A name the bot saved earlier is refreshed in place; a
// user-written skill is never overwritten; the per-user cap is enforced.
func (s *Server) saveSkillFor(userID string) chat.SaveSkillFunc {
	if s.deps.Skills == nil {
		return nil
	}
	return func(ctx context.Context, name, description, steps string) (string, error) {
		sk, err := s.deps.Skills.Create(ctx, storage.Skill{
			UserID: userID, Name: name, Description: description, Steps: steps,
			Source: storage.SkillSourceBot, Enabled: true,
		}, chat.MaxSkillsPerUser)
		switch {
		case errors.Is(err, storage.ErrSkillLimit):
			return "", &chat.SkillRefusal{Reason: "the skill library is full; ask the user to delete some skills first"}
		case errors.Is(err, storage.ErrDuplicate):
			return s.refreshBotSkill(ctx, userID, name, description, steps)
		case err != nil:
			return "", err
		}
		return sk.Name, nil
	}
}

func (s *Server) refreshBotSkill(ctx context.Context, userID, name, description, steps string) (string, error) {
	existing, err := s.deps.Skills.List(ctx, userID)
	if err != nil {
		return "", err
	}
	for _, sk := range existing {
		if !strings.EqualFold(sk.Name, name) {
			continue
		}
		if sk.Source != storage.SkillSourceBot {
			return "", &chat.SkillRefusal{Reason: "a skill named \"" + sk.Name + "\" already exists and was written by the user; pick a different name"}
		}
		up, err := s.deps.Skills.Update(ctx, sk.ID, userID, storage.SkillPatch{Description: &description, Steps: &steps})
		if err != nil {
			return "", err
		}
		return up.Name, nil
	}
	return "", &chat.SkillRefusal{Reason: "a skill with that name already exists; pick a different name"}
}
