import { Link } from "react-router";
import { toast } from "sonner";
import { AlertTriangle, CheckCircle2, Inbox, OctagonX } from "lucide-react";
import { ApiError } from "@/lib/api";
import { cn } from "@/lib/utils";
import type { BotNotification } from "@/lib/types";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { useBotNotifications, useMarkNotificationsRead } from "@/features/bots/useBots";

const KIND_ICON = {
  run_succeeded: <CheckCircle2 className="size-4 text-emerald-600" aria-label="Succeeded" />,
  run_failed: <AlertTriangle className="size-4 text-rose-600" aria-label="Failed" />,
  budget_stopped: <OctagonX className="size-4 text-amber-600" aria-label="Stopped by budget" />,
} as const;

/** Unread count for the header badge. */
export function useInboxUnread(): number {
  return useBotNotifications().data?.unread ?? 0;
}

function Entry({ n, onOpen }: { n: BotNotification; onOpen: (n: BotNotification) => void }) {
  return (
    <li>
      <Link
        to={`/bots/${n.botId}`}
        onClick={() => onOpen(n)}
        className={cn(
          "flex gap-3 rounded-lg border px-3 py-2.5 text-left transition-colors hover:bg-muted/60",
          n.readAt ? "border-border/40 opacity-70" : "border-border bg-muted/30",
        )}
      >
        <span className="mt-0.5 shrink-0">{KIND_ICON[n.kind]}</span>
        <span className="min-w-0 flex-1">
          <span className="flex items-center justify-between gap-2">
            <span className="truncate text-sm font-medium">{n.title}</span>
            <time className="shrink-0 font-mono text-[10px] text-muted-foreground" dateTime={n.createdAt}>
              {new Date(n.createdAt).toLocaleString()}
            </time>
          </span>
          <span className="mt-0.5 line-clamp-3 block whitespace-pre-line text-xs text-muted-foreground">
            {n.body}
          </span>
        </span>
      </Link>
    </li>
  );
}

/** The run inbox: what your bots finished, failed or were stopped on while you were away. */
export function InboxDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const { data, isLoading, isError } = useBotNotifications(open);
  const markRead = useMarkNotificationsRead();
  const items = data?.notifications ?? [];
  const unread = data?.unread ?? 0;

  function mark(ids: string[]) {
    markRead.mutate(ids, {
      onError: (err) => toast.error(err instanceof ApiError ? err.message : "Failed to update inbox"),
    });
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-lg">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <Inbox className="size-4" /> Run inbox
          </DialogTitle>
          <DialogDescription>
            Results and alerts from your bots&apos; unattended runs.
          </DialogDescription>
        </DialogHeader>
        {isLoading && <p className="text-xs text-muted-foreground">Loading…</p>}
        {isError && <p className="text-xs text-destructive">Failed to load the inbox.</p>}
        {!isLoading && !isError && items.length === 0 && (
          <p className="py-6 text-center text-sm text-muted-foreground">Nothing yet. All quiet.</p>
        )}
        {items.length > 0 && (
          <>
            <div className="flex items-center justify-between">
              <p className="text-xs text-muted-foreground">{unread} unread</p>
              <Button size="xs" variant="ghost" disabled={unread === 0 || markRead.isPending} onClick={() => mark([])}>
                Mark all read
              </Button>
            </div>
            <ul className="space-y-2">
              {items.map((n) => (
                <Entry key={n.id} n={n} onOpen={(x) => !x.readAt && mark([x.id])} />
              ))}
            </ul>
          </>
        )}
      </DialogContent>
    </Dialog>
  );
}
