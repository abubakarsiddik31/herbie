import { useEffect, useMemo, useRef, useState } from "react";
import { ReadAloudPlayer, browserEngine, serverEngine, type Engine, type Progress } from "./player";
import { useVoicePrefs } from "./voicePrefs";
import { synthesizeSpeech, useVoiceConfig } from "./voiceApi";

// useReadAloud speaks messages and long documents with server TTS when
// configured, falling back to the browser's speech synthesis, using the voice
// picked in Preferences. It exposes which text is playing, how far along it
// is, and pause/resume/skip.
export function useReadAloud() {
  const cfg = useVoiceConfig();
  const serverVoice = useVoicePrefs((s) => s.voice);
  const browserVoice = useVoicePrefs((s) => s.browserVoice);
  const [playingId, setPlayingId] = useState<string | null>(null);
  const [progress, setProgress] = useState<Progress | null>(null);
  const [paused, setPaused] = useState(false);
  const browserTts = typeof window !== "undefined" && "speechSynthesis" in window;
  const supported = cfg.tts || browserTts;
  // A stored voice the server no longer offers falls back to its default.
  const voice = cfg.voices.includes(serverVoice) ? serverVoice : undefined;

  const player = useMemo(() => {
    const engine: Engine = cfg.tts
      ? serverEngine((text) => synthesizeSpeech(text, voice))
      : browserTts
        ? browserEngine(window.speechSynthesis, browserVoice)
        : { speak: () => Promise.resolve(), cancel: () => {} };
    return new ReadAloudPlayer({
      engine,
      maxChars: cfg.tts ? Math.min(cfg.maxTTSChars, 1500) : 200,
      onChange: setPlayingId,
      onProgress: setProgress,
      onPause: setPaused,
    });
  }, [cfg.tts, cfg.maxTTSChars, browserTts, voice, browserVoice]);

  const ref = useRef(player);
  useEffect(() => {
    ref.current = player;
    return () => player.stop();
  }, [player]);

  return {
    supported,
    playingId,
    progress,
    paused,
    speak: (id: string, text: string) => player.speak(id, text),
    stop: () => player.stop(),
    pause: () => player.pause(),
    resume: () => player.resume(),
    skip: (delta: number) => player.skip(delta),
  };
}

export type ReadAloud = ReturnType<typeof useReadAloud>;
