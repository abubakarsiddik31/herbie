package storage

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Bot struct {
	ID              string
	UserID          string
	Name            string
	Emoji           string
	Color           string
	Instructions    string
	Model           string
	Temperature     *float64
	TopP            *float64
	MaxOutputTokens int
	Reasoning       string
	RagEnabled      bool
	IsArchived      bool
	// Operations settings. Budgets are micro-USD caps over the bot's own
	// run cost (UTC day/month; 0 = unlimited). MaxRetries bounds automatic
	// retries of failed runs. NotifyOn is none|failure|always.
	BudgetDailyMicroUSD   int64
	BudgetMonthlyMicroUSD int64
	MaxRetries            int
	NotifyOn              string
	NotifyEmail           bool
	NotifyWebhookURL      string
	// TemplateID is the built-in bot template this bot was created from
	// ("" for hand-made bots); unique per user.
	TemplateID string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// BotPatch carries optional bot changes. Pointer fields left nil are left
// unchanged. ClearTemperature resets the bot to the provider-default
// temperature (NULL), which Temperature being nil cannot express.
type BotPatch struct {
	Name             *string
	Emoji            *string
	Color            *string
	Instructions     *string
	Model            *string
	Temperature      *float64
	TopP             *float64
	ClearTopP        bool
	MaxOutputTokens  *int
	Reasoning        *string
	ClearTemperature bool
	RagEnabled       *bool
	IsArchived       *bool

	BudgetDailyMicroUSD   *int64
	BudgetMonthlyMicroUSD *int64
	MaxRetries            *int
	NotifyOn              *string
	NotifyEmail           *bool
	NotifyWebhookURL      *string
}

type Bots struct{ pool *pgxpool.Pool }

func NewBots(pool *pgxpool.Pool) *Bots { return &Bots{pool: pool} }

func (b *Bots) Create(ctx context.Context, bot Bot) (Bot, error) {
	// Zero-valued optional fields fall back to the schema defaults, the same
	// way Conversations.Create applies its defaults in Go. A plain bool cannot
	// express "unspecified", so RAG is on at creation; callers disable it via
	// Update.
	if bot.Emoji == "" {
		bot.Emoji = "🤖"
	}
	if bot.Color == "" {
		bot.Color = "sage"
	}
	bot.RagEnabled = true
	if bot.NotifyOn == "" {
		bot.NotifyOn = "failure"
	}
	row := b.pool.QueryRow(ctx, `
		INSERT INTO bots (user_id, name, emoji, color, instructions, model, temperature, top_p, max_output_tokens, reasoning, rag_enabled,
			budget_daily_micro_usd, budget_monthly_micro_usd, max_retries, notify_on, notify_email, notify_webhook_url, template_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)
		RETURNING id, emoji, color, is_archived, created_at, updated_at`,
		bot.UserID, bot.Name, bot.Emoji, bot.Color, bot.Instructions, bot.Model, bot.Temperature,
		bot.TopP, bot.MaxOutputTokens, SanitizeText(bot.Reasoning), bot.RagEnabled,
		bot.BudgetDailyMicroUSD, bot.BudgetMonthlyMicroUSD, bot.MaxRetries, bot.NotifyOn, bot.NotifyEmail, bot.NotifyWebhookURL, bot.TemplateID)
	err := row.Scan(&bot.ID, &bot.Emoji, &bot.Color, &bot.IsArchived, &bot.CreatedAt, &bot.UpdatedAt)
	if err != nil && bot.TemplateID != "" && isDuplicate(err) {
		// A concurrent instantiate of the same template won the race.
		return Bot{}, ErrDuplicate
	}
	return bot, err
}

func (b *Bots) Get(ctx context.Context, userID, id string) (Bot, error) {
	return scanBot(b.pool.QueryRow(ctx, `
		SELECT id, user_id, name, emoji, color, instructions, model, temperature, top_p, max_output_tokens, reasoning, rag_enabled, is_archived, budget_daily_micro_usd, budget_monthly_micro_usd, max_retries, notify_on, notify_email, notify_webhook_url, template_id, created_at, updated_at
		FROM bots WHERE id=$1 AND user_id=$2`, id, userID))
}

// GetByTemplate returns the user's bot created from the given template,
// archived or not (ErrNotFound when there is none). The unique index on
// (user_id, template_id) guarantees at most one.
func (b *Bots) GetByTemplate(ctx context.Context, userID, templateID string) (Bot, error) {
	return scanBot(b.pool.QueryRow(ctx, `
		SELECT id, user_id, name, emoji, color, instructions, model, temperature, top_p, max_output_tokens, reasoning, rag_enabled, is_archived, budget_daily_micro_usd, budget_monthly_micro_usd, max_retries, notify_on, notify_email, notify_webhook_url, template_id, created_at, updated_at
		FROM bots WHERE user_id=$1 AND template_id=$2 AND template_id <> ''`, userID, templateID))
}

func (b *Bots) List(ctx context.Context, userID string) ([]Bot, error) {
	rows, err := b.pool.Query(ctx, `
		SELECT id, user_id, name, emoji, color, instructions, model, temperature, top_p, max_output_tokens, reasoning, rag_enabled, is_archived, budget_daily_micro_usd, budget_monthly_micro_usd, max_retries, notify_on, notify_email, notify_webhook_url, template_id, created_at, updated_at
		FROM bots WHERE user_id=$1 AND is_archived=false ORDER BY updated_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Bot
	for rows.Next() {
		bot, err := scanBot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, bot)
	}
	return out, rows.Err()
}

func (b *Bots) Update(ctx context.Context, userID, id string, p BotPatch) (Bot, error) {
	bot, err := b.Get(ctx, userID, id)
	if err != nil {
		return Bot{}, err
	}
	if p.Name != nil {
		bot.Name = *p.Name
	}
	if p.Emoji != nil {
		bot.Emoji = *p.Emoji
	}
	if p.Color != nil {
		bot.Color = *p.Color
	}
	if p.Instructions != nil {
		bot.Instructions = *p.Instructions
	}
	if p.Model != nil {
		bot.Model = *p.Model
	}
	if p.Temperature != nil {
		bot.Temperature = p.Temperature
	}
	if p.ClearTemperature {
		bot.Temperature = nil
	}
	if p.ClearTopP {
		bot.TopP = nil
	} else if p.TopP != nil {
		bot.TopP = p.TopP
	}
	if p.MaxOutputTokens != nil {
		bot.MaxOutputTokens = *p.MaxOutputTokens
	}
	if p.Reasoning != nil {
		bot.Reasoning = *p.Reasoning
	}
	if p.RagEnabled != nil {
		bot.RagEnabled = *p.RagEnabled
	}
	if p.IsArchived != nil {
		bot.IsArchived = *p.IsArchived
	}
	if p.BudgetDailyMicroUSD != nil {
		bot.BudgetDailyMicroUSD = *p.BudgetDailyMicroUSD
	}
	if p.BudgetMonthlyMicroUSD != nil {
		bot.BudgetMonthlyMicroUSD = *p.BudgetMonthlyMicroUSD
	}
	if p.MaxRetries != nil {
		bot.MaxRetries = *p.MaxRetries
	}
	if p.NotifyOn != nil {
		bot.NotifyOn = *p.NotifyOn
	}
	if p.NotifyEmail != nil {
		bot.NotifyEmail = *p.NotifyEmail
	}
	if p.NotifyWebhookURL != nil {
		bot.NotifyWebhookURL = *p.NotifyWebhookURL
	}
	row := b.pool.QueryRow(ctx, `
		UPDATE bots SET name=$3, emoji=$4, color=$5, instructions=$6, model=$7, temperature=$8,
			top_p=$9, max_output_tokens=$10, reasoning=$11, rag_enabled=$12, is_archived=$13,
			budget_daily_micro_usd=$14, budget_monthly_micro_usd=$15, max_retries=$16, notify_on=$17, notify_email=$18, notify_webhook_url=$19, updated_at=now()
		WHERE id=$1 AND user_id=$2 RETURNING created_at, updated_at`,
		id, userID, bot.Name, bot.Emoji, bot.Color, bot.Instructions, bot.Model, bot.Temperature,
		bot.TopP, bot.MaxOutputTokens, SanitizeText(bot.Reasoning), bot.RagEnabled, bot.IsArchived,
		bot.BudgetDailyMicroUSD, bot.BudgetMonthlyMicroUSD, bot.MaxRetries, bot.NotifyOn, bot.NotifyEmail, bot.NotifyWebhookURL)
	if err := row.Scan(&bot.CreatedAt, &bot.UpdatedAt); err != nil {
		return Bot{}, err
	}
	return bot, nil
}

func (b *Bots) Delete(ctx context.Context, userID, id string) error {
	tag, err := b.pool.Exec(ctx, `DELETE FROM bots WHERE id=$1 AND user_id=$2`, id, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (b *Bots) Count(ctx context.Context, userID string) (int, error) {
	var n int
	err := b.pool.QueryRow(ctx, `SELECT count(*) FROM bots WHERE user_id=$1 AND is_archived=false`, userID).Scan(&n)
	return n, err
}

func scanBot(r interface{ Scan(...any) error }) (Bot, error) {
	var bot Bot
	err := r.Scan(&bot.ID, &bot.UserID, &bot.Name, &bot.Emoji, &bot.Color, &bot.Instructions, &bot.Model, &bot.Temperature,
		&bot.TopP, &bot.MaxOutputTokens, &bot.Reasoning, &bot.RagEnabled, &bot.IsArchived, &bot.BudgetDailyMicroUSD, &bot.BudgetMonthlyMicroUSD, &bot.MaxRetries, &bot.NotifyOn, &bot.NotifyEmail, &bot.NotifyWebhookURL, &bot.TemplateID, &bot.CreatedAt, &bot.UpdatedAt)
	if errors.Is(err, pgxErrNoRows) {
		return Bot{}, ErrNotFound
	}
	return bot, err
}
