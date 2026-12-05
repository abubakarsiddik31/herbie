import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { apiFetch } from "@/lib/api";
import type { Bot, BotRoutine } from "@/lib/types";

export interface BotTemplateTool {
  name: string;
  label: string;
  /** False when the tool would not work for this user yet (not connected / not configured). */
  available: boolean;
  /** What to connect when unavailable, e.g. "Connect Gmail". */
  needs?: string;
}

export interface BotTemplate {
  id: string;
  name: string;
  emoji: string;
  color: string;
  /** One line: what the bot does. */
  description: string;
  /** Example of what the bot sends. */
  sample: string;
  /** The bot's instructions (system prompt) the template adds. */
  instructions: string;
  /** Effective model ("" = the default model). */
  model: string;
  tools: BotTemplateTool[];
  /** The draft routine, created paused. */
  routine: { name: string; schedule: string; prompt: string };
  budget: { dailyUsd: number; monthlyUsd: number };
  /** The user's existing bot made from this template, or null. */
  bot: { id: string; name: string } | null;
}

export interface BotTemplatesResponse {
  templates: BotTemplate[];
  count: number;
}

export interface InstantiateBotTemplateResponse {
  /** False when the user already had a bot from this template. */
  created: boolean;
  bot: Bot;
  routine?: BotRoutine;
}

export function useBotTemplates() {
  return useQuery({
    queryKey: ["bot-templates"],
    queryFn: () => apiFetch<BotTemplatesResponse>("/api/bot-templates"),
  });
}

/** The browser's IANA timezone, which becomes the template routine's timezone. */
export function browserTimezone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
}

export function useInstantiateBotTemplate() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      apiFetch<InstantiateBotTemplateResponse>(
        `/api/bot-templates/${encodeURIComponent(id)}/instantiate`,
        { method: "POST", json: { timezone: browserTimezone() } },
      ),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["bots"] });
      void queryClient.invalidateQueries({ queryKey: ["bot-templates"] });
    },
  });
}
