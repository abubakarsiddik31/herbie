import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { MemoryRouter } from "react-router";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { useAuth } from "@/stores/auth";
import { AdminBudgetsPage } from "./AdminBudgetsPage";

const bob = {
  id: "u2", email: "bob@x.co", role: "user", createdAt: "2026-01-01T00:00:00Z", suspended: false, suspendedReason: "",
  budget: {
    limits: { dailyTokens: 500, monthlyTokens: null, dailyUsd: null, monthlyUsd: null },
    effective: { dailyTokens: 500, monthlyTokens: 0, dailyUsd: 0, monthlyUsd: 0 },
    usage: { dayTokens: 0, monthTokens: 0, dayCostUsd: 0, monthCostUsd: 0 },
    state: "ok",
  },
};

let putBody: unknown = null;
let suspendCalls = 0;
let roleBody: unknown = null;

const server = setupServer(
  http.get("*/api/admin/users", () => HttpResponse.json({ users: [bob] })),
  http.put("*/api/admin/users/u2/budget", async ({ request }) => {
    putBody = await request.json();
    return HttpResponse.json({});
  }),
  http.patch("*/api/admin/users/u2/role", async ({ request }) => { roleBody = await request.json(); return HttpResponse.json({}); }),
  http.get("*/api/admin/users/u2/usage", () =>
    HttpResponse.json({ totals: [{ kind: "chat", model: "gpt-5", inputTokens: 10, outputTokens: 5, requests: 2, costUsd: 0.0123 }] })),
  http.post("*/api/admin/users/u2/suspend", () => { suspendCalls++; return HttpResponse.json({}); }),
);

beforeAll(() => server.listen({ onUnhandledRequest: "error" }));
beforeEach(() => {
  putBody = null; suspendCalls = 0; roleBody = null;
  useAuth.setState({ user: { id: "u1", email: "root@x.co", role: "admin" }, accessToken: "tok" });
});
afterEach(() => server.resetHandlers());
afterAll(() => server.close());

function setup() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}><MemoryRouter><AdminBudgetsPage /></MemoryRouter></QueryClientProvider>,
  );
}

describe("AdminBudgetsPage", () => {
  it("saves caps with blank as null and 0 as unlimited", async () => {
    const user = userEvent.setup();
    setup();
    const daily = await screen.findByLabelText("Daily tokens for bob@x.co");
    expect((daily as HTMLInputElement).value).toBe("500");
    await user.clear(daily);
    await user.type(screen.getByLabelText("Monthly USD for bob@x.co"), "0");
    await user.type(screen.getByLabelText("Daily USD for bob@x.co"), "2.5");
    await user.click(screen.getByRole("button", { name: "Save caps" }));
    await waitFor(() => expect(putBody).toEqual({ dailyTokens: null, monthlyTokens: null, dailyUsd: 2.5, monthlyUsd: 0 }));
  });

  it("suspends a user", async () => {
    const user = userEvent.setup();
    setup();
    await user.click(await screen.findByRole("button", { name: "Suspend bob@x.co" }));
    await waitFor(() => expect(suspendCalls).toBe(1));
  });

  it("changes a role and shows per-user usage", async () => {
    const user = userEvent.setup();
    setup();
    await user.click(await screen.findByRole("button", { name: "Promote bob@x.co" }));
    await waitFor(() => expect(roleBody).toEqual({ role: "admin" }));
    await user.click(screen.getByRole("button", { name: "Usage for bob@x.co" }));
    expect(await screen.findByText("gpt-5")).toBeTruthy();
    expect(screen.getByText("$0.0123")).toBeTruthy();
  });
});
