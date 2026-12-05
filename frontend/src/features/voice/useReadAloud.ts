import { useEffect, useMemo, useRef, useState } from "react";
import { ReadAloudPlayer, browserEngine, serverEngine, type Engine } from "./player";
import { synthesizeSpeech, useVoiceConfig } from "./voiceApi";

// useReadAloud speaks messages with server TTS when configured, falling back
// to the browser's speech synthesis, and exposes which message is playing.
export function useReadAloud() {
  const cfg = useVoiceConfig();
  const [playingId, setPlayingId] = useState<string | null>(null);
  const browserTts = typeof window !== "undefined" && "speechSynthesis" in window;
  const supported = cfg.tts || browserTts;

  const player = useMemo(() => {
    const engine: Engine = cfg.tts ? serverEngine(synthesizeSpeech) : browserTts ? browserEngine() : { speak: () => Promise.resolve(), cancel: () => {} };
    return new ReadAloudPlayer({ engine, maxChars: cfg.tts ? Math.min(cfg.maxTTSChars, 1500) : 200, onChange: setPlayingId });
  }, [cfg.tts, cfg.maxTTSChars, browserTts]);

  const ref = useRef(player);
  useEffect(() => {
    ref.current = player;
    return () => player.stop();
  }, [player]);

  return {
    supported,
    playingId,
    speak: (id: string, text: string) => player.speak(id, text),
    stop: () => player.stop(),
  };
}
