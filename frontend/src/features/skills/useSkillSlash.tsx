import { useState, type KeyboardEvent, type RefObject } from "react";
import type { Skill } from "@/lib/types";
import { SkillMenu } from "./SkillMenu";
import { useSkills } from "./useSkills";

const SLASH_RE = /(^|\s)\/([A-Za-z0-9_-]*)$/;

/** The "/query" token ending at the caret, when "/" starts the text or follows
 *  whitespace (so paths like src/app never open the picker). */
export function slashTrigger(text: string, cursor: number): { query: string; start: number } | null {
  const m = text.slice(0, cursor).match(SLASH_RE);
  if (!m) return null;
  return { query: m[2], start: cursor - m[2].length - 1 };
}

/** Enabled skills whose name starts with, or contains, the query. */
export function filterSkills(skills: Skill[], query: string): Skill[] {
  const q = query.toLowerCase();
  const enabled = skills.filter((s) => s.enabled);
  if (!q) return enabled;
  const starts = enabled.filter((s) => s.name.toLowerCase().startsWith(q));
  const contains = enabled.filter((s) => !s.name.toLowerCase().startsWith(q) && s.name.toLowerCase().includes(q));
  return [...starts, ...contains];
}

interface Options {
  value: string;
  setValue: (next: string) => void;
  textareaRef: RefObject<HTMLTextAreaElement | null>;
}

/** Composer "/" skill picker: wire `onChange` after the text state updates,
 *  call `onKeyDown` first in the textarea's key handler (true = handled),
 *  and render `menu` beside the textarea. Choosing a skill replaces the
 *  "/query" token with "/skill-name " — the reference the backend injects. */
export function useSkillSlash({ value, setValue, textareaRef }: Options) {
  const [trigger, setTrigger] = useState<{ query: string; start: number } | null>(null);
  const [index, setIndex] = useState(0);
  const { data, isLoading } = useSkills(trigger !== null);
  const all = data?.skills ?? [];
  const matches = trigger ? filterSkills(all, trigger.query) : [];
  const libraryEmpty = !isLoading && !all.some((s) => s.enabled);
  // A filter with no hits stays out of the way: "/usr/bin" is just text.
  const open = trigger !== null && (matches.length > 0 || isLoading || (libraryEmpty && trigger.query === ""));

  function onChange(next: string, cursor: number) {
    const t = slashTrigger(next, cursor);
    setTrigger(t);
    setIndex(0);
  }

  function select(skill: Skill) {
    if (!trigger) return;
    const el = textareaRef.current;
    const cursor = el?.selectionStart ?? value.length;
    const next = `${value.slice(0, trigger.start)}/${skill.name} ${value.slice(cursor)}`;
    const pos = trigger.start + skill.name.length + 2;
    setValue(next);
    setTrigger(null);
    setTimeout(() => {
      textareaRef.current?.focus();
      textareaRef.current?.setSelectionRange(pos, pos);
    }, 0);
  }

  function onKeyDown(e: KeyboardEvent<HTMLTextAreaElement>): boolean {
    if (!open) return false;
    if (e.key === "Escape") {
      e.preventDefault();
      setTrigger(null);
      return true;
    }
    if (matches.length === 0) return false;
    if (e.key === "ArrowDown") {
      e.preventDefault();
      setIndex((i) => (i + 1) % matches.length);
      return true;
    }
    if (e.key === "ArrowUp") {
      e.preventDefault();
      setIndex((i) => (i - 1 + matches.length) % matches.length);
      return true;
    }
    if (e.key === "Enter" || e.key === "Tab") {
      e.preventDefault();
      select(matches[Math.min(index, matches.length - 1)]);
      return true;
    }
    return false;
  }

  const menu = open ? (
    <SkillMenu
      skills={matches}
      selectedIndex={index}
      loading={isLoading}
      libraryEmpty={libraryEmpty}
      onSelect={select}
      onHoverIndex={setIndex}
      onClose={() => setTrigger(null)}
    />
  ) : null;

  return { menu, onChange, onKeyDown, open };
}
