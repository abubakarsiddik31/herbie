import { useState } from "react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { ApiError } from "@/lib/api";
import type { Skill } from "@/lib/types";
import {
  SKILL_DESC_MAX,
  SKILL_NAME_MAX,
  SKILL_STEPS_MAX,
  normalizeSkillName,
  useCreateSkill,
  useUpdateSkill,
} from "./useSkills";

interface Props {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Present = edit; absent = create. */
  skill?: Skill;
}

const textareaClass =
  "w-full resize-y rounded-lg border border-input bg-transparent px-3 py-2 text-sm outline-none placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/20";

function SkillForm({ skill, onDone }: { skill?: Skill; onDone: () => void }) {
  const create = useCreateSkill();
  const update = useUpdateSkill();
  const [name, setName] = useState(skill?.name ?? "");
  const [description, setDescription] = useState(skill?.description ?? "");
  const [steps, setSteps] = useState(skill?.steps ?? "");

  const slug = normalizeSkillName(name);
  const saving = create.isPending || update.isPending;
  const canSave = slug !== "" && description.trim() !== "" && steps.trim() !== "";

  function submit(e: React.FormEvent) {
    e.preventDefault();
    if (!canSave || saving) return;
    const input = { name: slug, description: description.trim(), steps: steps.trim() };
    const opts = {
      onSuccess: () => {
        toast.success(skill ? "Skill updated" : "Skill created");
        onDone();
      },
      onError: (err: unknown) =>
        toast.error(err instanceof ApiError ? err.message : "Failed to save skill"),
    };
    if (skill) update.mutate({ id: skill.id, ...input }, opts);
    else create.mutate(input, opts);
  }

  return (
    <form onSubmit={submit} className="grid gap-3">
      <div className="grid gap-1.5">
        <Label htmlFor="skill-name">Name</Label>
        <Input
          id="skill-name"
          value={name}
          maxLength={SKILL_NAME_MAX}
          onChange={(e) => setName(e.target.value)}
          placeholder="e.g. weekly expense report"
        />
        <p className="text-[11px] text-muted-foreground">
          Used as <span className="font-mono">/{slug || "skill-name"}</span> in the composer.
        </p>
      </div>
      <div className="grid gap-1.5">
        <div className="flex items-center justify-between">
          <Label htmlFor="skill-description">When to use</Label>
          <span className="text-[11px] text-muted-foreground">
            {description.length}/{SKILL_DESC_MAX}
          </span>
        </div>
        <textarea
          id="skill-description"
          rows={2}
          value={description}
          maxLength={SKILL_DESC_MAX}
          onChange={(e) => setDescription(e.target.value)}
          placeholder="Describe the tasks this applies to — bots match on these words."
          className={textareaClass}
        />
      </div>
      <div className="grid gap-1.5">
        <div className="flex items-center justify-between">
          <Label htmlFor="skill-steps">Steps</Label>
          <span className="text-[11px] text-muted-foreground">
            {steps.length}/{SKILL_STEPS_MAX}
          </span>
        </div>
        <textarea
          id="skill-steps"
          rows={8}
          value={steps}
          maxLength={SKILL_STEPS_MAX}
          onChange={(e) => setSteps(e.target.value)}
          placeholder={"1. Collect the receipts…\n2. File them in the finance sheet…"}
          className={`${textareaClass} min-h-32 font-mono text-xs`}
        />
      </div>
      <DialogFooter>
        <Button type="button" variant="outline" onClick={onDone}>
          Cancel
        </Button>
        <Button type="submit" disabled={!canSave || saving}>
          {saving ? "Saving…" : "Save"}
        </Button>
      </DialogFooter>
    </form>
  );
}

/** Create or edit a skill: name, when to use it, and the steps. */
export function SkillFormDialog({ open, onOpenChange, skill }: Props) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{skill ? "Edit skill" : "New skill"}</DialogTitle>
          <DialogDescription>
            Written know-how your bots follow when a task matches. Type / in a message to use one directly.
          </DialogDescription>
        </DialogHeader>
        {/* Keyed so each open starts from the right skill's values. */}
        <SkillForm key={skill?.id ?? "new"} skill={skill} onDone={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  );
}
