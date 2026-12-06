import { useState } from "react";
import { Link, useNavigate } from "react-router";
import { toast } from "sonner";
import { AlertTriangle, ArrowRight, Check, Clock, Loader2, Plus, Wallet, Wrench } from "lucide-react";
import { ApiError } from "@/lib/api";
import { browserTimezone, timezoneLabel } from "@/lib/timezones";
import { cn } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { avatarClass } from "./botAvatar";
import {
  useBotTemplates,
  useInstantiateBotTemplate,
  type BotTemplate,
} from "./useBotTemplates";

function formatUsd(n: number) {
  return `$${Number.isInteger(n) ? n : n.toFixed(2)}`;
}

function TemplateCard({
  template,
  pendingId,
  onCreate,
}: {
  template: BotTemplate;
  pendingId: string | null;
  onCreate: (template: BotTemplate) => void;
}) {
  const busy = pendingId === template.id;
  const { routine, budget, bot } = template;
  const missing = template.tools.filter((t) => !t.available && t.needs);

  return (
    <Card
      className="gap-3 p-5 py-5 shadow-xs"
      data-testid={`bot-template-${template.id}`}
    >
      <div className="flex items-start gap-3">
        <span
          className={cn(
            "flex size-10 shrink-0 items-center justify-center rounded-2xl text-xl",
            avatarClass(template.color),
          )}
        >
          {template.emoji}
        </span>
        <div className="min-w-0">
          <h3 className="truncate text-sm font-semibold">{template.name}</h3>
          <p className="text-xs text-muted-foreground">{template.description}</p>
        </div>
      </div>

      <section aria-label={`What ${template.name} sends`} className="space-y-1">
        <h4 className="text-[10px] font-medium uppercase tracking-wide text-muted-foreground">
          What it sends
        </h4>
        <pre className="max-h-32 overflow-hidden whitespace-pre-wrap rounded-lg border border-border/50 bg-muted/40 p-2.5 font-sans text-[11px] leading-relaxed text-foreground/80">
          {template.sample}
        </pre>
      </section>

      <section aria-label={`What ${template.name} adds`} className="space-y-1.5">
        <h4 className="text-[10px] font-medium uppercase tracking-wide text-muted-foreground">
          Everything it adds
        </h4>
        <ul className="space-y-1.5 text-[11px] text-muted-foreground">
          <li className="flex gap-1.5">
            <Check className="mt-0.5 size-3 shrink-0" />
            <span>
              A bot with its own instructions
              {template.model && (
                <>
                  , on <code className="font-mono">{template.model}</code>
                </>
              )}
            </span>
          </li>
          <li className="flex gap-1.5">
            <Wrench className="mt-0.5 size-3 shrink-0" />
            <span className="flex flex-wrap items-center gap-1">
              Uses
              {template.tools.map((t) => (
                <Badge
                  key={t.name}
                  variant="outline"
                  className={cn(
                    "text-[10px] font-normal",
                    !t.available && "border-amber-500/40 text-amber-700 dark:text-amber-400",
                  )}
                  title={t.available ? "Ready" : (t.needs ?? "Not available")}
                >
                  {t.label}
                </Badge>
              ))}
            </span>
          </li>
          <li className="flex gap-1.5">
            <Clock className="mt-0.5 size-3 shrink-0" />
            <span>
              A routine <span className="font-medium">“{routine.name}”</span> —{" "}
              <code className="font-mono">{routine.schedule}</code> in{" "}
              {timezoneLabel(browserTimezone())}.{" "}
              <span className="font-medium">Paused</span> until you turn it on.
            </span>
          </li>
          <li className="flex gap-1.5">
            <Wallet className="mt-0.5 size-3 shrink-0" />
            <span>
              Spend cap of {formatUsd(budget.dailyUsd)}/day, {formatUsd(budget.monthlyUsd)}/month
            </span>
          </li>
        </ul>
        {missing.length > 0 && (
          <p className="flex gap-1.5 text-[11px] text-amber-700 dark:text-amber-400">
            <AlertTriangle className="mt-0.5 size-3 shrink-0" />
            <span>
              Nothing is connected for you:{" "}
              {Array.from(new Set(missing.map((t) => t.needs))).join("; ")}.
            </span>
          </p>
        )}
        <details className="text-[11px] text-muted-foreground">
          <summary className="cursor-pointer select-none">Show instructions</summary>
          <p className="mt-1 whitespace-pre-wrap rounded-lg bg-muted/40 p-2.5">
            {template.instructions}
          </p>
        </details>
      </section>

      <div className="mt-auto border-t border-border/40 pt-3">
        {bot ? (
          <Button size="xs" variant="outline" asChild>
            <Link to={`/bots/${bot.id}`} aria-label={`Open bot ${bot.name}`}>
              Open bot <ArrowRight />
            </Link>
          </Button>
        ) : (
          <Button
            size="xs"
            variant="brand"
            onClick={() => onCreate(template)}
            disabled={pendingId !== null}
            aria-label={`Create bot from ${template.name}`}
          >
            {busy ? <Loader2 className="animate-spin" /> : <Plus />}
            {busy ? "Creating…" : "Create bot"}
          </Button>
        )}
      </div>
    </Card>
  );
}

/** "Start from a template": ready-made bots with their example output and everything they add. */
export function BotTemplateGallery() {
  const { data, isLoading, isError, refetch } = useBotTemplates();
  const instantiate = useInstantiateBotTemplate();
  const navigate = useNavigate();
  const [pendingId, setPendingId] = useState<string | null>(null);

  async function handleCreate(template: BotTemplate) {
    setPendingId(template.id);
    try {
      const res = await instantiate.mutateAsync(template.id);
      toast.success(res.created ? `${template.name} created` : `Opened your ${template.name} bot`);
      navigate(`/bots/${res.bot.id}`);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to create bot");
    } finally {
      setPendingId(null);
    }
  }

  return (
    <section aria-labelledby="bot-templates-heading" className="space-y-3 pt-2">
      <div className="flex flex-col gap-1">
        <h2 id="bot-templates-heading" className="text-lg font-semibold tracking-tight">
          Start from a template
        </h2>
        <p className="text-xs text-muted-foreground">
          Ready-made bots for common jobs. Each one adds instructions and a routine that stays
          paused until you turn it on. Nothing is connected for you.
        </p>
      </div>

      {isLoading && (
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          {[0, 1, 2].map((i) => (
            <Skeleton key={i} className="h-64 rounded-2xl" />
          ))}
        </div>
      )}

      {isError && (
        <div className="flex items-center justify-between gap-3 rounded-2xl border border-destructive/30 bg-destructive/5 p-4">
          <p className="text-xs text-destructive">Failed to load templates.</p>
          <Button variant="outline" size="sm" onClick={() => void refetch()}>
            Retry
          </Button>
        </div>
      )}

      {data && (
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          {data.templates.map((t) => (
            <TemplateCard key={t.id} template={t} pendingId={pendingId} onCreate={(tpl) => void handleCreate(tpl)} />
          ))}
        </div>
      )}
    </section>
  );
}
