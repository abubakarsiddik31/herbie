import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { BotNotification } from "@/lib/types";
import { InboxDialog } from "./InboxDialog";

const h = vi.hoisted(() => ({
  items: [] as BotNotification[],
  unread: 0,
  mark: vi.fn(),
}));

vi.mock("./useBots", () => ({
  useBotNotifications: () => ({
    data: { notifications: h.items, unread: h.unread },
    isLoading: false,
    isError: false,
  }),
  useMarkNotificationsRead: () => ({ isPending: false, mutate: h.mark }),
}));

afterEach(() => {
  cleanup();
  h.mark.mockClear();
});

const base: BotNotification = {
  id: "n1",
  botId: "b1",
  runId: "r1",
  kind: "run_failed",
  title: "Scout: run failed",
  body: "Task: sweep\nError: provider 503",
  readAt: null,
  createdAt: "2026-12-05T10:00:00Z",
};

function renderInbox() {
  return render(
    <MemoryRouter>
      <InboxDialog open onOpenChange={() => {}} />
    </MemoryRouter>,
  );
}

describe("InboxDialog", () => {
  it("shows an empty state", () => {
    h.items = [];
    h.unread = 0;
    renderInbox();
    expect(screen.getByText(/Nothing yet/)).toBeTruthy();
  });

  it("lists entries, links to the bot and marks one read on open", () => {
    h.items = [base, { ...base, id: "n2", runId: "r2", kind: "budget_stopped", title: "Scout: stopped by budget", readAt: "2026-12-05T11:00:00Z" }];
    h.unread = 1;
    renderInbox();
    const link = screen.getByText("Scout: run failed").closest("a");
    expect(link?.getAttribute("href")).toBe("/bots/b1");
    expect(screen.getByText("1 unread")).toBeTruthy();
    fireEvent.click(link!);
    expect(h.mark).toHaveBeenCalledWith(["n1"], expect.anything());
    // Already-read entries are not re-marked.
    h.mark.mockClear();
    fireEvent.click(screen.getByText("Scout: stopped by budget").closest("a")!);
    expect(h.mark).not.toHaveBeenCalled();
  });

  it("marks everything read with an empty id list", () => {
    h.items = [base];
    h.unread = 1;
    renderInbox();
    fireEvent.click(screen.getByRole("button", { name: "Mark all read" }));
    expect(h.mark).toHaveBeenCalledWith([], expect.anything());
  });
});
