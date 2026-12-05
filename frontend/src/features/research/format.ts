import type { ResearchSource, ResearchStatus, Source } from "@/lib/types";

export const RESEARCH_STATUS_LABELS: Record<ResearchStatus, string> = {
  queued: "Queued",
  running: "Running",
  succeeded: "Done",
  failed: "Failed",
  cancelled: "Cancelled",
};

export const RESEARCH_STATUS_STYLES: Record<ResearchStatus, string> = {
  queued: "border-slate-500/30 text-slate-600 dark:text-slate-400",
  running: "border-emerald-600/25 bg-emerald-600/10 text-emerald-700 dark:text-emerald-400",
  succeeded: "border-emerald-600/30 text-emerald-700 dark:text-emerald-400",
  failed: "border-rose-600/25 bg-rose-600/10 text-rose-700 dark:text-rose-400",
  cancelled: "border-slate-500/30 text-slate-500 dark:text-slate-400",
};

export function describeResearchError(error: string): string {
  if (error.startsWith("budget_exceeded")) return "Stopped: the run reached its token/cost cap or your usage budget.";
  if (error === "account_suspended") return "Stopped: the account is suspended.";
  return error;
}

export function toCitationSources(sources: ResearchSource[]): Source[] {
  return sources.map((s) => ({
    documentId: s.url, title: s.title || s.url, heading: s.url, page: 0, snippet: s.snippet, score: 1, url: s.url,
  }));
}
