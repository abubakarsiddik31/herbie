import { useState } from "react";
import { Link } from "react-router";
import { toast } from "sonner";
import { Bot as BotIcon, Pencil, Plus, Sidebar, Sparkles, Trash2 } from "lucide-react";
import { ApiError } from "@/lib/api";
import type { Skill } from "@/lib/types";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { useSidebar } from "@/components/layout/SidebarContext";
import { SkillFormDialog } from "@/features/skills/SkillFormDialog";
import { useDeleteSkill, useSkills, useUpdateSkill } from "@/features/skills/useSkills";

function SkillCard({
  skill,
  onEdit,
  onDelete,
}: {
  skill: Skill;
  onEdit: (skill: Skill) => void;
  onDelete: (skill: Skill) => void;
}) {
  const update = useUpdateSkill();

  function toggle(enabled: boolean) {
    update.mutate(
      { id: skill.id, enabled },
      { onError: (err) => toast.error(err instanceof ApiError ? err.message : "Failed to update skill") },
    );
  }

  return (
    <Card className="gap-2 p-4 py-4 shadow-xs">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0 space-y-1">
          <div className="flex flex-wrap items-center gap-2">
            <h3 className="font-mono text-sm font-semibold">/{skill.name}</h3>
            <Badge variant="outline" className="gap-1 px-1.5 py-0 text-[10px] font-normal text-muted-foreground">
              {skill.source === "bot" ? <BotIcon className="size-2.5" /> : null}
              {skill.source === "bot" ? "Saved by a bot" : "Written by you"}
            </Badge>
          </div>
          <p className="text-xs text-muted-foreground">{skill.description}</p>
        </div>
        <div className="flex shrink-0 items-center gap-1">
          <Switch
            checked={skill.enabled}
            onCheckedChange={toggle}
            disabled={update.isPending}
            aria-label={`${skill.enabled ? "Disable" : "Enable"} ${skill.name}`}
          />
          <Button
            size="icon-xs"
            variant="ghost"
            aria-label={`Edit ${skill.name}`}
            title="Edit skill"
            onClick={() => onEdit(skill)}
          >
            <Pencil className="size-3.5" />
          </Button>
          <Button
            size="icon-xs"
            variant="ghost"
            aria-label={`Delete ${skill.name}`}
            title="Delete skill"
            className="text-muted-foreground hover:text-destructive"
            onClick={() => onDelete(skill)}
          >
            <Trash2 className="size-3.5" />
          </Button>
        </div>
      </div>
      <pre className="line-clamp-4 whitespace-pre-wrap rounded-lg bg-muted/40 p-2 font-mono text-[11px] text-muted-foreground">
        {skill.steps}
      </pre>
    </Card>
  );
}

export function SkillsPage() {
  const { toggleSidebar, setMobileOpen } = useSidebar();
  const { data, isLoading, isError, refetch } = useSkills();
  const skills = data?.skills ?? [];
  const limit = data?.limit ?? 50;
  const atLimit = skills.length >= limit;

  const [formOpen, setFormOpen] = useState(false);
  const [editing, setEditing] = useState<Skill | null>(null);
  const [pendingDelete, setPendingDelete] = useState<Skill | null>(null);
  const deleteSkill = useDeleteSkill();

  function openCreate() {
    setEditing(null);
    setFormOpen(true);
  }

  function handleDelete() {
    if (!pendingDelete) return;
    deleteSkill.mutate(pendingDelete.id, {
      onSuccess: () => {
        setPendingDelete(null);
        toast.success("Skill deleted");
      },
      onError: (err) => toast.error(err instanceof ApiError ? err.message : "Failed to delete skill"),
    });
  }

  return (
    <div className="flex h-full flex-col bg-background">
      <header className="z-10 flex shrink-0 items-center justify-between gap-2 border-b border-border/60 bg-background/80 px-4 py-2 backdrop-blur-xs">
        <div className="flex min-w-0 items-center gap-2">
          <Button
            variant="ghost"
            size="icon-xs"
            onClick={() => {
              if (window.innerWidth < 768) setMobileOpen(true);
              else toggleSidebar();
            }}
            aria-label="Toggle sidebar"
            title="Toggle sidebar (⌘B)"
            className="text-muted-foreground hover:text-foreground"
          >
            <Sidebar className="size-4" />
          </Button>
          <div className="flex items-center gap-2">
            <Sparkles className="size-4 text-muted-foreground" />
            <h1 className="text-sm font-semibold tracking-tight">Skills</h1>
            {data && (
              <span className="rounded-full bg-muted px-2 py-0.5 font-mono text-[10px] text-muted-foreground">
                {skills.length}/{limit}
              </span>
            )}
          </div>
        </div>
        <Button size="sm" variant="brand" onClick={openCreate} disabled={atLimit}>
          <Plus className="size-3.5" /> New skill
        </Button>
      </header>

      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto w-full max-w-4xl space-y-6 p-6">
          <div className="flex flex-col gap-1">
            <h2 className="text-lg font-semibold tracking-tight">Skills — know-how your bots reuse</h2>
            <p className="text-xs text-muted-foreground">
              A skill is a name, when to use it, and the steps to follow. Bots pick up matching skills
              on their own, can save new ones after a multi-step task, and you can use one in any
              message by typing <span className="font-mono">/</span>. Manage them from the{" "}
              <Link to="/bots" className="text-primary underline underline-offset-2">
                Bots
              </Link>{" "}
              area too.
            </p>
            {atLimit && (
              <p className="text-xs text-amber-600 dark:text-amber-400">
                You have reached the limit of {limit} skills. Delete one to add another.
              </p>
            )}
          </div>

          {isLoading && (
            <div className="space-y-3">
              {[0, 1, 2].map((i) => (
                <Skeleton key={i} className="h-28 rounded-2xl" />
              ))}
            </div>
          )}

          {isError && (
            <div className="flex flex-col items-center gap-3 rounded-2xl border border-destructive/30 bg-destructive/5 p-8 text-center">
              <p className="text-xs text-destructive">Failed to load skills.</p>
              <Button variant="outline" size="sm" onClick={() => void refetch()}>
                Retry
              </Button>
            </div>
          )}

          {!isLoading && !isError && skills.length === 0 && (
            <div className="flex flex-col items-center justify-center gap-4 rounded-2xl border border-dashed border-border/80 p-12 text-center">
              <div className="flex size-12 items-center justify-center rounded-2xl bg-muted text-muted-foreground">
                <Sparkles className="size-6" />
              </div>
              <div className="space-y-1">
                <h3 className="text-sm font-semibold">No skills yet</h3>
                <p className="max-w-sm text-xs text-muted-foreground">
                  Write one yourself, or ask a bot to “save that as a skill” after a task it handled well.
                </p>
              </div>
              <Button size="sm" variant="brand" onClick={openCreate}>
                <Plus className="size-3.5" /> Create your first skill
              </Button>
            </div>
          )}

          <div className="space-y-3">
            {skills.map((skill) => (
              <SkillCard
                key={skill.id}
                skill={skill}
                onEdit={(s) => {
                  setEditing(s);
                  setFormOpen(true);
                }}
                onDelete={setPendingDelete}
              />
            ))}
          </div>
        </div>
      </div>

      <SkillFormDialog
        open={formOpen}
        onOpenChange={(open) => {
          setFormOpen(open);
          if (!open) setEditing(null);
        }}
        skill={editing ?? undefined}
      />

      <Dialog open={pendingDelete !== null} onOpenChange={(open) => !open && setPendingDelete(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Delete skill?</DialogTitle>
            <DialogDescription>“{pendingDelete?.name}” will be permanently removed.</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setPendingDelete(null)}>
              Cancel
            </Button>
            <Button variant="destructive" onClick={handleDelete} disabled={deleteSkill.isPending}>
              {deleteSkill.isPending ? "Deleting…" : "Delete"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
