import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { TranscriptionStatus } from "./TranscriptionStatus";

describe("TranscriptionStatus", () => {
  it("renders nothing without items", () => {
    const { container } = render(<TranscriptionStatus items={[]} onRetry={vi.fn()} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("shows progress for running and queued transcriptions", () => {
    render(
      <TranscriptionStatus
        items={[
          { id: "a", filename: "standup.mp3", mime: "audio/mpeg", status: "processing", progress: 40 },
          { id: "b", filename: "podcast.m4a", mime: "audio/mp4", status: "pending" },
        ]}
        onRetry={vi.fn()}
      />,
    );
    expect(screen.getByRole("progressbar", { name: "Transcribing standup.mp3" })).toHaveAttribute("aria-valuenow", "40");
    expect(screen.getByText("40%")).toBeInTheDocument();
    expect(screen.getByText("queued")).toBeInTheDocument();
  });

  it("offers a retry for failures", async () => {
    const onRetry = vi.fn();
    render(
      <TranscriptionStatus
        items={[{ id: "f", filename: "bad.wav", mime: "audio/wav", status: "failed", error: "unsupported audio" }]}
        onRetry={onRetry}
      />,
    );
    expect(screen.getByText("unsupported audio")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Retry bad.wav" }));
    expect(onRetry).toHaveBeenCalledWith("f");
  });
});
