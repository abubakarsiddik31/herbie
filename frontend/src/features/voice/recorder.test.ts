import { describe, expect, it } from "vitest";
import { initialVad, startCapture, vadStep, type RecorderEnv } from "./recorder";

describe("vadStep", () => {
  it("detects start and ends the utterance after sustained silence", () => {
    const s = initialVad();
    expect(vadStep(s, 0.01, 0)).toBeNull();
    expect(vadStep(s, 0.2, 100)).toBe("speech-start");
    expect(vadStep(s, 0.2, 600)).toBeNull();
    expect(vadStep(s, 0.01, 1000)).toBeNull();
    expect(vadStep(s, 0.01, 1900)).toBe("utterance-end");
    expect(s.speaking).toBe(false);
  });
  it("drops blips shorter than the minimum speech length", () => {
    const s = initialVad();
    expect(vadStep(s, 0.2, 0)).toBe("speech-start");
    expect(vadStep(s, 0.01, 1500)).toBeNull();
    expect(s.speaking).toBe(false);
  });
});

class FakeRecorder {
  state: "inactive" | "recording" = "inactive";
  mimeType = "audio/webm";
  ondataavailable: ((e: { data: Blob }) => void) | null = null;
  onstop: (() => void) | null = null;
  start() { this.state = "recording"; this.ondataavailable?.({ data: new Blob(["abc"]) }); }
  stop() { this.state = "inactive"; this.onstop?.(); }
}

describe("startCapture", () => {
  const env = (r: FakeRecorder): RecorderEnv => ({
    getStream: async () => ({} as MediaStream),
    createRecorder: () => r as unknown as MediaRecorder,
  });
  it("resolves recorded audio on stop", async () => {
    const cap = startCapture({} as MediaStream, env(new FakeRecorder()));
    const blob = await cap.stop();
    expect(blob.size).toBe(3);
    expect(blob.type).toBe("audio/webm");
  });
  it("returns empty audio when cancelled", async () => {
    const cap = startCapture({} as MediaStream, env(new FakeRecorder()));
    cap.cancel();
    expect((await cap.stop()).size).toBe(0);
  });
});
