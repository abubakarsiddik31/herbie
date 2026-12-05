import { useQuery, type QueryClient } from "@tanstack/react-query";
import { apiFetch } from "@/lib/api";
import type { BudgetStatus } from "@/lib/types";

export const budgetKey = ["usage", "budget"] as const;

export function useBudget() {
  return useQuery({
    queryKey: budgetKey,
    queryFn: () => apiFetch<BudgetStatus>("/api/usage/budget"),
    staleTime: 60_000,
  });
}

export function invalidateBudget(client: QueryClient) {
  return client.invalidateQueries({ queryKey: budgetKey });
}
