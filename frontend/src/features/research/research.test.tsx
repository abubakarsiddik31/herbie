import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterAll, afterEach, beforeAll, describe, expect, it } from "vitest";
import { SidebarProvider } from "@/components/layout/SidebarContext";
import { ResearchPage } from "@/pages/ResearchPage";
import type { ResearchConfig, ResearchRun } from "@/lib/types";
import { parseResearchCommand, researchPollInterval } from "./useResearch";
import { describeResearchError, toCitationSources } from "./format";

const config: ResearchConfig = {
  available: true, reason: "", provider: "tavily",
  maxSources: 10, maxSubQueries: 5, maxTokensPerRun: 400000, maxUsdPerRun: 2, maxActivePerUser: 2,
};

function run(overrides: Partial<ResearchRun> = {}): ResearchRun {
  return {
    id: "r1", question: "When did the rover land?", model: "gpt-4o", status: "running", stage: "search",
    conversationId: "", botId: "",
    plan: {
      items: [
        { id: "plan", content: "Decompose the question into search queries", activeForm: "Planning queries", status: "completed" },
        { id: "search", content: "Search the web", activeForm: "Searching the web", status: "in_progress" },
        { id: "read", content: "Read the top sources", status: "pending" },
      ],
    },
    events: [{ at: "2026-12-05T10:00:00Z", stage: "plan", message: "Query: mars rover landing" }],
    sources: [], claims: [], report: "", error: "",
    inputTokens: 100, outputTokens: 50, requests: 1, costUsd: 0.0012,
    createdAt: "2026-12-05T10:00:00Z", startedAt: "2026-12-05T10:00:01Z", finishedAt: null,
    ...overrides,
  };
}

let cfg = config;
let runs: ResearchRun[] = [];
let started: unknown[] = [];
let cancelled: string[] = [];

const server = setupServer(
  http.get("*/api/research/config", () => HttpResponse.json(cfg)),
  http.get("*/api/research", () => HttpResponse.json({ runs })),
  http.post("*/api/research", async ({ request }) => {
    const body = (await request.json()) as { question: string };
    started.push(body);
    const created = run({ id: "r-new", question: body.question, status: "queued", stage: "", plan: { items: [] }, events: [] });
    runs = [created, ...runs];
    return HttpResponse.json({ run: created }, { status: 202 });
  }),
  http.get("*/api/research/:id", ({ params }) => {
    const found = runs.find((r) => r.id === params.id);
    return found ? HttpResponse.json(found) : HttpResponse.json({ error: { code: "not_found", message: "nope" } }, { status: 404 });
  }),
  http.post("*/api/research/:id/cancel", ({ params }) => {
    cancelled.push(String(params.id));
    runs = runs.map((r) => (r.id === params.id ? { ...r, status: "cancelled" as const } : r));
    return HttpResponse.json({ run: runs[0] });
  }),
  http.delete("*/api/research/:id", ({ params }) => {
    runs = runs.filter((r) => r.id !== params.id);
    return new HttpResponse(null, { status: 204 });
  }),
);

beforeAll(() => server.listen({ onUnhandledRequest: "error" }));
afterEach(() => {
  cleanup();
  server.resetHandlers();
  cfg = config;
  runs = [];
  started = [];
  cancelled = [];
});
afterAll(() => server.close());

function renderAt(path: string) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[path]}>
        <SidebarProvider>
          <Routes>
            <Route path="/research/:runId?" element={<ResearchPage />} />
            <Route path="/chat/:id" element={<p>chat page</p>} />
          </Routes>
        </SidebarProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("research helpers", () => {
  it("parses the /research composer command", () => {
    expect(parseResearchCommand("/research solid-state batteries")).toBe("solid-state batteries");
    expect(parseResearchCommand("  /Research   spaced  out  ")).toBe("spaced  out");
    expect(parseResearchCommand("/research")).toBe("");
    expect(parseResearchCommand("/researcher x")).toBeNull();
    expect(parseResearchCommand("tell me about /research")).toBeNull();
  });

  it("polls only while a run is in flight", () => {
    expect(researchPollInterval(undefined)).toBe(false);
    expect(researchPollInterval([run({ status: "succeeded" })])).toBe(false);
    expect(researchPollInterval([run({ status: "succeeded" }), run({ status: "queued" })])).toBe(3000);
  });

  it("explains budget stops and maps sources to citation chips", () => {
    expect(describeResearchError("budget_exceeded: the run reached its token/cost cap")).toMatch(/cap or your usage budget/);
    expect(describeResearchError("boom")).toBe("boom");
    const [s] = toCitationSources([{ index: 1, title: "", url: "https://a.example/x", snippet: "s", read: true }]);
    expect(s).toMatchObject({ title: "https://a.example/x", url: "https://a.example/x", documentId: "https://a.example/x" });
  });
});

describe("ResearchPage", () => {
  it("lists runs and starts a new one, then opens its progress view", async () => {
    runs = [run({ id: "old", question: "Older question", status: "succeeded", finishedAt: "2026-12-05T10:05:00Z" })];
    renderAt("/research");
    expect(await screen.findByText("Older question")).toBeInTheDocument();

    await userEvent.type(screen.getByLabelText(/what should herbie research/i), "How do batteries work?");
    await userEvent.click(screen.getByRole("button", { name: /start research/i }));

    await waitFor(() => expect(started).toEqual([{ question: "How do batteries work?" }]));
    expect(await screen.findByRole("heading", { name: "How do batteries work?" })).toBeInTheDocument();
    expect(screen.getByText(/waiting for the runner/i)).toBeInTheDocument();
  });

  it("shows the live plan, activity and a cancel control for a running run", async () => {
    runs = [run()];
    renderAt("/research/r1");
    const plan = await screen.findByRole("list", { name: "Research plan" });
    const items = within(plan).getAllByRole("listitem");
    expect(items.map((i) => i.getAttribute("data-status"))).toEqual(["completed", "in_progress", "pending"]);
    expect(within(plan).getByText("Searching the web…")).toBeInTheDocument();
    expect(screen.getByText("Query: mars rover landing")).toBeInTheDocument();
    expect(screen.getByText("Running")).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /^cancel$/i }));
    await waitFor(() => expect(cancelled).toEqual(["r1"]));
  });

  it("renders the finished report with citation chips, claims and numbered sources", async () => {
    runs = [
      run({
        status: "succeeded", stage: "done", finishedAt: "2026-12-05T10:05:00Z",
        plan: { items: [{ id: "report", content: "Write the cited report", status: "completed" }] },
        report: "The rover landed in Jezero crater [1][2].",
        sources: [
          { index: 1, title: "NASA mission page", url: "https://nasa.example/p", snippet: "landed", read: true },
          { index: 2, title: "ESA note", url: "https://esa.example/n", snippet: "crater", read: false },
        ],
        claims: [{ text: "Landed in Jezero crater", sources: [1, 2], status: "corroborated" }],
        conversationId: "c9",
      }),
    ];
    renderAt("/research/r1");
    const report = await screen.findByRole("region", { name: "Report" });
    expect(within(report).getByText(/The rover landed in Jezero crater/)).toBeInTheDocument();
    expect(within(report).getByRole("button", { name: "Source 1: NASA mission page" })).toBeInTheDocument();
    expect(within(report).getByRole("button", { name: "Source 2: ESA note" })).toBeInTheDocument();

    const sources = screen.getByRole("region", { name: "Sources" });
    expect(within(sources).getByRole("link", { name: /NASA mission page/ })).toHaveAttribute("href", "https://nasa.example/p");
    expect(within(sources).getByText("(snippet only)")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Verified claims" })).toHaveTextContent("Corroborated");
    expect(screen.getByRole("link", { name: /open conversation/i })).toHaveAttribute("href", "/chat/c9");
    expect(screen.queryByRole("button", { name: /^cancel$/i })).not.toBeInTheDocument();
  });

  it("explains a failed run in plain words", async () => {
    runs = [run({ status: "failed", error: "budget_exceeded: the run reached its token/cost cap before finishing." })];
    renderAt("/research/r1");
    expect(await screen.findByRole("alert")).toHaveTextContent(/cap or your usage budget/i);
  });

  it("degrades gracefully when no search provider is configured", async () => {
    cfg = { ...config, available: false, reason: "Web search is disabled: set WEB_SEARCH_PROVIDER." };
    renderAt("/research");
    expect(await screen.findByRole("status")).toHaveTextContent(/unavailable.*WEB_SEARCH_PROVIDER/);
    expect(screen.getByLabelText(/what should herbie research/i)).toBeDisabled();
    expect(screen.getByRole("button", { name: /start research/i })).toBeDisabled();
  });

  it("cancels or deletes from the list depending on state", async () => {
    runs = [run({ id: "live" }), run({ id: "done", question: "Finished one", status: "succeeded" })];
    renderAt("/research");
    await screen.findByText("Finished one");
    await userEvent.click(screen.getByRole("button", { name: "Cancel research" }));
    await waitFor(() => expect(cancelled).toEqual(["live"]));
    await userEvent.click(await screen.findAllByRole("button", { name: "Delete research" }).then((b) => b[0]));
    await waitFor(() => expect(runs.length).toBeLessThan(2));
  });

  it("reports an unknown run", async () => {
    renderAt("/research/missing");
    expect(await screen.findByRole("alert")).toHaveTextContent(/not found/i);
  });
});
