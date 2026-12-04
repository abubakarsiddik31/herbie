package httpapi

import (
	"errors"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/budget"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

const (
	maxBudgetTokens = int64(1_000_000_000_000_000) // 1e15
	maxBudgetUSD    = 1_000_000_000.0
	maxSuspendNote  = 500
)

func usdToMicros(usd float64) int64 { return int64(math.Round(usd * 1e6)) }

func microsToCap(m int64) float64 { return float64(m) / 1e6 }

// budgetLimitsDTO carries a user's cap overrides: null inherits the default,
// 0 is explicitly unlimited, a positive value is the cap.
type budgetLimitsDTO struct {
	DailyTokens   *int64   `json:"dailyTokens"`
	MonthlyTokens *int64   `json:"monthlyTokens"`
	DailyUsd      *float64 `json:"dailyUsd"`
	MonthlyUsd    *float64 `json:"monthlyUsd"`
}

func microsPtrToUSD(m *int64) *float64 {
	if m == nil {
		return nil
	}
	v := microsToCap(*m)
	return &v
}

func limitsDTOFrom(l storage.BudgetLimits) budgetLimitsDTO {
	return budgetLimitsDTO{
		DailyTokens: l.DailyTokens, MonthlyTokens: l.MonthlyTokens,
		DailyUsd: microsPtrToUSD(l.DailyMicroUSD), MonthlyUsd: microsPtrToUSD(l.MonthlyMicroUSD),
	}
}

func (d budgetLimitsDTO) toStorage() (storage.BudgetLimits, string) {
	var l storage.BudgetLimits
	for _, f := range []struct {
		name string
		src  *int64
		dst  **int64
	}{
		{"dailyTokens", d.DailyTokens, &l.DailyTokens},
		{"monthlyTokens", d.MonthlyTokens, &l.MonthlyTokens},
	} {
		if f.src == nil {
			continue
		}
		if *f.src < 0 || *f.src > maxBudgetTokens {
			return l, f.name + " must be between 0 and 1e15"
		}
		v := *f.src
		*f.dst = &v
	}
	for _, f := range []struct {
		name string
		src  *float64
		dst  **int64
	}{
		{"dailyUsd", d.DailyUsd, &l.DailyMicroUSD},
		{"monthlyUsd", d.MonthlyUsd, &l.MonthlyMicroUSD},
	} {
		if f.src == nil {
			continue
		}
		if math.IsNaN(*f.src) || math.IsInf(*f.src, 0) || *f.src < 0 || *f.src > maxBudgetUSD {
			return l, f.name + " must be between 0 and 1e9"
		}
		v := usdToMicros(*f.src)
		*f.dst = &v
	}
	return l, ""
}

type effectiveLimitsDTO struct {
	DailyTokens   int64   `json:"dailyTokens"`
	MonthlyTokens int64   `json:"monthlyTokens"`
	DailyUsd      float64 `json:"dailyUsd"`
	MonthlyUsd    float64 `json:"monthlyUsd"`
}

func effectiveDTO(l budget.Limits) effectiveLimitsDTO {
	return effectiveLimitsDTO{
		DailyTokens: l.DailyTokens, MonthlyTokens: l.MonthlyTokens,
		DailyUsd: microsToCap(l.DailyMicroUSD), MonthlyUsd: microsToCap(l.MonthlyMicroUSD),
	}
}

type spendDTO struct {
	DayTokens    int64   `json:"dayTokens"`
	MonthTokens  int64   `json:"monthTokens"`
	DayCostUsd   float64 `json:"dayCostUsd"`
	MonthCostUsd float64 `json:"monthCostUsd"`
}

func spendDTOFrom(s budget.Spend) spendDTO {
	return spendDTO{
		DayTokens: s.DayTokens, MonthTokens: s.MonthTokens,
		DayCostUsd: microsToCap(s.DayMicros), MonthCostUsd: microsToCap(s.MonthMicros),
	}
}

type adminBudgetDTO struct {
	Limits    budgetLimitsDTO    `json:"limits"`
	Effective effectiveLimitsDTO `json:"effective"`
	Usage     spendDTO           `json:"usage"`
	State     budget.State       `json:"state"`
}

func (s *Server) adminBudgetFor(row storage.UserBudget, ws storage.WindowSpend) adminBudgetDTO {
	eff := budget.Resolve(overridesOf(row.Limits), s.defaultLimits())
	spend := budget.Spend{DayTokens: ws.DayTokens, MonthTokens: ws.MonthTokens, DayMicros: ws.DayMicros, MonthMicros: ws.MonthMicros}
	return adminBudgetDTO{
		Limits: limitsDTOFrom(row.Limits), Effective: effectiveDTO(eff), Usage: spendDTOFrom(spend),
		State: budget.Evaluate(eff, spend, s.warnPercent()).State,
	}
}

type adminBudgetStatusDTO struct {
	Suspended       bool           `json:"suspended"`
	SuspendedReason string         `json:"suspendedReason"`
	Budget          adminBudgetDTO `json:"budget"`
}

// adminBudgetBlock is the per-user suspended + budget fields the user list
// carries. It reads every stored row and every user's month spend in one
// query each.
func (s *Server) adminBudgetBlocks(r *http.Request) (map[string]adminBudgetStatusDTO, error) {
	rows := map[string]storage.UserBudget{}
	spends := map[string]storage.WindowSpend{}
	if s.deps.Budgets != nil {
		var err error
		if rows, err = s.deps.Budgets.ListAll(r.Context()); err != nil {
			return nil, err
		}
	}
	if s.deps.Spend != nil {
		dayStart, _, monthStart, _ := budget.Windows(s.now())
		var err error
		if spends, err = s.deps.Spend.WindowSpendAll(r.Context(), dayStart, monthStart); err != nil {
			return nil, err
		}
	}
	out := map[string]adminBudgetStatusDTO{}
	for id, row := range rows {
		out[id] = adminBudgetStatusDTO{Suspended: row.Suspended(), SuspendedReason: row.SuspendedReason, Budget: s.adminBudgetFor(row, spends[id])}
	}
	for id, ws := range spends {
		if _, ok := out[id]; !ok {
			out[id] = adminBudgetStatusDTO{Budget: s.adminBudgetFor(storage.UserBudget{UserID: id}, ws)}
		}
	}
	return out, nil
}

func (s *Server) adminBudgetBlockFor(id string, blocks map[string]adminBudgetStatusDTO) adminBudgetStatusDTO {
	if b, ok := blocks[id]; ok {
		return b
	}
	return adminBudgetStatusDTO{Budget: s.adminBudgetFor(storage.UserBudget{UserID: id}, storage.WindowSpend{})}
}

func (s *Server) auditBudgetAction(r *http.Request, callerID, action, summary string) {
	if s.deps.Audits == nil {
		return
	}
	_ = s.deps.Audits.RecordToolAudit(r.Context(), storage.ToolAuditLog{
		UserID: callerID, CallerType: "admin", CallerID: callerID,
		ToolName: "budget", Action: action, InputSummary: summary,
		Status: "success", CreatedAt: time.Now(),
	})
}

func (s *Server) adminBudgetStoreReady(w http.ResponseWriter) bool {
	if s.deps.Users == nil || s.deps.Budgets == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "budget management not configured")
		return false
	}
	return true
}

func (s *Server) handleAdminSetBudget(w http.ResponseWriter, r *http.Request) {
	if !s.adminBudgetStoreReady(w) {
		return
	}
	callerID, _ := userIDFrom(r.Context())
	targetID := r.PathValue("id")
	var req budgetLimitsDTO
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid json body")
		return
	}
	limits, problem := req.toStorage()
	if problem != "" {
		writeError(w, http.StatusBadRequest, "validation_error", problem)
		return
	}
	if err := s.deps.Budgets.SetLimits(r.Context(), targetID, limits, callerID); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "user not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not update budget")
		return
	}
	s.invalidateBudget(targetID)
	s.auditBudgetAction(r, callerID, "update_budget", "target="+targetID)
	row, err := s.deps.Budgets.Get(r.Context(), targetID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load budget")
		return
	}
	var ws storage.WindowSpend
	if s.deps.Spend != nil {
		ws, _ = s.spendWindows(r, targetID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": targetID, "budget": s.adminBudgetFor(row, ws)})
}

func (s *Server) spendWindows(r *http.Request, userID string) (storage.WindowSpend, error) {
	dayStart, _, monthStart, _ := budget.Windows(s.now())
	return s.deps.Spend.WindowSpend(r.Context(), userID, dayStart, monthStart)
}

// suspendTarget validates a suspension request: the target must exist and
// must not be the caller or any admin (which would lock operators out).
func (s *Server) suspendTarget(w http.ResponseWriter, r *http.Request, callerID, targetID string) bool {
	if callerID == targetID {
		writeError(w, http.StatusBadRequest, "lockout_prevented", "you cannot suspend your own account")
		return false
	}
	users, err := s.deps.Users.List(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load users")
		return false
	}
	for _, u := range users {
		if u.ID != targetID {
			continue
		}
		if u.Role == "admin" {
			writeError(w, http.StatusBadRequest, "lockout_prevented", "administrators cannot be suspended")
			return false
		}
		return true
	}
	writeError(w, http.StatusNotFound, "not_found", "user not found")
	return false
}

func (s *Server) handleAdminSuspend(w http.ResponseWriter, r *http.Request) {
	if !s.adminBudgetStoreReady(w) {
		return
	}
	callerID, _ := userIDFrom(r.Context())
	targetID := r.PathValue("id")
	var req struct {
		Reason string `json:"reason"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSON(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid json body")
			return
		}
	}
	reason := strings.TrimSpace(storage.SanitizeText(req.Reason))
	if len([]rune(reason)) > maxSuspendNote {
		writeError(w, http.StatusBadRequest, "validation_error", "reason is too long")
		return
	}
	if !s.suspendTarget(w, r, callerID, targetID) {
		return
	}
	if err := s.deps.Budgets.Suspend(r.Context(), targetID, reason, callerID); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "user not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not suspend user")
		return
	}
	s.invalidateBudget(targetID)
	s.auditBudgetAction(r, callerID, "suspend", "target="+targetID)
	writeJSON(w, http.StatusOK, map[string]any{"id": targetID, "suspended": true, "suspendedReason": reason})
}

func (s *Server) handleAdminUnsuspend(w http.ResponseWriter, r *http.Request) {
	if !s.adminBudgetStoreReady(w) {
		return
	}
	callerID, _ := userIDFrom(r.Context())
	targetID := r.PathValue("id")
	if err := s.deps.Budgets.Unsuspend(r.Context(), targetID, callerID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not unsuspend user")
		return
	}
	s.invalidateBudget(targetID)
	s.auditBudgetAction(r, callerID, "unsuspend", "target="+targetID)
	writeJSON(w, http.StatusOK, map[string]any{"id": targetID, "suspended": false, "suspendedReason": ""})
}

type windowDTO struct {
	Tokens   usedLimitDTO `json:"tokens"`
	CostUsd  usedLimitDTO `json:"costUsd"`
	ResetsAt string       `json:"resetsAt"`
}

// usedLimitDTO pairs spend with its cap; a limit of 0 means unlimited.
type usedLimitDTO struct {
	Used  float64 `json:"used"`
	Limit float64 `json:"limit"`
}

type userBudgetDTO struct {
	State           budget.State `json:"state"`
	Suspended       bool         `json:"suspended"`
	SuspendedReason string       `json:"suspendedReason,omitempty"`
	WarnPercent     int          `json:"warnPercent"`
	Breach          *breachDTO   `json:"breach"`
	Daily           windowDTO    `json:"daily"`
	Monthly         windowDTO    `json:"monthly"`
}

type breachDTO struct {
	Window string `json:"window"`
	Metric string `json:"metric"`
}

// handleUsageBudget reports the caller's spend against their effective caps
// for the current UTC day and month, plus suspension state. It is a read, so
// suspended users can still see why they are blocked.
func (s *Server) handleUsageBudget(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	now := s.now()
	_, nextDay, _, nextMonth := budget.Windows(now)
	out := userBudgetDTO{State: budget.StateOK, WarnPercent: s.warnPercent()}
	var row storage.UserBudget
	if s.budgetsEnabled() {
		var err error
		if row, err = s.deps.Budgets.Get(r.Context(), userID); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not load budget")
			return
		}
	}
	eff := budget.Resolve(overridesOf(row.Limits), s.defaultLimits())
	var spend budget.Spend
	if s.deps.Spend != nil {
		var err error
		if spend, _, err = s.spendNow(r.Context(), userID); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not load usage")
			return
		}
	}
	status := budget.Evaluate(eff, spend, out.WarnPercent)
	out.State = status.State
	if status.Breach != nil {
		out.Breach = &breachDTO{Window: string(status.Breach.Window), Metric: string(status.Breach.Metric)}
	}
	out.Suspended, out.SuspendedReason = row.Suspended(), row.SuspendedReason
	out.Daily = windowDTO{
		Tokens:   usedLimitDTO{Used: float64(spend.DayTokens), Limit: float64(eff.DailyTokens)},
		CostUsd:  usedLimitDTO{Used: microsToCap(spend.DayMicros), Limit: microsToCap(eff.DailyMicroUSD)},
		ResetsAt: nextDay.UTC().Format(timeRFC3339),
	}
	out.Monthly = windowDTO{
		Tokens:   usedLimitDTO{Used: float64(spend.MonthTokens), Limit: float64(eff.MonthlyTokens)},
		CostUsd:  usedLimitDTO{Used: microsToCap(spend.MonthMicros), Limit: microsToCap(eff.MonthlyMicroUSD)},
		ResetsAt: nextMonth.UTC().Format(timeRFC3339),
	}
	writeJSON(w, http.StatusOK, out)
}
