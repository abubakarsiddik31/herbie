import { AlertTriangle, Ban } from "lucide-react";
import { useBudget } from "@/features/usage/useBudget";
import { breachUsage, fmtAmount, fmtResetTime, metricLabel, windowLabel } from "@/features/usage/budget";

export function BudgetBanner() {
  const { data } = useBudget();
  if (!data) return null;

  if (data.suspended) {
    return (
      <div role="alert" className="flex items-center gap-2 border-b border-destructive/30 bg-destructive/10 px-4 py-2 text-xs text-destructive">
        <Ban className="size-3.5 shrink-0" />
        <span>
          Your account is suspended.
          {data.suspendedReason ? ` Reason: ${data.suspendedReason}` : ""} Contact an administrator to restore access.
        </span>
      </div>
    );
  }

  const usage = breachUsage(data);
  if (!usage || data.state === "ok") return null;

  const label = `${windowLabel(usage.window)} ${metricLabel(usage.metric)} budget`;
  if (data.state === "exceeded") {
    return (
      <div role="alert" className="flex items-center gap-2 border-b border-destructive/30 bg-destructive/10 px-4 py-2 text-xs text-destructive">
        <Ban className="size-3.5 shrink-0" />
        <span>
          You've reached your {label} ({fmtAmount(usage.metric, usage.used)} of {fmtAmount(usage.metric, usage.limit)}).
          Chats resume at {fmtResetTime(usage.resetsAt)}.
        </span>
      </div>
    );
  }
  return (
    <div role="status" className="flex items-center gap-2 border-b border-amber-500/30 bg-amber-500/10 px-4 py-2 text-xs text-amber-700 dark:text-amber-400">
      <AlertTriangle className="size-3.5 shrink-0" />
      <span>
        You've used {usage.pct}% of your {label} ({fmtAmount(usage.metric, usage.used)} of {fmtAmount(usage.metric, usage.limit)}).
        It resets at {fmtResetTime(usage.resetsAt)}.
      </span>
    </div>
  );
}
