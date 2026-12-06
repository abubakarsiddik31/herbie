package httpapi

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/abubakarsiddik31/golem"
	"github.com/abubakarsiddik31/golem-chatbot/internal/budget"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

// BudgetStore bridges per-user cap overrides and suspension to storage.
type BudgetStore interface {
	Get(ctx context.Context, userID string) (storage.UserBudget, error)
	ListAll(ctx context.Context) (map[string]storage.UserBudget, error)
	SetLimits(ctx context.Context, userID string, l storage.BudgetLimits, updatedBy string) error
	Suspend(ctx context.Context, userID, reason, updatedBy string) error
	Unsuspend(ctx context.Context, userID, updatedBy string) error
}

var _ BudgetStore = (*storage.Budgets)(nil)

// SpendStore reads ledger totals over the current UTC windows.
type SpendStore interface {
	WindowSpend(ctx context.Context, userID string, dayStart, monthStart time.Time) (storage.WindowSpend, error)
	WindowSpendAll(ctx context.Context, dayStart, monthStart time.Time) (map[string]storage.WindowSpend, error)
}

var _ SpendStore = (*storage.Usage)(nil)

const (
	// budgetCacheTTL bounds how stale a suspension or cap change can be
	// when it was made by another process; admin writes in this process
	// invalidate the cache immediately.
	budgetCacheTTL = 5 * time.Second
	// defaultRunTokenCap is the per-run hard stop assumed when the agent
	// reports none (it is 300k in production).
	defaultRunTokenCap = 300_000
	defaultWarnPercent = 80

	budgetReachedMessage = "usage budget reached"
)

// budgetRuntime is the in-process budget state. Its zero value is ready; the
// reservation ledger and cache are created on first use so test servers
// built directly still work.
type budgetRuntime struct {
	once  sync.Once
	res   *budget.Reservations
	mu    sync.Mutex
	cache map[string]cachedBudget
}

type cachedBudget struct {
	row storage.UserBudget
	at  time.Time
}

func (b *budgetRuntime) reservations() *budget.Reservations {
	b.once.Do(func() { b.res = budget.NewReservations() })
	return b.res
}

func (s *Server) now() time.Time {
	if s.deps.Now != nil {
		return s.deps.Now()
	}
	return time.Now()
}

func (s *Server) budgetsEnabled() bool { return s.deps.Budgets != nil }

func (s *Server) defaultLimits() budget.Limits {
	b := s.deps.Cfg.Budget
	return s.cp.defaultsOver(budget.Limits{
		DailyTokens: b.DailyTokens, MonthlyTokens: b.MonthlyTokens,
		DailyMicroUSD: b.DailyMicroUSD, MonthlyMicroUSD: b.MonthlyMicroUSD,
	})
}

func (s *Server) envDefaultLimits() budget.Limits {
	b := s.deps.Cfg.Budget
	return budget.Limits{
		DailyTokens: b.DailyTokens, MonthlyTokens: b.MonthlyTokens,
		DailyMicroUSD: b.DailyMicroUSD, MonthlyMicroUSD: b.MonthlyMicroUSD,
	}
}

func (s *Server) warnPercent() int {
	if p := s.deps.Cfg.Budget.WarnPercent; p > 0 {
		return p
	}
	return defaultWarnPercent
}

func (s *Server) runTokenCap() int64 {
	if s.deps.Agent != nil {
		if c := s.deps.Agent.TokenCap(); c > 0 {
			return int64(c)
		}
	}
	return defaultRunTokenCap
}

func overridesOf(l storage.BudgetLimits) budget.Overrides {
	return budget.Overrides{
		DailyTokens: l.DailyTokens, MonthlyTokens: l.MonthlyTokens,
		DailyMicroUSD: l.DailyMicroUSD, MonthlyMicroUSD: l.MonthlyMicroUSD,
	}
}

// budgetRow returns the user's stored budget row through a short cache.
func (s *Server) budgetRow(ctx context.Context, userID string) (storage.UserBudget, error) {
	rt := &s.bud
	rt.mu.Lock()
	if c, ok := rt.cache[userID]; ok && s.now().Sub(c.at) < budgetCacheTTL {
		rt.mu.Unlock()
		return c.row, nil
	}
	rt.mu.Unlock()
	row, err := s.deps.Budgets.Get(ctx, userID)
	if err != nil {
		return storage.UserBudget{}, err
	}
	rt.mu.Lock()
	if rt.cache == nil {
		rt.cache = map[string]cachedBudget{}
	}
	rt.cache[userID] = cachedBudget{row: row, at: s.now()}
	rt.mu.Unlock()
	return row, nil
}

func (s *Server) invalidateBudget(userID string) {
	s.bud.mu.Lock()
	delete(s.bud.cache, userID)
	s.bud.mu.Unlock()
}

// tokenPriceMicros is the worst-case price of one token for the model in
// micro-USD (USD per 1M tokens equals micro-USD per token). The auto alias
// may land on any catalog model, so it takes the table maximum.
func (s *Server) tokenPriceMicros(modelID string) float64 {
	t := s.deps.Rates
	rate := func(model string) float64 {
		r := t.RatesFor(model)
		return math.Max(r.ChatInputPerM, r.ChatOutputPerM)
	}
	if modelID != chat.AutoModelID && modelID != "" {
		return rate(modelID)
	}
	best := rate("")
	for m := range t.ByModel {
		best = math.Max(best, rate(m))
	}
	return best
}

func (s *Server) spendNow(ctx context.Context, userID string) (budget.Spend, time.Time, error) {
	now := s.now()
	dayStart, _, monthStart, _ := budget.Windows(now)
	ws, err := s.deps.Spend.WindowSpend(ctx, userID, dayStart, monthStart)
	if err != nil {
		return budget.Spend{}, now, err
	}
	return budget.Spend{DayTokens: ws.DayTokens, MonthTokens: ws.MonthTokens, DayMicros: ws.DayMicros, MonthMicros: ws.MonthMicros}, now, nil
}

// budgetDenial is a refused admission: 403 for a suspended account, 429 for
// an exhausted cap (with the dimension that decided it), 500 when the check
// itself failed.
type budgetDenial struct {
	status   int
	code     string
	message  string
	breach   *budget.Breach
	resetsAt time.Time
}

var noRelease = func() {}

// admit decides whether userID may start a run. On success it returns the
// release to call once the run's ledger write has landed, and tightens
// spec.MaxTotalTokens to the user's remaining headroom. Without a budget
// store, or with no cap in force, it admits unconditionally.
func (s *Server) admit(ctx context.Context, userID string, spec *chat.RunSpec) (func(), *budgetDenial) {
	if !s.budgetsEnabled() {
		return noRelease, nil
	}
	row, err := s.budgetRow(ctx, userID)
	if err != nil {
		s.deps.Log.Error("load user budget", "err", err, "user_id", userID)
		return nil, &budgetDenial{status: http.StatusInternalServerError, code: "internal", message: "could not check usage budget"}
	}
	if row.Suspended() {
		return nil, suspendedDenial(row)
	}
	limits := budget.Resolve(overridesOf(row.Limits), s.defaultLimits())
	if limits.Unlimited() || s.deps.Spend == nil {
		return noRelease, nil
	}
	price := s.tokenPriceMicros(spec.Model)
	var decision budget.Decision
	var now time.Time
	release, err := s.bud.reservations().Reserve(userID, func(held budget.Held) (*budget.Held, error) {
		spend, at, serr := s.spendNow(ctx, userID)
		if serr != nil {
			return nil, serr
		}
		now = at
		decision = budget.Admit(limits, spend, held, price, s.runTokenCap())
		if decision.Blocked {
			return nil, nil
		}
		return &decision.Reserve, nil
	})
	if err != nil {
		s.deps.Log.Error("check usage budget", "err", err, "user_id", userID)
		return nil, &budgetDenial{status: http.StatusInternalServerError, code: "internal", message: "could not check usage budget"}
	}
	if decision.Blocked {
		b := decision.Breach
		return nil, &budgetDenial{
			status: http.StatusTooManyRequests, code: "budget_exceeded", message: "usage budget reached",
			breach: &b, resetsAt: budget.ResetsAt(now, b.Window),
		}
	}
	if decision.Limited {
		spec.MaxTotalTokens = int(decision.Ceiling)
		spec.BudgetLimited = true
	}
	return release, nil
}

func suspendedDenial(row storage.UserBudget) *budgetDenial {
	msg := "this account is suspended"
	if r := strings.TrimSpace(row.SuspendedReason); r != "" {
		msg += ": " + r
	}
	return &budgetDenial{status: http.StatusForbidden, code: "account_suspended", message: msg}
}

// admitRun is admit for HTTP handlers: on refusal it writes the response and
// reports ok=false. Callers invoke it right after beginRun and before any
// message row is written, so a refused request leaves no orphan prompt.
func (s *Server) admitRun(w http.ResponseWriter, ctx context.Context, userID string, spec *chat.RunSpec) (release func(), ok bool) {
	release, denial := s.admit(ctx, userID, spec)
	if denial != nil {
		writeBudgetDenial(w, denial)
		return nil, false
	}
	return release, true
}

func writeBudgetDenial(w http.ResponseWriter, d *budgetDenial) {
	body := map[string]any{"code": d.code, "message": d.message}
	if d.breach != nil {
		body["window"] = string(d.breach.Window)
		body["metric"] = string(d.breach.Metric)
		body["limit"] = breachAmount(d.breach.Metric, d.breach.Limit)
		body["used"] = breachAmount(d.breach.Metric, d.breach.Used)
		body["resetsAt"] = d.resetsAt.UTC().Format(timeRFC3339)
		if secs := int(time.Until(d.resetsAt).Seconds()); secs > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(secs))
		}
	}
	writeJSON(w, d.status, map[string]any{"error": body})
}

func breachAmount(m budget.Metric, v int64) any {
	if m == budget.USD {
		return microsToUSD(v)
	}
	return v
}

// budgetDenialFor is a cheap, reservation-free check: it refuses a suspended
// account or one whose cap is already reached. Lookup failures read as open;
// callers that must fail closed use admit.
func (s *Server) budgetDenialFor(ctx context.Context, userID string) *budgetDenial {
	if !s.budgetsEnabled() {
		return nil
	}
	row, err := s.budgetRow(ctx, userID)
	if err != nil {
		return nil
	}
	if row.Suspended() {
		return suspendedDenial(row)
	}
	limits := budget.Resolve(overridesOf(row.Limits), s.defaultLimits())
	if limits.Unlimited() || s.deps.Spend == nil {
		return nil
	}
	spend, now, err := s.spendNow(ctx, userID)
	if err != nil {
		return nil
	}
	if st := budget.Evaluate(limits, spend, 0); st.State == budget.StateExceeded {
		return &budgetDenial{
			status: http.StatusTooManyRequests, code: "budget_exceeded", message: budgetReachedMessage,
			breach: st.Breach, resetsAt: budget.ResetsAt(now, st.Breach.Window),
		}
	}
	return nil
}

// budgetBlocked reports whether best-effort background spend (auto-titles,
// semantic search) should be skipped: the account is suspended or a cap is
// already reached. These paths degrade; they never gate.
func (s *Server) budgetBlocked(ctx context.Context, userID string) bool {
	return s.budgetDenialFor(ctx, userID) != nil
}

// BudgetBlocked is the exported form used by background workers outside the
// package (the document-ingest queue) to skip spend for suspended or
// over-cap owners. Lookup failures read as open, like budgetBlocked.
func (s *Server) BudgetBlocked(ctx context.Context, userID string) bool {
	return s.budgetBlocked(ctx, userID)
}

// suspended reports whether the account is administratively suspended.
// Lookup failures read as active so a DB blip does not lock everyone out;
// run admission, which fails closed, still checks again.
func (s *Server) suspended(ctx context.Context, userID string) (storage.UserBudget, bool) {
	if !s.budgetsEnabled() {
		return storage.UserBudget{}, false
	}
	row, err := s.budgetRow(ctx, userID)
	if err != nil {
		return storage.UserBudget{}, false
	}
	return row, row.Suspended()
}

// suspendedAllowed lists what a suspended user may still do: read anything,
// delete their own account, revoke sessions, and revoke API keys (a leaked
// key must stay revocable while suspended).
func suspendedAllowed(r *http.Request) bool {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	case http.MethodPost:
		return r.URL.Path == "/api/account/delete"
	case http.MethodDelete:
		return r.URL.Path == "/api/account/sessions" || strings.HasPrefix(r.URL.Path, "/api/account/sessions/") ||
			strings.HasPrefix(r.URL.Path, "/api/api-keys/")
	}
	return false
}

// requireActive is deny-by-default for suspended accounts: only the
// requests suspendedAllowed names get through. The role in the JWT cannot
// carry suspension, so this reads the (cached) budget row.
type activeGate struct {
	serve http.Handler
	inner http.Handler
}

// Handler keeps the wrapped mux's pattern visible to requireAuth's route label.
func (g activeGate) Handler(r *http.Request) (http.Handler, string) {
	return g.serve, patternOf(g.inner, r)
}

func (s *Server) requireActive(next http.Handler) http.Handler {
	return activeGate{inner: next, serve: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !suspendedAllowed(r) {
			userID, _ := userIDFrom(r.Context())
			if row, sus := s.suspended(r.Context(), userID); sus {
				writeBudgetDenial(w, suspendedDenial(row))
				return
			}
		}
		next.ServeHTTP(w, r)
	})}
}

// budgetCutoff reports whether err is a run that stopped at the token bound
// a user budget set (rather than the per-run hard stop).
func budgetCutoff(spec chat.RunSpec, err error) bool {
	if !spec.BudgetLimited {
		return false
	}
	var limitErr *golem.UsageLimitError
	return errors.As(err, &limitErr) && limitErr.Kind == "total token"
}

func (g activeGate) ServeHTTP(w http.ResponseWriter, r *http.Request) { g.serve.ServeHTTP(w, r) }
