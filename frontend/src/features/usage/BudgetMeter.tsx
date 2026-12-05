import { useBudget } from "@/features/usage/useBudget";
import { fmtAmount, fmtResetTime } from "@/features/usage/budget";
import type { BudgetMetric, BudgetUsedLimit } from "@/lib/types";
import { cn } from "@/lib/utils";

function Row({ label, metric, ul, resetsAt }: { label: string; metric: BudgetMetric; ul: BudgetUsedLimit; resetsAt: string }) {
  if (ul.limit <= 0) return null;
  const pct = Math.min(100, (ul.used / ul.limit) * 100);
  return (
    <div className="space-y-1">
      <div className="flex items-center justify-between text-xs">
        <span className="font-medium text-foreground">{label}</span>
        <span className="text-muted-foreground">
          {fmtAmount(metric, ul.used)} of {fmtAmount(metric, ul.limit)} · resets {fmtResetTime(resetsAt)}
        </span>
      </div>
      <div
        role="progressbar"
        aria-label={label}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={Math.round(pct)}
        className="h-1.5 w-full overflow-hidden rounded-full bg-muted"
      >
        <div className={cn("h-full rounded-full", pct >= 100 ? "bg-destructive" : pct >= 80 ? "bg-amber-500" : "bg-primary")} style={{ width: `${pct}%` }} />
      </div>
    </div>
  );
}

export function BudgetMeter() {
  const { data } = useBudget();
  if (!data) return null;
  const rows = [
    { label: "Daily tokens", metric: "tokens" as const, ul: data.daily.tokens, resetsAt: data.daily.resetsAt },
    { label: "Daily spend", metric: "usd" as const, ul: data.daily.costUsd, resetsAt: data.daily.resetsAt },
    { label: "Monthly tokens", metric: "tokens" as const, ul: data.monthly.tokens, resetsAt: data.monthly.resetsAt },
    { label: "Monthly spend", metric: "usd" as const, ul: data.monthly.costUsd, resetsAt: data.monthly.resetsAt },
  ].filter((r) => r.ul.limit > 0);
  if (rows.length === 0) return null;
  return (
    <section aria-label="Usage budget" className="space-y-3 rounded-xl border border-border/80 bg-card/60 p-4">
      <h3 className="text-sm font-semibold tracking-tight">Budget</h3>
      {rows.map((r) => (
        <Row key={r.label} {...r} />
      ))}
    </section>
  );
}
