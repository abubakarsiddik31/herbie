import { useQuery } from "@tanstack/react-query";
import { apiFetch, apiFetchBlob } from "@/lib/api";
import type { AudioClip } from "@/lib/types";

export interface VoiceConfig {
  stt: boolean;
  tts: boolean;
  maxTTSChars: number;
  /** Server TTS voices the user can pick; empty when TTS is off. */
  voices: string[];
  defaultVoice: string;
  /** Recorded voice messages (needs STT and object storage). */
  audioMessages: boolean;
  /** Audio/video uploads are transcribed in the background. */
  transcribe: boolean;
  maxMediaBytes: number;
}

const NONE: VoiceConfig = {
  stt: false,
  tts: false,
  maxTTSChars: 4000,
  voices: [],
  defaultVoice: "",
  audioMessages: false,
  transcribe: false,
  maxMediaBytes: 100 << 20,
};

// useVoiceConfig reports which server voice features exist. Failure reads as
// "none" so the UI falls back to browser APIs instead of breaking.
export function useVoiceConfig(): VoiceConfig {
  const q = useQuery({
    queryKey: ["voice-config"],
    queryFn: async () => ({ ...NONE, ...(await apiFetch<Partial<VoiceConfig>>("/api/voice/config")) }),
    staleTime: Infinity,
    retry: false,
  });
  return q.data ?? NONE;
}

export async function transcribeAudio(blob: Blob, lang?: string): Promise<string> {
  const form = new FormData();
  form.append("file", blob, audioFilename(blob));
  if (lang) form.append("lang", lang);
  const res = await apiFetch<{ text: string }>("/api/voice/transcribe", { method: "POST", body: form });
  return res.text;
}

export function synthesizeSpeech(text: string, voice?: string): Promise<Blob> {
  return apiFetchBlob("/api/voice/speech", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(voice ? { text, voice } : { text }),
  });
}

function audioFilename(blob: Blob): string {
  const t = blob.type;
  if (t.includes("mp4")) return "audio.mp4";
  if (t.includes("ogg")) return "audio.ogg";
  return "audio.webm";
}

/** Stores a recording as a voice message and returns it with its transcript. */
export function uploadAudioMessage(blob: Blob, durationMs: number, lang?: string): Promise<AudioClip> {
  const form = new FormData();
  form.append("file", blob, audioFilename(blob));
  form.append("durationMs", String(Math.round(durationMs)));
  if (lang) form.append("lang", lang);
  return apiFetch<AudioClip>("/api/audio", { method: "POST", body: form });
}

/** Discards a recording that was never sent. */
export function deleteAudioMessage(id: string): Promise<void> {
  return apiFetch<void>(`/api/audio/${id}`, { method: "DELETE" });
}

export function fetchAudioBlob(id: string): Promise<Blob> {
  return apiFetchBlob(`/api/audio/${id}/content`);
}
