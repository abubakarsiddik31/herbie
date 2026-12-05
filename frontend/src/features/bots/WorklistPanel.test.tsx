import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { BotFollowup, BotWorkItem } from "@/lib/types";
import { WorklistPanel } from "./WorklistPanel";

const h = vi.hoisted(() => ({
  items: [] as BotWorkItem[],
  followups: [] as BotFollowup[],
  loading: false,
  add: vi.fn(),
  update: vi.fn(),
  remove: vi.fn(),
  cancel: vi.fn(),
}));

vi.mock("./useWorklist", () => ({
  useWorklist: () => ({
    data: h.loading ? undefined : { items: h.items, followups: h.followups },
    isLoading: h.loading,
    isError: false,
  }),
  useAddWorkItem: () => ({ isPending: false, mutate: h.add }),
  useUpdateWorkItem: () => ({ isPending: false, mutate: h.update }),
  useDeleteWorkItem: () => ({ isPending: false, mutate: h.remove }),
  useCancelFollowup: () => ({ isPending: false, mutate: h.cancel }),
}));

afterEach(() => {
  cleanup();
  Object.values(h).forEach((v) => typeof v === "function" && "mockClear" in v && v.mockClear());
  h.items = [];
  h.followups = [];
  h.loading = false;
});

const item = (over: Partial<BotWorkItem>): BotWorkItem => ({
  id: "i1",
  botId: "b1",
  text: "Send the contract",
  status: "open",
  createdAt: "2026-12-05T10:00:00Z",
  updatedAt: "2026-12-05T10:00:00Z",
  completedAt: null,
  ...over,
});

const followup = (over: Partial<BotFollowup>): BotFollowup => ({
  id: "f1",
  botId: "b1",
  conversationId: "c1",
  itemId: "i1",
  itemText: "Send the contract",
  note: "check inbox",
  dueAt: "2026-12-11T09:00:00Z",
  status: "pending",
  createdAt: "2026-12-05T10:00:00Z",
  firedAt: null,
  ...over,
});

describe("WorklistPanel", () => {
  it("shows an empty state", () => {
    render(<WorklistPanel botId="b1" botName="Scout" />);
    expect(screen.getByText("Nothing outstanding")).toBeTruthy();
  });

  it("adds an item from the input, trimmed, and ignores blank input", () => {
    render(<WorklistPanel botId="b1" botName="Scout" />);
    const input = screen.getByLabelText("New work item");
    const addButton = screen.getByRole("button", { name: "Add" }) as HTMLButtonElement;
    expect(addButton.disabled).toBe(true);
    fireEvent.change(input, { target: { value: "  Call Dana  " } });
    fireEvent.click(addButton);
    expect(h.add).toHaveBeenCalledTimes(1);
    expect(h.add.mock.calls[0][0]).toBe("Call Dana");
  });

  it("completes and removes open items", () => {
    h.items = [item({}), item({ id: "i2", text: "Book venue" })];
    render(<WorklistPanel botId="b1" botName="Scout" />);
    expect(screen.getByText("Send the contract")).toBeTruthy();
    fireEvent.click(screen.getByLabelText("Mark done: Book venue"));
    expect(h.update.mock.calls[0][0]).toEqual({ itemId: "i2", status: "done" });
    fireEvent.click(screen.getByLabelText("Remove: Send the contract"));
    expect(h.remove.mock.calls[0][0]).toBe("i1");
  });

  it("lists done items separately and can reopen them", () => {
    h.items = [item({ id: "d1", text: "Old chore", status: "done", completedAt: "2026-12-04T10:00:00Z" })];
    render(<WorklistPanel botId="b1" botName="Scout" />);
    expect(screen.getByText("Done (1)")).toBeTruthy();
    fireEvent.click(screen.getByLabelText("Reopen: Old chore"));
    expect(h.update.mock.calls[0][0]).toEqual({ itemId: "d1", status: "open" });
  });

  it("shows pending follow-ups with cancel, and settled ones as history", () => {
    h.items = [item({})];
    h.followups = [
      followup({}),
      followup({ id: "f2", itemText: "Quiet one", status: "skipped" }),
      followup({ id: "f3", itemText: "Called back", status: "fired" }),
    ];
    render(<WorklistPanel botId="b1" botName="Scout" />);
    expect(screen.getByText(/check inbox/)).toBeTruthy();
    expect(screen.getByText("Already done — stayed quiet")).toBeTruthy();
    expect(screen.getByText("Checked in")).toBeTruthy();
    fireEvent.click(screen.getByLabelText("Cancel follow-up: Send the contract"));
    expect(h.cancel.mock.calls[0][0]).toBe("f1");
    // Only the pending one offers a cancel button.
    expect(screen.getAllByRole("button", { name: /Cancel follow-up/ })).toHaveLength(1);
  });

  it("shows a skeleton while loading", () => {
    h.loading = true;
    render(<WorklistPanel botId="b1" botName="Scout" />);
    expect(screen.queryByText("Nothing outstanding")).toBeNull();
  });
});
