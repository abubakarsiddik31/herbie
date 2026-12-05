import { useEffect, useMemo } from "react";
import { Loader2, Square, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import type { RecordedClip, VoiceMessageState } from "./useVoiceMessage";
import { formatDuration } from "./useVoiceMessage";
import { AudioClipPlayer } from "./AudioClipPlayer";

interface Props {
  state: VoiceMessageState;
  elapsedMs: number;
  clips: RecordedClip[];
  onStop: () => void;
  onCancel: () => void;
  onRemove: (id: string) => void;
}

// VoiceMessageBar shows the live recording timer and the recorded clips that
// will go out with the next message.
export function VoiceMessageBar({ state, elapsedMs, clips, onStop, onCancel, onRemove }: Props) {
  if (state === "idle" && clips.length === 0) return null;
  return (
    <div className="mb-2 flex flex-wrap items-center gap-2">
      {state === "recording" && (
        <div role="status" className="flex items-center gap-2 rounded-xl border border-rose-500/40 bg-rose-500/10 px-3 py-1.5 text-xs">
          <span className="size-2 animate-pulse rounded-full bg-rose-500" />
          <span>Recording {formatDuration(elapsedMs)}</span>
          <Button type="button" size="xs" variant="ghost" onClick={onStop} aria-label="Stop recording">
            <Square className="size-3 fill-current" />
            Done
          </Button>
          <Button type="button" size="xs" variant="ghost" onClick={onCancel} aria-label="Discard recording">
            Cancel
          </Button>
        </div>
      )}
      {state === "uploading" && (
        <div role="status" className="flex items-center gap-2 rounded-xl bg-muted/40 px-3 py-1.5 text-xs text-muted-foreground">
          <Loader2 className="size-3.5 animate-spin text-primary" />
          Transcribing…
        </div>
      )}
      {clips.map((r) => (
        <PendingClip key={r.clip.id} recorded={r} onRemove={onRemove} />
      ))}
    </div>
  );
}

function PendingClip({ recorded, onRemove }: { recorded: RecordedClip; onRemove: (id: string) => void }) {
  const src = useMemo(() => URL.createObjectURL(recorded.blob), [recorded.blob]);
  useEffect(() => () => URL.revokeObjectURL(src), [src]);
  return (
    <div className="flex items-center gap-1.5 rounded-xl border border-border/80 bg-muted/50 px-2 py-1 text-xs shadow-xs">
      <AudioClipPlayer clip={recorded.clip} src={src} />
      <button
        type="button"
        aria-label="Remove voice message"
        onClick={() => onRemove(recorded.clip.id)}
        className="rounded-full p-0.5 text-muted-foreground hover:bg-muted hover:text-destructive"
      >
        <X className="size-3" />
      </button>
    </div>
  );
}
