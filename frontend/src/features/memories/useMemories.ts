import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { apiFetch, apiFetchBlob } from "@/lib/api";

export type MemoryScope = "global" | "project";

export interface Memory {
  id: string;
  userId: string;
  content: string;
  pinned: boolean;
  scope: MemoryScope;
  projectId: string | null;
  /** "proposed" memories were auto-captured and await accept/reject. */
  status: "active" | "proposed";
  source: "user" | "tool" | "auto" | "import";
  createdAt: string;
  updatedAt: string;
}

export interface CreateMemoryInput {
  content: string;
  pinned?: boolean;
  scope?: MemoryScope;
  projectId?: string;
}

export interface UpdateMemoryInput {
  id: string;
  content?: string;
  pinned?: boolean;
  /** "active" accepts a proposed memory. */
  status?: "active";
}

export interface MemoryExport {
  version: number;
  memories: Array<{ content: string; pinned: boolean; scope: MemoryScope; projectId?: string }>;
}

export interface ImportResult {
  created: number;
  merged: number;
  skipped: number;
}

function useInvalidateMemories() {
  const queryClient = useQueryClient();
  return () => void queryClient.invalidateQueries({ queryKey: ["memories"] });
}

export function useMemories() {
  return useQuery({
    queryKey: ["memories"],
    queryFn: () => apiFetch<Memory[]>("/api/memories"),
  });
}

export function useCreateMemory() {
  const invalidate = useInvalidateMemories();
  return useMutation({
    mutationFn: (input: CreateMemoryInput | string) =>
      apiFetch<Memory>("/api/memories", {
        method: "POST",
        json: typeof input === "string" ? { content: input } : input,
      }),
    onSuccess: invalidate,
  });
}

export function useUpdateMemory() {
  const invalidate = useInvalidateMemories();
  return useMutation({
    mutationFn: ({ id, ...patch }: UpdateMemoryInput) =>
      apiFetch<Memory>(`/api/memories/${id}`, { method: "PATCH", json: patch }),
    onSuccess: invalidate,
  });
}

export function useDeleteMemory() {
  const invalidate = useInvalidateMemories();
  return useMutation({
    mutationFn: (id: string) => apiFetch<void>(`/api/memories/${id}`, { method: "DELETE" }),
    onSuccess: invalidate,
  });
}

export function useClearMemories() {
  const invalidate = useInvalidateMemories();
  return useMutation({
    mutationFn: () => apiFetch<void>("/api/memories", { method: "DELETE" }),
    onSuccess: invalidate,
  });
}

export function useExportMemories() {
  return useMutation({
    mutationFn: async () => {
      const blob = await apiFetchBlob("/api/memories/export");
      const url = URL.createObjectURL(blob);
      const link = document.createElement("a");
      link.href = url;
      link.download = "herbie-memories.json";
      document.body.appendChild(link);
      link.click();
      link.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    },
  });
}

/** Parses an exported memories file; throws on anything that is not one. */
export function parseMemoryImport(text: string): MemoryExport["memories"] {
  const data: unknown = JSON.parse(text);
  const list = Array.isArray(data) ? data : (data as { memories?: unknown })?.memories;
  if (!Array.isArray(list)) throw new Error("Not a memories export");
  return list.filter(
    (m): m is MemoryExport["memories"][number] =>
      typeof m === "object" && m !== null && typeof (m as { content?: unknown }).content === "string",
  );
}

export function useImportMemories() {
  const invalidate = useInvalidateMemories();
  return useMutation({
    mutationFn: (memories: MemoryExport["memories"]) =>
      apiFetch<ImportResult>("/api/memories/import", { method: "POST", json: { memories } }),
    onSuccess: invalidate,
  });
}
