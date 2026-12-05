import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { MemoryRouter } from "react-router";
import { afterAll, afterEach, beforeAll, describe, expect, it } from "vitest";
import type { Bot } from "@/lib/types";
import { TaskComposer } from "./TaskComposer";

const stamp = "2026-01-01T00:00:00.000Z";
const server = setupServer(
  http.get("*/api/skills", () =>
    HttpResponse.json({
      limit: 50,
      skills: [
        { id: "s-1", name: "expense-report", description: "File expenses", steps: "1", source: "user", enabled: true, createdAt: stamp, updatedAt: stamp },
      ],
    }),
  ),
);
beforeAll(() => server.listen({ onUnhandledRequest: "error" }));
afterEach(() => {
  cleanup();
  server.resetHandlers();
});
afterAll(() => server.close());

const bot = { id: "b1", name: "Scout" } as Bot;

describe("TaskComposer skills picker", () => {
  it("inserts a /skill reference into the task", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <TaskComposer bot={bot} runActive={false} />
        </MemoryRouter>
      </QueryClientProvider>,
    );
    const box = screen.getByLabelText("Task for Scout") as HTMLTextAreaElement;
    await userEvent.type(box, "/exp");
    await userEvent.click(await screen.findByRole("option", { name: /expense-report/ }));
    expect(box.value).toBe("/expense-report ");
  });
});
