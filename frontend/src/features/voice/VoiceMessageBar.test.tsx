import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { VoiceMessageBar } from "./VoiceMessageBar";

const clip = { id: "c1", mime: "audio/webm", durationMs: 4000, transcript: "hi" };
const recorded = { clip, blob: new Blob(["x"], { type: "audio/webm" }) };

function setup(over: Partial<Parameters<typeof VoiceMessageBar>[0]> = {}) {
  const props = { state: "idle" as const, elapsedMs: 0, clips: [], onStop: vi.fn(), onCancel: vi.fn(), onRemove: vi.fn(), ...over };
  render(<VoiceMessageBar {...props} />);
  return props;
}

describe("VoiceMessageBar", () => {
  beforeEach(() => {
    URL.createObjectURL = vi.fn(() => "blob:pending");
    URL.revokeObjectURL = vi.fn();
  });

  it("renders nothing while idle without clips", () => {
    const { container } = render(<VoiceMessageBar state="idle" elapsedMs={0} clips={[]} onStop={vi.fn()} onCancel={vi.fn()} onRemove={vi.fn()} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("shows the timer and stops or cancels the recording", async () => {
    const props = setup({ state: "recording", elapsedMs: 65_000 });
    expect(screen.getByText("Recording 1:05")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Stop recording" }));
    await userEvent.click(screen.getByRole("button", { name: "Discard recording" }));
    expect(props.onStop).toHaveBeenCalled();
    expect(props.onCancel).toHaveBeenCalled();
  });

  it("shows transcribing while uploading", () => {
    setup({ state: "uploading" });
    expect(screen.getByText("Transcribing…")).toBeInTheDocument();
  });

  it("plays a pending clip locally and removes it", async () => {
    const props = setup({ clips: [recorded] });
    expect(screen.getByLabelText("Voice message")).toHaveAttribute("src", "blob:pending");
    await userEvent.click(screen.getByRole("button", { name: "Remove voice message" }));
    expect(props.onRemove).toHaveBeenCalledWith("c1");
  });
});
