import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "@/lib/api";
import { browserTimezone } from "@/lib/timezones";
import type { BotRoutine } from "@/lib/types";
import { RoutineFormDialog } from "./RoutineFormDialog";

const h = vi.hoisted(() => ({
  create: vi.fn(),
  update: vi.fn(),
  regenerate: vi.fn(),
}));

vi.mock("./useBots", () => ({
  useCreateRoutine: () => ({ isPending: false, mutateAsync: h.create }),
  useUpdateRoutine: () => ({ isPending: false, mutateAsync: h.update }),
  useRegenerateRoutineWebhook: () => ({ isPending: false, mutateAsync: h.regenerate }),
}));

afterEach(() => {
  cleanup();
  h.create.mockReset();
  h.update.mockReset();
  h.regenerate.mockReset();
});

const WEBHOOK_ROUTINE: BotRoutine = {
  id: "rt-1",
  botId: "bot-1",
  name: "On deploy",
  schedule: "",
  timezone: "UTC",
  prompt: "Summarize the deploy.",
  enabled: true,
  lastRunAt: "2026-12-06T10:00:00Z",
  nextRunAt: null,
  triggerType: "webhook",
  webhookPath: "/api/routine-webhooks/rt-1.oldsecret",
  createdAt: "2026-12-01T00:00:00Z",
  updatedAt: "2026-12-01T00:00:00Z",
};

describe("RoutineFormDialog", () => {
  it("submits a new routine with the form fields", async () => {
    h.create.mockResolvedValue(undefined);
    render(
      <RoutineFormDialog open onOpenChange={vi.fn()} botId="bot-1" />
    );

    fireEvent.change(screen.getByLabelText("Name"), {
      target: { value: "Morning digest" },
    });
    fireEvent.change(screen.getByLabelText("Schedule"), {
      target: { value: "0 8 * * 1-5" },
    });
    fireEvent.change(screen.getByLabelText("Prompt"), {
      target: { value: "Summarize yesterday's emails." },
    });
    fireEvent.click(screen.getByRole("button", { name: "Create routine" }));

    await waitFor(() => expect(h.create).toHaveBeenCalledTimes(1));
    expect(h.create.mock.calls[0]?.[0]).toEqual({
      name: "Morning digest",
      schedule: "0 8 * * 1-5",
      timezone: browserTimezone(),
      prompt: "Summarize yesterday's emails.",
      triggerType: "cron",
    });
  });

  it("keeps a stored zone outside the defaults selectable and explains the schedule zone", () => {
    render(
      <RoutineFormDialog
        open
        onOpenChange={vi.fn()}
        botId="bot-1"
        routine={{ ...WEBHOOK_ROUTINE, triggerType: "cron", webhookPath: "", timezone: "America/Chicago", schedule: "0 8 * * *" }}
      />,
    );
    const select = screen.getByLabelText("Timezone") as HTMLSelectElement;
    expect(select.value).toBe("America/Chicago");
    expect(screen.getByText(/interpreted in America\/Chicago/)).toBeInTheDocument();
  });

  it("rejects an unknown timezone client-side under the timezone field", async () => {
    render(
      <RoutineFormDialog
        open
        onOpenChange={vi.fn()}
        botId="bot-1"
        routine={{ ...WEBHOOK_ROUTINE, triggerType: "cron", webhookPath: "", timezone: "Mars/Phobos", schedule: "0 8 * * *" }}
      />,
    );
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    expect(await screen.findByText(/Unknown timezone "Mars\/Phobos"/)).toBeInTheDocument();
    expect(h.update).not.toHaveBeenCalled();
  });

  it("shows the server's invalid_schedule message inline under the schedule field", async () => {
    h.create.mockRejectedValue(
      new ApiError(
        400,
        "invalid_schedule",
        "invalid 5-field cron schedule (m h dom mon dow): expected exactly 5 fields"
      )
    );
    render(
      <RoutineFormDialog open onOpenChange={vi.fn()} botId="bot-1" />
    );

    fireEvent.change(screen.getByLabelText("Name"), {
      target: { value: "Morning digest" },
    });
    fireEvent.change(screen.getByLabelText("Schedule"), {
      target: { value: "0 8 * *" },
    });
    fireEvent.change(screen.getByLabelText("Prompt"), {
      target: { value: "Summarize yesterday's emails." },
    });
    fireEvent.click(screen.getByRole("button", { name: "Create routine" }));

    expect(
      await screen.findByText(
        "invalid 5-field cron schedule (m h dom mon dow): expected exactly 5 fields"
      )
    ).toBeInTheDocument();
    expect(h.create).toHaveBeenCalledTimes(1);
  });
  it("hides schedule fields in webhook mode and submits a schedule-less webhook routine", async () => {
    h.create.mockResolvedValue(undefined);
    render(<RoutineFormDialog open onOpenChange={vi.fn()} botId="bot-1" />);

    expect(screen.getByLabelText("Schedule")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Trigger"), { target: { value: "webhook" } });

    expect(screen.queryByLabelText("Schedule")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Timezone")).not.toBeInTheDocument();
    expect(screen.getByText(/generated when you create the routine/i)).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "On deploy" } });
    fireEvent.change(screen.getByLabelText("Prompt"), { target: { value: "Summarize the deploy." } });
    fireEvent.click(screen.getByRole("button", { name: "Create routine" }));

    await waitFor(() => expect(h.create).toHaveBeenCalledTimes(1));
    expect(h.create.mock.calls[0]?.[0]).toMatchObject({
      name: "On deploy",
      schedule: "",
      triggerType: "webhook",
    });
  });

  it("shows the webhook URL, last-fired time, and regenerates after confirmation", async () => {
    h.regenerate.mockResolvedValue({
      routine: { ...WEBHOOK_ROUTINE, webhookPath: "/api/routine-webhooks/rt-1.newsecret" },
    });
    render(<RoutineFormDialog open onOpenChange={vi.fn()} botId="bot-1" routine={WEBHOOK_ROUTINE} />);

    const url = screen.getByLabelText("Webhook URL") as HTMLInputElement;
    expect(url.value).toContain("/api/routine-webhooks/rt-1.oldsecret");
    expect(url).toHaveAttribute("readonly");
    expect(screen.getByText(/Last fired:/)).not.toHaveTextContent("never");
    expect(screen.queryByLabelText("Schedule")).not.toBeInTheDocument();

    // Regenerate is two-step: the first click only asks.
    fireEvent.click(screen.getByRole("button", { name: "Regenerate secret" }));
    expect(h.regenerate).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Yes, regenerate" }));

    await waitFor(() => expect(h.regenerate).toHaveBeenCalledWith("rt-1"));
    await waitFor(() =>
      expect((screen.getByLabelText("Webhook URL") as HTMLInputElement).value).toContain("rt-1.newsecret")
    );
  });

  it("copies the webhook URL to the clipboard", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    render(<RoutineFormDialog open onOpenChange={vi.fn()} botId="bot-1" routine={WEBHOOK_ROUTINE} />);

    fireEvent.click(screen.getByRole("button", { name: "Copy" }));
    await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1));
    expect(writeText.mock.calls[0]?.[0]).toContain("/api/routine-webhooks/rt-1.oldsecret");
  });

  it("explains a cron routine being switched to webhook, and shows never-fired state", () => {
    render(
      <RoutineFormDialog
        open
        onOpenChange={vi.fn()}
        botId="bot-1"
        routine={{ ...WEBHOOK_ROUTINE, triggerType: "cron", webhookPath: "", schedule: "0 8 * * *" }}
      />
    );
    fireEvent.change(screen.getByLabelText("Trigger"), { target: { value: "webhook" } });
    expect(screen.getByText(/Save to switch this routine to a webhook/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Regenerate secret" })).not.toBeInTheDocument();
  });

  it("shows 'never' when a webhook routine has not fired", () => {
    render(
      <RoutineFormDialog
        open
        onOpenChange={vi.fn()}
        botId="bot-1"
        routine={{ ...WEBHOOK_ROUTINE, lastRunAt: null }}
      />
    );
    expect(screen.getByText(/Last fired:/)).toHaveTextContent("never");
  });
});
