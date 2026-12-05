import {
  browserRecorderEnv, initialVad, startCapture, stopStream, vadStep, watchLevel,
  type Capture, type RecorderEnv, type VadOptions, DEFAULT_VAD,
} from "./recorder";
import type { RecognitionCtor, RecognitionLike } from "../chat/useVoiceInput";

// A Listener turns the microphone into utterances. onSpeech fires as soon as
// the user starts talking (used to interrupt read-aloud); onUtterance fires
// once per finished phrase with its transcript.
export interface ListenerHandlers {
  onSpeech(partial: string): void;
  onUtterance(text: string): void;
  onError(message: string): void;
}

export interface Listener {
  start(): Promise<void>;
  stop(): void;
}

export function createNativeListener(Ctor: RecognitionCtor, lang: string, h: ListenerHandlers): Listener {
  let rec: RecognitionLike | null = null;
  let active = false;
  const begin = () => {
    const r = new Ctor();
    r.lang = lang;
    r.continuous = true;
    r.interimResults = true;
    r.onresult = (e) => {
      for (let i = e.resultIndex; i < e.results.length; i++) {
        const res = e.results[i];
        const t = res[0].transcript.trim();
        if (!t) continue;
        if (res.isFinal) h.onUtterance(t);
        else h.onSpeech(t);
      }
    };
    // Browsers end continuous recognition on their own; keep it alive.
    r.onend = () => {
      if (active && rec === r) {
        try { begin(); } catch { /* already starting */ }
      }
    };
    r.onerror = (e) => {
      if (e.error === "not-allowed" || e.error === "service-not-allowed") {
        active = false;
        h.onError("Microphone permission was denied.");
      }
    };
    rec = r;
    r.start();
  };
  return {
    async start() {
      active = true;
      begin();
    },
    stop() {
      active = false;
      const r = rec;
      rec = null;
      r?.abort();
    },
  };
}

export interface ServerListenerOptions {
  transcribe(blob: Blob): Promise<string>;
  env?: RecorderEnv;
  vad?: VadOptions;
  /** Idle audio is discarded and recapture restarts at this interval. */
  maxIdleMs?: number;
}

export function createServerListener(o: ServerListenerOptions, h: ListenerHandlers): Listener {
  const env = o.env ?? browserRecorderEnv;
  const vadOpts = o.vad ?? DEFAULT_VAD;
  let stream: MediaStream | null = null;
  let cap: Capture | null = null;
  let stopLevel: (() => void) | null = null;
  let active = false;
  let segmentStart = 0;
  const vad = initialVad();

  const newSegment = () => {
    if (stream) {
      cap = startCapture(stream, env);
      segmentStart = performance.now();
    }
  };

  const finishUtterance = async () => {
    const finished = cap;
    newSegment();
    if (!finished) return;
    const blob = await finished.stop();
    if (!active || blob.size === 0) return;
    try {
      const text = (await o.transcribe(blob)).trim();
      if (text && active) h.onUtterance(text);
    } catch {
      if (active) h.onError("Could not transcribe audio.");
    }
  };

  return {
    async start() {
      active = true;
      try {
        stream = await env.getStream();
      } catch {
        active = false;
        h.onError("Microphone permission was denied.");
        return;
      }
      newSegment();
      stopLevel = watchLevel(stream, (rms, now) => {
        const ev = vadStep(vad, rms, now, vadOpts);
        if (ev === "speech-start") h.onSpeech("");
        else if (ev === "utterance-end") void finishUtterance();
        else if (!vad.speaking && now - segmentStart > (o.maxIdleMs ?? 30000)) {
          cap?.cancel();
          newSegment();
        }
      });
    },
    stop() {
      active = false;
      stopLevel?.();
      stopLevel = null;
      cap?.cancel();
      cap = null;
      stopStream(stream);
      stream = null;
    },
  };
}
