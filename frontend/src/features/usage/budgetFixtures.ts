import type { BudgetStatus } from "@/lib/types";

export function budgetStatus(over: Partial<BudgetStatus> = {}): BudgetStatus {
  return {
    state: "ok",
    suspended: false,
    warnPercent: 80,
    breach: null,
    daily: { tokens: { used: 0, limit: 0 }, costUsd: { used: 0, limit: 0 }, resetsAt: "2026-12-05T00:00:00.000Z" },
    monthly: { tokens: { used: 0, limit: 0 }, costUsd: { used: 0, limit: 0 }, resetsAt: "2027-01-01T00:00:00.000Z" },
    ...over,
  };
}
