import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { SidebarProvider } from "@/components/layout/SidebarContext";
import type { ConnectorsOverview, Digest } from "@/features/connectors/useConnectors";
import { ConnectorsPage } from "./ConnectorsPage";

function overview(over: Partial<ConnectorsOverview> = {}): ConnectorsOverview {
  return {
    connectors: [
      { id: "google_drive", name: "Google Drive", kind: "oauth", configured: true, connected: true, capabilities: ["search"] },
      { id: "gmail", name: "Gmail", kind: "oauth", configured: true, connected: false, capabilities: ["search"] },
      { id: "notion", name: "Notion", kind: "mcp", configured: true, connected: false, capabilities: ["search"] },
      { id: "slack", name: "Slack", kind: "oauth", configured: false, connected: false, capabilities: ["post"] },
      { id: "obsidian", name: "Obsidian", kind: "mcp_custom", configured: true, connected: false, capabilities: ["search"] },
    ],
    ragEnabled: true,
    slack: { linked: false, eventsConfigured: true, requestUrl: "https://herbie.test/api/connectors/slack/events" },
    digest: { configured: false, enabled: true, sources: [] },
    ...over,
  };
}

let data: ConnectorsOverview = overview();
let starts: string[] = [];
let digestPuts: unknown[] = [];
let imports: unknown[] = [];
let runs = 0;
let deletes: string[] = [];
let driveStatus = 200;

const server = setupServer(
  http.get("*/api/connectors", () => HttpResponse.json(data)),
  http.get("*/api/tool-oauth/providers", () => HttpResponse.json({ providers: [] })),
  http.get("*/api/mcp/servers", () => HttpResponse.json({ servers: [] })),
  http.get("*/api/mcp/catalog", () => HttpResponse.json({ apps: [] })),
  http.get("*/api/tool-oauth/:id/start", ({ request, params }) => {
    starts.push(`${String(params.id)}?${new URL(request.url).search}`);
    return HttpResponse.json({ url: "#authorize" });
  }),
  http.get("*/api/connectors/drive/files", () =>
    driveStatus === 200
      ? HttpResponse.json({
          files: [
            { id: "f1", name: "Roadmap", mimeType: "application/vnd.google-apps.document", modifiedTime: "2026-01-02T00:00:00Z", imported: false },
            { id: "f2", name: "Budget", mimeType: "text/csv", modifiedTime: "2026-01-03T00:00:00Z", imported: true },
          ],
        })
      : HttpResponse.json({ error: { code: "auth_expired", message: "expired" } }, { status: driveStatus }),
  ),
  http.post("*/api/connectors/drive/import", async ({ request }) => {
    imports.push(await request.json());
    return HttpResponse.json({ results: [{ id: "f1", name: "Roadmap", status: "imported", documentId: "d1" }] });
  }),
  http.put("*/api/connectors/digest", async ({ request }) => {
    digestPuts.push(await request.json());
    return HttpResponse.json({ digest: { configured: true, enabled: true, sources: ["drive"] } });
  }),
  http.delete("*/api/connectors/digest", () => {
    deletes.push("digest");
    return HttpResponse.json({ ok: true });
  }),
  http.post("*/api/connectors/digest/run", () => {
    runs++;
    return HttpResponse.json({ conversationId: "c1", botId: "b1" }, { status: 202 });
  }),
  http.delete("*/api/connectors/slack", () => {
    deletes.push("slack");
    return HttpResponse.json({ ok: true });
  }),
);

beforeAll(() => server.listen({ onUnhandledRequest: "error" }));
afterEach(() => {
  cleanup();
  server.resetHandlers();
  data = overview();
  starts = [];
  digestPuts = [];
  imports = [];
  runs = 0;
  deletes = [];
  driveStatus = 200;
});
afterAll(() => server.close());

function Where() {
  const loc = useLocation();
  return <div data-testid="where">{loc.pathname + loc.search}</div>;
}

function renderPage(path = "/connectors") {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[path]}>
        <SidebarProvider>
          <Routes>
            <Route path="/connectors" element={<><ConnectorsPage /><Where /></>} />
          </Routes>
        </SidebarProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

const card = async (name: string) => within(await screen.findByRole("article", { name }));

describe("ConnectorsPage", () => {
  it("shows each connector with its connection state and next action", async () => {
    renderPage();
    expect((await card("Google Drive")).getByText("Connected")).toBeInTheDocument();
    expect((await card("Google Drive")).getByRole("button", { name: /Import/ })).toBeInTheDocument();
    expect((await card("Gmail")).getByRole("button", { name: "Connect" })).toBeInTheDocument();
    expect((await card("Slack")).getByRole("button", { name: "Set up OAuth" })).toBeInTheDocument();
    expect((await card("Notion")).getByLabelText("Notion integration token")).toBeInTheDocument();
    expect((await card("Obsidian")).getByRole("button", { name: "Manage MCP servers" })).toBeInTheDocument();
  });

  it("starts OAuth and returns to the connectors page", async () => {
    renderPage();
    await userEvent.click((await card("Gmail")).getByRole("button", { name: "Connect" }));
    await waitFor(() => expect(starts).toHaveLength(1));
    expect(starts[0]).toContain("gmail");
    expect(decodeURIComponent(starts[0])).toContain("return_to=/connectors");
  });

  it("hides import and explains when retrieval is disabled", async () => {
    data = overview({ ragEnabled: false });
    renderPage();
    expect(await screen.findByRole("status")).toHaveTextContent(/retrieval is disabled/i);
    expect((await card("Google Drive")).queryByRole("button", { name: /Import/ })).not.toBeInTheDocument();
  });

  it("imports selected Drive files and shows per-file results", async () => {
    renderPage();
    await userEvent.click((await card("Google Drive")).getByRole("button", { name: /Import/ }));
    const dialog = await screen.findByRole("dialog");
    await userEvent.click(await within(dialog).findByLabelText("Select Roadmap"));
    await userEvent.click(within(dialog).getByRole("button", { name: "Import (1)" }));
    const results = await within(dialog).findByLabelText("Import results");
    expect(within(results).getByText("Roadmap")).toBeInTheDocument();
    expect(within(results).getByText("Imported")).toBeInTheDocument();
    expect(imports).toEqual([{ fileIds: ["f1"] }]);
  });

  it("tells the user to reconnect when the provider authorization expired", async () => {
    driveStatus = 502;
    renderPage();
    await userEvent.click((await card("Google Drive")).getByRole("button", { name: /Import/ }));
    expect(await within(await screen.findByRole("dialog")).findByRole("alert")).toHaveTextContent(/reconnect/i);
  });

  it("schedules a digest with the chosen sources and window", async () => {
    renderPage();
    const digest = within(await screen.findByLabelText("Scheduled digest"));
    await userEvent.click(digest.getByLabelText("Gmail"));
    await userEvent.click(digest.getByLabelText("Notion"));
    await userEvent.selectOptions(digest.getByLabelText("Look back"), "168");
    await userEvent.click(digest.getByRole("button", { name: "Schedule digest" }));
    await waitFor(() => expect(digestPuts).toHaveLength(1));
    expect(digestPuts[0]).toMatchObject({ schedule: "0 8 * * *", sources: ["drive"], windowHours: 168, enabled: true, slackChannel: "" });
  });

  it("runs and removes an existing digest", async () => {
    const existing: Digest = {
      configured: true, enabled: true, schedule: "0 8 * * 1-5", timezone: "UTC", sources: ["drive", "gmail"], windowHours: 24,
      conversationId: "c9", nextRunAt: "2026-02-01T08:00:00Z",
    };
    data = overview({ digest: existing });
    renderPage();
    const digest = within(await screen.findByLabelText("Scheduled digest"));
    expect(digest.getByLabelText("Schedule")).toHaveValue("0 8 * * 1-5");
    expect(digest.getByRole("link", { name: "Open digest conversation" })).toHaveAttribute("href", "/chat/c9");
    await userEvent.click(digest.getByRole("button", { name: /Run now/ }));
    await waitFor(() => expect(runs).toBe(1));
    await userEvent.click(digest.getByRole("button", { name: /Remove/ }));
    await waitFor(() => expect(deletes).toEqual(["digest"]));
  });

  it("offers the Slack channel field only when Slack is connected", async () => {
    renderPage();
    const first = within(await screen.findByLabelText("Scheduled digest"));
    expect(first.queryByLabelText("Slack channel ID")).not.toBeInTheDocument();
    cleanup();
    data = overview({
      connectors: overview().connectors.map((c) => (c.id === "slack" ? { ...c, configured: true, connected: true } : c)),
    });
    renderPage();
    const second = within(await screen.findByLabelText("Scheduled digest"));
    await userEvent.type(second.getByLabelText("Slack channel ID"), "C0123456789");
    await userEvent.click(second.getByRole("button", { name: "Schedule digest" }));
    await waitFor(() => expect(digestPuts).toHaveLength(1));
    expect(digestPuts[0]).toMatchObject({ slackChannel: "C0123456789" });
  });

  it("shows the Slack assistant state, warns without a signing secret and unlinks", async () => {
    data = overview({
      connectors: overview().connectors.map((c) => (c.id === "slack" ? { ...c, configured: true, connected: true } : c)),
      slack: { linked: true, teamId: "T1", slackUserId: "U1", eventsConfigured: false, requestUrl: "https://herbie.test/api/connectors/slack/events" },
    });
    renderPage();
    const slack = within(await screen.findByLabelText("Slack assistant"));
    expect(slack.getByText(/Linked to Slack member U1 in workspace T1/)).toBeInTheDocument();
    expect(slack.getByRole("alert")).toHaveTextContent(/SLACK_SIGNING_SECRET/);
    expect(slack.getByText("https://herbie.test/api/connectors/slack/events")).toBeInTheDocument();
    await userEvent.click(slack.getByRole("button", { name: "Unlink" }));
    await waitFor(() => expect(deletes).toEqual(["slack"]));
  });

  it("copies the Slack request URL", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    data = overview({
      connectors: overview().connectors.map((c) => (c.id === "slack" ? { ...c, configured: true, connected: true } : c)),
    });
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Copy request URL" }));
    expect(writeText).toHaveBeenCalledWith("https://herbie.test/api/connectors/slack/events");
  });

  it("consumes the connected query param", async () => {
    renderPage("/connectors?connected=gmail");
    await card("Gmail");
    await waitFor(() => expect(screen.getByTestId("where")).toHaveTextContent(/^\/connectors$/));
  });
});
