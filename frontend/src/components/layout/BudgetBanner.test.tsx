import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { useAuth } from "@/stores/auth";
import { budgetStatus } from "@/features/usage/budgetFixtures";
import type { BudgetStatus } from "@/lib/types";
import { BudgetBanner } from "./BudgetBanner";

let current: BudgetStatus = budgetStatus();
const server = setupServer(http.get("*/api/usage/budget", () => HttpResponse.json(current)));

beforeAll(() => server.listen({ onUnhandledRequest: "error" }));
beforeEach(() => useAuth.setState({ user: { id: "u", email: "a@b.co" }, accessToken: "tok" }));
afterEach(() => {
  cleanup();
  server.resetHandlers();
});
afterAll(() => server.close());

function renderBanner() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <BudgetBanner />
    </QueryClientProvider>,
  );
}

describe("BudgetBanner", () => {
  it("renders nothing while the budget is fine", async () => {
    current = budgetStatus();
    const { container } = renderBanner();
    await new Promise((r) => setTimeout(r, 50));
    expect(container).toBeEmptyDOMElement();
  });

  it("warns with a polite status role and the percentage used", async () => {
    current = budgetStatus({
      state: "warn",
      breach: { window: "daily", metric: "tokens" },
      daily: { tokens: { used: 85000, limit: 100000 }, costUsd: { used: 0, limit: 0 }, resetsAt: "2026-12-05T00:00:00.000Z" },
    });
    renderBanner();
    const banner = await screen.findByRole("status");
    expect(banner).toHaveTextContent("85%");
    expect(banner).toHaveTextContent("daily token budget");
    expect(banner).toHaveTextContent("Dec 5, 00:00 UTC");
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("alerts when exceeded and shows the UTC reset time", async () => {
    current = budgetStatus({
      state: "exceeded",
      breach: { window: "monthly", metric: "usd" },
      monthly: { tokens: { used: 0, limit: 0 }, costUsd: { used: 5, limit: 5 }, resetsAt: "2027-01-01T00:00:00.000Z" },
    });
    renderBanner();
    const banner = await screen.findByRole("alert");
    expect(banner).toHaveTextContent("monthly spend budget");
    expect(banner).toHaveTextContent("$5.00 of $5.00");
    expect(banner).toHaveTextContent("Jan 1, 00:00 UTC");
  });

  it("alerts for a suspended account with the reason", async () => {
    current = budgetStatus({ suspended: true, suspendedReason: "abuse report" });
    renderBanner();
    const banner = await screen.findByRole("alert");
    expect(banner).toHaveTextContent("suspended");
    expect(banner).toHaveTextContent("abuse report");
  });
});
