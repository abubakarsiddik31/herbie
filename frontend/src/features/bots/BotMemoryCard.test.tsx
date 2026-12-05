import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { BotMemoryCard } from "./BotMemoryCard";

const state = vi.hoisted(() => ({
  data: {
    memories: [
      { id: "m1", content: "Prefers metric units", createdAt: "2026-10-24T10:00:00Z", updatedAt: "2026-10-25T10:00:00Z", bytes: 20 },
      { id: "m2", content: "Reports go to finance", createdAt: "2026-10-24T09:00:00Z", updatedAt: "2026-10-24T09:00:00Z", bytes: 21 },
    ],
    usedBytes: 41,
    capBytes: 4096,
  } as { memories: unknown[]; usedBytes: number; capBytes: number },
  createMock: vi.fn(),
  updateMock: vi.fn(),
  deleteMock: vi.fn(),
  downloadMock: vi.fn(),
}));

vi.mock("./useBots", () => ({
  useBotMemories: () => ({ data: state.data, isLoading: false }),
  useCreateBotMemory: () => ({ isPending: false, mutate: state.createMock }),
  useUpdateBotMemory: () => ({ isPending: false, mutate: state.updateMock }),
  useDeleteBotMemory: () => ({ isPending: false, mutate: state.deleteMock }),
  useDownloadBotMemory: () => ({ isPending: false, mutate: state.downloadMock }),
}));

afterEach(() => {
  cleanup();
  state.createMock.mockClear();
  state.updateMock.mockClear();
  state.deleteMock.mockClear();
  state.downloadMock.mockClear();
});

function renderCard() {
  return render(
    <MemoryRouter>
      <BotMemoryCard botId="b1" />
    </MemoryRouter>,
  );
}

describe("BotMemoryCard", () => {
  it("lists notes with usage against the cap and links to shared memory", () => {
    renderCard();
    expect(screen.getByText("Prefers metric units")).toBeInTheDocument();
    expect(screen.getByText("Reports go to finance")).toBeInTheDocument();
    expect(screen.getByText(/41 B of 4\.0 KB used/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Manage shared memory" })).toHaveAttribute("href", "/preferences");
  });

  it("edits a note in place", () => {
    renderCard();
    fireEvent.click(screen.getAllByRole("button", { name: "Edit memory" })[0]);
    const input = screen.getByLabelText("Edit note");
    fireEvent.change(input, { target: { value: "Prefers imperial units" } });
    fireEvent.click(screen.getByRole("button", { name: "Save note" }));
    expect(state.updateMock).toHaveBeenCalledWith(
      { id: "m1", content: "Prefers imperial units" },
      expect.anything(),
    );
  });

  it("does not save an empty edit", () => {
    renderCard();
    fireEvent.click(screen.getAllByRole("button", { name: "Edit memory" })[0]);
    fireEvent.change(screen.getByLabelText("Edit note"), { target: { value: "   " } });
    fireEvent.click(screen.getByRole("button", { name: "Save note" }));
    expect(state.updateMock).not.toHaveBeenCalled();
  });

  it("deletes a note and downloads MEMORY.md", () => {
    renderCard();
    fireEvent.click(screen.getAllByRole("button", { name: "Delete memory" })[1]);
    expect(state.deleteMock).toHaveBeenCalledWith("m2", expect.anything());
    fireEvent.click(screen.getByRole("button", { name: "Download memory" }));
    expect(state.downloadMock).toHaveBeenCalled();
  });

  it("adds a note by hand", () => {
    renderCard();
    const add = screen.getByRole("button", { name: "Add" });
    expect(add).toBeDisabled();
    fireEvent.change(screen.getByLabelText("New note"), { target: { value: " Invoices on Fridays " } });
    fireEvent.click(add);
    expect(state.createMock).toHaveBeenCalledWith("Invoices on Fridays", expect.anything());
  });

  it("shows the empty state and disables download with no notes", () => {
    state.data = { memories: [], usedBytes: 0, capBytes: 4096 };
    renderCard();
    expect(screen.getByText(/Nothing remembered yet/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Download memory" })).toBeDisabled();
    state.data = {
      memories: [
        { id: "m1", content: "Prefers metric units", createdAt: "2026-10-24T10:00:00Z", updatedAt: "2026-10-25T10:00:00Z", bytes: 20 },
        { id: "m2", content: "Reports go to finance", createdAt: "2026-10-24T09:00:00Z", updatedAt: "2026-10-24T09:00:00Z", bytes: 21 },
      ],
      usedBytes: 41,
      capBytes: 4096,
    };
  });
});
