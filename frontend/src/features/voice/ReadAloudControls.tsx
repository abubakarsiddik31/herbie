import { Loader2, Pause, Play, SkipBack, SkipForward, Square, Volume2 } from "lucide-react";
import { cn } from "@/lib/utils";
import type { ReadAloud } from "./useReadAloud";

interface Props {
  reader: ReadAloud;
  /** Identifies this text so only its own button shows as playing. */
  id: string;
  /** Markdown or plain text to read. */
  text: string;
  className?: string;
  /** Hides the skip buttons (short texts). */
  compact?: boolean;
}

// ReadAloudControls is the Listen button for long texts (documents,
// artifacts, transcripts). While its text plays it offers pause/resume, skip
// by section and a "section n of m" readout.
export function ReadAloudControls({ reader, id, text, className, compact }: Props) {
  if (!reader.supported || !text.trim()) return null;
  const playing = reader.playingId === id;
  const btn = "rounded-md border bg-background/80 p-1.5 text-muted-foreground hover:text-foreground transition-colors cursor-pointer";
  if (!playing) {
    return (
      <button
        type="button"
        className={cn(btn, "flex items-center gap-1 text-[11px]", className)}
        aria-label="Listen"
        title="Read aloud"
        onClick={() => void reader.speak(id, text)}
      >
        <Volume2 className="size-3.5" />
        <span className="max-sm:hidden pr-0.5">Listen</span>
      </button>
    );
  }
  const p = reader.progress;
  const many = !compact && !!p && p.total > 1;
  return (
    <div className={cn("flex items-center gap-1", className)} role="group" aria-label="Read aloud controls">
      {many && (
        <button type="button" className={btn} aria-label="Previous section" title="Previous section" onClick={() => reader.skip(-1)}>
          <SkipBack className="size-3.5" />
        </button>
      )}
      <button
        type="button"
        className={btn}
        aria-label={reader.paused ? "Resume" : "Pause"}
        title={reader.paused ? "Resume" : "Pause"}
        onClick={() => (reader.paused ? reader.resume() : reader.pause())}
      >
        {reader.paused ? <Play className="size-3.5" /> : <Pause className="size-3.5" />}
      </button>
      {many && (
        <button type="button" className={btn} aria-label="Next section" title="Next section" onClick={() => reader.skip(1)}>
          <SkipForward className="size-3.5" />
        </button>
      )}
      <button type="button" className={btn} aria-label="Stop listening" title="Stop" onClick={() => reader.stop()}>
        <Square className="size-3.5" />
      </button>
      {p ? (
        <span className="font-mono text-[10px] text-muted-foreground tabular-nums" aria-live="polite">
          {p.index + 1}/{p.total}
        </span>
      ) : (
        <Loader2 className="size-3 animate-spin text-muted-foreground" />
      )}
    </div>
  );
}
