import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { apiFetch } from "@/lib/api";
import type { Skill, SkillsResponse } from "@/lib/types";

/** Mirrors the backend limits (chat.ValidateSkill). */
export const SKILL_NAME_MAX = 48;
export const SKILL_DESC_MAX = 500;
export const SKILL_STEPS_MAX = 8000;

export interface SkillInput {
  name: string;
  description: string;
  steps: string;
  enabled?: boolean;
}

/** Canonical slash-command form of a skill name: lower-case, hyphenated. */
export function normalizeSkillName(name: string): string {
  return name.trim().toLowerCase().split(/\s+/).filter(Boolean).join("-");
}

export function useSkills(enabled = true) {
  return useQuery({
    queryKey: ["skills"],
    queryFn: () => apiFetch<SkillsResponse>("/api/skills"),
    enabled,
  });
}

export function useCreateSkill() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: SkillInput) => apiFetch<Skill>("/api/skills", { method: "POST", json: input }),
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: ["skills"] }),
  });
}

export function useUpdateSkill() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({ id, ...patch }: Partial<SkillInput> & { id: string }) =>
      apiFetch<Skill>(`/api/skills/${id}`, { method: "PATCH", json: patch }),
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: ["skills"] }),
  });
}

export function useDeleteSkill() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => apiFetch<void>(`/api/skills/${id}`, { method: "DELETE" }),
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: ["skills"] }),
  });
}
