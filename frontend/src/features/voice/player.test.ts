import { describe, expect, it } from "vitest";
import { ReadAloudPlayer, type Engine } from "./player";

function fakeEngine() {
  const spoken: string[] = [];
  let release: (() => void) | null = null;
  const engine: Engine & { spoken: string[]; finish(): void; failNext: boolean } = {
    spoken,
    failNext: false,
    speak(text) {
      spoken.push(text);
      if (engine.failNext) return Promise.reject(new Error("x"));
      return new Promise<void>((r) => { release = r; });
    },
    cancel() { release?.(); },
    finish() { release?.(); },
  };
  return engine;
}
const tick = () => new Promise((r) => setTimeout(r, 0));

describe("ReadAloudPlayer", () => {
  it("speaks markdown-stripped chunks in order and clears state", async () => {
    const e = fakeEngine();
    const seen: (string | null)[] = [];
    const p = new ReadAloudPlayer({ engine: e, maxChars: 12, onChange: (id) => seen.push(id) });
    const done = p.speak("m1", "**One.** Two. Three.");
    await tick();
    expect(p.playingId).toBe("m1");
    e.finish(); await tick();
    e.finish(); await tick();
    await done;
    expect(e.spoken).toEqual(["One. Two.", "Three."]);
    expect(seen).toEqual(["m1", null]);
  });

  it("stop() cancels playback mid-message", async () => {
    const e = fakeEngine();
    const p = new ReadAloudPlayer({ engine: e, maxChars: 5 });
    const done = p.speak("m1", "Aaaa. Bbbb. Cccc.");
    await tick();
    p.stop();
    await done;
    expect(e.spoken).toEqual(["Aaaa."]);
    expect(p.playingId).toBeNull();
  });

  it("a new message supersedes the current one", async () => {
    const e = fakeEngine();
    const p = new ReadAloudPlayer({ engine: e, maxChars: 100 });
    const first = p.speak("a", "First.");
    await tick();
    const second = p.speak("b", "Second.");
    await tick();
    expect(p.playingId).toBe("b");
    e.finish();
    await Promise.all([first, second]);
    expect(e.spoken).toEqual(["First.", "Second."]);
    expect(p.playingId).toBeNull();
  });

  it("a failing engine ends playback without throwing", async () => {
    const e = fakeEngine();
    e.failNext = true;
    const p = new ReadAloudPlayer({ engine: e, maxChars: 100 });
    await p.speak("a", "Hi.");
    expect(p.playingId).toBeNull();
  });
});
