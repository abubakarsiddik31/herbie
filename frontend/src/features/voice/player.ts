import { chunkDocument } from "./speechText";

// Engine is one way of speaking a chunk: it resolves when the chunk has
// finished playing and rejects if it fails. cancel() must make a pending
// speak() settle promptly. prefetch/pause/resume are optional extras.
export interface Engine {
  speak(text: string): Promise<void>;
  cancel(): void;
  /** Starts preparing a chunk that will be spoken soon (server synthesis). */
  prefetch?(text: string): void;
  pause?(): void;
  resume?(): void;
}

export interface Progress {
  /** 0-based index of the chunk being spoken. */
  index: number;
  total: number;
}

export interface PlayerOptions {
  engine: Engine;
  maxChars: number;
  onChange?: (playingId: string | null) => void;
  onProgress?: (p: Progress | null) => void;
  onPause?: (paused: boolean) => void;
}

// Only one reader speaks at a time, even across independent players (chat,
// document viewer): starting one silences the other.
let active: ReadAloudPlayer | null = null;

// ReadAloudPlayer speaks one text at a time, chunk by chunk. Starting a new
// text (or stop()) supersedes the current one. Long documents get progress,
// pause/resume, chunk skipping and a prefetched next chunk.
export class ReadAloudPlayer {
  private gen = 0;
  private current: string | null = null;
  private jump: number | null = null;
  private pos: Progress | null = null;
  private isPaused = false;

  private opts: PlayerOptions;

  constructor(opts: PlayerOptions) {
    this.opts = opts;
  }

  get playingId() {
    return this.current;
  }

  get paused() {
    return this.isPaused;
  }

  get progress() {
    return this.pos;
  }

  private set(id: string | null) {
    this.current = id;
    this.opts.onChange?.(id);
  }

  private setPos(p: Progress | null) {
    if (p === null && this.pos === null) return;
    this.pos = p;
    this.opts.onProgress?.(p);
  }

  private setPaused(v: boolean) {
    if (this.isPaused === v) return;
    this.isPaused = v;
    this.opts.onPause?.(v);
  }

  stop() {
    this.gen++;
    this.jump = null;
    this.opts.engine.cancel();
    this.setPaused(false);
    if (this.current !== null) this.set(null);
    this.setPos(null);
    if (active === this) active = null;
  }

  pause() {
    if (this.current === null || this.isPaused || !this.opts.engine.pause) return;
    this.opts.engine.pause();
    this.setPaused(true);
  }

  resume() {
    if (!this.isPaused) return;
    this.opts.engine.resume?.();
    this.setPaused(false);
  }

  /** Moves delta chunks forward (or back) from the current one. */
  skip(delta: number) {
    if (this.current === null || !this.pos) return;
    const target = Math.min(Math.max(this.pos.index + delta, 0), this.pos.total - 1);
    this.jump = target;
    this.setPaused(false);
    this.opts.engine.cancel();
  }

  /** Speaks the text; resolves when finished, stopped or failed. */
  async speak(id: string, markdown: string): Promise<void> {
    if (active && active !== this) active.stop();
    this.stop();
    const gen = this.gen;
    const chunks = chunkDocument(markdown, this.opts.maxChars);
    if (chunks.length === 0) return;
    active = this;
    this.set(id);
    try {
      let i = 0;
      while (i < chunks.length) {
        if (gen !== this.gen) return;
        this.setPos({ index: i, total: chunks.length });
        if (i + 1 < chunks.length) this.opts.engine.prefetch?.(chunks[i + 1]);
        await this.opts.engine.speak(chunks[i]);
        if (gen !== this.gen) return;
        if (this.jump !== null) {
          i = this.jump;
          this.jump = null;
        } else {
          i++;
        }
      }
    } catch {
      /* a failed chunk ends playback quietly */
    } finally {
      if (gen === this.gen) {
        this.setPaused(false);
        this.set(null);
        this.setPos(null);
        if (active === this) active = null;
      }
    }
  }
}

// serverEngine plays server-synthesized audio, synthesizing the next chunk
// while the current one plays.
export function serverEngine(synthesize: (text: string) => Promise<Blob>, createAudio = (url: string) => new Audio(url)): Engine {
  let audio: HTMLAudioElement | null = null;
  let cancelled: (() => void) | null = null;
  let version = 0;
  const cache = new Map<string, Promise<Blob>>();
  const fetchBlob = (text: string) => {
    const hit = cache.get(text);
    if (hit) {
      cache.delete(text);
      return hit;
    }
    return synthesize(text);
  };
  return {
    prefetch(text) {
      if (cache.has(text)) return;
      const p = synthesize(text);
      p.catch(() => {}); // a failed prefetch surfaces when the chunk is spoken
      cache.set(text, p);
    },
    async speak(text) {
      const v = ++version;
      const blob = await fetchBlob(text);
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
    pause() {
      audio?.pause();
    },
    resume() {
      void audio?.play().catch(() => {});
    },
    cancel() {
      version++;
      cache.clear();
      audio?.pause();
      audio = null;
      cancelled?.();
    },
  };
}

// browserEngine falls back to the Web Speech synthesis voices. voiceURI
// picks one of synth.getVoices(); unknown or empty uses the browser default.
export function browserEngine(synth: SpeechSynthesis = window.speechSynthesis, voiceURI = ""): Engine {
  let settle: (() => void) | null = null;
  return {
    speak(text) {
      return new Promise<void>((resolve, reject) => {
        const u = new SpeechSynthesisUtterance(text);
        const v = voiceURI ? synth.getVoices().find((x) => x.voiceURI === voiceURI) : undefined;
        if (v) u.voice = v;
        settle = resolve;
        u.onend = () => resolve();
        u.onerror = (e) => (e.error === "canceled" || e.error === "interrupted" ? resolve() : reject(new Error(e.error)));
        synth.speak(u);
      });
    },
    pause() {
      synth.pause();
    },
    resume() {
      synth.resume();
    },
    cancel() {
      synth.cancel();
      settle?.();
    },
  };
}
