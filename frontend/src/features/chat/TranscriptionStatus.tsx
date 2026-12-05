import { AlertTriangle, AudioLines, Loader2, RotateCw } from "lucide-react";
import { Button } from "@/components/ui/button";
import type { PersistedAttachment } from "@/lib/files";

interface Props {
  items: PersistedAttachment[];
  onRetry: (id: string) => void;
  retrying?: boolean;
}

// TranscriptionStatus lists the recordings still being transcribed, with
// progress, and the ones that failed, with a retry.
export function TranscriptionStatus({ items, onRetry, retrying }: Props) {
  if (items.length === 0) return null;
  return (
    <ul className="mb-2 flex flex-col gap-1.5" aria-label="Transcriptions">
      {items.map((a) => (
        <li key={a.id} className="flex items-center gap-2 rounded-xl bg-muted/40 px-3 py-1.5 text-xs">
          {a.status === "failed" ? (
            <AlertTriangle className="size-3.5 shrink-0 text-destructive" />
          ) : (
            <Loader2 className="size-3.5 shrink-0 animate-spin text-primary" />
          )}
          <AudioLines className="size-3.5 shrink-0 text-muted-foreground" />
          <span className="min-w-0 max-w-[200px] truncate font-medium" title={a.filename}>
            {a.filename}
          </span>
          {a.status === "failed" ? (
            <>
              <span className="truncate text-destructive" title={a.error}>
                {a.error || "Transcription failed"}
              </span>
              <Button type="button" size="xs" variant="ghost" disabled={retrying} onClick={() => onRetry(a.id)} aria-label={`Retry ${a.filename}`}>
                <RotateCw className="size-3" />
                Retry
              </Button>
            </>
          ) : (
            <>
              <div
                role="progressbar"
                aria-label={`Transcribing ${a.filename}`}
                aria-valuemin={0}
                aria-valuemax={100}
                aria-valuenow={a.progress ?? 0}
                className="h-1.5 w-24 overflow-hidden rounded-full bg-muted"
              >
                <div className="h-full bg-primary transition-all" style={{ width: `${a.progress ?? 0}%` }} />
              </div>
              <span className="font-mono text-[11px] text-muted-foreground">
                {a.status === "pending" ? "queued" : `${a.progress ?? 0}%`}
              </span>
            </>
          )}
        </li>
      ))}
    </ul>
  );
}
