import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { apiFetch } from "@/lib/api";
import type { BotFollowup, BotWorkItem } from "@/lib/types";

export interface WorklistResponse {
  items: BotWorkItem[];
  followups: BotFollowup[];
}

const key = (botId: string | null) => ["bot-worklist", botId] as const;

export function useWorklist(botId: string | null) {
  return useQuery({
    queryKey: key(botId),
    queryFn: () => apiFetch<WorklistResponse>(`/api/bots/${botId}/worklist`),
    enabled: botId !== null,
    // The bot edits its own list while it works; keep the panel fresh.
    refetchInterval: 15_000,
  });
}

function useInvalidate(botId: string) {
  const queryClient = useQueryClient();
  return () => queryClient.invalidateQueries({ queryKey: key(botId) });
}

export function useAddWorkItem(botId: string) {
  const invalidate = useInvalidate(botId);
  return useMutation({
    mutationFn: (text: string) =>
      apiFetch<{ item: BotWorkItem }>(`/api/bots/${botId}/worklist`, { method: "POST", json: { text } }),
    onSuccess: () => void invalidate(),
  });
}

export function useUpdateWorkItem(botId: string) {
  const invalidate = useInvalidate(botId);
  return useMutation({
    mutationFn: (vars: { itemId: string; status?: "open" | "done"; text?: string }) =>
      apiFetch<{ item: BotWorkItem }>(`/api/bots/${botId}/worklist/${vars.itemId}`, {
        method: "PATCH",
        json: {
          ...(vars.status !== undefined && { status: vars.status }),
          ...(vars.text !== undefined && { text: vars.text }),
        },
      }),
    onSuccess: () => void invalidate(),
  });
}

export function useDeleteWorkItem(botId: string) {
  const invalidate = useInvalidate(botId);
  return useMutation({
    mutationFn: (itemId: string) =>
      apiFetch<void>(`/api/bots/${botId}/worklist/${itemId}`, { method: "DELETE" }),
    onSuccess: () => void invalidate(),
  });
}

export function useCancelFollowup(botId: string) {
  const invalidate = useInvalidate(botId);
  return useMutation({
    mutationFn: (followupId: string) =>
      apiFetch<void>(`/api/bots/${botId}/followups/${followupId}`, { method: "DELETE" }),
    onSuccess: () => void invalidate(),
  });
}
