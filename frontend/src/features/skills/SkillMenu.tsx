import { useEffect, useRef } from "react";
import { Link } from "react-router";
import { Sparkles } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/utils";
import type { Skill } from "@/lib/types";

export interface SkillMenuProps {
  skills: Skill[];
  selectedIndex: number;
  loading?: boolean;
  /** True when the user has no enabled skills at all (vs. a filter with no hits). */
  libraryEmpty?: boolean;
  onSelect: (skill: Skill) => void;
  onHoverIndex?: (index: number) => void;
  onClose: () => void;
  className?: string;
}

const shell =
  "absolute bottom-full left-0 z-50 mb-2 rounded-2xl border border-border/80 bg-popover/95 shadow-2xl backdrop-blur-md";

/** Composer popup listing skills for the "/" picker. */
export function SkillMenu({
  skills,
  selectedIndex,
  loading,
  libraryEmpty,
  onSelect,
  onHoverIndex,
  onClose,
  className,
}: SkillMenuProps) {
  const listRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const active = listRef.current?.children[selectedIndex] as HTMLElement | undefined;
    if (active && typeof active.scrollIntoView === "function") active.scrollIntoView({ block: "nearest" });
  }, [selectedIndex]);

  if (skills.length === 0) {
    return (
      <div className={cn(shell, "w-72 p-3 text-xs", className)} role="status">
        <p className="text-center text-muted-foreground">
          {loading ? (
            "Loading skills…"
          ) : libraryEmpty ? (
            <>
              No skills yet.{" "}
              <Link to="/skills" className="text-primary underline underline-offset-2">
                Create one
              </Link>
            </>
          ) : (
            "No skills match"
          )}
        </p>
      </div>
    );
  }

  return (
    <div
      role="listbox"
      aria-label="Skills"
      className={cn(shell, "w-80 p-1.5 animate-in fade-in slide-in-from-bottom-2 duration-150 sm:w-96", className)}
    >
      <div className="flex items-center justify-between border-b border-border/40 px-2.5 py-1.5 text-[11px] font-semibold text-muted-foreground">
        <span>Skills</span>
        <span>Type to filter</span>
      </div>
      <div ref={listRef} className="max-h-64 space-y-0.5 overflow-y-auto py-1">
        {skills.map((skill, idx) => (
          <button
            key={skill.id}
            type="button"
            role="option"
            aria-selected={idx === selectedIndex}
            onMouseEnter={() => onHoverIndex?.(idx)}
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => onSelect(skill)}
            className={cn(
              "flex w-full items-start gap-2.5 rounded-xl px-2.5 py-2 text-left text-xs transition-colors",
              idx === selectedIndex ? "bg-accent text-accent-foreground shadow-2xs" : "text-foreground hover:bg-muted/50",
            )}
          >
            <div className="mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-lg border border-border/60 bg-muted/40">
              <Sparkles className="size-3.5 text-primary" />
            </div>
            <div className="min-w-0 flex-1">
              <span className="font-mono text-[11px] font-semibold text-foreground">/{skill.name}</span>
              <p className="truncate text-[11px] text-muted-foreground">{skill.description}</p>
            </div>
            {skill.source === "bot" && (
              <Badge variant="secondary" className="shrink-0 self-center px-1.5 py-0 text-[10px] font-normal text-muted-foreground">
                Bot
              </Badge>
            )}
          </button>
        ))}
      </div>
      <div className="flex items-center justify-between border-t border-border/40 px-2.5 py-1 text-[10px] text-muted-foreground">
        <span>↑↓ navigate</span>
        <span>↵ select</span>
        <button type="button" onClick={onClose} className="underline underline-offset-2 hover:text-foreground">
          esc dismiss
        </button>
      </div>
    </div>
  );
}
