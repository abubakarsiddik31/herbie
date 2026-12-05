import { useQuery } from "@tanstack/react-query";
import { apiFetch, apiFetchBlob } from "@/lib/api";

export interface VoiceConfig {
  stt: boolean;
  tts: boolean;
  maxTTSChars: number;
}

const NONE: VoiceConfig = { stt: false, tts: false, maxTTSChars: 4000 };

// useVoiceConfig reports which server voice features exist. Failure reads as
// "none" so the UI falls back to browser APIs instead of breaking.
export function useVoiceConfig(): VoiceConfig {
  const q = useQuery({
    queryKey: ["voice-config"],
    queryFn: () => apiFetch<VoiceConfig>("/api/voice/config"),
    staleTime: Infinity,
    retry: false,
  });
  return q.data ?? NONE;
}

export async function transcribeAudio(blob: Blob, lang?: string): Promise<string> {
  const form = new FormData();
  form.append("file", blob, blob.type.includes("mp4") ? "audio.mp4" : "audio.webm");
  if (lang) form.append("lang", lang);
  const res = await apiFetch<{ text: string }>("/api/voice/transcribe", { method: "POST", body: form });
  return res.text;
}

export function synthesizeSpeech(text: string): Promise<Blob> {
  return apiFetchBlob("/api/voice/speech", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ text }),
  });
}
