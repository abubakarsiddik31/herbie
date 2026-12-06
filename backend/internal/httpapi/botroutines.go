package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/robfig/cron/v3"

	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

// BotRoutineStore is the bot_routines surface; *storage.BotRoutines
// satisfies it (pin below), tests run against in-memory fakes.
type BotRoutineStore interface {
	Create(ctx context.Context, routine storage.BotRoutine) (storage.BotRoutine, error)
	Get(ctx context.Context, userID, id string) (storage.BotRoutine, error)
	// GetByID is owner-unscoped: only the public webhook endpoint uses it,
	// after authenticating the request by the routine's secret.
	GetByID(ctx context.Context, id string) (storage.BotRoutine, error)
	ListByBot(ctx context.Context, userID, botID string) ([]storage.BotRoutine, error)
	ListEnabled(ctx context.Context) ([]storage.BotRoutine, error)
	Update(ctx context.Context, userID, id string, p storage.BotRoutinePatch) (storage.BotRoutine, error)
	Delete(ctx context.Context, userID, id string) error
	SetLastRun(ctx context.Context, id string, at time.Time) error
	// ClaimDue takes one occurrence with a compare-and-swap on last_run_at:
	// only the caller that advances it from the value the scheduler judged
	// due enqueues, so several instances never double-fire.
	ClaimDue(ctx context.Context, id string, prev *time.Time, now time.Time) (bool, error)
}

var _ BotRoutineStore = (*storage.BotRoutines)(nil)

const (
	maxRoutineNameChars   = 64
	maxRoutinePromptChars = 8000
	// botRoutineTickDefault mirrors config's BOT_ROUTINE_TICK_MS default;
	// it guards zero-valued test configs the same way the runner floors its
	// own intervals.
	botRoutineTickDefault = 30 * time.Second
)

// routineParser is the strict 5-field parser: no seconds field, no @every,
// no descriptors — a routine schedule is exactly `m h dom mon dow`.
var routineParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

// parseRoutineSchedule validates a routine's schedule and timezone together
// and returns the compiled schedule with its location, so callers compute
// occurrences in the routine's zone (sched.Next(last.In(loc))) — Next on a
// time in another location interprets the cron fields in that location. An
// empty timezone is UTC (time.LoadLocation's contract), matching the store's
// default.
func parseRoutineSchedule(schedule, timezone string) (cron.Schedule, *time.Location, error) {
	sched, err := routineParser.Parse(schedule)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid 5-field cron schedule (m h dom mon dow): %w", err)
	}
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return nil, nil, fmt.Errorf("unknown timezone %q", timezone)
	}
	return sched, loc, nil
}

// botRoutineDTO is a routine as the API sees it. nextRunAt is computed
// server-side for display (sched.Next of the last run, or of creation when
// the routine has never fired) — there is no next_run_at column; the
// scheduler recomputes due-ness from last_run_at every tick. Null when the
// stored schedule no longer parses (a legacy row, not a crash).
type botRoutineDTO struct {
	ID        string  `json:"id"`
	BotID     string  `json:"botId"`
	Name      string  `json:"name"`
	Schedule  string  `json:"schedule"`
	Timezone  string  `json:"timezone"`
	Prompt    string  `json:"prompt"`
	Enabled   bool    `json:"enabled"`
	LastRunAt *string `json:"lastRunAt"`
	NextRunAt *string `json:"nextRunAt"`
	// TriggerType is "cron" or "webhook". WebhookPath is the secret inbound
	// path ("" for cron routines); it carries the routine's token, so it is
	// returned only to the owner through the authenticated routine API.
	TriggerType string `json:"triggerType"`
	WebhookPath string `json:"webhookPath"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
}

func toBotRoutineDTO(r storage.BotRoutine) botRoutineDTO {
	var next *string
	trigger := r.TriggerType
	if trigger == "" {
		trigger = storage.TriggerCron
	}
	if sched, loc, err := parseRoutineSchedule(r.Schedule, r.Timezone); err == nil && trigger == storage.TriggerCron {
		last := r.CreatedAt
		if r.LastRunAt != nil {
			last = *r.LastRunAt
		}
		if n := sched.Next(last.In(loc)); !n.IsZero() {
			s := n.UTC().Format(timeRFC3339)
			next = &s
		}
	}
	return botRoutineDTO{
		ID: r.ID, BotID: r.BotID, Name: r.Name, Schedule: r.Schedule, Timezone: r.Timezone,
		Prompt: r.Prompt, Enabled: r.Enabled, LastRunAt: formatTimePtr(r.LastRunAt),
		NextRunAt: next, TriggerType: trigger, WebhookPath: routineWebhookPath(r),
		CreatedAt: r.CreatedAt.UTC().Format(timeRFC3339), UpdatedAt: r.UpdatedAt.UTC().Format(timeRFC3339),
	}
}

// StartRoutineScheduler boots the routine ticker as the runner's second
// goroutine: StartBotRunner calls it with the same parent context (one
// lifecycle — SIGINT/SIGTERM stops run claiming and routine firing
// together), and the loop shares the runner's wake channel so enqueues also
// nudge due-routine checks. Idempotent; nil BotRoutines is a no-op.
func (s *Server) StartRoutineScheduler(parent context.Context) {
	r := s.runner.Load()
	if r == nil || (s.deps.BotRoutines == nil && s.deps.BotWork == nil) {
		return
	}
	tick := s.deps.Cfg.BotRoutineTickInterval
	if tick <= 0 {
		tick = botRoutineTickDefault
	}
	go r.routineLoop(parent, tick)
}

// routineLoop is the routine scheduler: every tick (or wake) it walks the
// enabled routines and fires every one whose next occurrence is due.
func (r *botRunner) routineLoop(ctx context.Context, tick time.Duration) {
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
		case <-t.C:
		}
		r.fireDueRoutines(ctx)
		r.fireDueFollowups(ctx)
	}
}

// fireDueRoutines fires each due enabled routine. Due-ness is recomputed
// from last_run_at (or created_at) every tick: next = sched.Next(last), due
// when next is not after now (both in the routine's timezone). A routine
// whose schedule or timezone no longer parses is skipped with a log line —
// validation happens at write time, so this only happens to rows written by
// older code or a renamed zone.
func (r *botRunner) fireDueRoutines(ctx context.Context) {
	s := r.s
	if s.deps.BotRoutines == nil {
		return
	}
	routines, err := s.deps.BotRoutines.ListEnabled(ctx)
	if err != nil {
		s.deps.Log.Error("routine list", "err", err)
		return
	}
	for _, routine := range routines {
		if routine.TriggerType == storage.TriggerWebhook {
			continue // event-triggered; never fires on a clock
		}
		sched, loc, err := parseRoutineSchedule(routine.Schedule, routine.Timezone)
		if err != nil {
			s.deps.Log.Error("routine schedule", "err", err, "routine_id", routine.ID)
			continue
		}
		last := routine.CreatedAt.In(loc)
		if routine.LastRunAt != nil {
			last = routine.LastRunAt.In(loc)
		}
		if next := sched.Next(last); next.After(time.Now().In(loc)) {
			continue // not due yet
		}
		s.fireRoutine(ctx, routine)
	}
}

// routineConversation resolves the conversation a routine's runs land in:
// the bot's latest bot-scoped one, or a freshly opened one built exactly
// the way handleCreateBotConversation does (model + RAG inherited from the
// live bot, bot_id stored).
func (s *Server) routineConversation(ctx context.Context, routine storage.BotRoutine) (storage.Conversation, error) {
	conv, err := s.deps.Convos.LatestForBot(ctx, routine.BotID, routine.UserID)
	if err == nil {
		return conv, nil
	}
	if !errors.Is(err, storage.ErrNotFound) {
		return storage.Conversation{}, err
	}
	bot, err := s.deps.Bots.Get(ctx, routine.UserID, routine.BotID)
	if err != nil {
		return storage.Conversation{}, err
	}
	return s.newBotConversation(ctx, routine.UserID, bot)
}

// newBotConversation opens a bot-scoped conversation the way
// handleCreateBotConversation does (model + RAG inherited, bot_id stored).
func (s *Server) newBotConversation(ctx context.Context, userID string, bot storage.Bot) (storage.Conversation, error) {
	model, rag := bot.Model, bot.RagEnabled
	botID := bot.ID
	manualTitle := "manual"
	return s.deps.Convos.Create(ctx, userID, bot.Name, storage.ConversationPatch{
		Model:       &model,
		RagEnabled:  &rag,
		BotID:       &botID,
		TitleSource: &manualTitle,
	})
}

// fireRoutine runs one due routine occurrence. The occurrence is claimed
// first (a CAS on last_run_at from the value the scheduler judged due), so
// with several instances only the winner enqueues; a loser moves on
// silently. Claiming before any side effect also means a claimed occurrence
// is always consumed — a skipped tick (suspension, busy conversation or
// unresolved approvals) burns the occurrence rather than retrying it every
// tick, as before. Only a failed claim leaves last_run alone, so the next
// tick retries.
func (s *Server) fireRoutine(ctx context.Context, routine storage.BotRoutine) {
	now := time.Now()
	claimed, err := s.deps.BotRoutines.ClaimDue(ctx, routine.ID, routine.LastRunAt, now)
	if err != nil {
		s.deps.Log.Error("routine claim", "err", err, "routine_id", routine.ID)
		return
	}
	if !claimed {
		return // another instance fired this occurrence
	}
	// A suspended owner's routines do not run; the occurrence is consumed so
	// it is not retried every tick. Exhausted budgets still enqueue: the
	// runner refuses them and the run history records why.
	if _, suspended := s.suspended(ctx, routine.UserID); suspended {
		return
	}
	conv, err := s.routineConversation(ctx, routine)
	if err != nil {
		s.deps.Log.Error("routine conversation", "err", err, "routine_id", routine.ID)
		return
	}
	// Same guards as handleCreateBotTask, minus the HTTP: no new work while
	// a run is live on the conversation or a parked run's approvals are
	// unresolved.
	if s.deps.Pending != nil {
		pending, perr := s.deps.Pending.ForConversation(ctx, conv.ID, routine.UserID)
		if perr != nil {
			s.deps.Log.Error("routine pending check", "err", perr, "routine_id", routine.ID)
			return
		}
		if len(pending) > 0 {
			return
		}
	}
	active, aerr := s.deps.BotRuns.HasActiveForConversation(ctx, routine.UserID, conv.ID)
	if aerr != nil {
		s.deps.Log.Error("routine active check", "err", aerr, "routine_id", routine.ID)
		return
	}
	if !active {
		if _, err := s.deps.BotRuns.Create(ctx, storage.BotRun{
			BotID: routine.BotID, ConversationID: conv.ID, UserID: routine.UserID,
			Status: "queued", Task: routine.Prompt, TriggerSource: "routine",
		}); err != nil {
			s.deps.Log.Error("routine enqueue", "err", err, "routine_id", routine.ID)
			return
		}
		s.WakeBotRunner()
	}
}

// validateRoutineName applies the shared name rule (1..64 runes after trim).
func validateRoutineName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxRoutineNameChars {
		return "", errors.New("name must be 1-64 characters")
	}
	return name, nil
}

// validateTriggerType accepts "cron" (also the empty default) or "webhook".
func validateTriggerType(t string) (string, error) {
	switch strings.TrimSpace(t) {
	case "", storage.TriggerCron:
		return storage.TriggerCron, nil
	case storage.TriggerWebhook:
		return storage.TriggerWebhook, nil
	}
	return "", errors.New(`triggerType must be "cron" or "webhook"`)
}

// validateRoutinePrompt applies the shared prompt rule (1..8000 runes after
// trim), the same budget as a manual bot task.
func validateRoutinePrompt(prompt string) (string, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" || utf8.RuneCountInString(prompt) > maxRoutinePromptChars {
		return "", errors.New("prompt must be 1-8000 characters")
	}
	return prompt, nil
}

// handleListRoutines lists a bot's routines, newest first.
func (s *Server) handleListRoutines(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	routines, err := s.deps.BotRoutines.ListByBot(r.Context(), userID, r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not list routines")
		return
	}
	out := make([]botRoutineDTO, 0, len(routines))
	for _, routine := range routines {
		out = append(out, toBotRoutineDTO(routine))
	}
	writeJSON(w, http.StatusOK, map[string]any{"routines": out, "count": len(out)})
}

// handleCreateRoutine attaches a cron routine to a bot. The schedule and
// timezone are validated as a pair (parseRoutineSchedule), so a stored
// routine is always schedulable; creation is always enabled (the store
// forces it — disable via PATCH).
func (s *Server) handleCreateRoutine(w http.ResponseWriter, r *http.Request) {
	if s.deps.BotRoutines == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "routines not configured")
		return
	}
	userID, _ := userIDFrom(r.Context())
	var req struct {
		Name        string `json:"name"`
		Schedule    string `json:"schedule"`
		Timezone    string `json:"timezone"`
		Prompt      string `json:"prompt"`
		TriggerType string `json:"triggerType"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	triggerType, err := validateTriggerType(req.TriggerType)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_trigger", err.Error())
		return
	}
	name, err := validateRoutineName(req.Name)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_name", err.Error())
		return
	}
	timezone := strings.TrimSpace(req.Timezone)
	if timezone == "" {
		timezone = "UTC"
	}
	schedule := strings.TrimSpace(req.Schedule)
	webhookSecret := ""
	if triggerType == storage.TriggerWebhook {
		// Event-triggered: no schedule, a fresh inbound secret instead.
		schedule = ""
		if webhookSecret, err = newWebhookSecret(); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not generate webhook secret")
			return
		}
	} else if _, _, err := parseRoutineSchedule(schedule, timezone); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_schedule", err.Error())
		return
	}
	prompt, err := validateRoutinePrompt(req.Prompt)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_prompt", err.Error())
		return
	}
	botID := r.PathValue("id")
	bot, err := s.deps.Bots.Get(r.Context(), userID, botID)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "bot not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load bot")
		return
	}
	if bot.IsArchived {
		writeError(w, http.StatusBadRequest, "bot_archived", "archived bots cannot run routines")
		return
	}
	limit := s.deps.Cfg.MaxRoutinesPerBot
	if limit <= 0 {
		limit = 10 // config default; guards zero-valued test configs
	}
	rows, err := s.deps.BotRoutines.ListByBot(r.Context(), userID, botID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not list routines")
		return
	}
	if len(rows) >= limit {
		writeError(w, http.StatusBadRequest, "routine_limit_reached", "routine limit reached")
		return
	}
	routine, err := s.deps.BotRoutines.Create(r.Context(), storage.BotRoutine{
		BotID: botID, UserID: userID, Name: name,
		Schedule: schedule, Timezone: timezone, Prompt: prompt,
		TriggerType: triggerType, WebhookSecret: webhookSecret,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not create routine")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"routine": toBotRoutineDTO(routine)})
}

// handleUpdateRoutine patches a routine. When schedule or timezone changes,
// the EFFECTIVE pair (new value(s) merged with the stored one) must still
// parse — a routine may never become unschedulable through an update.
func (s *Server) handleUpdateRoutine(w http.ResponseWriter, r *http.Request) {
	if s.deps.BotRoutines == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "routines not configured")
		return
	}
	userID, _ := userIDFrom(r.Context())
	id := r.PathValue("id")
	var req struct {
		Name     *string `json:"name"`
		Schedule *string `json:"schedule"`
		Timezone *string `json:"timezone"`
		Prompt   *string `json:"prompt"`
		Enabled  *bool   `json:"enabled"`
		// TriggerType switches between "cron" and "webhook".
		TriggerType *string `json:"triggerType"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	routine, err := s.deps.BotRoutines.Get(r.Context(), userID, id)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "routine not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load routine")
		return
	}
	patch := storage.BotRoutinePatch{Enabled: req.Enabled}
	if req.Name != nil {
		name, err := validateRoutineName(*req.Name)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_name", err.Error())
			return
		}
		patch.Name = &name
	}
	trigger := routine.TriggerType
	if trigger == "" {
		trigger = storage.TriggerCron
	}
	if req.TriggerType != nil {
		t, err := validateTriggerType(*req.TriggerType)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_trigger", err.Error())
			return
		}
		trigger = t
		patch.TriggerType = &t
	}
	switch {
	case trigger == storage.TriggerWebhook:
		// A webhook routine keeps no schedule and needs a secret: mint one
		// when switching over, keep the existing one otherwise.
		if routine.WebhookSecret == "" {
			secret, err := newWebhookSecret()
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal", "could not generate webhook secret")
				return
			}
			patch.WebhookSecret = &secret
		}
		if routine.TriggerType != storage.TriggerWebhook {
			empty := ""
			patch.Schedule = &empty
		}
	case req.Schedule != nil || req.Timezone != nil || routine.TriggerType == storage.TriggerWebhook:
		// Cron: the effective pair must parse — including when a webhook
		// routine is switched back to cron without supplying a schedule.
		schedule := strings.TrimSpace(routine.Schedule)
		if req.Schedule != nil {
			schedule = strings.TrimSpace(*req.Schedule)
		}
		timezone := strings.TrimSpace(routine.Timezone)
		if req.Timezone != nil {
			timezone = strings.TrimSpace(*req.Timezone)
			if timezone == "" {
				timezone = "UTC"
			}
		}
		if _, _, err := parseRoutineSchedule(schedule, timezone); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_schedule", err.Error())
			return
		}
		patch.Schedule = &schedule
		patch.Timezone = &timezone
		if routine.TriggerType == storage.TriggerWebhook {
			cleared := "" // leaving webhook mode retires the old URL
			patch.WebhookSecret = &cleared
		}
	}
	if req.Prompt != nil {
		prompt, err := validateRoutinePrompt(*req.Prompt)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_prompt", err.Error())
			return
		}
		patch.Prompt = &prompt
	}
	routine, err = s.deps.BotRoutines.Update(r.Context(), userID, id, patch)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "routine not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not update routine")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"routine": toBotRoutineDTO(routine)})
}

// handleDeleteRoutine drops a routine (and with it its future firings).
func (s *Server) handleDeleteRoutine(w http.ResponseWriter, r *http.Request) {
	if s.deps.BotRoutines == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "routines not configured")
		return
	}
	userID, _ := userIDFrom(r.Context())
	if err := s.deps.BotRoutines.Delete(r.Context(), userID, r.PathValue("id")); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "routine not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not delete routine")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleRunRoutineNow fires a routine out of band: same enqueue path as the
// scheduler (conversation resolution included) with trigger "manual". The
// busy/pending guards mirror handleCreateBotTask, and last_run is stamped
// too — otherwise the scheduler would re-fire this occurrence on its next
// tick (sched.Next(last) would still be in the past).
func (s *Server) handleRunRoutineNow(w http.ResponseWriter, r *http.Request) {
	if s.deps.BotRoutines == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "routines not configured")
		return
	}
	if s.deps.Convos == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "conversations not configured")
		return
	}
	ctx := r.Context()
	userID, _ := userIDFrom(ctx)
	routine, err := s.deps.BotRoutines.Get(ctx, userID, r.PathValue("id"))
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "routine not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load routine")
		return
	}
	bot, err := s.deps.Bots.Get(ctx, userID, routine.BotID)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "bot not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load bot")
		return
	}
	if bot.IsArchived {
		writeError(w, http.StatusBadRequest, "bot_archived", "archived bots cannot run routines")
		return
	}
	if denial := s.budgetDenialFor(ctx, userID); denial != nil {
		writeBudgetDenial(w, denial)
		return
	}
	conv, err := s.routineConversation(ctx, routine)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not resolve conversation")
		return
	}
	if s.blockedByPendingApproval(w, ctx, conv.ID, userID) {
		return
	}
	active, err := s.deps.BotRuns.HasActiveForConversation(ctx, userID, conv.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not check active runs")
		return
	}
	if active {
		writeError(w, http.StatusConflict, "run_active", "a run is already active for this conversation")
		return
	}
	run, err := s.deps.BotRuns.Create(ctx, storage.BotRun{
		BotID: routine.BotID, ConversationID: conv.ID, UserID: userID,
		Status: "queued", Task: routine.Prompt, TriggerSource: "manual",
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not enqueue run")
		return
	}
	if lerr := s.deps.BotRoutines.SetLastRun(ctx, routine.ID, time.Now()); lerr != nil {
		s.deps.Log.Error("routine set last run", "err", lerr, "routine_id", routine.ID)
	}
	s.WakeBotRunner()
	writeJSON(w, http.StatusAccepted, map[string]any{"run": toBotRunDTO(run)})
}
