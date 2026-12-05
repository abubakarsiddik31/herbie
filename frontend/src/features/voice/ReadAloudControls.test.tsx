import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { ReadAloudControls } from "./ReadAloudControls";
import type { ReadAloud } from "./useReadAloud";

function reader(over: Partial<ReadAloud> = {}): ReadAloud {
  return {
    supported: true, playingId: null, progress: null, paused: false,
    speak: vi.fn(), stop: vi.fn(), pause: vi.fn(), resume: vi.fn(), skip: vi.fn(),
    ...over,
  } as ReadAloud;
}

describe("ReadAloudControls", () => {
  it("starts reading the text from the Listen button", async () => {
    const r = reader();
    render(<ReadAloudControls reader={r} id="doc:1" text={"# Title\n\nBody"} />);
    await userEvent.click(screen.getByRole("button", { name: "Listen" }));
    expect(r.speak).toHaveBeenCalledWith("doc:1", "# Title\n\nBody");
  });

  it("renders nothing without speech support or text", () => {
    const { container, rerender } = render(<ReadAloudControls reader={reader({ supported: false })} id="a" text="x" />);
    expect(container).toBeEmptyDOMElement();
    rerender(<ReadAloudControls reader={reader()} id="a" text="   " />);
    expect(container).toBeEmptyDOMElement();
  });

  it("offers pause, skip and progress while this text plays", async () => {
    const r = reader({ playingId: "doc:1", progress: { index: 1, total: 4 } });
    render(<ReadAloudControls reader={r} id="doc:1" text="long text" />);
    expect(screen.getByText("2/4")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Pause" }));
    await userEvent.click(screen.getByRole("button", { name: "Next section" }));
    await userEvent.click(screen.getByRole("button", { name: "Previous section" }));
    await userEvent.click(screen.getByRole("button", { name: "Stop listening" }));
    expect(r.pause).toHaveBeenCalled();
    expect(r.skip).toHaveBeenNthCalledWith(1, 1);
    expect(r.skip).toHaveBeenNthCalledWith(2, -1);
    expect(r.stop).toHaveBeenCalled();
  });

  it("resumes when paused, and a single chunk has no skip buttons", async () => {
    const r = reader({ playingId: "m", progress: { index: 0, total: 1 }, paused: true });
    render(<ReadAloudControls reader={r} id="m" text="short" />);
    expect(screen.queryByRole("button", { name: "Next section" })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Resume" }));
    expect(r.resume).toHaveBeenCalled();
  });

  it("does not show another text's playback as its own", () => {
    render(<ReadAloudControls reader={reader({ playingId: "other" })} id="mine" text="x" />);
    expect(screen.getByRole("button", { name: "Listen" })).toBeInTheDocument();
  });
});
