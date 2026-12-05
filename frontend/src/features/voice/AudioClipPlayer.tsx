import { useEffect, useRef, useState } from "react";
import { Loader2, Play } from "lucide-react";
import { toast } from "sonner";
import type { AudioClip } from "@/lib/types";
import { fetchAudioBlob } from "./voiceApi";
import { formatDuration } from "./useVoiceMessage";

interface Props {
  clip: AudioClip;
  /** A ready object URL (a recording not sent yet); otherwise the clip is fetched on play. */
  src?: string;
}

// AudioClipPlayer plays a voice message. Sent clips live behind the
// authenticated API, so the audio is fetched as a blob on the first play.
export function AudioClipPlayer({ clip, src }: Props) {
  const [url, setUrl] = useState<string | null>(src ?? null);
  const [loading, setLoading] = useState(false);
  const owned = useRef<string | null>(null);

  useEffect(
    () => () => {
      if (owned.current) URL.revokeObjectURL(owned.current);
    },
    [],
  );

  async function load() {
    setLoading(true);
    try {
      const blob = await fetchAudioBlob(clip.id);
      const next = URL.createObjectURL(blob);
      owned.current = next;
      setUrl(next);
    } catch {
      toast.error("Could not load the voice message");
    } finally {
      setLoading(false);
    }
  }

  if (!url) {
    return (
      <button
        type="button"
        onClick={() => void load()}
        disabled={loading}
        aria-label="Play voice message"
        className="flex items-center gap-2 rounded-full border border-border/80 bg-muted/50 px-3 py-1.5 text-xs hover:bg-muted disabled:opacity-60 cursor-pointer"
      >
        {loading ? <Loader2 className="size-3.5 animate-spin" /> : <Play className="size-3.5 text-primary" />}
        <span className="font-medium">Voice message</span>
        <span className="font-mono text-[11px] text-muted-foreground">{formatDuration(clip.durationMs)}</span>
      </button>
    );
  }
  return <audio controls autoPlay={!src} src={url} aria-label="Voice message" className="h-9 max-w-full" />;
}
