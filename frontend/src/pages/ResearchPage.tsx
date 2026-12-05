import { useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { toast } from "sonner";
import { ArrowLeft, Loader2, Sidebar, Telescope, Trash2, X } from "lucide-react";
import { ApiError } from "@/lib/api";
import { cn } from "@/lib/utils";
import type { ResearchRun } from "@/lib/types";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { useSidebar } from "@/components/layout/SidebarContext";
import { ResearchRunView, ResearchStatusBadge } from "@/features/research/ResearchRunView";
import {
  isResearchActive,
  useCancelResearch,
  useDeleteResearch,
  useResearchConfig,
  useResearchRun,
  useResearchRuns,
  useStartResearch,
} from "@/features/research/useResearch";

const MAX_QUESTION = 2000;

function NewResearchForm({ onStarted }: { onStarted: (id: string) => void }) {
  const [question, setQuestion] = useState("");
  const { data: config } = useResearchConfig();
  const start = useStartResearch();
  const unavailable = config !== undefined && !config.available;

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    const q = question.trim();
    if (!q || start.isPending || unavailable) return;
    try {
      const res = await start.mutateAsync({ question: q });
      setQuestion("");
      onStarted(res.run.id);
    } catch (err) {
      if (!(err instanceof ApiError)) toast.error("Failed to start research");
    }
  }

  return (
    <form onSubmit={(e) => void submit(e)} className="space-y-2">
      {unavailable && (
        <p role="status" className="rounded-md border border-amber-600/25 bg-amber-600/10 px-3 py-2 text-sm text-amber-700 dark:text-amber-400">
          Deep research is unavailable. {config?.reason}
        </p>
      )}
      <label htmlFor="research-question" className="text-sm font-medium">
        What should Herbie research?
      </label>
      <textarea
        id="research-question"
        value={question}
        onChange={(e) => setQuestion(e.target.value)}
        maxLength={MAX_QUESTION}
        rows={3}
        disabled={unavailable}
        placeholder="e.g. How do solid-state batteries compare with lithium-ion for EVs, and when will they ship?"
        className="w-full resize-y rounded-md border border-input bg-background px-3 py-2 text-sm outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60"
      />
      <div className="flex items-center justify-between gap-2">
        <p className="text-xs text-muted-foreground">
          Plans queries, searches in parallel, reads sources, verifies claims and writes a cited report in the background.
          {config?.available && ` Up to ${config.maxSources} sources, capped at $${config.maxUsdPerRun.toFixed(2)} per run.`}
        </p>
        <Button type="submit" size="sm" disabled={!question.trim() || start.isPending || unavailable}>
          {start.isPending ? <Loader2 className="animate-spin" /> : <Telescope />}
          Start research
        </Button>
      </div>
    </form>
  );
}

function RunRow({ run }: { run: ResearchRun }) {
  const cancel = useCancelResearch();
  const del = useDeleteResearch();
  const active = isResearchActive(run.status);
  return (
    <Card className="flex-row items-center gap-3 p-3 py-3 shadow-xs">
      <Link to={`/research/${run.id}`} className="min-w-0 flex-1 outline-none">
        <p className="truncate text-sm font-medium">{run.question}</p>
        <p className="text-xs text-muted-foreground">
          {new Date(run.createdAt).toLocaleString()}
          {active && run.stage ? ` · ${run.stage}` : ""}
        </p>
      </Link>
      <ResearchStatusBadge status={run.status} />
      {active ? (
        <Button size="icon-xs" variant="ghost" aria-label="Cancel research" title="Cancel" onClick={() => cancel.mutate(run.id)}>
          <X />
        </Button>
      ) : (
        <Button size="icon-xs" variant="ghost" aria-label="Delete research" title="Delete" onClick={() => del.mutate(run.id)}>
          <Trash2 />
        </Button>
      )}
    </Card>
  );
}

function RunDetail({ runId }: { runId: string }) {
  const { data: run, isLoading, isError } = useResearchRun(runId);
  const cancel = useCancelResearch();
  if (isLoading) return <Skeleton className="h-40 w-full" />;
  if (isError || !run) return <p role="alert" className="text-sm text-muted-foreground">Research run not found.</p>;
  return (
    <div className="space-y-4">
      <div className="flex items-start justify-between gap-3">
        <h2 className="text-base font-semibold leading-snug">{run.question}</h2>
        {isResearchActive(run.status) && (
          <Button size="sm" variant="outline" onClick={() => cancel.mutate(run.id)} disabled={cancel.isPending}>
            <X /> Cancel
          </Button>
        )}
      </div>
      <ResearchRunView run={run} />
    </div>
  );
}

export function ResearchPage() {
  const { runId } = useParams();
  const navigate = useNavigate();
  const { toggleSidebar, setMobileOpen } = useSidebar();
  const { data, isLoading } = useResearchRuns();
  const runs = data?.runs ?? [];

  return (
    <div className="flex h-full flex-col bg-background">
      <header className="z-10 flex shrink-0 items-center gap-2 border-b border-border/60 bg-background/80 px-4 py-2 backdrop-blur-xs">
        <Button
          variant="ghost"
          size="icon-xs"
          onClick={() => (window.innerWidth < 768 ? setMobileOpen(true) : toggleSidebar())}
          aria-label="Toggle sidebar"
          title="Toggle sidebar (⌘B)"
          className="text-muted-foreground hover:text-foreground"
        >
          <Sidebar className="size-4" />
        </Button>
        <Telescope className="size-4 text-muted-foreground" aria-hidden />
        <h1 className="text-sm font-semibold tracking-tight">Deep research</h1>
        {runId && (
          <Link to="/research" className="ml-auto inline-flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground">
            <ArrowLeft className="size-3" aria-hidden /> All research
          </Link>
        )}
      </header>

      <main className={cn("mx-auto w-full max-w-3xl flex-1 space-y-6 overflow-y-auto p-4")}>
        {runId ? (
          <RunDetail runId={runId} />
        ) : (
          <>
            <NewResearchForm onStarted={(id) => navigate(`/research/${id}`)} />
            <section aria-label="Past research" className="space-y-2">
              <h2 className="text-xs font-semibold uppercase tracking-wide text-muted-foreground">Recent runs</h2>
              {isLoading ? (
                <Skeleton className="h-14 w-full" />
              ) : runs.length === 0 ? (
                <p className="text-sm text-muted-foreground">No research yet. Ask a question above, or type /research in any chat.</p>
              ) : (
                runs.map((r) => <RunRow key={r.id} run={r} />)
              )}
            </section>
          </>
        )}
      </main>
    </div>
  );
}
