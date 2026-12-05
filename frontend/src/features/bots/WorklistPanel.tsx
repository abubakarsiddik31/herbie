import { useState } from "react";
import { toast } from "sonner";
import { BellRing, Check, Circle, ListChecks, Undo2, X } from "lucide-react";
import { ApiError } from "@/lib/api";
import type { BotFollowup, BotFollowupStatus } from "@/lib/types";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import {
  useAddWorkItem,
  useCancelFollowup,
  useDeleteWorkItem,
  useUpdateWorkItem,
  useWorklist,
} from "./useWorklist";

const MAX_ITEM_CHARS = 300;

const FOLLOWUP_STATUS_LABEL: Record<Exclude<BotFollowupStatus, "pending">, string> = {
  fired: "Checked in",
  skipped: "Already done — stayed quiet",
  cancelled: "Cancelled",
};

function errorToast(err: unknown, fallback: string) {
  toast.error(err instanceof ApiError ? err.message : fallback);
}

/** The bot's open work list: things it owes you, which it maintains itself and
 *  you can add to, complete or remove, plus the follow-ups it scheduled. */
export function WorklistPanel({ botId, botName }: { botId: string; botName: string }) {
  const worklist = useWorklist(botId);
  const add = useAddWorkItem(botId);
  const update = useUpdateWorkItem(botId);
  const remove = useDeleteWorkItem(botId);
  const cancelFollowup = useCancelFollowup(botId);
  const [text, setText] = useState("");

  const items = worklist.data?.items ?? [];
  const open = items.filter((i) => i.status === "open");
  const done = items.filter((i) => i.status === "done");
  const followups = worklist.data?.followups ?? [];
  const pending = followups.filter((f) => f.status === "pending");
  const settled = followups.filter((f) => f.status !== "pending");

  function handleAdd(e: React.FormEvent) {
    e.preventDefault();
    const value = text.trim();
    if (!value) return;
    add.mutate(value, {
      onSuccess: () => setText(""),
      onError: (err) => errorToast(err, "Failed to add item"),
    });
  }

  function handleStatus(id: string, status: "open" | "done") {
    update.mutate({ itemId: id, status }, { onError: (err) => errorToast(err, "Failed to update item") });
  }

  function handleDelete(id: string) {
    remove.mutate(id, { onError: (err) => errorToast(err, "Failed to remove item") });
  }

  function handleCancel(f: BotFollowup) {
    cancelFollowup.mutate(f.id, {
      onSuccess: () => toast.success("Follow-up cancelled"),
      onError: (err) => errorToast(err, "Failed to cancel follow-up"),
    });
  }

  return (
    <div className="space-y-6">
      <p className="text-xs text-muted-foreground">
        What {botName} still owes you. It adds and ticks off items as it works; you can too.
      </p>

      <form onSubmit={handleAdd} className="flex gap-2">
        <Input
          value={text}
          onChange={(e) => setText(e.target.value)}
          maxLength={MAX_ITEM_CHARS}
          placeholder="Add something to the list…"
          aria-label="New work item"
        />
        <Button type="submit" size="sm" variant="brand" disabled={add.isPending || text.trim() === ""}>
          Add
        </Button>
      </form>

      {worklist.isLoading && <Skeleton className="h-32 rounded-2xl" />}
      {worklist.isError && <p className="text-xs text-destructive">Failed to load the work list.</p>}

      {!worklist.isLoading && !worklist.isError && open.length === 0 && (
        <div className="flex flex-col items-center gap-2 rounded-2xl border border-dashed border-border/80 p-10 text-center">
          <ListChecks className="size-6 text-muted-foreground" />
          <h3 className="text-sm font-semibold">Nothing outstanding</h3>
          <p className="max-w-sm text-xs text-muted-foreground">
            When {botName} promises something or leaves a task unfinished, it shows up here.
          </p>
        </div>
      )}

      {open.length > 0 && (
        <ul className="space-y-2" aria-label="Open items">
          {open.map((item) => (
            <li
              key={item.id}
              className="flex items-center gap-3 rounded-2xl border border-border/60 bg-card px-4 py-3"
            >
              <Button
                variant="ghost"
                size="icon-xs"
                aria-label={`Mark done: ${item.text}`}
                title="Mark done"
                onClick={() => handleStatus(item.id, "done")}
              >
                <Circle className="size-4" />
              </Button>
              <span className="min-w-0 flex-1 break-words text-sm">{item.text}</span>
              <Button
                variant="ghost"
                size="icon-xs"
                className="text-muted-foreground hover:text-destructive"
                aria-label={`Remove: ${item.text}`}
                title="Remove"
                onClick={() => handleDelete(item.id)}
              >
                <X className="size-4" />
              </Button>
            </li>
          ))}
        </ul>
      )}

      {(pending.length > 0 || settled.length > 0) && (
        <section className="space-y-2">
          <h3 className="text-xs font-semibold uppercase tracking-wide text-muted-foreground">Follow-ups</h3>
          <ul className="space-y-2" aria-label="Follow-ups">
            {pending.map((f) => (
              <li
                key={f.id}
                className="flex items-center gap-3 rounded-2xl border border-border/60 bg-card px-4 py-3"
              >
                <BellRing className="size-4 shrink-0 text-muted-foreground" />
                <div className="min-w-0 flex-1">
                  <p className="break-words text-sm">{f.itemText}</p>
                  <p className="text-xs text-muted-foreground">
                    Checks in {new Date(f.dueAt).toLocaleString()}
                    {f.note ? ` · ${f.note}` : ""}
                  </p>
                </div>
                <Button
                  variant="ghost"
                  size="xs"
                  aria-label={`Cancel follow-up: ${f.itemText}`}
                  onClick={() => handleCancel(f)}
                  disabled={cancelFollowup.isPending}
                >
                  Cancel
                </Button>
              </li>
            ))}
            {settled.map((f) => (
              <li key={f.id} className="flex items-center gap-3 px-4 py-1.5 text-xs text-muted-foreground">
                <BellRing className="size-3.5 shrink-0 opacity-50" />
                <span className="min-w-0 flex-1 truncate">{f.itemText}</span>
                <span>{FOLLOWUP_STATUS_LABEL[f.status as Exclude<BotFollowupStatus, "pending">]}</span>
              </li>
            ))}
          </ul>
        </section>
      )}

      {done.length > 0 && (
        <details className="group">
          <summary className="cursor-pointer text-xs font-semibold uppercase tracking-wide text-muted-foreground">
            Done ({done.length})
          </summary>
          <ul className="mt-2 space-y-1" aria-label="Done items">
            {done.map((item) => (
              <li key={item.id} className="flex items-center gap-3 px-4 py-1.5 text-sm text-muted-foreground">
                <Check className="size-4 shrink-0" />
                <span className="min-w-0 flex-1 break-words line-through">{item.text}</span>
                <Button
                  variant="ghost"
                  size="icon-xs"
                  aria-label={`Reopen: ${item.text}`}
                  title="Reopen"
                  onClick={() => handleStatus(item.id, "open")}
                >
                  <Undo2 className="size-3.5" />
                </Button>
                <Button
                  variant="ghost"
                  size="icon-xs"
                  className="hover:text-destructive"
                  aria-label={`Remove: ${item.text}`}
                  title="Remove"
                  onClick={() => handleDelete(item.id)}
                >
                  <X className="size-3.5" />
                </Button>
              </li>
            ))}
          </ul>
        </details>
      )}
    </div>
  );
}
