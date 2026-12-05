import { useEffect, useRef } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { ApiError, apiFetch } from "@/lib/api";
import type { ResearchConfig, ResearchRun, ResearchStatus } from "@/lib/types";

export function isResearchActive(status: ResearchStatus): boolean {
  return status === "queued" || status === "running";
}

const POLL_MS = 3000;

export function researchPollInterval(runs: ResearchRun[] | undefined): number | false {
  return runs?.some((r) => isResearchActive(r.status)) ? POLL_MS : false;
}

export function useResearchConfig() {
  return useQuery({
    queryKey: ["research-config"],
    queryFn: () => apiFetch<ResearchConfig>("/api/research/config"),
    staleTime: 60_000,
  });
}

export function useResearchRuns() {
  return useQuery({
    queryKey: ["research-runs"],
    queryFn: () => apiFetch<{ runs: ResearchRun[] }>("/api/research"),
    refetchInterval: (query) => researchPollInterval(query.state.data?.runs),
  });
}

/** Polls a single run while it is queued or running, so a reloaded page picks the run back up mid-flight. */
export function useResearchRun(runId: string | null) {
  return useQuery({
    queryKey: ["research-run", runId],
    queryFn: () => apiFetch<ResearchRun>(`/api/research/${runId}`),
    enabled: runId !== null,
    refetchInterval: (query) => {
      const status = query.state.data?.status;
      return status && isResearchActive(status) ? POLL_MS : false;
    },
  });
}

export function useStartResearch() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (body: { question: string; conversationId?: string; model?: string }) =>
      apiFetch<{ run: ResearchRun }>("/api/research", { method: "POST", json: body }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["research-runs"] });
    },
    onError: (err) => toast.error(err instanceof ApiError ? err.message : "Failed to start research"),
  });
}

export function useCancelResearch() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (runId: string) => apiFetch<{ run: ResearchRun }>(`/api/research/${runId}/cancel`, { method: "POST" }),
    onSuccess: (_d, runId) => {
      void queryClient.invalidateQueries({ queryKey: ["research-runs"] });
      void queryClient.invalidateQueries({ queryKey: ["research-run", runId] });
    },
    onError: (err) => toast.error(err instanceof ApiError ? err.message : "Failed to cancel research"),
  });
}

export function useDeleteResearch() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (runId: string) => apiFetch<void>(`/api/research/${runId}`, { method: "DELETE" }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["research-runs"] });
    },
    onError: (err) => toast.error(err instanceof ApiError ? err.message : "Failed to delete research"),
  });
}

/** `/research <question>` in the composer starts a deep-research run instead of sending a chat message. */
export function parseResearchCommand(text: string): string | null {
  const m = /^\/research(?:\s+([\s\S]+))?$/i.exec(text.trim());
  if (!m) return null;
  return (m[1] ?? "").trim();
}

/**
 * Watches the research runs attached to a conversation. While one is in
 * flight the runs list polls; when it settles the conversation is refetched so
 * the server-delivered report appears without a reload.
 */
export function useConversationResearch(conversationId: string | null) {
  const queryClient = useQueryClient();
  const { data } = useResearchRuns();
  const active = useRef<Set<string>>(new Set());
  const mine = (data?.runs ?? []).filter((r) => conversationId !== null && r.conversationId === conversationId);
  const running = mine.filter((r) => isResearchActive(r.status));

  useEffect(() => {
    const now = new Set(running.map((r) => r.id));
    for (const id of active.current) {
      if (now.has(id)) continue;
      const run = mine.find((r) => r.id === id);
      if (!run) continue;
      void queryClient.invalidateQueries({ queryKey: ["conversation", conversationId] });
      if (run.status === "succeeded") toast.success("Deep research finished — the report is in this chat");
      else if (run.status === "failed") toast.error("Deep research failed");
    }
    active.current = now;
  });

  return { running };
}
