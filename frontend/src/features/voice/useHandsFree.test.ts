import { act } from "react";
import { renderHook } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { useHandsFree } from "./useHandsFree";
import type { Listener, ListenerHandlers } from "./listener";

function setup() {
  let handlers!: ListenerHandlers;
  const listener: Listener = { start: vi.fn(async () => {}), stop: vi.fn() };
  const send = vi.fn();
  const speak = vi.fn(() => new Promise<void>((r) => { finishSpeak = r; }));
  let finishSpeak: () => void = () => {};
  const stopSpeaking = vi.fn();
  type Props = { status: string; text: string; id: string | null };
  const hook = renderHook((p: Props) => useHandsFree({
    createListener: (h) => { handlers = h; return listener; },
    send, status: p.status, lastAssistantText: p.text, lastAssistantId: p.id, speak, stopSpeaking,
  }), { initialProps: { status: "idle", text: "", id: null } as Props });
  return { hook, listener, send, speak, stopSpeaking, handlers: () => handlers, finish: () => finishSpeak() };
}

describe("useHandsFree", () => {
  it("listens, sends the utterance, reads the reply, then listens again", async () => {
    const s = setup();
    await act(async () => { await s.hook.result.current.enable(); });
    expect(s.hook.result.current.phase).toBe("listening");

    act(() => s.handlers().onUtterance("what time is it"));
    expect(s.send).toHaveBeenCalledWith("what time is it");
    expect(s.hook.result.current.phase).toBe("thinking");

    s.hook.rerender({ status: "running", text: "", id: "tmp" });
    s.hook.rerender({ status: "idle", text: "It is noon.", id: "a1" });
    expect(s.speak).toHaveBeenCalledWith("a1", "It is noon.");
    expect(s.hook.result.current.phase).toBe("speaking");

    await act(async () => { s.finish(); await Promise.resolve(); });
    expect(s.hook.result.current.phase).toBe("listening");
  });

  it("speaking over the reply interrupts it", async () => {
    const s = setup();
    await act(async () => { await s.hook.result.current.enable(); });
    act(() => s.handlers().onUtterance("hi"));
    s.hook.rerender({ status: "running", text: "", id: "t" });
    s.hook.rerender({ status: "idle", text: "Hello!", id: "a" });
    s.stopSpeaking.mockClear();
    act(() => s.handlers().onSpeech("wait"));
    expect(s.stopSpeaking).toHaveBeenCalled();
    expect(s.hook.result.current.phase).toBe("listening");
  });

  it("returns to listening without speaking when the run fails", async () => {
    const s = setup();
    await act(async () => { await s.hook.result.current.enable(); });
    act(() => s.handlers().onUtterance("hi"));
    s.hook.rerender({ status: "running", text: "", id: "t" });
    s.hook.rerender({ status: "error", text: "", id: null });
    expect(s.speak).not.toHaveBeenCalled();
    expect(s.hook.result.current.phase).toBe("listening");
  });

  it("ignores utterances while thinking and releases the mic on disable", async () => {
    const s = setup();
    await act(async () => { await s.hook.result.current.enable(); });
    act(() => s.handlers().onUtterance("one"));
    act(() => s.handlers().onUtterance("two"));
    expect(s.send).toHaveBeenCalledTimes(1);
    act(() => s.hook.result.current.disable());
    expect(s.listener.stop).toHaveBeenCalled();
    expect(s.hook.result.current.phase).toBe("off");
  });

  it("surfaces listener errors and turns off", async () => {
    const s = setup();
    await act(async () => { await s.hook.result.current.enable(); });
    act(() => s.handlers().onError("Microphone permission was denied."));
    expect(s.hook.result.current.phase).toBe("off");
    expect(s.hook.result.current.error).toBe("Microphone permission was denied.");
  });
});
