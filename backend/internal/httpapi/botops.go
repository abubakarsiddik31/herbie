package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/abubakarsiddik31/golem"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/budget"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/workflow"
)

// Bot operations: retries with backoff, per-bot budgets, notifications.

const (
	maxBotRetries       = 5
	maxBotBudgetUSD     = 100_000
	maxWebhookURLChars  = 2048
	botNotifyNone       = "none"
	botNotifyFailure    = "failure"
	botNotifyAlways     = "always"
	botBudgetCode       = "bot_budget_exceeded"
	defaultRetryBase    = 30 * time.Second
	defaultRetryMax     = 10 * time.Minute
	webhookTimeout      = 10 * time.Second
	notifyEmailTimeout  = 15 * time.Second
	notifBodyMaxRunes   = 600
	notificationsListN  = 50
	notificationsMaxN   = 200
	notifKindSucceeded  = "run_succeeded"
	notifKindFailed     = "run_failed"
	notifKindBudgetStop = "budget_stopped"
)

// retryBackoff is the delay before retry number attempt+1: base doubling per
// attempt (attempt 0 → base), capped at max. Pure so the schedule is tested
// without clocks.
func retryBackoff(attempt int, base, max time.Duration) time.Duration {
	if base <= 0 {
		base = defaultRetryBase
	}
	if max <= 0 {
		max = defaultRetryMax
	}
	d := base
	for i := 0; i < attempt; i++ {
		d *= 2
		if d >= max {
			return max
		}
	}
	if d > max {
		return max
	}
	return d
}

func (s *Server) retryDelay(attempt int) time.Duration {
	return retryBackoff(attempt, s.deps.Cfg.BotRetryBase, s.deps.Cfg.BotRetryMax)
}

// retriableBotRunError reports whether a failed attempt is worth repeating.
// Budget stops, usage hard-stops, and cancellations are deliberate: a retry
// would hit the same wall (or defy the user), so they fail immediately.
func retriableBotRunError(spec chat.RunSpec, err error) bool {
	if err == nil || budgetCutoff(spec, err) {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var limitErr *golem.UsageLimitError
	return !errors.As(err, &limitErr)
}

// ---- per-bot budgets ----

// botBudgetVerdict judges a bot's own spend against its caps. remaining is
// the micro-USD headroom under the tightest cap (only meaningful when
// limited); blocked means a cap is already reached, with the breach.
type botBudgetVerdict struct {
	limited   bool
	blocked   bool
	remaining int64
	breach    *budget.Breach
}

func judgeBotBudget(daily, monthly, spentDay, spentMonth int64) botBudgetVerdict {
	v := botBudgetVerdict{}
	check := func(w budget.Window, limit, used int64) {
		if limit <= 0 {
			return
		}
		left := limit - used
		if !v.limited || left < v.remaining {
			v.limited, v.remaining = true, left
		}
		if left <= 0 && !v.blocked {
			v.blocked = true
			v.breach = &budget.Breach{Window: w, Metric: budget.USD, Limit: limit, Used: used}
		}
	}
	check(budget.Daily, daily, spentDay)
	check(budget.Monthly, monthly, spentMonth)
	return v
}

// admitBot enforces the bot's own caps on top of the user's. A reached cap
// refuses the run; otherwise spec.MaxTotalTokens is tightened so one run
// cannot spend past the remaining headroom (priced at the model's worst-case
// per-token rate). Spend counts settled runs only: concurrent in-flight
// runs of one bot may overshoot by up to their own ceilings.
func (s *Server) admitBot(ctx context.Context, bot *storage.Bot, spec *chat.RunSpec) *budgetDenial {
	if bot == nil || (bot.BudgetDailyMicroUSD <= 0 && bot.BudgetMonthlyMicroUSD <= 0) || s.deps.BotRuns == nil {
		return nil
	}
	now := s.now()
	dayStart, _, monthStart, _ := budget.Windows(now)
	var spentDay, spentMonth int64
	var err error
	if bot.BudgetDailyMicroUSD > 0 {
		if spentDay, err = s.deps.BotRuns.SpendSince(ctx, bot.ID, dayStart); err != nil {
			s.deps.Log.Error("bot budget spend", "err", err, "bot_id", bot.ID)
			return &budgetDenial{status: http.StatusInternalServerError, code: "internal", message: "could not check bot budget"}
		}
	}
	if bot.BudgetMonthlyMicroUSD > 0 {
		if spentMonth, err = s.deps.BotRuns.SpendSince(ctx, bot.ID, monthStart); err != nil {
			s.deps.Log.Error("bot budget spend", "err", err, "bot_id", bot.ID)
			return &budgetDenial{status: http.StatusInternalServerError, code: "internal", message: "could not check bot budget"}
		}
	}
	v := judgeBotBudget(bot.BudgetDailyMicroUSD, bot.BudgetMonthlyMicroUSD, spentDay, spentMonth)
	if v.blocked {
		return &budgetDenial{
			status: http.StatusTooManyRequests, code: botBudgetCode, message: "this bot's budget is reached",
			breach: v.breach, resetsAt: budget.ResetsAt(now, v.breach.Window),
		}
	}
	if v.limited && spec != nil {
		if price := s.tokenPriceMicros(spec.Model); price > 0 {
			ceil := int64(float64(v.remaining) / price)
			if ceil < 1 {
				ceil = 1
			}
			if c := s.runTokenCap(); ceil > c {
				ceil = c
			}
			if spec.MaxTotalTokens <= 0 || ceil < int64(spec.MaxTotalTokens) {
				spec.MaxTotalTokens = int(ceil)
				spec.BudgetLimited = true
			}
		}
	}
	return nil
}

// botBudgetDenialFor is the cheap enqueue-time check (no spec to tighten).
func (s *Server) botBudgetDenialFor(ctx context.Context, bot storage.Bot) *budgetDenial {
	return s.admitBot(ctx, &bot, nil)
}

func isBudgetStopMessage(msg string) bool {
	switch msg {
	case "budget_exceeded", botBudgetCode, "account_suspended":
		return true
	}
	return false
}

// ---- notifications ----

// BotNotificationStore is the run-inbox surface; *storage.BotNotifications
// satisfies it, tests use an in-memory fake.
type BotNotificationStore interface {
	Create(ctx context.Context, n storage.BotNotification) (storage.BotNotification, bool, error)
	List(ctx context.Context, userID string, unreadOnly bool, limit int) ([]storage.BotNotification, error)
	UnreadCount(ctx context.Context, userID string) (int, error)
	MarkRead(ctx context.Context, userID string, ids []string) (int, error)
}

var _ BotNotificationStore = (*storage.BotNotifications)(nil)

// UserLookup resolves an account's email for notification mail.
type UserLookup interface {
	ByID(ctx context.Context, id string) (auth.UserRecord, error)
}

var _ UserLookup = (*storage.Users)(nil)

// shouldNotify applies the bot's notify_on policy to a terminal status.
func shouldNotify(notifyOn, status string) bool {
	switch status {
	case "failed":
		return notifyOn != botNotifyNone
	case "succeeded":
		return notifyOn == botNotifyAlways
	}
	return false
}

func ellipsize(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

// composeNotification builds the inbox entry for a finished run.
func composeNotification(bot storage.Bot, run storage.BotRun, status, runErr string, costMicros int64) storage.BotNotification {
	n := storage.BotNotification{UserID: run.UserID, BotID: bot.ID, RunID: run.ID}
	task := ellipsize(strings.TrimSpace(run.Task), 160)
	switch {
	case status == "succeeded":
		n.Kind = notifKindSucceeded
		n.Title = bot.Name + ": run finished"
		n.Body = fmt.Sprintf("Task: %s\nCost: $%.4f", task, float64(costMicros)/1e6)
	case isBudgetStopMessage(runErr):
		n.Kind = notifKindBudgetStop
		n.Title = bot.Name + ": stopped by budget"
		n.Body = fmt.Sprintf("Task: %s\nReason: %s", task, budgetStopReason(runErr))
	default:
		n.Kind = notifKindFailed
		n.Title = bot.Name + ": run failed"
		n.Body = fmt.Sprintf("Task: %s\nError: %s", task, ellipsize(runErr, notifBodyMaxRunes))
		if run.Attempt > 0 {
			n.Body += fmt.Sprintf("\nAttempts: %d", run.Attempt+1)
		}
	}
	return n
}

func budgetStopReason(code string) string {
	switch code {
	case botBudgetCode:
		return "this bot's spend cap was reached"
	case "account_suspended":
		return "the account is suspended"
	}
	return "your usage budget was reached"
}

// notifyRunFinished records the run's inbox entry and fans it out to the
// bot's external channels. Best-effort: failures are logged, never returned
// — a notification problem must not disturb the run's settlement. The
// unique run_id makes it idempotent, so email/webhook go out once per run.
func (s *Server) notifyRunFinished(ctx context.Context, run storage.BotRun, status string, costMicros int64, runErr string) {
	s.deliverConnectorOutputs(ctx, run, status, runErr)
	bot := s.botFor(ctx, run.UserID, &run.BotID)
	if bot == nil || !shouldNotify(bot.NotifyOn, status) {
		return
	}
	n := composeNotification(*bot, run, status, runErr, costMicros)
	fresh := true
	if s.deps.BotNotifications != nil {
		saved, created, err := s.deps.BotNotifications.Create(ctx, n)
		if err != nil {
			s.deps.Log.Error("create bot notification", "err", err, "run_id", run.ID)
		} else {
			n, fresh = saved, created
		}
	}
	if !fresh {
		return
	}
	if bot.NotifyEmail || bot.NotifyWebhookURL != "" {
		go s.deliverExternal(context.WithoutCancel(ctx), *bot, run, status, n)
	}
}

// deliverExternal sends the email and webhook channels, each independently.
func (s *Server) deliverExternal(ctx context.Context, bot storage.Bot, run storage.BotRun, status string, n storage.BotNotification) {
	if bot.NotifyEmail {
		s.sendNotificationEmail(ctx, bot, run, n)
	}
	if bot.NotifyWebhookURL != "" {
		if err := s.postNotificationWebhook(ctx, bot, run, status, n); err != nil {
			s.deps.Log.Warn("bot webhook delivery failed", "err", err, "bot_id", bot.ID, "run_id", run.ID)
		}
	}
}

func (s *Server) botLink(botID string) string {
	base := s.deps.Cfg.AppURL
	if base == "" {
		base = s.deps.Cfg.FrontendOrigin
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + "/bots/" + botID
	return u.String()
}

func (s *Server) sendNotificationEmail(ctx context.Context, bot storage.Bot, run storage.BotRun, n storage.BotNotification) {
	if s.deps.Mailer == nil || s.deps.UserLookup == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, notifyEmailTimeout)
	defer cancel()
	user, err := s.deps.UserLookup.ByID(ctx, run.UserID)
	if err != nil || user.Email == "" {
		s.deps.Log.Warn("bot email: recipient unavailable", "err", err, "bot_id", bot.ID)
		return
	}
	body := n.Body
	if link := s.botLink(bot.ID); link != "" {
		body += "\n\nOpen the bot: " + link
	}
	// Subject comes from a user-chosen bot name: strip control characters so
	// it cannot smuggle headers (the mailer also rejects CR/LF outright).
	subject := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, n.Title)
	if err := s.deps.Mailer.Send(ctx, user.Email, subject, body); err != nil {
		s.deps.Log.Warn("bot email delivery failed", "err", err, "bot_id", bot.ID)
	}
}

func (s *Server) notifyHTTPClient() *http.Client {
	if s.deps.NotifyHTTP != nil {
		return s.deps.NotifyHTTP
	}
	return workflow.NewSafeHTTPClient(s.deps.Cfg.ToolAllowPrivateHosts, webhookTimeout)
}

// postNotificationWebhook POSTs a JSON event. The body also carries "text"
// and "content" so Slack and Discord incoming webhooks accept it as-is.
// The safe client blocks private addresses at dial time (DNS-rebinding
// proof) and on redirects, unless TOOL_ALLOW_PRIVATE_HOSTS is set.
func (s *Server) postNotificationWebhook(ctx context.Context, bot storage.Bot, run storage.BotRun, status string, n storage.BotNotification) error {
	ctx, cancel := context.WithTimeout(ctx, webhookTimeout)
	defer cancel()
	if _, err := workflow.ValidatePublicURL(ctx, bot.NotifyWebhookURL, s.deps.Cfg.ToolAllowPrivateHosts); err != nil {
		return err
	}
	text := n.Title + "\n" + n.Body
	payload, err := json.Marshal(map[string]any{
		"event": n.Kind,
		"text":  text, "content": text,
		"bot": map[string]any{"id": bot.ID, "name": bot.Name},
		"run": map[string]any{
			"id": run.ID, "status": status, "attempt": run.Attempt + 1,
			"task": ellipsize(run.Task, 500),
		},
		"title": n.Title, "body": n.Body,
		"createdAt": time.Now().UTC().Format(timeRFC3339),
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, bot.NotifyWebhookURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "herbie-bot-notifier")
	resp, err := s.notifyHTTPClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned %d", resp.StatusCode)
	}
	return nil
}

// validateWebhookURL checks a configured destination at save time.
func (s *Server) validateWebhookURL(ctx context.Context, raw string) error {
	if raw == "" {
		return nil
	}
	if utf8.RuneCountInString(raw) > maxWebhookURLChars {
		return errors.New("webhook URL is too long")
	}
	_, err := workflow.ValidatePublicURL(ctx, raw, s.deps.Cfg.ToolAllowPrivateHosts)
	return err
}

// ---- bot ops settings (create/update) ----

// botOpsInput is the operations block shared by bot create and update.
// Budgets are dollars (0 = unlimited).
type botOpsInput struct {
	BudgetDailyUSD   *float64 `json:"budgetDailyUsd"`
	BudgetMonthlyUSD *float64 `json:"budgetMonthlyUsd"`
	MaxRetries       *int     `json:"maxRetries"`
	NotifyOn         *string  `json:"notifyOn"`
	NotifyEmail      *bool    `json:"notifyEmail"`
	NotifyWebhookURL *string  `json:"notifyWebhookUrl"`
}

// applyTo validates the block and writes it into the patch.
func (in botOpsInput) applyTo(ctx context.Context, s *Server, p *storage.BotPatch) error {
	usd := func(v *float64, name string) (*int64, error) {
		if v == nil {
			return nil, nil
		}
		if *v < 0 || *v > maxBotBudgetUSD {
			return nil, fmt.Errorf("%s must be between 0 and %d", name, maxBotBudgetUSD)
		}
		m := usdToMicros(*v)
		return &m, nil
	}
	var err error
	if p.BudgetDailyMicroUSD, err = usd(in.BudgetDailyUSD, "budgetDailyUsd"); err != nil {
		return err
	}
	if p.BudgetMonthlyMicroUSD, err = usd(in.BudgetMonthlyUSD, "budgetMonthlyUsd"); err != nil {
		return err
	}
	if in.MaxRetries != nil {
		if *in.MaxRetries < 0 || *in.MaxRetries > maxBotRetries {
			return fmt.Errorf("maxRetries must be between 0 and %d", maxBotRetries)
		}
		p.MaxRetries = in.MaxRetries
	}
	if in.NotifyOn != nil {
		switch *in.NotifyOn {
		case botNotifyNone, botNotifyFailure, botNotifyAlways:
			p.NotifyOn = in.NotifyOn
		default:
			return errors.New("notifyOn must be none, failure or always")
		}
	}
	p.NotifyEmail = in.NotifyEmail
	if in.NotifyWebhookURL != nil {
		raw := strings.TrimSpace(*in.NotifyWebhookURL)
		if err := s.validateWebhookURL(ctx, raw); err != nil {
			return fmt.Errorf("invalid webhook URL: %w", err)
		}
		p.NotifyWebhookURL = &raw
	}
	return nil
}

// ---- inbox endpoints ----

type notificationDTO struct {
	ID        string  `json:"id"`
	BotID     string  `json:"botId"`
	RunID     string  `json:"runId"`
	Kind      string  `json:"kind"`
	Title     string  `json:"title"`
	Body      string  `json:"body"`
	ReadAt    *string `json:"readAt"`
	CreatedAt string  `json:"createdAt"`
}

func toNotificationDTO(n storage.BotNotification) notificationDTO {
	d := notificationDTO{ID: n.ID, BotID: n.BotID, RunID: n.RunID, Kind: n.Kind, Title: n.Title, Body: n.Body,
		CreatedAt: n.CreatedAt.UTC().Format(timeRFC3339)}
	d.ReadAt = formatTimePtr(n.ReadAt)
	return d
}

// handleListBotNotifications is the run inbox: newest first, with the
// unread badge count. ?unread=1 narrows to unread; ?limit caps (default 50).
func (s *Server) handleListBotNotifications(w http.ResponseWriter, r *http.Request) {
	if s.deps.BotNotifications == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "notifications not configured")
		return
	}
	userID, _ := userIDFrom(r.Context())
	limit := notificationsListN
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "invalid_limit", "limit must be a positive integer")
			return
		}
		limit = min(n, notificationsMaxN)
	}
	unreadOnly := r.URL.Query().Get("unread") == "1"
	items, err := s.deps.BotNotifications.List(r.Context(), userID, unreadOnly, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load notifications")
		return
	}
	unread, err := s.deps.BotNotifications.UnreadCount(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load notifications")
		return
	}
	out := make([]notificationDTO, len(items))
	for i, n := range items {
		out[i] = toNotificationDTO(n)
	}
	writeJSON(w, http.StatusOK, map[string]any{"notifications": out, "unread": unread})
}

// handleReadBotNotifications marks the given IDs read, or all when none.
func (s *Server) handleReadBotNotifications(w http.ResponseWriter, r *http.Request) {
	if s.deps.BotNotifications == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "notifications not configured")
		return
	}
	userID, _ := userIDFrom(r.Context())
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	if len(req.IDs) > notificationsMaxN {
		writeError(w, http.StatusBadRequest, "too_many_ids", "too many ids")
		return
	}
	n, err := s.deps.BotNotifications.MarkRead(r.Context(), userID, req.IDs)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "could not mark notifications read")
		return
	}
	unread, _ := s.deps.BotNotifications.UnreadCount(r.Context(), userID)
	writeJSON(w, http.StatusOK, map[string]any{"updated": n, "unread": unread})
}

const defaultBotMaxRetries = 2

func derefInt64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func derefIntOr(p *int, d int) int {
	if p == nil {
		return d
	}
	return *p
}

func derefStrOr(p *string, d string) string {
	if p == nil {
		return d
	}
	return *p
}
