import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { useAuth } from "@/stores/auth";
import { AdminProvidersPage } from "./AdminProvidersPage";

const providers = [
  { provider: "gemini", enabled: true, keySource: "env", available: true, models: 5 },
  { provider: "openai", enabled: true, keySource: "admin", available: true, models: 2 },
  { provider: "anthropic", enabled: false, keySource: "none", available: false, models: 2 },
];
const zero = { dailyTokens: 0, monthlyTokens: 0, dailyUsd: 0, monthlyUsd: 0 };
const quotas = {
  defaults: { dailyTokens: 100, monthlyTokens: null, dailyUsd: null, monthlyUsd: null },
  effective: { ...zero, dailyTokens: 100 },
  environment: { ...zero, monthlyTokens: 9000 },
  warnPercent: 80,
};

let putBodies: Record<string, unknown> = {};
let cleared = 0;

const server = setupServer(
  http.get("*/api/admin/providers", () => HttpResponse.json({ providers })),
  http.get("*/api/admin/quotas", () => HttpResponse.json(quotas)),
  http.put("*/api/admin/providers/:p", async ({ request, params }) => {
    putBodies[String(params.p)] = await request.json();
    return HttpResponse.json({});
  }),
  http.delete("*/api/admin/providers/openai/key", () => { cleared++; return HttpResponse.json({}); }),
  http.put("*/api/admin/quotas", async ({ request }) => {
    putBodies.quotas = await request.json();
    return HttpResponse.json(quotas);
  }),
);

beforeAll(() => server.listen({ onUnhandledRequest: "error" }));
beforeEach(() => {
  putBodies = {}; cleared = 0;
  useAuth.setState({ user: { id: "u1", email: "root@x.co", role: "admin" }, accessToken: "tok" });
});
afterEach(() => server.resetHandlers());
afterAll(() => server.close());

function setup() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={["/admin/providers"]}>
        <Routes>
          <Route path="/admin/providers" element={<AdminProvidersPage />} />
          <Route path="/chat" element={<p>chat home</p>} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("AdminProvidersPage", () => {
  it("redirects non-admins", async () => {
    useAuth.setState({ user: { id: "u2", email: "u@x.co", role: "user" }, accessToken: "tok" });
    setup();
    expect(await screen.findByText("chat home")).toBeTruthy();
  });

  it("shows key sources and never renders a key", async () => {
    setup();
    expect(await screen.findByText(/Environment key/)).toBeTruthy();
    expect(screen.getByText(/Stored key/)).toBeTruthy();
    expect((screen.getByLabelText("API key for openai") as HTMLInputElement).type).toBe("password");
  });

  it("saves a key write-only and clears the field", async () => {
    const user = userEvent.setup();
    setup();
    const input = await screen.findByLabelText("API key for anthropic");
    await user.type(input, "sk-new");
    await user.click(screen.getAllByRole("button", { name: "Save key" })[2]);
    await waitFor(() => expect(putBodies.anthropic).toEqual({ apiKey: "sk-new" }));
    await waitFor(() => expect((input as HTMLInputElement).value).toBe(""));
  });

  it("toggles a provider and removes a stored key", async () => {
    const user = userEvent.setup();
    setup();
    await user.click(await screen.findByRole("button", { name: "Disable openai" }));
    await waitFor(() => expect(putBodies.openai).toEqual({ enabled: false }));
    await user.click(screen.getByRole("button", { name: "Remove stored key for openai" }));
    await waitFor(() => expect(cleared).toBe(1));
  });

  it("saves default quotas with blank as null", async () => {
    const user = userEvent.setup();
    setup();
    const daily = await screen.findByLabelText("Default Daily tokens");
    expect((daily as HTMLInputElement).value).toBe("100");
    await user.type(screen.getByLabelText("Default Monthly USD"), "0");
    await user.click(screen.getByRole("button", { name: "Save defaults" }));
    await waitFor(() =>
      expect(putBodies.quotas).toEqual({ dailyTokens: 100, monthlyTokens: null, dailyUsd: null, monthlyUsd: 0 }),
    );
  });
});
