// Server-STT capture: MediaRecorder for audio plus a tiny energy VAD so
// hands-free mode knows when an utterance starts and ends.

export interface VadOptions {
  /** RMS (0..1) above which a frame counts as speech. */
  threshold: number;
  /** Silence after speech that ends an utterance, ms. */
  silenceMs: number;
  /** Speech shorter than this is treated as noise, ms. */
  minSpeechMs: number;
}

export const DEFAULT_VAD: VadOptions = { threshold: 0.04, silenceMs: 1200, minSpeechMs: 250 };

export interface VadState {
  speaking: boolean;
  speechStart: number | null;
  lastVoice: number | null;
}

export type VadEvent = "speech-start" | "utterance-end" | null;

export const initialVad = (): VadState => ({ speaking: false, speechStart: null, lastVoice: null });

// vadStep advances the detector by one frame. It is pure so tests drive it
// with synthetic levels.
export function vadStep(s: VadState, rms: number, now: number, o: VadOptions = DEFAULT_VAD): VadEvent {
  const voiced = rms >= o.threshold;
  if (voiced) {
    s.lastVoice = now;
    if (!s.speaking) {
      s.speaking = true;
      s.speechStart = now;
      return "speech-start";
    }
    return null;
  }
  if (s.speaking && s.lastVoice !== null && now - s.lastVoice >= o.silenceMs) {
    const long = s.speechStart !== null && s.lastVoice - s.speechStart >= o.minSpeechMs;
    s.speaking = false;
    s.speechStart = null;
    s.lastVoice = null;
    return long ? "utterance-end" : null;
  }
  return null;
}

export interface Capture {
  /** Stops recording and resolves the audio captured so far. */
  stop(): Promise<Blob>;
  /** Stops without producing audio. */
  cancel(): void;
}

export interface RecorderEnv {
  getStream(): Promise<MediaStream>;
  createRecorder(stream: MediaStream): MediaRecorder;
}

export const browserRecorderEnv: RecorderEnv = {
  getStream: () => navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true } }),
  createRecorder: (stream) => new MediaRecorder(stream),
};

export function recordingSupported(): boolean {
  return typeof MediaRecorder !== "undefined" && !!navigator.mediaDevices?.getUserMedia;
}

// startCapture records from a stream until stopped.
export function startCapture(stream: MediaStream, env: RecorderEnv = browserRecorderEnv): Capture {
  const rec = env.createRecorder(stream);
  const chunks: Blob[] = [];
  let discard = false;
  const done = new Promise<Blob>((resolve) => {
    rec.ondataavailable = (e) => {
      if (e.data && e.data.size > 0) chunks.push(e.data);
    };
    rec.onstop = () => resolve(discard ? new Blob([]) : new Blob(chunks, { type: rec.mimeType || "audio/webm" }));
  });
  rec.start();
  return {
    stop() {
      if (rec.state !== "inactive") rec.stop();
      return done;
    },
    cancel() {
      discard = true;
      if (rec.state !== "inactive") rec.stop();
    },
  };
}

export function stopStream(stream: MediaStream | null) {
  stream?.getTracks().forEach((t) => t.stop());
}

// watchLevel samples the stream's loudness (RMS) on an interval and returns
// a disposer.
export function watchLevel(stream: MediaStream, onLevel: (rms: number, now: number) => void, intervalMs = 60): () => void {
  const Ctx = window.AudioContext ?? (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
  if (!Ctx) return () => {};
  const ctx = new Ctx();
  const analyser = ctx.createAnalyser();
  analyser.fftSize = 1024;
  ctx.createMediaStreamSource(stream).connect(analyser);
  const buf = new Float32Array(analyser.fftSize);
  const id = window.setInterval(() => {
    analyser.getFloatTimeDomainData(buf);
    let sum = 0;
    for (const v of buf) sum += v * v;
    onLevel(Math.sqrt(sum / buf.length), performance.now());
  }, intervalMs);
  return () => {
    window.clearInterval(id);
    void ctx.close();
  };
}
