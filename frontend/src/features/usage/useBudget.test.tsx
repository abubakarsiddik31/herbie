import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderHook, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { useAuth } from "@/stores/auth";
import { budgetStatus } from "./budgetFixtures";
import { budgetKey, invalidateBudget, useBudget } from "./useBudget";

let calls = 0;
let used = 10;

const server = setupServer(
  http.get("*/api/usage/budget", () => {
    calls++;
    return HttpResponse.json(budgetStatus({
      daily: { tokens: { used, limit: 100 }, costUsd: { used: 0, limit: 0 }, resetsAt: "2026-12-05T00:00:00.000Z" },
    }));
  }),
);

beforeAll(() => server.listen({ onUnhandledRequest: "error" }));
beforeEach(() => {
  calls = 0;
  used = 10;
  useAuth.setState({ user: { id: "u", email: "a@b.co" }, accessToken: "tok" });
});
afterEach(() => server.resetHandlers());
afterAll(() => server.close());

function setup() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: React.ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  );
  return { client, ...renderHook(() => useBudget(), { wrapper }) };
}

describe("useBudget", () => {
  it("loads the caller's budget status", async () => {
    const { result } = setup();
    await waitFor(() => expect(result.current.data?.daily.tokens.used).toBe(10));
  });

  it("keeps the result fresh for 60s", async () => {
    const { client, result } = setup();
    await waitFor(() => expect(result.current.data).toBeDefined());
    expect(client.getQueryState(budgetKey)?.dataUpdatedAt).toBeGreaterThan(0);
    const observer = client.getQueryCache().find({ queryKey: budgetKey });
    expect(observer?.isStale()).toBe(false);
    expect(calls).toBe(1);
  });

  it("refetches after invalidation", async () => {
    const { client, result } = setup();
    await waitFor(() => expect(result.current.data?.daily.tokens.used).toBe(10));
    used = 95;
    await invalidateBudget(client);
    await waitFor(() => expect(result.current.data?.daily.tokens.used).toBe(95));
    expect(calls).toBe(2);
  });
});
