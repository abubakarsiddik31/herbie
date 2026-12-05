import { describe, expect, it } from "vitest";
import { ReadAloudPlayer, serverEngine, type Engine } from "./player";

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

describe("ReadAloudPlayer long documents", () => {
  it("reports progress, prefetches the next chunk and breaks at paragraphs", async () => {
    const e = fakeEngine();
    const prefetched: string[] = [];
    e.prefetch = (t) => prefetched.push(t);
    const progress: (string | null)[] = [];
    const p = new ReadAloudPlayer({ engine: e, maxChars: 20, onProgress: (x) => progress.push(x ? `${x.index + 1}/${x.total}` : null) });
    const done = p.speak("doc", "Alpha paragraph one.\n\nBeta paragraph two.\n\nGamma three.");
    await tick();
    expect(prefetched).toEqual(["Beta paragraph two."]);
    e.finish(); await tick();
    e.finish(); await tick();
    e.finish(); await done;
    expect(e.spoken).toEqual(["Alpha paragraph one.", "Beta paragraph two.", "Gamma three."]);
    expect(progress).toEqual(["1/3", "2/3", "3/3", null]);
  });

  it("pauses and resumes through the engine", async () => {
    const e = fakeEngine();
    const calls: string[] = [];
    e.pause = () => calls.push("pause");
    e.resume = () => calls.push("resume");
    const flags: boolean[] = [];
    const p = new ReadAloudPlayer({ engine: e, maxChars: 100, onPause: (v) => flags.push(v) });
    const done = p.speak("a", "Hello there.");
    await tick();
    p.pause();
    expect(p.paused).toBe(true);
    p.resume();
    expect(p.paused).toBe(false);
    p.stop();
    await done;
    expect(calls).toEqual(["pause", "resume"]);
    expect(flags).toEqual([true, false]);
  });

  it("does not pause an engine that cannot", async () => {
    const e = fakeEngine();
    const p = new ReadAloudPlayer({ engine: e, maxChars: 100 });
    const done = p.speak("a", "Hello there.");
    await tick();
    p.pause();
    expect(p.paused).toBe(false);
    p.stop();
    await done;
  });

  it("skips forward and back by chunk", async () => {
    const e = fakeEngine();
    const p = new ReadAloudPlayer({ engine: e, maxChars: 10 });
    const done = p.speak("a", "One one.\n\nTwo two.\n\nThree 3.");
    await tick();
    p.skip(1); await tick();
    expect(e.spoken).toEqual(["One one.", "Two two."]);
    p.skip(1); await tick();
    expect(e.spoken).toEqual(["One one.", "Two two.", "Three 3."]);
    p.skip(-2); await tick();
    expect(e.spoken.at(-1)).toBe("One one.");
    p.skip(99); await tick();
    expect(e.spoken.at(-1)).toBe("Three 3.");
    p.stop();
    await done;
  });

  it("only one player speaks at a time", async () => {
    const a = fakeEngine();
    const b = fakeEngine();
    const pa = new ReadAloudPlayer({ engine: a, maxChars: 100 });
    const pb = new ReadAloudPlayer({ engine: b, maxChars: 100 });
    const da = pa.speak("a", "First.");
    await tick();
    const db = pb.speak("b", "Second.");
    await tick();
    expect(pa.playingId).toBeNull();
    expect(pb.playingId).toBe("b");
    pb.stop();
    await Promise.all([da, db]);
  });
});

describe("serverEngine", () => {
  it("uses a prefetched chunk instead of synthesizing twice, and honours cancel", async () => {
    const calls: string[] = [];
    const synth = (t: string) => {
      calls.push(t);
      return Promise.resolve(new Blob([t]));
    };
    const audios: { onended?: () => void; pause: () => void; play: () => Promise<void> }[] = [];
    const create = () => {
      const a = { onended: undefined as undefined | (() => void), onerror: undefined, pause: () => {}, play: () => Promise.resolve() };
      audios.push(a);
      return a as unknown as HTMLAudioElement;
    };
    URL.createObjectURL = () => "blob:x";
    URL.revokeObjectURL = () => {};
    const eng = serverEngine(synth, create);
    eng.prefetch?.("next");
    eng.prefetch?.("next");
    const first = eng.speak("next");
    await tick();
    audios[0].onended?.();
    await first;
    expect(calls).toEqual(["next"]);
    const second = eng.speak("other");
    await tick();
    eng.cancel();
    await second;
    expect(calls).toEqual(["next", "other"]);
  });
});
