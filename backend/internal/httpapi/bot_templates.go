package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/bottemplates"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/connectors"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

// Bot template gallery: a built-in catalog (internal/bottemplates) plus an
// instantiate endpoint that turns a template into a real bot and a paused
// routine. The catalog lives in code; the only state is bots.template_id,
// which makes instantiation idempotent per user + template.

// botTemplateToolDTO is a template tool with its readiness for this user.
type botTemplateToolDTO struct {
	Name      string `json:"name"`
	Label     string `json:"label"`
	Available bool   `json:"available"`
	Needs     string `json:"needs,omitempty"` // what to connect when unavailable
}

type botTemplateBotRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type botTemplateDTO struct {
	ID           string               `json:"id"`
	Name         string               `json:"name"`
	Emoji        string               `json:"emoji"`
	Color        string               `json:"color"`
	Description  string               `json:"description"`
	Sample       string               `json:"sample"`
	Instructions string               `json:"instructions"`
	Model        string               `json:"model"` // effective model ("" = default)
	Tools        []botTemplateToolDTO `json:"tools"`
	Routine      bottemplates.Routine `json:"routine"`
	Budget       bottemplates.Budget  `json:"budget"`
	Bot          *botTemplateBotRef   `json:"bot"` // the user's existing bot from this template, or null
}

// templateToolAvailable reports whether a template tool would work for the
// user right now: connector tools need a linked account, server-side tools
// need their backing service configured.
func (s *Server) templateToolAvailable(ctx context.Context, userID, name string) bool {
	switch name {
	case chat.WebSearchToolName:
		return s.deps.WebSearch != nil
	case chat.DeepResearchToolName:
		ok, _ := s.researchAvailable()
		return ok
	case chat.RememberToolName:
		return s.deps.Memories != nil || s.deps.BotMemories != nil
	case chat.WriteFileToolName:
		return s.deps.BotFiles != nil
	case chat.GmailToolName:
		return s.hasCredential(ctx, userID, connectors.GmailProvider)
	case chat.GoogleDriveToolName:
		return s.hasCredential(ctx, userID, connectors.DriveProvider)
	case chat.SlackToolName:
		return s.hasCredential(ctx, userID, connectors.SlackProvider)
	case chat.GoogleCalendarToolName:
		return s.hasCalendarCredential(ctx, userID)
	case chat.ConnectorDigestToolName:
		return s.hasCredential(ctx, userID, connectors.DriveProvider) ||
			s.hasCredential(ctx, userID, connectors.GmailProvider) ||
			s.notionClient(ctx, userID) != nil
	}
	return false
}

// templateModel is the template's suggested model when it is usable on this
// server, otherwise "" (the bot then follows the default model).
func (s *Server) templateModel(t bottemplates.Template) string {
	if t.Model == "" || s.validateBotModel(t.Model) != nil {
		return ""
	}
	return t.Model
}

func (s *Server) toBotTemplateDTO(ctx context.Context, userID string, t bottemplates.Template, existing *storage.Bot) botTemplateDTO {
	tools := make([]botTemplateToolDTO, 0, len(t.Tools))
	for _, tl := range t.Tools {
		avail := s.templateToolAvailable(ctx, userID, tl.Name)
		d := botTemplateToolDTO{Name: tl.Name, Label: tl.Label, Available: avail}
		if !avail {
			d.Needs = tl.Needs
		}
		tools = append(tools, d)
	}
	out := botTemplateDTO{
		ID: t.ID, Name: t.Name, Emoji: t.Emoji, Color: t.Color, Description: t.Description,
		Sample: t.Sample, Instructions: t.Instructions, Model: s.templateModel(t),
		Tools: tools, Routine: t.Routine, Budget: t.Budget,
	}
	if existing != nil {
		out.Bot = &botTemplateBotRef{ID: existing.ID, Name: existing.Name}
	}
	return out
}

// handleListBotTemplates lists the catalog with per-user readiness and the
// bot the user already made from each template.
func (s *Server) handleListBotTemplates(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID, _ := userIDFrom(ctx)
	byTemplate := map[string]storage.Bot{}
	if s.deps.Bots != nil {
		bots, err := s.deps.Bots.List(ctx, userID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not list bots")
			return
		}
		for _, b := range bots {
			if b.TemplateID != "" {
				byTemplate[b.TemplateID] = b
			}
		}
	}
	all := bottemplates.All()
	out := make([]botTemplateDTO, 0, len(all))
	for _, t := range all {
		var existing *storage.Bot
		if b, ok := byTemplate[t.ID]; ok {
			existing = &b
		}
		out = append(out, s.toBotTemplateDTO(ctx, userID, t, existing))
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": out, "count": len(out)})
}

// handleInstantiateBotTemplate creates the bot (name, instructions, model,
// per-bot budget defaults) and its routine (paused, in the caller's
// timezone) from a template. Idempotent: when the user already has a bot
// from this template it is returned as-is (200, created=false) instead of a
// duplicate. A concurrent duplicate create loses to the unique index and
// resolves to the winner.
func (s *Server) handleInstantiateBotTemplate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID, _ := userIDFrom(ctx)
	if s.deps.Bots == nil || s.deps.BotRoutines == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "bots are not configured")
		return
	}
	tpl, ok := bottemplates.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "template not found")
		return
	}
	var req struct {
		Timezone string `json:"timezone"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid body")
			return
		}
	}
	tz := strings.TrimSpace(req.Timezone)
	if tz == "" {
		tz = "UTC"
	}
	if _, err := time.LoadLocation(tz); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_timezone", "unknown timezone "+tz)
		return
	}

	if bot, found, err := s.existingTemplateBot(ctx, userID, tpl.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load bot")
		return
	} else if found {
		s.writeExistingTemplateBot(w, ctx, userID, bot)
		return
	}

	limit := s.deps.Cfg.MaxBotsPerUser
	if limit <= 0 {
		limit = 20 // config default; guards zero-valued test configs
	}
	if n, err := s.deps.Bots.Count(ctx, userID); err == nil && n >= limit {
		writeError(w, http.StatusBadRequest, "bot_limit_reached", "bot limit reached")
		return
	}

	bot, err := s.deps.Bots.Create(ctx, storage.Bot{
		UserID: userID, Name: tpl.Name, Emoji: tpl.Emoji, Color: tpl.Color,
		Instructions: tpl.Instructions, Model: s.templateModel(tpl),
		BudgetDailyMicroUSD:   usdToMicros(tpl.Budget.DailyUSD),
		BudgetMonthlyMicroUSD: usdToMicros(tpl.Budget.MonthlyUSD),
		MaxRetries:            defaultBotMaxRetries,
		NotifyOn:              botNotifyFailure,
		TemplateID:            tpl.ID,
	})
	if errors.Is(err, storage.ErrDuplicate) {
		if bot, found, gerr := s.existingTemplateBot(ctx, userID, tpl.ID); gerr == nil && found {
			s.writeExistingTemplateBot(w, ctx, userID, bot)
			return
		}
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "failed to create bot")
		return
	}

	// Routines are created enabled by the store; pause immediately so the
	// draft never fires before the user reviews it. Any failure rolls the
	// bot back (its routines cascade) so a retry starts clean.
	routine, err := s.deps.BotRoutines.Create(ctx, storage.BotRoutine{
		BotID: bot.ID, UserID: userID, Name: tpl.Routine.Name,
		Schedule: tpl.Routine.Schedule, Timezone: tz, Prompt: tpl.Routine.Prompt,
	})
	if err == nil {
		off := false
		routine, err = s.deps.BotRoutines.Update(ctx, userID, routine.ID, storage.BotRoutinePatch{Enabled: &off})
	}
	if err != nil {
		if derr := s.deps.Bots.Delete(ctx, userID, bot.ID); derr != nil && s.deps.Log != nil {
			s.deps.Log.Error("bot template rollback", "err", derr, "bot_id", bot.ID)
		}
		writeError(w, http.StatusInternalServerError, "internal", "failed to create routine")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"created": true,
		"bot":     toBotDTO(bot, ""),
		"routine": toBotRoutineDTO(routine),
	})
}

func (s *Server) existingTemplateBot(ctx context.Context, userID, templateID string) (storage.Bot, bool, error) {
	bot, err := s.deps.Bots.GetByTemplate(ctx, userID, templateID)
	if errors.Is(err, storage.ErrNotFound) {
		return storage.Bot{}, false, nil
	}
	if err != nil {
		return storage.Bot{}, false, err
	}
	return bot, true, nil
}

// writeExistingTemplateBot answers an idempotent re-instantiate: the
// existing bot (restored from the archive when needed) and its first routine.
func (s *Server) writeExistingTemplateBot(w http.ResponseWriter, ctx context.Context, userID string, bot storage.Bot) {
	if bot.IsArchived {
		active := false
		restored, err := s.deps.Bots.Update(ctx, userID, bot.ID, storage.BotPatch{IsArchived: &active})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not restore bot")
			return
		}
		bot = restored
	}
	out := map[string]any{"created": false, "bot": toBotDTO(bot, s.latestConvIDsByBot(ctx, userID)[bot.ID])}
	if rows, err := s.deps.BotRoutines.ListByBot(ctx, userID, bot.ID); err == nil && len(rows) > 0 {
		out["routine"] = toBotRoutineDTO(rows[len(rows)-1]) // ListByBot is newest-first; the template's is the oldest
	}
	writeJSON(w, http.StatusOK, out)
}
