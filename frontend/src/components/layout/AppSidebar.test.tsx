import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter } from "react-router";
import { afterAll, afterEach, beforeAll, describe, expect, it } from "vitest";
import { AppSidebar } from "./AppSidebar";
import { SidebarProvider } from "./SidebarContext";

const mockConversations = [
  {
    id: "conv-1",
    title: "--- File: 2026-q3-forecast.pdf ---\n```pdf\n[binary content]\n```\n\nPlease analyze the attached file(s) above.",
    createdAt: new Date().toISOString(),
    updatedAt: new Date().toISOString(),
    model: "gpt-4o",
    temperature: 0.7,
    systemPrompt: "",
    ragEnabled: false,
  },
  {
    id: "conv-2",
    title: "--- File: audit.docx ---\n```docx\n...\n```\n\nFind compliance violations",
    createdAt: new Date().toISOString(),
    updatedAt: new Date().toISOString(),
    model: "gpt-4o",
    temperature: 0.7,
    systemPrompt: "",
    ragEnabled: false,
  },
  {
    id: "conv-pinned",
    title: "Pinned planning",
    createdAt: new Date().toISOString(),
    updatedAt: new Date().toISOString(),
    model: "gpt-4o",
    temperature: 0.7,
    systemPrompt: "",
    ragEnabled: false,
    pinnedAt: new Date().toISOString(),
  },
  {
    id: "conv-archived",
    title: "Old archived chat",
    createdAt: new Date().toISOString(),
    updatedAt: new Date().toISOString(),
    model: "gpt-4o",
    temperature: 0.7,
    systemPrompt: "",
    ragEnabled: false,
    archivedAt: new Date().toISOString(),
  },
  {
    id: "conv-3",
    title: "Regular discussion without files",
    createdAt: new Date().toISOString(),
    updatedAt: new Date().toISOString(),
    model: "gpt-4o",
    temperature: 0.7,
    systemPrompt: "",
    ragEnabled: false,
  },
];

const mockProjects = [
  {
    id: "proj-1",
    name: "Autonomous Agent Project",
    filesCount: 1,
    conversationsCount: 1,
    updatedAt: new Date().toISOString(),
  },
];

const mockProjectDetail = {
  project: {
    id: "proj-1",
    name: "Autonomous Agent Project",
    description: "",
    customInstructions: "",
    createdAt: new Date().toISOString(),
    updatedAt: new Date().toISOString(),
  },
  files: [],
  conversations: [
    { id: "conv-p1", title: "Project Strategy Discussion" },
  ],
};

const server = setupServer(
  http.get("*/api/conversations", ({ request }) => {
    const params = new URL(request.url).searchParams;
    const archived = params.get("archived") === "true";
    const pinned = params.get("pinned") === "true";
    let rows = mockConversations.filter((c) => (archived ? Boolean(c.archivedAt) : !c.archivedAt));
    if (pinned) rows = rows.filter((c) => Boolean(c.pinnedAt));
    return HttpResponse.json(rows);
  }),
  http.get("*/api/tools", () => HttpResponse.json([])),
  http.get("*/api/projects", () => HttpResponse.json({ projects: mockProjects })),
  http.get("*/api/projects/proj-1", () => HttpResponse.json(mockProjectDetail)),
  http.get("*/api/workflows", () => HttpResponse.json({ workflows: [] })),
  http.get("*/api/tool-oauth/providers", () => HttpResponse.json([])),
  http.get("*/api/mcp/servers", () => HttpResponse.json({ servers: [] })),
);

beforeAll(() => server.listen());
afterEach(() => {
  cleanup();
  server.resetHandlers();
});
afterAll(() => server.close());

function renderSidebar(initialPath = "/chat/conv-1") {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[initialPath]}>
        <SidebarProvider>
          <AppSidebar />
        </SidebarProvider>
      </MemoryRouter>
    </QueryClientProvider>
  );
}

describe("AppSidebar", () => {
  it("links to the image gallery", async () => {
    renderSidebar();
    expect(await screen.findByRole("link", { name: /Gallery/ })).toHaveAttribute("href", "/gallery");
  });

  it("cleans file conversation titles and does not show raw file wrappers", async () => {
    renderSidebar();

    // The first conv should be displayed cleanly as "2026-q3-forecast.pdf", NOT "--- File: ..."
    expect(await screen.findByText("2026-q3-forecast.pdf")).toBeInTheDocument();
    expect(screen.queryByText(/--- File:/i)).not.toBeInTheDocument();

    // The second conv had a custom prompt "Find compliance violations", so that prompt should be the title
    expect(screen.getByText("Find compliance violations")).toBeInTheDocument();

    // Regular conversation
    expect(screen.getByText("Regular discussion without files")).toBeInTheDocument();
  });

  it("renders options dropdown menu and opens rename dialog with clean title", async () => {
    const user = userEvent.setup();
    renderSidebar();

    await screen.findByText("2026-q3-forecast.pdf");

    // Options button for active conversation conv-1
    const optionsBtn = screen.getByRole("button", { name: "Options for 2026-q3-forecast.pdf" });
    expect(optionsBtn).toBeInTheDocument();
    await user.click(optionsBtn);

    // Dropdown items should be visible
    const renameItem = await screen.findByRole("menuitem", { name: "Rename 2026-q3-forecast.pdf" });
    expect(screen.getByRole("menuitem", { name: "Share 2026-q3-forecast.pdf" })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "Delete 2026-q3-forecast.pdf" })).toBeInTheDocument();

    // Click rename
    await user.click(renameItem);

    // Rename dialog should appear with clean title in the input
    expect(await screen.findByRole("heading", { name: "Rename conversation" })).toBeInTheDocument();
    const titleInput = screen.getByLabelText("Title");
    expect(titleInput).toHaveValue("2026-q3-forecast.pdf");
  });

  it("opens delete confirmation dialog from options menu", async () => {
    const user = userEvent.setup();
    renderSidebar();

    await screen.findByText("2026-q3-forecast.pdf");

    const optionsBtn = screen.getByRole("button", { name: "Options for 2026-q3-forecast.pdf" });
    await user.click(optionsBtn);

    const deleteItem = await screen.findByRole("menuitem", { name: "Delete 2026-q3-forecast.pdf" });
    await user.click(deleteItem);

    expect(await screen.findByRole("heading", { name: "Delete conversation?" })).toBeInTheDocument();
    expect(screen.getByText(/and all of its messages will be permanently removed/)).toBeInTheDocument();
  });

  it("renders Apps & MCP navigation item with neutral icon and aligned count badge", async () => {
    const user = userEvent.setup();
    renderSidebar();

    // Verify Apps & MCP button exists
    const appsBtn = await screen.findByRole("button", { name: /Apps & MCP/i });
    expect(appsBtn).toBeInTheDocument();

    // Verify the icon inside does not have purple styling
    const plugIcon = appsBtn.querySelector("svg");
    expect(plugIcon).toBeInTheDocument();
    expect(plugIcon?.className).not.toContain("text-purple-500");

    // Default count is 1 for built-in web search
    expect(screen.getByText("Apps & MCP")).toBeInTheDocument();
    expect(appsBtn.textContent).toContain("1");

    // Apps & MCP is expanded by default -> Web Search is visible
    expect(await screen.findByText("Web Search")).toBeInTheDocument();
    expect(screen.getByText("Add & Manage Apps")).toBeInTheDocument();

    // Clicking appsBtn collapses it
    await user.click(appsBtn);
    expect(screen.queryByText("Web Search")).not.toBeInTheDocument();

    // Clicking again expands it
    await user.click(appsBtn);
    expect(await screen.findByText("Web Search")).toBeInTheDocument();
  });

  it("renders 'New chat' at the top for standard routes, and changes to 'New project chat' in project workspace", async () => {
    const user = userEvent.setup();
    const { unmount } = renderSidebar("/chat");

    // Standard chat route: top button says "New chat"
    expect(screen.getByRole("button", { name: /New chat/i })).toBeInTheDocument();
    expect(screen.queryByText("New project chat")).not.toBeInTheDocument();

    unmount();

    // In a project workspace route: top button dynamically changes to "New project chat"
    renderSidebar("/projects/proj-1");
    expect(await screen.findByText("New project chat")).toBeInTheDocument();

    // The project row should be clean and not have redundant "+ New chat in this project" button
    expect(await screen.findByText("Autonomous Agent Project")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /New chat in Autonomous Agent Project/i })).not.toBeInTheDocument();

    // Expand the project
    const expandBtn = screen.getByRole("button", { name: /Expand Autonomous Agent Project/i });
    await user.click(expandBtn);

    // Should display conversation title and NOT a redundant "New chat" item
    expect(await screen.findByText("Project Strategy Discussion")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^New chat$/i })).not.toBeInTheDocument();
  });

  it("does not permanently show hover options on selected conversation, keeping options hidden until hover/focus", async () => {
    renderSidebar("/chat/conv-1");

    await screen.findByText("2026-q3-forecast.pdf");

    const optionsBtn = screen.getByRole("button", { name: "Options for 2026-q3-forecast.pdf" });
    const optionsContainer = optionsBtn.parentElement;
    expect(optionsContainer?.className).toContain("opacity-0");
    expect(optionsContainer?.className).toContain("group-hover:opacity-100");
  });

  it("renders pinned and archived sections and calls pin/archive/unarchive", async () => {
    const user = userEvent.setup();
    const calls: Array<{ kind: string; id: string; body: Record<string, unknown> }> = [];
    server.use(
      http.put("*/api/conversations/:id/pin", async ({ request, params }) => {
        calls.push({ kind: "pin", id: params.id as string, body: (await request.json()) as Record<string, unknown> });
        return new HttpResponse(null, { status: 204 });
      }),
      http.put("*/api/conversations/:id/archive", async ({ request, params }) => {
        calls.push({ kind: "archive", id: params.id as string, body: (await request.json()) as Record<string, unknown> });
        return new HttpResponse(null, { status: 204 });
      }),
    );
    renderSidebar();

    // Pinned section above the date groups, excluded from the normal list.
    expect(await screen.findByText("Pinned")).toBeInTheDocument();
    expect(screen.getByText("Pinned planning")).toBeInTheDocument();
    expect(screen.getAllByText("Pinned planning")).toHaveLength(1);
    expect(screen.queryByText("Old archived chat")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Options for Pinned planning" }));
    await user.click(await screen.findByRole("menuitem", { name: "Unpin Pinned planning" }));
    await waitFor(() =>
      expect(calls.some((c) => c.kind === "pin" && c.id === "conv-pinned" && c.body.pinned === false)).toBe(true),
    );

    await user.click(screen.getByRole("button", { name: "Options for Regular discussion without files" }));
    await user.click(await screen.findByRole("menuitem", { name: "Archive Regular discussion without files" }));
    await waitFor(() =>
      expect(calls.some((c) => c.kind === "archive" && c.id === "conv-3" && c.body.archived === true)).toBe(true),
    );

    // Archived loads lazily and offers an unarchive action.
    await user.click(screen.getByRole("button", { name: /Archived/ }));
    expect(await screen.findByText("Old archived chat")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Unarchive Old archived chat" }));
    await waitFor(() =>
      expect(calls.some((c) => c.kind === "archive" && c.id === "conv-archived" && c.body.archived === false)).toBe(true),
    );
  });
});
