import { Link } from "react-router";
import { Check, CircleDashed, ExternalLink, Loader2, MessageSquare, X } from "lucide-react";
import { cn } from "@/lib/utils";
import type { ResearchClaim, ResearchPlanItem, ResearchRun, ResearchSource, ResearchStatus } from "@/lib/types";
import { Badge } from "@/components/ui/badge";
import { StreamingText } from "@/components/ai/StreamingText";
import { isResearchActive } from "@/features/research/useResearch";
import { RESEARCH_STATUS_LABELS, RESEARCH_STATUS_STYLES, describeResearchError, toCitationSources } from "@/features/research/format";

const CLAIM_LABELS: Record<ResearchClaim["status"], string> = {
  corroborated: "Corroborated",
  single_source: "Single source",
  contested: "Contested",
};

export function ResearchStatusBadge({ status }: { status: ResearchStatus }) {
  return (
    <Badge variant="outline" className={cn("shrink-0 text-[10px]", RESEARCH_STATUS_STYLES[status])}>
      {RESEARCH_STATUS_LABELS[status]}
    </Badge>
  );
}

function StepIcon({ status }: { status: ResearchPlanItem["status"] }) {
  if (status === "completed") return <Check className="size-3.5 text-emerald-600" aria-hidden />;
  if (status === "in_progress") return <Loader2 className="size-3.5 animate-spin text-emerald-600" aria-hidden />;
  if (status === "cancelled") return <X className="size-3.5 text-muted-foreground" aria-hidden />;
  return <CircleDashed className="size-3.5 text-muted-foreground" aria-hidden />;
}

export function ResearchPlan({ items }: { items: ResearchPlanItem[] }) {
  if (items.length === 0) return null;
  return (
    <ol aria-label="Research plan" className="space-y-1.5">
      {items.map((item) => (
        <li key={item.id} data-status={item.status} className="flex items-center gap-2 text-sm">
          <StepIcon status={item.status} />
          <span className={cn(item.status === "pending" && "text-muted-foreground")}>
            {item.status === "in_progress" && item.activeForm ? `${item.activeForm}…` : item.content}
          </span>
        </li>
      ))}
    </ol>
  );
}

function SourceList({ sources }: { sources: ResearchSource[] }) {
  if (sources.length === 0) return null;
  return (
    <section aria-label="Sources" className="space-y-1.5">
      <h3 className="text-xs font-semibold uppercase tracking-wide text-muted-foreground">Sources</h3>
      <ol className="space-y-1.5">
        {sources.map((s) => (
          <li key={s.index} className="flex gap-2 text-sm">
            <span className="w-6 shrink-0 text-right font-mono text-xs text-muted-foreground">[{s.index}]</span>
            <div className="min-w-0">
              <a
                href={s.url}
                target="_blank"
                rel="noopener noreferrer"
                className="inline-flex max-w-full items-center gap-1 font-medium underline-offset-4 hover:underline"
              >
                <span className="truncate">{s.title || s.url}</span>
                <ExternalLink className="size-3 shrink-0" aria-hidden />
              </a>
              {!s.read && <span className="ml-1 text-[10px] text-muted-foreground">(snippet only)</span>}
              <p className="truncate text-xs text-muted-foreground">{s.url}</p>
            </div>
          </li>
        ))}
      </ol>
    </section>
  );
}

function ClaimList({ claims }: { claims: ResearchClaim[] }) {
  if (claims.length === 0) return null;
  return (
    <section aria-label="Verified claims" className="space-y-1.5">
      <h3 className="text-xs font-semibold uppercase tracking-wide text-muted-foreground">Verified claims</h3>
      <ul className="space-y-1.5">
        {claims.map((c, i) => (
          <li key={i} className="flex items-start gap-2 text-sm">
            <Badge
              variant="outline"
              className={cn(
                "mt-0.5 shrink-0 text-[10px]",
                c.status === "corroborated" && "border-emerald-600/30 text-emerald-700 dark:text-emerald-400",
                c.status === "contested" && "border-amber-600/30 text-amber-700 dark:text-amber-400",
              )}
            >
              {CLAIM_LABELS[c.status]}
            </Badge>
            <span>
              {c.text}{" "}
              <span className="font-mono text-xs text-muted-foreground">{c.sources.map((n) => `[${n}]`).join("")}</span>
            </span>
          </li>
        ))}
      </ul>
    </section>
  );
}

function ActivityLog({ run }: { run: ResearchRun }) {
  if (run.events.length === 0) return null;
  return (
    <section aria-label="Activity" className="space-y-1.5">
      <h3 className="text-xs font-semibold uppercase tracking-wide text-muted-foreground">Activity</h3>
      <ul className="max-h-48 space-y-0.5 overflow-y-auto rounded-md border border-border/60 bg-muted/30 p-2 font-mono text-xs">
        {run.events.map((e, i) => (
          <li key={i}>
            <span className="text-muted-foreground">{e.stage}</span> {e.message}
          </li>
        ))}
      </ul>
    </section>
  );
}

export function ResearchRunView({ run }: { run: ResearchRun }) {
  const active = isResearchActive(run.status);
  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center gap-2">
        <ResearchStatusBadge status={run.status} />
        <span className="font-mono text-[10px] text-muted-foreground">
          {run.requests} calls · {(run.inputTokens + run.outputTokens).toLocaleString()} tokens · ${run.costUsd.toFixed(4)}
        </span>
        {run.conversationId && (
          <Link
            to={`/chat/${run.conversationId}`}
            className="inline-flex items-center gap-1 text-xs text-muted-foreground underline-offset-4 hover:underline"
          >
            <MessageSquare className="size-3" aria-hidden /> Open conversation
          </Link>
        )}
      </div>

      {run.error && (
        <p role="alert" className="rounded-md border border-rose-600/25 bg-rose-600/10 px-3 py-2 text-sm text-rose-700 dark:text-rose-400">
          {describeResearchError(run.error)}
        </p>
      )}

      <ResearchPlan items={run.plan.items} />
      {active && run.events.length === 0 && <p className="text-sm text-muted-foreground">Waiting for the runner to pick this up…</p>}
      <ActivityLog run={run} />

      {run.report && (
        <section aria-label="Report" className="rounded-xl border border-border/60 bg-card p-4">
          <StreamingText content={run.report} citations={{ sources: toCitationSources(run.sources) }} />
        </section>
      )}
      <ClaimList claims={run.claims} />
      <SourceList sources={run.sources} />
    </div>
  );
}
