import { useEffect, useState } from "react";
import { Volume2 } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { useReadAloud } from "./useReadAloud";
import { useVoicePrefs } from "./voicePrefs";
import { useVoiceConfig } from "./voiceApi";

const SAMPLE = "Hello, this is how I will sound when I read to you.";
const PREVIEW_ID = "voice-preview";
const selectClass =
  "h-8 w-full max-w-xs rounded-md border border-input bg-transparent px-2 text-sm outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50";

function useBrowserVoices(): SpeechSynthesisVoice[] {
  const [voices, setVoices] = useState<SpeechSynthesisVoice[]>([]);
  useEffect(() => {
    if (typeof window === "undefined" || !("speechSynthesis" in window)) return;
    const synth = window.speechSynthesis;
    const read = () => setVoices(synth.getVoices());
    read();
    synth.addEventListener?.("voiceschanged", read);
    return () => synth.removeEventListener?.("voiceschanged", read);
  }, []);
  return voices;
}

// VoiceSettingsCard picks the read-aloud voice: one of the server's TTS
// voices when server TTS is on, otherwise one of this browser's own voices.
// The choice is stored per browser.
export function VoiceSettingsCard() {
  const cfg = useVoiceConfig();
  const { voice, browserVoice, setVoice, setBrowserVoice } = useVoicePrefs();
  const reader = useReadAloud();
  const browserVoices = useBrowserVoices();
  if (!reader.supported) return null;

  const server = cfg.tts;
  const previewing = reader.playingId === PREVIEW_ID;
  const serverValue = cfg.voices.includes(voice) ? voice : "";

  return (
    <Card>
      <CardHeader>
        <CardTitle>Read-aloud voice</CardTitle>
        <CardDescription>
          {server
            ? "The voice used when Herbie reads messages, documents and artifacts aloud."
            : "Server speech is not configured, so Herbie uses a voice installed in this browser."}
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-3">
        <div className="grid gap-1.5">
          <label htmlFor="tts-voice" className="text-sm font-medium">
            Voice
          </label>
          {server ? (
            <select id="tts-voice" className={selectClass} value={serverValue} onChange={(e) => setVoice(e.target.value)}>
              <option value="">Default ({cfg.defaultVoice || "server"})</option>
              {cfg.voices
                .filter((v) => v !== cfg.defaultVoice)
                .map((v) => (
                  <option key={v} value={v}>
                    {v}
                  </option>
                ))}
            </select>
          ) : (
            <select id="tts-voice" className={selectClass} value={browserVoice} onChange={(e) => setBrowserVoice(e.target.value)}>
              <option value="">Browser default</option>
              {browserVoices.map((v) => (
                <option key={v.voiceURI} value={v.voiceURI}>
                  {v.name} ({v.lang})
                </option>
              ))}
            </select>
          )}
          <p className="text-muted-foreground text-xs">Saved on this device.</p>
        </div>
        <Button
          type="button"
          variant="outline"
          size="sm"
          onClick={() => (previewing ? reader.stop() : void reader.speak(PREVIEW_ID, SAMPLE))}
        >
          <Volume2 className="size-3.5" />
          {previewing ? "Stop preview" : "Preview voice"}
        </Button>
      </CardContent>
    </Card>
  );
}
