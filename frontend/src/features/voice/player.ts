import { chunkText, toSpeakable } from "./speechText";

// Engine is one way of speaking a chunk: it resolves when the chunk has
// finished playing and rejects if it fails. cancel() must make a pending
// speak() settle promptly.
export interface Engine {
  speak(text: string): Promise<void>;
  cancel(): void;
}

export interface PlayerOptions {
  engine: Engine;
  maxChars: number;
  onChange?: (playingId: string | null) => void;
}

// ReadAloudPlayer speaks one message at a time, chunk by chunk. Starting a
// new message (or stop()) supersedes the current one.
export class ReadAloudPlayer {
  private gen = 0;
  private current: string | null = null;

  private opts: PlayerOptions;

  constructor(opts: PlayerOptions) {
    this.opts = opts;
  }

  get playingId() {
    return this.current;
  }

  private set(id: string | null) {
    this.current = id;
    this.opts.onChange?.(id);
  }

  stop() {
    this.gen++;
    this.opts.engine.cancel();
    if (this.current !== null) this.set(null);
  }

  /** Speaks the message; resolves when finished, stopped or failed. */
  async speak(id: string, markdown: string): Promise<void> {
    this.stop();
    const gen = this.gen;
    const chunks = chunkText(toSpeakable(markdown), this.opts.maxChars);
    if (chunks.length === 0) return;
    this.set(id);
    try {
      for (const c of chunks) {
        if (gen !== this.gen) return;
        await this.opts.engine.speak(c);
      }
    } catch {
      /* a failed chunk ends playback quietly */
    } finally {
      if (gen === this.gen) this.set(null);
    }
  }
}

// serverEngine plays server-synthesized audio, fetching the next chunk
// while the current one plays.
export function serverEngine(synthesize: (text: string) => Promise<Blob>, createAudio = (url: string) => new Audio(url)): Engine {
  let audio: HTMLAudioElement | null = null;
  let cancelled: (() => void) | null = null;
  let version = 0;
  return {
    async speak(text) {
      const v = ++version;
      const blob = await synthesize(text);
      if (v !== version) return;
      const url = URL.createObjectURL(blob);
      await new Promise<void>((resolve, reject) => {
        const a = createAudio(url);
        audio = a;
        const end = () => {
          URL.revokeObjectURL(url);
          cancelled = null;
          resolve();
        };
        cancelled = end;
        a.onended = end;
        a.onerror = () => {
          URL.revokeObjectURL(url);
          cancelled = null;
          reject(new Error("playback failed"));
        };
        void a.play().catch(reject);
      });
    },
    cancel() {
      version++;
      audio?.pause();
      audio = null;
      cancelled?.();
    },
  };
}

// browserEngine falls back to the Web Speech synthesis voices.
export function browserEngine(synth: SpeechSynthesis = window.speechSynthesis): Engine {
  let settle: (() => void) | null = null;
  return {
    speak(text) {
      return new Promise<void>((resolve, reject) => {
        const u = new SpeechSynthesisUtterance(text);
        settle = resolve;
        u.onend = () => resolve();
        u.onerror = (e) => (e.error === "canceled" || e.error === "interrupted" ? resolve() : reject(new Error(e.error)));
        synth.speak(u);
      });
    },
    cancel() {
      synth.cancel();
      settle?.();
    },
  };
}
