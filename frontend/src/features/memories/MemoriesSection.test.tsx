import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterAll, afterEach, beforeAll, describe, expect, it } from "vitest";
import { MemoriesSection } from "./MemoriesSection";
import { parseMemoryImport, type Memory } from "./useMemories";

function mem(over: Partial<Memory>): Memory {
  return {
    id: "m1", userId: "u", content: "Likes tea", pinned: false, scope: "global",
    projectId: null, status: "active", source: "user",
    createdAt: "2026-01-01T00:00:00Z", updatedAt: "2026-01-01T00:00:00Z", ...over,
  };
}

let rows: Memory[] = [];
const calls: Array<{ method: string; url: string; body?: unknown }> = [];

const server = setupServer(
  http.get("*/api/memories", () => HttpResponse.json(rows)),
  http.get("*/api/projects", () =>
    HttpResponse.json({ projects: [{ id: "p1", name: "Alpha", filesCount: 0 }] })),
  http.patch("*/api/memories/:id", async ({ request, params }) => {
    const body = (await request.json()) as Partial<Memory>;
    calls.push({ method: "PATCH", url: String(params.id), body });
    rows = rows.map((m) => (m.id === params.id ? { ...m, ...body } : m));
    return HttpResponse.json(rows.find((m) => m.id === params.id));
  }),
  http.delete("*/api/memories/:id", ({ params }) => {
    calls.push({ method: "DELETE", url: String(params.id) });
    rows = rows.filter((m) => m.id !== params.id);
    return new HttpResponse(null, { status: 204 });
  }),
  http.post("*/api/memories", async ({ request }) => {
    const body = await request.json();
    calls.push({ method: "POST", url: "/api/memories", body });
    return HttpResponse.json(mem({ id: "new" }), { status: 201 });
  }),
  http.post("*/api/memories/import", async ({ request }) => {
    calls.push({ method: "POST", url: "import", body: await request.json() });
    return HttpResponse.json({ created: 1, merged: 0, skipped: 0 });
  }),
);

beforeAll(() => server.listen());
afterEach(() => {
  cleanup();
  server.resetHandlers();
  rows = [];
  calls.length = 0;
});
afterAll(() => server.close());

function renderSection() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoriesSection />
    </QueryClientProvider>,
  );
}

describe("MemoriesSection", () => {
  it("pins a memory", async () => {
    rows = [mem({})];
    renderSection();
    await userEvent.click(await screen.findByLabelText("Pin memory: Likes tea"));
    await waitFor(() => expect(calls).toContainEqual({ method: "PATCH", url: "m1", body: { pinned: true } }));
  });

  it("edits a memory inline", async () => {
    rows = [mem({})];
    renderSection();
    await userEvent.click(await screen.findByLabelText("Edit memory: Likes tea"));
    const input = screen.getByLabelText("Edit memory");
    await userEvent.clear(input);
    await userEvent.type(input, "Likes green tea{Enter}");
    await waitFor(() =>
      expect(calls).toContainEqual({ method: "PATCH", url: "m1", body: { content: "Likes green tea" } }));
  });

  it("lists suggestions separately and accepts or rejects them", async () => {
    rows = [
      mem({ id: "s1", content: "Prefers metric", status: "proposed", source: "auto" }),
      mem({ id: "s2", content: "Owns a cat", status: "proposed", source: "auto" }),
      mem({ id: "m1" }),
    ];
    renderSection();
    expect(await screen.findByText("Suggested from your chats")).toBeInTheDocument();
    await userEvent.click(screen.getByLabelText("Accept memory: Prefers metric"));
    await waitFor(() =>
      expect(calls).toContainEqual({ method: "PATCH", url: "s1", body: { status: "active" } }));
    await userEvent.click(screen.getByLabelText("Reject memory: Owns a cat"));
    await waitFor(() => expect(calls).toContainEqual({ method: "DELETE", url: "s2" }));
  });

  it("creates a project-scoped memory", async () => {
    renderSection();
    await userEvent.type(await screen.findByLabelText("New memory"), "Uses pnpm");
    await userEvent.selectOptions(await screen.findByLabelText("Memory scope"), "p1");
    await userEvent.click(screen.getByRole("button", { name: /add/i }));
    await waitFor(() =>
      expect(calls).toContainEqual({
        method: "POST", url: "/api/memories",
        body: { content: "Uses pnpm", scope: "project", projectId: "p1" },
      }));
  });

  it("imports a memories file", async () => {
    renderSection();
    const file = new File([JSON.stringify({ version: 1, memories: [{ content: "A", pinned: true, scope: "global" }] })], "m.json", { type: "application/json" });
    await userEvent.upload(await screen.findByTestId("memory-import-input"), file);
    await waitFor(() =>
      expect(calls).toContainEqual({
        method: "POST", url: "import",
        body: { memories: [{ content: "A", pinned: true, scope: "global" }] },
      }));
  });
});

describe("parseMemoryImport", () => {
  it("accepts export objects and bare arrays, drops junk, rejects non-exports", () => {
    expect(parseMemoryImport('{"memories":[{"content":"a"},{"x":1}]}')).toHaveLength(1);
    expect(parseMemoryImport('[{"content":"a"}]')).toHaveLength(1);
    expect(() => parseMemoryImport('{"foo":1}')).toThrow();
    expect(() => parseMemoryImport("nope")).toThrow();
  });
});
