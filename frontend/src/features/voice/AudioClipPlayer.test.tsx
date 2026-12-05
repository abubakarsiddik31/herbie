import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { AudioClipPlayer } from "./AudioClipPlayer";

const server = setupServer();
beforeAll(() => server.listen({ onUnhandledRequest: "error" }));
afterEach(() => server.resetHandlers());
afterAll(() => server.close());

const clip = { id: "c1", mime: "audio/webm", durationMs: 65_000, transcript: "hello" };

describe("AudioClipPlayer", () => {
  it("shows the duration and fetches the audio only when played", async () => {
    let hits = 0;
    server.use(http.get("*/api/audio/c1/content", () => {
      hits++;
      return new HttpResponse(new Uint8Array([1, 2, 3]), { headers: { "Content-Type": "audio/webm" } });
    }));
    URL.createObjectURL = vi.fn(() => "blob:clip");
    URL.revokeObjectURL = vi.fn();
    render(<AudioClipPlayer clip={clip} />);
    expect(screen.getByText("1:05")).toBeInTheDocument();
    expect(hits).toBe(0);
    await userEvent.click(screen.getByRole("button", { name: "Play voice message" }));
    await waitFor(() => expect(screen.getByLabelText("Voice message")).toHaveAttribute("src", "blob:clip"));
    expect(hits).toBe(1);
  });

  it("uses a local recording directly without any request", () => {
    render(<AudioClipPlayer clip={clip} src="blob:local" />);
    expect(screen.getByLabelText("Voice message")).toHaveAttribute("src", "blob:local");
  });

  it("keeps the play button when the recording cannot be loaded", async () => {
    server.use(http.get("*/api/audio/c1/content", () => HttpResponse.json({ error: { code: "not_found", message: "gone" } }, { status: 404 })));
    render(<AudioClipPlayer clip={clip} />);
    await userEvent.click(screen.getByRole("button", { name: "Play voice message" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Play voice message" })).toBeEnabled());
    expect(screen.queryByLabelText("Voice message")).not.toBeInTheDocument();
  });
});
