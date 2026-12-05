package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth/authtest"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

type adminBudgetEnv struct {
	srv     *Server
	h       http.Handler
	admin   string
	user    string
	users   *fakeAdminUsersStore
	budgets *fakeBudgets
	spend   *fakeSpend
	audits  *fakeAuditStore
}

func newAdminBudgetEnv(t *testing.T, def config.BudgetConfig) *adminBudgetEnv {
	t.Helper()
	secret := "0123456789abcdef0123456789abcdef"
	tm, err := auth.NewTokenMaker(secret)
	if err != nil {
		t.Fatal(err)
	}
	fakeUsers := authtest.NewFakeUsers()
	svc, err := auth.NewService(fakeUsers, authtest.NewFakeRefreshStore(), authtest.NewFakeOAuthStore(fakeUsers), secret)
	if err != nil {
		t.Fatal(err)
	}
	e := &adminBudgetEnv{
		users: &fakeAdminUsersStore{users: []auth.UserRecord{
			{ID: "admin-1", Email: "admin@test.dev", Role: "admin", CreatedAt: time.Now()},
			{ID: "admin-2", Email: "admin2@test.dev", Role: "admin", CreatedAt: time.Now()},
			{ID: "u-1", Email: "user@test.dev", Role: "user", CreatedAt: time.Now()},
		}},
		budgets: newFakeBudgets(), audits: &fakeAuditStore{},
	}
	e.spend = &fakeSpend{usage: newFakeUsage()}
	e.srv, e.h = newServer(ServerDeps{
		Cfg:    config.Config{FrontendOrigin: "http://localhost:5173", Budget: def},
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:   svc,
		Tokens: tm,
		Users:  e.users, Audits: e.audits,
		Budgets: e.budgets, Spend: e.spend,
	})
	e.admin, _, _ = tm.IssueWithRole("admin-1", "admin", time.Now())
	e.user, _, _ = tm.IssueWithRole("u-1", "user", time.Now())
	return e
}

func (e *adminBudgetEnv) call(token, method, path string, body any) *httptest.ResponseRecorder {
	return doJSON(e.h, method, path, token, body)
}

func TestAdminBudgetEndpointsRequireAdmin(t *testing.T) {
	e := newAdminBudgetEnv(t, config.BudgetConfig{})
	for _, ep := range []struct{ method, path string }{
		{http.MethodPut, "/api/admin/users/u-1/budget"},
		{http.MethodPost, "/api/admin/users/u-1/suspend"},
		{http.MethodPost, "/api/admin/users/u-1/unsuspend"},
	} {
		if rec := e.call("", ep.method, ep.path, map[string]any{}); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s unauthenticated = %d", ep.method, ep.path, rec.Code)
		}
		if rec := e.call(e.user, ep.method, ep.path, map[string]any{}); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s as user = %d", ep.method, ep.path, rec.Code)
		}
	}
	if len(e.budgets.rows) != 0 {
		t.Fatalf("a refused call changed state: %+v", e.budgets.rows)
	}
}

func TestAdminSetBudgetSerialisesNullZeroAndValues(t *testing.T) {
	e := newAdminBudgetEnv(t, config.BudgetConfig{DailyTokens: 500, MonthlyMicroUSD: 9_000_000})
	rec := e.call(e.admin, http.MethodPut, "/api/admin/users/u-1/budget", map[string]any{
		"dailyTokens": 1000, "monthlyTokens": 0, "dailyUsd": 1.5, "monthlyUsd": nil,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("set budget: %d %s", rec.Code, rec.Body.String())
	}
	got := e.budgets.rows["u-1"].Limits
	if got.DailyTokens == nil || *got.DailyTokens != 1000 ||
		got.MonthlyTokens == nil || *got.MonthlyTokens != 0 ||
		got.DailyMicroUSD == nil || *got.DailyMicroUSD != 1_500_000 ||
		got.MonthlyMicroUSD != nil {
		t.Fatalf("stored limits = %+v", got)
	}
	var body struct {
		Budget adminBudgetDTO `json:"budget"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Budget.Limits.MonthlyUsd != nil || body.Budget.Limits.DailyUsd == nil || *body.Budget.Limits.DailyUsd != 1.5 {
		t.Fatalf("limits echo = %+v", body.Budget.Limits)
	}
	// Effective: explicit values, 0 = unlimited, null inherits the default.
	if eff := body.Budget.Effective; eff.DailyTokens != 1000 || eff.MonthlyTokens != 0 || eff.DailyUsd != 1.5 || eff.MonthlyUsd != 9 {
		t.Fatalf("effective = %+v", eff)
	}
	if len(e.audits.audits) != 1 || e.audits.audits[0].Action != "update_budget" || e.audits.audits[0].CallerID != "admin-1" {
		t.Fatalf("audit = %+v", e.audits.audits)
	}

	// An empty body clears every override back to inherit.
	if rec := e.call(e.admin, http.MethodPut, "/api/admin/users/u-1/budget", map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("clear: %d", rec.Code)
	}
	if l := e.budgets.rows["u-1"].Limits; l.DailyTokens != nil || l.DailyMicroUSD != nil {
		t.Fatalf("limits not cleared: %+v", l)
	}
}

func TestAdminSetBudgetValidation(t *testing.T) {
	e := newAdminBudgetEnv(t, config.BudgetConfig{})
	for name, body := range map[string]string{
		"negative tokens":   `{"dailyTokens": -1}`,
		"fractional tokens": `{"dailyTokens": 1.5}`,
		"string tokens":     `{"dailyTokens": "lots"}`,
		"negative usd":      `{"dailyUsd": -0.01}`,
		"huge tokens":       `{"monthlyTokens": 9000000000000000}`,
		"huge usd":          `{"monthlyUsd": 1e12}`,
		"not json":          `nope`,
	} {
		req := httptest.NewRequest(http.MethodPut, "/api/admin/users/u-1/budget", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+e.admin)
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if len(e.budgets.rows) != 0 {
		t.Fatalf("invalid input wrote state: %+v", e.budgets.rows)
	}
}

func TestAdminSetBudgetTakesEffectImmediately(t *testing.T) {
	e := newAdminBudgetEnv(t, config.BudgetConfig{})
	e.spend.base = storage.WindowSpend{DayTokens: 100}
	if d := e.srv.budgetDenialFor(context.Background(), "u-1"); d != nil {
		t.Fatalf("unlimited user denied: %+v", d)
	}
	if rec := e.call(e.admin, http.MethodPut, "/api/admin/users/u-1/budget", map[string]any{"dailyTokens": 100}); rec.Code != http.StatusOK {
		t.Fatalf("set: %d", rec.Code)
	}
	if d := e.srv.budgetDenialFor(context.Background(), "u-1"); d == nil || d.code != "budget_exceeded" {
		t.Fatalf("a stale cached row survived the admin write: %+v", d)
	}
}

func TestAdminSuspendRules(t *testing.T) {
	e := newAdminBudgetEnv(t, config.BudgetConfig{})
	for name, tc := range map[string]struct {
		target string
		code   int
		err    string
	}{
		"self":          {"admin-1", http.StatusBadRequest, "lockout_prevented"},
		"another admin": {"admin-2", http.StatusBadRequest, "lockout_prevented"},
		"unknown":       {"nobody", http.StatusNotFound, "not_found"},
	} {
		rec := e.call(e.admin, http.MethodPost, "/api/admin/users/"+tc.target+"/suspend", map[string]any{"reason": "x"})
		if rec.Code != tc.code || decodeErr(t, rec).Code != tc.err {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if len(e.budgets.rows) != 0 {
		t.Fatalf("refused suspensions wrote state: %+v", e.budgets.rows)
	}

	rec := e.call(e.admin, http.MethodPost, "/api/admin/users/u-1/suspend", map[string]any{"reason": "  abuse of the API  "})
	if rec.Code != http.StatusOK {
		t.Fatalf("suspend: %d %s", rec.Code, rec.Body.String())
	}
	row := e.budgets.rows["u-1"]
	if !row.Suspended() || row.SuspendedReason != "abuse of the API" {
		t.Fatalf("row = %+v", row)
	}
	if n := len(e.audits.audits); n == 0 || e.audits.audits[n-1].Action != "suspend" || e.audits.audits[n-1].Status != "success" {
		t.Fatalf("audit = %+v", e.audits.audits)
	}

	if rec := e.call(e.admin, http.MethodPost, "/api/admin/users/u-1/suspend", map[string]any{"reason": strings.Repeat("x", 501)}); rec.Code != http.StatusBadRequest {
		t.Fatalf("oversized reason: %d", rec.Code)
	}
}

func TestSuspendAndUnsuspendTakeEffectImmediately(t *testing.T) {
	e := newAdminBudgetEnv(t, config.BudgetConfig{})
	if rec := e.call(e.user, http.MethodPatch, "/api/profile", map[string]string{"instructions": "x"}); rec.Code == http.StatusForbidden {
		t.Fatalf("active user blocked: %s", rec.Body.String())
	}
	if rec := e.call(e.admin, http.MethodPost, "/api/admin/users/u-1/suspend", map[string]any{"reason": "abuse"}); rec.Code != http.StatusOK {
		t.Fatalf("suspend: %d", rec.Code)
	}
	rec := e.call(e.user, http.MethodPatch, "/api/profile", map[string]string{"instructions": "x"})
	if rec.Code != http.StatusForbidden || decodeErr(t, rec).Code != "account_suspended" || !strings.Contains(rec.Body.String(), "abuse") {
		t.Fatalf("suspended user: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.call(e.admin, http.MethodPost, "/api/admin/users/u-1/unsuspend", nil); rec.Code != http.StatusOK {
		t.Fatalf("unsuspend: %d", rec.Code)
	}
	if rec := e.call(e.user, http.MethodPatch, "/api/profile", map[string]string{"instructions": "x"}); rec.Code == http.StatusForbidden {
		t.Fatalf("unsuspended user still blocked: %s", rec.Body.String())
	}
}

func TestAdminListUsersCarriesSuspensionAndBudgetUsage(t *testing.T) {
	e := newAdminBudgetEnv(t, config.BudgetConfig{WarnPercent: 80})
	e.spend.base = storage.WindowSpend{DayTokens: 90, MonthTokens: 90, DayMicros: 250_000, MonthMicros: 250_000}
	e.call(e.admin, http.MethodPut, "/api/admin/users/u-1/budget", map[string]any{"dailyTokens": 100})
	e.call(e.admin, http.MethodPost, "/api/admin/users/u-1/suspend", map[string]any{"reason": "abuse"})

	rec := e.call(e.admin, http.MethodGet, "/api/admin/users", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Users []adminUserDTO `json:"users"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	byID := map[string]adminUserDTO{}
	for _, u := range body.Users {
		byID[u.ID] = u
	}
	u := byID["u-1"]
	if !u.Suspended || u.SuspendedReason != "abuse" || u.Budget.State != "warn" ||
		u.Budget.Usage.DayTokens != 90 || u.Budget.Usage.DayCostUsd != 0.25 ||
		u.Budget.Limits.DailyTokens == nil || *u.Budget.Limits.DailyTokens != 100 {
		t.Fatalf("user block = %+v", u)
	}
	if a := byID["admin-1"]; a.Suspended || a.Budget.State != "ok" || a.Budget.Limits.DailyTokens != nil {
		t.Fatalf("untouched user block = %+v", a)
	}
}

func TestUsageBudgetEndpoint(t *testing.T) {
	m := newBudgetEnv(t, nil, config.BudgetConfig{DailyTokens: 100, MonthlyMicroUSD: 10_000_000, WarnPercent: 80}, func(d *ServerDeps) {
		d.Now = func() time.Time { return time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC) }
	})
	type resp struct {
		State       string `json:"state"`
		Suspended   bool   `json:"suspended"`
		WarnPercent int    `json:"warnPercent"`
		Breach      *struct{ Window, Metric string }
		Daily       struct {
			Tokens   struct{ Used, Limit float64 }
			CostUsd  struct{ Used, Limit float64 }
			ResetsAt string
		}
		Monthly struct {
			Tokens   struct{ Used, Limit float64 }
			CostUsd  struct{ Used, Limit float64 }
			ResetsAt string
		}
	}
	get := func() resp {
		rec := m.do(http.MethodGet, "/api/usage/budget", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("usage budget: %d %s", rec.Code, rec.Body.String())
		}
		var r resp
		if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}

	r := get()
	if r.State != "ok" || r.Breach != nil || r.WarnPercent != 80 || r.Daily.Tokens.Limit != 100 || r.Monthly.CostUsd.Limit != 10 ||
		r.Daily.ResetsAt != "2026-12-05T00:00:00.000Z" || r.Monthly.ResetsAt != "2027-01-01T00:00:00.000Z" {
		t.Fatalf("fresh budget = %+v", r)
	}

	m.spend.base = storage.WindowSpend{DayTokens: 85, MonthTokens: 85, MonthMicros: 1_000_000}
	if r := get(); r.State != "warn" || r.Breach == nil || r.Breach.Window != "daily" || r.Daily.Tokens.Used != 85 || r.Monthly.CostUsd.Used != 1 {
		t.Fatalf("warn budget = %+v", r)
	}

	m.spend.base = storage.WindowSpend{DayTokens: 100}
	if r := get(); r.State != "exceeded" || r.Breach.Metric != "tokens" {
		t.Fatalf("exceeded budget = %+v", r)
	}

	now := time.Now()
	m.budgets.set("u-1", storage.UserBudget{SuspendedAt: &now, SuspendedReason: "abuse"})
	m.invalidate()
	if r := get(); !r.Suspended {
		t.Fatalf("suspended flag missing: %+v", r)
	}
}
