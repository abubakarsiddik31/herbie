import { useMutation, useQueryClient } from "@tanstack/react-query";
import { apiFetch } from "@/lib/api";
import type { Conversation } from "@/lib/types";

// useImportConversations uploads the raw conversations.json of a ChatGPT or
// Claude export; the server detects the format.
export function useImportConversations() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (file: File) =>
      apiFetch<{ imported: number }>("/api/conversations/import", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: await file.text(),
      }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["conversations"] });
    },
  });
}

export function useForkShared() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ token, password }: { token: string; password?: string }) =>
      apiFetch<Conversation>(`/api/shared/${token}/fork`, {
        method: "POST",
        headers: password ? { "X-Share-Password": password } : undefined,
      }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["conversations"] });
    },
  });
}
