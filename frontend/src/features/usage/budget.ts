import type { BudgetMetric, BudgetStatus, BudgetWindow } from "@/lib/types";
import { fmtTokens } from "@/lib/utils";

export function fmtResetTime(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  const text = d.toLocaleString("en-US", {
    timeZone: "UTC", month: "short", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false,
  });
  return `${text} UTC`;
}

export function fmtUsd(v: number): string {
  return v < 0.01 && v > 0 ? `$${v.toFixed(4)}` : `$${v.toFixed(2)}`;
}

export function fmtAmount(metric: BudgetMetric, v: number): string {
  return metric === "usd" ? fmtUsd(v) : `${fmtTokens(Math.round(v))} tokens`;
}

export function windowLabel(w: BudgetWindow): string {
  return w === "daily" ? "daily" : "monthly";
}

export function metricLabel(m: BudgetMetric): string {
  return m === "usd" ? "spend" : "token";
}

export function breachUsage(b: BudgetStatus) {
  if (!b.breach) return null;
  const win = b.breach.window === "daily" ? b.daily : b.monthly;
  const ul = b.breach.metric === "usd" ? win.costUsd : win.tokens;
  const pct = ul.limit > 0 ? Math.min(100, Math.floor((ul.used / ul.limit) * 100)) : 0;
  return { ...ul, pct, resetsAt: win.resetsAt, window: b.breach.window, metric: b.breach.metric };
}

export function budgetToastMessage(code: string, details: Record<string, unknown>): string | null {
  if (code === "account_suspended") return "Your account is suspended. Contact an administrator.";
  if (code !== "budget_exceeded") return null;
  const resetsAt = typeof details.resetsAt === "string" ? fmtResetTime(details.resetsAt) : "";
  const window = details.window === "monthly" ? "monthly" : "daily";
  const metric = details.metric === "usd" ? "spend" : "token";
  const when = resetsAt ? ` It resets at ${resetsAt}.` : "";
  return `You've reached your ${window} ${metric} budget.${when}`;
}
