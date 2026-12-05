import { useRef, useState } from "react";
import { toast } from "sonner";
import { Brain, Check, Download, Pencil, Pin, Plus, Trash2, Upload, X } from "lucide-react";
import { ApiError } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { useProjects } from "@/features/projects/useProjects";
import {
  parseMemoryImport,
  useClearMemories,
  useCreateMemory,
  useDeleteMemory,
  useExportMemories,
  useImportMemories,
  useMemories,
  useUpdateMemory,
  type Memory,
} from "./useMemories";

export const MAX_MEMORY_CHARS = 1000;

const errMsg = (err: unknown, fallback: string) => (err instanceof ApiError ? err.message : fallback);

/** Manage cross-chat memories: add/edit/pin/delete, review auto-captured
 *  proposals, choose a scope, and import/export JSON. */
export function MemoriesSection() {
  const { data, isLoading } = useMemories();
  const { data: projects } = useProjects();
  const create = useCreateMemory();
  const update = useUpdateMemory();
  const del = useDeleteMemory();
  const clear = useClearMemories();
  const exportMemories = useExportMemories();
  const importMemories = useImportMemories();
  const fileRef = useRef<HTMLInputElement>(null);

  const [draft, setDraft] = useState("");
  const [projectId, setProjectId] = useState(""); // "" = all chats
  const [editing, setEditing] = useState<{ id: string; text: string } | null>(null);

  const memories: Memory[] = Array.isArray(data) ? data : [];
  const proposals = memories.filter((m) => m.status === "proposed");
  const saved = memories.filter((m) => m.status !== "proposed");
  const projectName = (id: string | null) => projects?.find((p) => p.id === id)?.name ?? "Project";

  function handleAdd(e: React.FormEvent) {
    e.preventDefault();
    const content = draft.trim();
    if (!content) return;
    if (content.length > MAX_MEMORY_CHARS) {
      toast.error(`Memory cannot exceed ${MAX_MEMORY_CHARS} characters`);
      return;
    }
    create.mutate(
      projectId ? { content, scope: "project", projectId } : { content },
      {
        onSuccess: () => {
          setDraft("");
          toast.success("Memory saved");
        },
        onError: (err) => toast.error(errMsg(err, "Failed to save memory")),
      },
    );
  }

  function saveEdit() {
    if (!editing) return;
    const content = editing.text.trim();
    if (!content || content.length > MAX_MEMORY_CHARS) {
      toast.error(content ? `Memory cannot exceed ${MAX_MEMORY_CHARS} characters` : "Memory cannot be empty");
      return;
    }
    update.mutate(
      { id: editing.id, content },
      {
        onSuccess: () => setEditing(null),
        onError: (err) => toast.error(errMsg(err, "Failed to update memory")),
      },
    );
  }

  async function handleImportFile(file: File) {
    let items;
    try {
      items = parseMemoryImport(await file.text());
    } catch {
      toast.error("That file is not a memories export");
      return;
    }
    if (items.length === 0) {
      toast.error("No memories found in that file");
      return;
    }
    importMemories.mutate(items, {
      onSuccess: (r) =>
        toast.success(`Imported ${r.created} new, ${r.merged} merged, ${r.skipped} skipped`),
      onError: (err) => toast.error(errMsg(err, "Import failed")),
    });
  }

  return (
    <div className="border-t pt-4">
      <div className="flex items-center justify-between gap-2">
        <div>
          <div className="flex items-center gap-1.5">
            <Brain className="size-4 text-primary" />
            <h3 className="text-sm font-semibold text-foreground">Saved memories</h3>
          </div>
          <p className="text-xs text-muted-foreground mt-0.5">
            Details Herbie has remembered across your conversations. Pinned memories come first.
          </p>
        </div>
        <div className="flex items-center gap-1">
          <Button
            variant="ghost"
            size="icon-xs"
            aria-label="Export memories"
            disabled={exportMemories.isPending}
            onClick={() =>
              exportMemories.mutate(undefined, {
                onError: (err) => toast.error(errMsg(err, "Export failed")),
              })
            }
          >
            <Download className="size-3.5" />
          </Button>
          <Button
            variant="ghost"
            size="icon-xs"
            aria-label="Import memories"
            disabled={importMemories.isPending}
            onClick={() => fileRef.current?.click()}
          >
            <Upload className="size-3.5" />
          </Button>
          <input
            ref={fileRef}
            type="file"
            accept="application/json,.json"
            className="hidden"
            data-testid="memory-import-input"
            onChange={(e) => {
              const file = e.target.files?.[0];
              e.target.value = "";
              if (file) void handleImportFile(file);
            }}
          />
          {memories.length > 0 && (
            <Button
              variant="ghost"
              size="xs"
              className="text-destructive hover:text-destructive text-xs"
              disabled={clear.isPending}
              onClick={() => {
                if (confirm("Clear all remembered memories?")) {
                  clear.mutate(undefined, { onSuccess: () => toast.success("Memories cleared") });
                }
              }}
            >
              Clear all
            </Button>
          )}
        </div>
      </div>

      <form onSubmit={handleAdd} className="mt-3 flex gap-2">
        <input
          aria-label="New memory"
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
          placeholder="Add something for Herbie to remember…"
          className="flex-1 rounded-lg border border-input bg-transparent px-3 py-1.5 text-xs outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40"
        />
        {projects && projects.length > 0 && (
          <select
            aria-label="Memory scope"
            value={projectId}
            onChange={(e) => setProjectId(e.target.value)}
            className="max-w-32 rounded-lg border border-input bg-transparent px-2 py-1.5 text-xs"
          >
            <option value="">All chats</option>
            {projects.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </select>
        )}
        <Button type="submit" size="sm" disabled={!draft.trim() || create.isPending}>
          <Plus className="size-3.5" /> Add
        </Button>
      </form>

      {proposals.length > 0 && (
        <div className="mt-3" aria-label="Suggested memories">
          <p className="text-xs font-medium text-foreground">Suggested from your chats</p>
          <div className="mt-1.5 space-y-1.5">
            {proposals.map((m) => (
              <div
                key={m.id}
                className="flex items-center justify-between gap-2 rounded-lg border border-dashed border-primary/40 bg-card px-3 py-2 text-xs"
              >
                <span className="min-w-0 flex-1">{m.content}</span>
                <Button
                  variant="ghost"
                  size="icon-xs"
                  className="text-primary"
                  aria-label={`Accept memory: ${m.content}`}
                  disabled={update.isPending}
                  onClick={() => update.mutate({ id: m.id, status: "active" })}
                >
                  <Check className="size-3.5" />
                </Button>
                <Button
                  variant="ghost"
                  size="icon-xs"
                  className="text-muted-foreground hover:text-destructive"
                  aria-label={`Reject memory: ${m.content}`}
                  onClick={() => del.mutate(m.id)}
                >
                  <X className="size-3.5" />
                </Button>
              </div>
            ))}
          </div>
        </div>
      )}

      <div className="mt-3 max-h-44 space-y-1.5 overflow-y-auto">
        {isLoading && <Skeleton className="h-10 w-full rounded-lg" />}
        {!isLoading && saved.length === 0 && (
          <p className="py-4 text-center text-xs text-muted-foreground">
            No memories saved yet. You can tell Herbie to remember things, or add them here.
          </p>
        )}
        {saved.map((m) => (
          <div
            key={m.id}
            className="group flex items-center justify-between gap-2 rounded-lg border border-border/50 bg-card px-3 py-2 text-xs"
          >
            {editing?.id === m.id ? (
              <>
                <input
                  aria-label="Edit memory"
                  autoFocus
                  value={editing.text}
                  onChange={(e) => setEditing({ id: m.id, text: e.target.value })}
                  onKeyDown={(e) => {
                    if (e.key === "Enter") saveEdit();
                    if (e.key === "Escape") setEditing(null);
                  }}
                  className="min-w-0 flex-1 rounded border border-input bg-transparent px-2 py-1 text-xs outline-none"
                />
                <Button variant="ghost" size="icon-xs" aria-label="Save edit" onClick={saveEdit}>
                  <Check className="size-3.5" />
                </Button>
                <Button variant="ghost" size="icon-xs" aria-label="Cancel edit" onClick={() => setEditing(null)}>
                  <X className="size-3.5" />
                </Button>
              </>
            ) : (
              <>
                <span className="min-w-0 flex-1 truncate">
                  {m.content}
                  {m.scope === "project" && (
                    <span className="ml-1.5 rounded bg-muted px-1.5 py-0.5 text-[10px] text-muted-foreground">
                      {projectName(m.projectId)}
                    </span>
                  )}
                </span>
                <Button
                  variant="ghost"
                  size="icon-xs"
                  className={m.pinned ? "text-primary" : "opacity-0 group-hover:opacity-100 text-muted-foreground"}
                  aria-label={`${m.pinned ? "Unpin" : "Pin"} memory: ${m.content}`}
                  aria-pressed={m.pinned}
                  onClick={() => update.mutate({ id: m.id, pinned: !m.pinned })}
                >
                  <Pin className="size-3" />
                </Button>
                <Button
                  variant="ghost"
                  size="icon-xs"
                  className="opacity-0 group-hover:opacity-100 text-muted-foreground"
                  aria-label={`Edit memory: ${m.content}`}
                  onClick={() => setEditing({ id: m.id, text: m.content })}
                >
                  <Pencil className="size-3" />
                </Button>
                <Button
                  variant="ghost"
                  size="icon-xs"
                  className="opacity-0 group-hover:opacity-100 text-muted-foreground hover:text-destructive"
                  onClick={() => del.mutate(m.id)}
                  aria-label={`Delete memory: ${m.content}`}
                >
                  <Trash2 className="size-3" />
                </Button>
              </>
            )}
          </div>
        ))}
      </div>
    </div>
  );
}
