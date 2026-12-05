import { create } from "zustand";
import { persist } from "zustand/middleware";

interface VoicePrefs {
  /** Server TTS voice; "" = the server default. */
  voice: string;
  /** Browser speech-synthesis voice (voiceURI) used when server TTS is off; "" = browser default. */
  browserVoice: string;
  setVoice: (v: string) => void;
  setBrowserVoice: (v: string) => void;
}

// Voice choices live in this browser: they follow the device's speakers and
// installed voices, not the account.
export const useVoicePrefs = create<VoicePrefs>()(
  persist(
    (set) => ({
      voice: "",
      browserVoice: "",
      setVoice: (voice) => set({ voice }),
      setBrowserVoice: (browserVoice) => set({ browserVoice }),
    }),
    { name: "herbie:voice-prefs", partialize: (s) => ({ voice: s.voice, browserVoice: s.browserVoice }) },
  ),
);
