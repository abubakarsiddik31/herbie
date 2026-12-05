import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { MemoryRouter } from "react-router";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { SidebarProvider } from "@/components/layout/SidebarContext";
import type { Skill } from "@/lib/types";
import { SkillsPage } from "./SkillsPage";

const toastError = vi.hoisted(() => vi.fn());
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: toastError } }));

const stamp = "2026-01-01T00:00:00.000Z";

let skills: Skill[] = [];
let limit = 50;
let posted: unknown[] = [];
let patched: { id: string; body: Record<string, unknown> }[] = [];
let deleted: string[] = [];
let createError: { status: number; code: string; message: string } | null = null;

const server = setupServer(
  http.get("*/api/skills", () => HttpResponse.json({ skills, limit })),
  http.post("*/api/skills", async ({ request }) => {
    const body = (await request.json()) as { name: string; description: string; steps: string };
    posted.push(body);
    if (createError) {
      return HttpResponse.json({ error: { code: createError.code, message: createError.message } }, { status: createError.status });
    }
    const created: Skill = { id: `s-${skills.length + 1}`, source: "user", enabled: true, createdAt: stamp, updatedAt: stamp, ...body };
    skills = [created, ...skills];
    return HttpResponse.json(created, { status: 201 });
  }),
  http.patch("*/api/skills/:id", async ({ request, params }) => {
    const body = (await request.json()) as Record<string, unknown>;
    patched.push({ id: params.id as string, body });
    skills = skills.map((s) => (s.id === params.id ? { ...s, ...body } : s));
    return HttpResponse.json(skills.find((s) => s.id === params.id));
  }),
  http.delete("*/api/skills/:id", ({ params }) => {
    deleted.push(params.id as string);
    skills = skills.filter((s) => s.id !== params.id);
    return new HttpResponse(null, { status: 204 });
  }),
);

beforeAll(() => {
  globalThis.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
  server.listen({ onUnhandledRequest: "error" });
});
beforeEach(() => {
  limit = 50;
  createError = null;
  posted = [];
  patched = [];
  deleted = [];
  skills = [
    { id: "s-1", name: "expense-report", description: "File the weekly expenses", steps: "1. collect receipts", source: "user", enabled: true, createdAt: stamp, updatedAt: stamp },
    { id: "s-2", name: "standup", description: "Daily standup summary", steps: "1. list yesterday", source: "bot", enabled: false, createdAt: stamp, updatedAt: stamp },
  ];
});
afterEach(() => {
  cleanup();
  server.resetHandlers();
});
afterAll(() => server.close());

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <SidebarProvider>
          <SkillsPage />
        </SidebarProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("SkillsPage", () => {
  it("lists skills with source and enabled state", async () => {
    renderPage();
    expect(await screen.findByText("/expense-report")).toBeInTheDocument();
    expect(screen.getByText("/standup")).toBeInTheDocument();
    expect(screen.getByText("Written by you")).toBeInTheDocument();
    expect(screen.getByText("Saved by a bot")).toBeInTheDocument();
    expect(screen.getByText("2/50")).toBeInTheDocument();
    expect(screen.getByRole("switch", { name: "Disable expense-report" })).toBeChecked();
    expect(screen.getByRole("switch", { name: "Enable standup" })).not.toBeChecked();
  });

  it("shows an empty state", async () => {
    skills = [];
    renderPage();
    expect(await screen.findByText("No skills yet")).toBeInTheDocument();
  });

  it("creates a skill with a normalized name", async () => {
    renderPage();
    await screen.findByText("/expense-report");
    await userEvent.click(screen.getByRole("button", { name: /New skill/ }));
    await userEvent.type(screen.getByLabelText("Name"), "Publish Blog Post");
    expect(screen.getByText("/publish-blog-post")).toBeInTheDocument();
    await userEvent.type(screen.getByLabelText("When to use"), "Publishing a blog post");
    await userEvent.type(screen.getByLabelText("Steps"), "1. draft");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(posted).toHaveLength(1));
    expect(posted[0]).toEqual({ name: "publish-blog-post", description: "Publishing a blog post", steps: "1. draft" });
    expect(await screen.findByText("/publish-blog-post")).toBeInTheDocument();
  });

  it("requires all fields and surfaces server errors", async () => {
    createError = { status: 409, code: "duplicate", message: "you already have a skill with that name" };
    renderPage();
    await screen.findByText("/expense-report");
    await userEvent.click(screen.getByRole("button", { name: /New skill/ }));
    const save = screen.getByRole("button", { name: "Save" });
    expect(save).toBeDisabled();
    await userEvent.type(screen.getByLabelText("Name"), "standup");
    await userEvent.type(screen.getByLabelText("When to use"), "x");
    expect(save).toBeDisabled();
    await userEvent.type(screen.getByLabelText("Steps"), "y");
    expect(save).toBeEnabled();
    await userEvent.click(save);
    await waitFor(() => expect(toastError).toHaveBeenCalledWith("you already have a skill with that name"));
    // The dialog stays open so the name can be fixed.
    expect(screen.getByLabelText("Name")).toBeInTheDocument();
  });

  it("edits a skill", async () => {
    renderPage();
    await screen.findByText("/expense-report");
    await userEvent.click(screen.getByRole("button", { name: "Edit expense-report" }));
    const steps = screen.getByLabelText("Steps");
    expect(steps).toHaveValue("1. collect receipts");
    await userEvent.clear(steps);
    await userEvent.type(steps, "1. new steps");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(patched).toHaveLength(1));
    expect(patched[0].id).toBe("s-1");
    expect(patched[0].body).toMatchObject({ name: "expense-report", steps: "1. new steps" });
    expect(await screen.findByText("1. new steps")).toBeInTheDocument();
  });

  it("enables and disables a skill", async () => {
    renderPage();
    await userEvent.click(await screen.findByRole("switch", { name: "Enable standup" }));
    await waitFor(() => expect(patched).toEqual([{ id: "s-2", body: { enabled: true } }]));
    expect(await screen.findByRole("switch", { name: "Disable standup" })).toBeChecked();
  });

  it("deletes a skill after confirmation", async () => {
    renderPage();
    await screen.findByText("/expense-report");
    await userEvent.click(screen.getByRole("button", { name: "Delete expense-report" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(/permanently removed/)).toBeInTheDocument();
    await userEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(deleted).toEqual(["s-1"]));
    await waitFor(() => expect(screen.queryByText("/expense-report")).toBeNull());
  });

  it("blocks creating past the limit", async () => {
    limit = 2;
    renderPage();
    await screen.findByText("/expense-report");
    expect(screen.getByRole("button", { name: /New skill/ })).toBeDisabled();
    expect(screen.getByText(/reached the limit of 2 skills/)).toBeInTheDocument();
  });
});
