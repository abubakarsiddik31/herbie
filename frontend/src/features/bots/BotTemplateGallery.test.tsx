import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "@/lib/api";
import { BotTemplateGallery } from "./BotTemplateGallery";
import type { BotTemplate } from "./useBotTemplates";

const h = vi.hoisted(() => ({
  templates: [] as BotTemplate[],
  state: { isLoading: false, isError: false },
  mutateAsync: vi.fn(),
  toastSuccess: vi.fn(),
  toastError: vi.fn(),
}));

vi.mock("sonner", () => ({
  toast: { success: h.toastSuccess, error: h.toastError },
}));

vi.mock("./useBotTemplates", () => ({
  useBotTemplates: () => ({
    data: h.state.isLoading || h.state.isError ? undefined : { templates: h.templates, count: h.templates.length },
    isLoading: h.state.isLoading,
    isError: h.state.isError,
    refetch: vi.fn(),
  }),
  useInstantiateBotTemplate: () => ({ isPending: false, mutateAsync: h.mutateAsync }),
}));

function tpl(over: Partial<BotTemplate> & Pick<BotTemplate, "id" | "name">): BotTemplate {
  return {
    emoji: "☀️",
    color: "amber",
    description: "Your day at a glance",
    sample: "**Thursday**\n- Alex asked for the Q4 numbers",
    instructions: "You write the morning briefing.",
    model: "gemini-3.5-flash",
    tools: [
      { name: "web_search", label: "Web search", available: true },
      { name: "gmail", label: "Gmail", available: false, needs: "Connect Gmail" },
    ],
    routine: { name: "Morning briefing", schedule: "30 7 * * 1-5", prompt: "Write it." },
    budget: { dailyUsd: 0.5, monthlyUsd: 10 },
    bot: null,
    ...over,
  };
}

function renderGallery() {
  return render(
    <MemoryRouter initialEntries={["/bots"]}>
      <Routes>
        <Route path="/bots" element={<BotTemplateGallery />} />
        <Route path="/bots/:id" element={<div>bot detail page</div>} />
      </Routes>
    </MemoryRouter>,
  );
}

beforeEach(() => {
  h.templates = [
    tpl({ id: "morning-briefing", name: "Morning briefing" }),
    tpl({
      id: "inbox-triage",
      name: "Inbox triage",
      description: "Sorts new email",
      bot: { id: "b-42", name: "Inbox triage" },
    }),
  ];
  h.state = { isLoading: false, isError: false };
});

afterEach(() => {
  cleanup();
  h.mutateAsync.mockReset();
  h.toastSuccess.mockReset();
  h.toastError.mockReset();
});

describe("BotTemplateGallery", () => {
  it("shows each template's name, what it sends, and everything it adds", () => {
    renderGallery();
    const card = screen.getByTestId("bot-template-morning-briefing");

    expect(screen.getByRole("heading", { name: "Start from a template" })).toBeInTheDocument();
    expect(card).toHaveTextContent("Morning briefing");
    expect(card).toHaveTextContent("Your day at a glance");
    expect(card).toHaveTextContent("What it sends");
    expect(card).toHaveTextContent("Alex asked for the Q4 numbers");
    expect(card).toHaveTextContent("Everything it adds");
    expect(card).toHaveTextContent("Web search");
    expect(card).toHaveTextContent("30 7 * * 1-5");
    expect(card).toHaveTextContent(/Paused/);
    expect(card).toHaveTextContent("$0.50/day, $10/month");
    expect(card).toHaveTextContent("You write the morning briefing.");
  });

  it("flags tools that still need connecting", () => {
    renderGallery();
    expect(screen.getByTestId("bot-template-morning-briefing")).toHaveTextContent(
      "Nothing is connected for you: Connect Gmail.",
    );
  });

  it("creates the bot and navigates to it", async () => {
    h.mutateAsync.mockResolvedValue({ created: true, bot: { id: "b-new" } });
    renderGallery();

    fireEvent.click(screen.getByRole("button", { name: "Create bot from Morning briefing" }));

    await waitFor(() => expect(screen.getByText("bot detail page")).toBeInTheDocument());
    expect(h.mutateAsync).toHaveBeenCalledWith("morning-briefing");
    expect(h.toastSuccess).toHaveBeenCalledWith("Morning briefing created");
  });

  it("shows Open bot for an existing instantiation and links to it", () => {
    renderGallery();
    const card = screen.getByTestId("bot-template-inbox-triage");

    expect(card.querySelector("button")).toBeNull();
    const link = screen.getByRole("link", { name: "Open bot Inbox triage" });
    expect(link).toHaveAttribute("href", "/bots/b-42");
  });

  it("reports a failed create and stays on the page", async () => {
    h.mutateAsync.mockRejectedValue(new ApiError(400, "bot_limit_reached", "bot limit reached"));
    renderGallery();

    fireEvent.click(screen.getByRole("button", { name: "Create bot from Morning briefing" }));

    await waitFor(() => expect(h.toastError).toHaveBeenCalledWith("bot limit reached"));
    expect(screen.queryByText("bot detail page")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Create bot from Morning briefing" })).toBeEnabled();
  });

  it("shows an error state with retry when loading fails", () => {
    h.state = { isLoading: false, isError: true };
    renderGallery();
    expect(screen.getByText("Failed to load templates.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
  });
});
