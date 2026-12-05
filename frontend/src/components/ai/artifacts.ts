import { createContext, useCallback, useContext, useMemo, useState } from "react";
import type { ArtifactKind } from "@/lib/export";
import type { ReadAloud } from "@/features/voice/useReadAloud";

export interface ArtifactInfo {
  kind: ArtifactKind;
  defaultTab: "code" | "preview";
}

// `document` is the explicit canvas fence and opens rendered. Plain markdown
// and csv fences are just as editable and exportable but open as code, since
// they are often shown as syntax examples rather than as deliverables.
const ARTIFACT_LANGS: Record<string, ArtifactInfo> = {
  document: { kind: "document", defaultTab: "preview" },
  markdown: { kind: "document", defaultTab: "code" },
  md: { kind: "document", defaultTab: "code" },
  csv: { kind: "csv", defaultTab: "code" },
  html: { kind: "html", defaultTab: "preview" },
  svg: { kind: "svg", defaultTab: "preview" },
  mermaid: { kind: "mermaid", defaultTab: "preview" },
};

export function artifactInfo(language: string): ArtifactInfo | null {
  return ARTIFACT_LANGS[language] ?? null;
}

export interface IterateRequest {
  language: string;
  content: string;
  edited: boolean;
}

export interface ArtifactActions {
  onIterate?: (req: IterateRequest) => void;
  /** Read-aloud engine of the surrounding page; document artifacts get a Listen button. */
  reader?: ReadAloud;
}

export const ArtifactActionsContext = createContext<ArtifactActions>({});

export function useArtifactActions(): ArtifactActions {
  return useContext(ArtifactActionsContext);
}

export function buildIteratePrompt({ language, content: raw, edited }: IterateRequest): string {
  const content = raw.replace(/\n+$/, "");
  const fence = language === "md" || language === "markdown" ? "document" : language;
  const lead = edited ? "Here is my current version of the artifact (I edited it)." : "Here is the current artifact.";
  const marks = "`".repeat(Math.max(3, longestBacktickRun(content) + 1));
  return `${lead} Revise it as follows, and reply with the complete updated artifact in a single \`${fence}\` code block:\n\n${marks}${fence}\n${content}\n${marks}\n\nChanges: `;
}

function longestBacktickRun(s: string): number {
  let max = 0;
  for (const m of s.matchAll(/`+/g)) max = Math.max(max, m[0].length);
  return max;
}

const DRAFT_PREFIX = "herbie:artifact-draft:";

function hash(s: string): string {
  let h = 0x811c9dc5;
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i);
    h = Math.imul(h, 0x01000193);
  }
  return `${(h >>> 0).toString(36)}-${s.length}`;
}

function readDraft(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

function writeDraft(key: string, value: string | null) {
  try {
    if (value === null) localStorage.removeItem(key);
    else localStorage.setItem(key, value);
  } catch {
    // Storage unavailable or full: edits stay in memory for this session.
  }
}

// useArtifactDraft keeps the user's edits to a generated artifact. Edits live
// in this browser only, keyed by the generated content, so they survive
// reloads but never alter the stored message.
export function useArtifactDraft(original: string, enabled: boolean) {
  const key = enabled ? DRAFT_PREFIX + hash(original) : null;
  const stored = useMemo(() => (key ? readDraft(key) : null), [key]);
  const [local, setLocal] = useState<{ key: string; value: string | null } | null>(null);
  const edited = key && local?.key === key ? local.value : stored;

  const save = useCallback(
    (value: string) => {
      if (!key) return;
      const next = value === original ? null : value;
      setLocal({ key, value: next });
      writeDraft(key, next);
    },
    [key, original],
  );

  const revert = useCallback(() => {
    if (!key) return;
    setLocal({ key, value: null });
    writeDraft(key, null);
  }, [key]);

  return { edited, save, revert };
}
