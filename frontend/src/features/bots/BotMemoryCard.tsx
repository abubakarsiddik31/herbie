import { useState } from "react";
import { Link } from "react-router";
import { toast } from "sonner";
import { Brain, Check, Download, Pencil, Trash2, X } from "lucide-react";
import { ApiError } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import {
  useBotMemories,
  useCreateBotMemory,
  useDeleteBotMemory,
  useDownloadBotMemory,
  useUpdateBotMemory,
} from "./useBots";
import { formatBytes } from "./FileViewerDialog";

/** Largest single note the server accepts (storage.MaxBotMemoryNoteBytes). */
export const MAX_BOT_NOTE_BYTES = 512;

const errMsg = (err: unknown, fallback: string) => (err instanceof ApiError ? err.message : fallback);

/** The bot's private memory: its own notes (written via remember, one fact
 *  per note, size-capped), editable, deletable and downloadable as MEMORY.md.
 *  The user's shared memory, which every bot also reads, lives in Preferences. */
export function BotMemoryCard({ botId }: { botId: string }) {
  const memories = useBotMemories(botId);
  const create = useCreateBotMemory(botId);
  const update = useUpdateBotMemory(botId);
  const del = useDeleteBotMemory(botId);
  const download = useDownloadBotMemory(botId);

  const [draft, setDraft] = useState("");
  const [editing, setEditing] = useState<{ id: string; text: string } | null>(null);

  const list = memories.data?.memories ?? [];
  const used = memories.data?.usedBytes ?? 0;
  const cap = memories.data?.capBytes ?? 0;
  const pct = cap > 0 ? Math.min(100, Math.round((used / cap) * 100)) : 0;

  function add(e: React.FormEvent) {
    e.preventDefault();
    const content = draft.trim();
    if (!content) return;
    create.mutate(content, {
      onSuccess: () => setDraft(""),
      onError: (err) => toast.error(errMsg(err, "Failed to save note")),
    });
  }

  function saveEdit() {
    if (!editing) return;
    const content = editing.text.trim();
    if (!content) {
      toast.error("A note cannot be empty");
      return;
    }
    update.mutate(
      { id: editing.id, content },
      {
        onSuccess: () => setEditing(null),
        onError: (err) => toast.error(errMsg(err, "Failed to update note")),
      },
    );
  }

  return (
    <Card>
      <CardHeader>
        <div className="flex items-start justify-between gap-2">
          <div className="space-y-1.5">
            <CardTitle className="text-base">Memory</CardTitle>
            <CardDescription>
              Private notes this bot keeps, one fact per note — included in every run. Only this bot writes them.
            </CardDescription>
          </div>
          <Button
            variant="ghost"
            size="icon-xs"
            aria-label="Download memory"
            title="Download as MEMORY.md"
            disabled={download.isPending || list.length === 0}
            onClick={() =>
              download.mutate(undefined, {
                onError: (err) => toast.error(errMsg(err, "Download failed")),
              })
            }
          >
            <Download className="size-3.5" />
          </Button>
        </div>
        {cap > 0 && (
          <div className="space-y-1 pt-1" data-testid="bot-memory-usage">
            <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
              <div
                className={pct >= 90 ? "h-full bg-destructive" : "h-full bg-primary"}
                style={{ width: `${pct}%` }}
              />
            </div>
            <p className="text-[11px] text-muted-foreground">
              {formatBytes(used)} of {formatBytes(cap)} used — when full, the bot drops its oldest notes.
            </p>
          </div>
        )}
      </CardHeader>
      <CardContent className="space-y-2">
        {memories.isLoading && <Skeleton className="h-32 rounded-2xl" />}

        {list.map((m) =>
          editing?.id === m.id ? (
            <div key={m.id} className="flex items-center gap-2 rounded-xl border border-border/60 bg-card px-3 py-2">
              <Input
                value={editing.text}
                maxLength={MAX_BOT_NOTE_BYTES}
                aria-label="Edit note"
                onChange={(e) => setEditing({ id: m.id, text: e.target.value })}
                onKeyDown={(e) => {
                  if (e.key === "Enter") saveEdit();
                  if (e.key === "Escape") setEditing(null);
                }}
                autoFocus
              />
              <Button variant="ghost" size="icon-xs" aria-label="Save note" disabled={update.isPending} onClick={saveEdit}>
                <Check className="size-4" />
              </Button>
              <Button variant="ghost" size="icon-xs" aria-label="Cancel edit" onClick={() => setEditing(null)}>
                <X className="size-4" />
              </Button>
            </div>
          ) : (
            <div
              key={m.id}
              className="flex items-start justify-between gap-3 rounded-xl border border-border/60 bg-card px-3 py-2"
            >
              <div className="min-w-0 space-y-0.5">
                <p className="text-xs break-words">{m.content}</p>
                <p className="text-[11px] text-muted-foreground">
                  {new Date(m.updatedAt || m.createdAt).toLocaleString()}
                </p>
              </div>
              <div className="flex shrink-0 items-center">
                <Button
                  variant="ghost"
                  size="icon-xs"
                  className="text-muted-foreground"
                  onClick={() => setEditing({ id: m.id, text: m.content })}
                  aria-label="Edit memory"
                  title="Edit memory"
                >
                  <Pencil className="size-4" />
                </Button>
                <Button
                  variant="ghost"
                  size="icon-xs"
                  className="text-muted-foreground hover:text-destructive"
                  onClick={() =>
                    del.mutate(m.id, {
                      onError: (err) => toast.error(errMsg(err, "Failed to delete memory")),
                    })
                  }
                  disabled={del.isPending}
                  aria-label="Delete memory"
                  title="Delete memory"
                >
                  <Trash2 className="size-4" />
                </Button>
              </div>
            </div>
          ),
        )}

        {!memories.isLoading && list.length === 0 && (
          <div className="flex flex-col items-center justify-center gap-2 rounded-xl border border-dashed border-border/80 p-8 text-center">
            <Brain className="size-5 text-muted-foreground" />
            <p className="text-xs text-muted-foreground">
              Nothing remembered yet — ask the bot to remember something.
            </p>
          </div>
        )}

        <form onSubmit={add} className="flex items-center gap-2 pt-1">
          <Input
            value={draft}
            maxLength={MAX_BOT_NOTE_BYTES}
            placeholder="Add a note by hand…"
            aria-label="New note"
            onChange={(e) => setDraft(e.target.value)}
          />
          <Button type="submit" size="sm" disabled={create.isPending || draft.trim() === ""}>
            Add
          </Button>
        </form>

        <p className="pt-1 text-[11px] text-muted-foreground">
          Every bot also reads your shared memory (read-only for bots).{" "}
          <Link to="/preferences" className="underline underline-offset-2 hover:text-foreground">
            Manage shared memory
          </Link>
        </p>
      </CardContent>
    </Card>
  );
}
