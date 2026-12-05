import { useCallback, useEffect, useRef, useState } from "react";
import type { AudioClip } from "@/lib/types";
import { browserRecorderEnv, startCapture, stopStream, type Capture, type RecorderEnv } from "./recorder";

export type VoiceMessageState = "idle" | "recording" | "uploading";

export const MAX_VOICE_MESSAGE_MS = 10 * 60 * 1000;
/** Matches the server cap on voice messages per chat message. */
export const MAX_AUDIO_PER_MESSAGE = 3;

export interface RecordedClip {
  clip: AudioClip;
  /** The recording itself, for local playback before it is sent. */
  blob: Blob;
}

interface Options {
  /** Stores and transcribes the recording on the server. */
  upload: (blob: Blob, durationMs: number) => Promise<AudioClip>;
  onClip: (recorded: RecordedClip) => void;
  onError: (message: string) => void;
  env?: RecorderEnv;
  maxMs?: number;
}

// useVoiceMessage records a voice message from the microphone and uploads it
// for transcription. It stops on its own at maxMs.
export function useVoiceMessage({ upload, onClip, onError, env = browserRecorderEnv, maxMs = MAX_VOICE_MESSAGE_MS }: Options) {
  const [state, setState] = useState<VoiceMessageState>("idle");
  const [elapsedMs, setElapsedMs] = useState(0);
  const capture = useRef<Capture | null>(null);
  const stream = useRef<MediaStream | null>(null);
  const startedAt = useRef(0);
  const timer = useRef<number | null>(null);
  const latest = useRef({ upload, onClip, onError });
  latest.current = { upload, onClip, onError };

  const clearTimer = () => {
    if (timer.current !== null) window.clearInterval(timer.current);
    timer.current = null;
  };

  const release = useCallback(() => {
    clearTimer();
    stopStream(stream.current);
    stream.current = null;
    capture.current = null;
  }, []);

  const cancel = useCallback(() => {
    capture.current?.cancel();
    release();
    setElapsedMs(0);
    setState((s) => (s === "recording" ? "idle" : s));
  }, [release]);

  const finish = useCallback(async () => {
    const cap = capture.current;
    if (!cap) return;
    const durationMs = Date.now() - startedAt.current;
    clearTimer();
    setState("uploading");
    try {
      const blob = await cap.stop();
      release();
      if (blob.size === 0) {
        setState("idle");
        return;
      }
      const clip = await latest.current.upload(blob, durationMs);
      latest.current.onClip({ clip, blob });
    } catch (err) {
      release();
      latest.current.onError(err instanceof Error ? err.message : "Could not send the recording");
    } finally {
      setElapsedMs(0);
      setState("idle");
    }
  }, [release]);

  const start = useCallback(async () => {
    if (capture.current) return;
    try {
      const s = await env.getStream();
      stream.current = s;
      capture.current = startCapture(s, env);
    } catch {
      release();
      latest.current.onError("Microphone permission was denied.");
      return;
    }
    startedAt.current = Date.now();
    setElapsedMs(0);
    setState("recording");
    timer.current = window.setInterval(() => {
      const ms = Date.now() - startedAt.current;
      setElapsedMs(ms);
      if (ms >= maxMs) void finish();
    }, 250);
  }, [env, finish, maxMs, release]);

  useEffect(() => () => {
    capture.current?.cancel();
    release();
  }, [release]);

  return { state, elapsedMs, start, stop: finish, cancel };
}

export function formatDuration(ms: number): string {
  const total = Math.max(0, Math.round(ms / 1000));
  const m = Math.floor(total / 60);
  const s = total % 60;
  return `${m}:${String(s).padStart(2, "0")}`;
}
