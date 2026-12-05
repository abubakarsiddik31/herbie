import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { RecorderEnv } from "./recorder";
import { formatDuration, useVoiceMessage } from "./useVoiceMessage";

function fakeEnv(opts: { denied?: boolean; data?: string } = {}) {
  const tracks = { stopped: 0 };
  const stream = { getTracks: () => [{ stop: () => tracks.stopped++ }] } as unknown as MediaStream;
  const recorders: FakeRecorder[] = [];
  class FakeRecorder {
    state: "inactive" | "recording" = "inactive";
    mimeType = "audio/webm";
    ondataavailable: ((e: { data: Blob }) => void) | null = null;
    onstop: (() => void) | null = null;
    start() { this.state = "recording"; }
    stop() {
      this.state = "inactive";
      if (opts.data) this.ondataavailable?.({ data: new Blob([opts.data]) });
      this.onstop?.();
    }
  }
  const env: RecorderEnv = {
    getStream: () => (opts.denied ? Promise.reject(new Error("denied")) : Promise.resolve(stream)),
    createRecorder: () => {
      const r = new FakeRecorder();
      recorders.push(r);
      return r as unknown as MediaRecorder;
    },
  };
  return { env, tracks, recorders };
}

describe("useVoiceMessage", () => {
  beforeEach(() => vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "Date"] }));
  afterEach(() => vi.useRealTimers());

  it("records, uploads and hands back the clip", async () => {
    const { env, tracks } = fakeEnv({ data: "opus" });
    const clip = { id: "a1", mime: "audio/webm", durationMs: 3000, transcript: "hello" };
    const upload = vi.fn().mockResolvedValue(clip);
    const onClip = vi.fn();
    const { result } = renderHook(() => useVoiceMessage({ upload, onClip, onError: vi.fn(), env }));

    await act(async () => { await result.current.start(); });
    expect(result.current.state).toBe("recording");
    act(() => { vi.advanceTimersByTime(3000); });
    expect(result.current.elapsedMs).toBeGreaterThanOrEqual(3000);

    await act(async () => { await result.current.stop(); });
    expect(upload).toHaveBeenCalledTimes(1);
    expect(upload.mock.calls[0][0]).toBeInstanceOf(Blob);
    expect(upload.mock.calls[0][1]).toBeGreaterThanOrEqual(3000);
    expect(onClip).toHaveBeenCalledWith({ clip, blob: expect.any(Blob) });
    expect(result.current.state).toBe("idle");
    expect(tracks.stopped).toBe(1);
  });

  it("cancel discards the recording without uploading", async () => {
    const { env, tracks } = fakeEnv({ data: "opus" });
    const upload = vi.fn();
    const { result } = renderHook(() => useVoiceMessage({ upload, onClip: vi.fn(), onError: vi.fn(), env }));
    await act(async () => { await result.current.start(); });
    act(() => result.current.cancel());
    expect(result.current.state).toBe("idle");
    expect(upload).not.toHaveBeenCalled();
    expect(tracks.stopped).toBe(1);
  });

  it("reports a denied microphone", async () => {
    const { env } = fakeEnv({ denied: true });
    const onError = vi.fn();
    const { result } = renderHook(() => useVoiceMessage({ upload: vi.fn(), onClip: vi.fn(), onError, env }));
    await act(async () => { await result.current.start(); });
    expect(onError).toHaveBeenCalledWith("Microphone permission was denied.");
    expect(result.current.state).toBe("idle");
  });

  it("surfaces upload failures and stays usable", async () => {
    const { env } = fakeEnv({ data: "opus" });
    const onError = vi.fn();
    const upload = vi.fn().mockRejectedValue(new Error("no speech was detected in the recording"));
    const { result } = renderHook(() => useVoiceMessage({ upload, onClip: vi.fn(), onError, env }));
    await act(async () => { await result.current.start(); });
    await act(async () => { await result.current.stop(); });
    expect(onError).toHaveBeenCalledWith("no speech was detected in the recording");
    expect(result.current.state).toBe("idle");
  });

  it("stops by itself at the maximum length", async () => {
    const { env } = fakeEnv({ data: "opus" });
    const upload = vi.fn().mockResolvedValue({ id: "a", mime: "audio/webm", durationMs: 1000, transcript: "x" });
    const { result } = renderHook(() => useVoiceMessage({ upload, onClip: vi.fn(), onError: vi.fn(), env, maxMs: 1000 }));
    await act(async () => { await result.current.start(); });
    await act(async () => { vi.advanceTimersByTime(1250); });
    expect(upload).toHaveBeenCalledTimes(1);
  });

  it("drops an empty recording silently", async () => {
    const { env } = fakeEnv({ data: "" });
    const upload = vi.fn();
    const { result } = renderHook(() => useVoiceMessage({ upload, onClip: vi.fn(), onError: vi.fn(), env }));
    await act(async () => { await result.current.start(); });
    await act(async () => { await result.current.stop(); });
    expect(upload).not.toHaveBeenCalled();
    expect(result.current.state).toBe("idle");
  });
});

describe("formatDuration", () => {
  it("renders m:ss", () => {
    expect(formatDuration(0)).toBe("0:00");
    expect(formatDuration(65_400)).toBe("1:05");
    expect(formatDuration(-5)).toBe("0:00");
  });
});
