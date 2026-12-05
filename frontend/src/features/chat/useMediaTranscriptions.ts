import { useEffect, useRef } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { useRetryDocument } from "@/features/documents/useDocuments";
import { isMediaMime, listAttachments, type PersistedAttachment } from "@/lib/files";

export const TRANSCRIPTION_POLL_MS = 3000;

const open = (a: PersistedAttachment) => a.status === "pending" || a.status === "processing";

// useMediaTranscriptions follows the audio and video files uploaded to a
// conversation while the server transcribes them in the background. It polls
// only while one is unfinished, and toasts when each one settles. Pass
// enabled=false until something was uploaded so idle chats make no requests.
export function useMediaTranscriptions(conversationId: string | null, enabled: boolean) {
  const queryClient = useQueryClient();
  const retryDocument = useRetryDocument();
  const seen = useRef(new Map<string, PersistedAttachment["status"]>());
  const { data } = useQuery({
    queryKey: ["media-transcriptions", conversationId],
    queryFn: () => listAttachments(conversationId as string),
    enabled: enabled && conversationId !== null,
    refetchInterval: (query) => {
      const rows = query.state.data;
      return !rows || rows.some((a) => isMediaMime(a.mime) && open(a)) ? TRANSCRIPTION_POLL_MS : false;
    },
  });

  const media = (data ?? []).filter((a) => isMediaMime(a.mime));

  useEffect(() => {
    for (const a of media) {
      const before = seen.current.get(a.id);
      seen.current.set(a.id, a.status);
      if (before === undefined || !open({ ...a, status: before })) continue;
      if (a.status === "ready") toast.success(`${a.filename} is transcribed and searchable`);
      else if (a.status === "failed") toast.error(`Transcription failed: ${a.filename}`);
    }
  });

  const retry = (id: string) =>
    retryDocument.mutate(id, {
      onSuccess: () => void queryClient.invalidateQueries({ queryKey: ["media-transcriptions", conversationId] }),
    });

  return { items: media.filter((a) => open(a) || a.status === "failed"), retry, retrying: retryDocument.isPending };
}
