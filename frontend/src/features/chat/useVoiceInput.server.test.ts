import { act } from "react";
import { renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

const stopStream = vi.fn();
const cap = { stop: vi.fn(async () => new Blob(["abc"], { type: "audio/webm" })), cancel: vi.fn() };
vi.mock("../voice/recorder", () => ({
  browserRecorderEnv: { getStream: vi.fn(async () => ({ id: "stream" })) },
  recordingSupported: () => true,
  startCapture: () => cap,
  stopStream: (s: unknown) => stopStream(s),
}));

import { useVoiceInput } from "./useVoiceInput";

describe("useVoiceInput server fallback", () => {
  it("records, then transcribes on the server when speech recognition is missing", async () => {
    const onFinal = vi.fn();
    const serverStt = vi.fn(async () => " hello server ");
    const { result } = renderHook(() => useVoiceInput({ onInterim: vi.fn(), onFinal, serverStt }));
    expect(result.current.supported).toBe(true);

    act(() => result.current.toggle());
    expect(result.current.listening).toBe(true);
    await waitFor(() => expect(cap.stop).not.toHaveBeenCalled());
    await act(async () => { await Promise.resolve(); });

    act(() => result.current.toggle());
    expect(result.current.listening).toBe(false);
    await waitFor(() => expect(onFinal).toHaveBeenCalledWith("hello server"));
    expect(serverStt).toHaveBeenCalledTimes(1);
    expect(stopStream).toHaveBeenCalled();
  });

  it("reports failures through onError", async () => {
    const onError = vi.fn();
    const serverStt = vi.fn(async () => { throw new Error("x"); });
    const { result } = renderHook(() => useVoiceInput({ onInterim: vi.fn(), onFinal: vi.fn(), serverStt, onError }));
    act(() => result.current.toggle());
    await act(async () => { await Promise.resolve(); });
    act(() => result.current.toggle());
    await waitFor(() => expect(onError).toHaveBeenCalledWith("Could not transcribe audio."));
  });
});
