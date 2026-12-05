import { useEffect, useMemo, useRef, useState } from "react";
import { useNavigate } from "react-router";
import { useTheme } from "next-themes";
import {
  BookMarked,
  Download,
  FileText,
  FileUp,
  Gauge,
  MessageSquare,
  Moon,
  Plus,
  Search,
  Settings,
  Share2,
  SlidersHorizontal,
  Sparkles,
  Sun,
  Wrench,
  type LucideIcon,
} from "lucide-react";
import { toast } from "sonner";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { ScrollArea } from "@/components/ui/scroll-area";
import { ApiError, apiFetch } from "@/lib/api";
import { cleanConversationTitle, isFileTitle } from "@/lib/utils";
import type { Conversation, MessageSearchHit } from "@/lib/types";
import { HighlightedSnippet } from "./SearchSnippet";
import { useMessageSearch } from "./useMessageSearch";

interface Props {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  conversations: Conversation[] | undefined;
  activeConversation: Conversation | undefined;
  onNewChat: () => void;
  onExport: () => void;
  onExportJson?: () => void;
  onExportPdf?: () => void;
  onShare: () => void;
  onOpenSettings: () => void;
  onOpenShortcuts: () => void;
  onOpenPromptLibrary: () => void;
  semanticAvailable?: boolean;
}

interface PaletteItem {
  id: string;
  category: "Actions" | "Navigation" | "Conversations" | "Messages";
  title: string;
  subtitle?: string;
  snippet?: string;
  icon: LucideIcon;
  run: () => void;
}

export function CommandPalette({
  open,
  onOpenChange,
  conversations,
  activeConversation,
  onNewChat,
  onExport,
  onExportJson,
  onExportPdf,
  onShare,
  onOpenSettings,
  onOpenShortcuts,
  onOpenPromptLibrary,
  semanticAvailable = false,
}: Props) {
  const [query, setQuery] = useState("");
  const [semantic, setSemantic] = useState(false);
  const [selectedIndex, setSelectedIndex] = useState(0);
  const navigate = useNavigate();
  const { theme, setTheme } = useTheme();
  const inputRef = useRef<HTMLInputElement>(null);
  const { data: searchData, isFetching: searching } = useMessageSearch(query, open, semantic);

  // Jumping to an off-path hit activates its branch first; the conversation
  // page then scrolls to `?m=`. Activation failures (run active, bot scope,
  // already on the active path) fall through to navigation, where the jump
  // effect retries or simply scrolls if the row is present.
  async function openMessageHit(hit: MessageSearchHit) {
    try {
      await apiFetch<void>(
        `/api/conversations/${hit.conversationId}/messages/${hit.messageId}/activate`,
        { method: "POST" },
      );
    } catch (err) {
      if (!(err instanceof ApiError)) {
        toast.error("Could not open the search result");
      }
    }
    onOpenChange(false);
    navigate(`/chat/${hit.conversationId}?m=${hit.messageId}`);
  }

  const messageItems: PaletteItem[] = (searchData?.hits ?? []).map((hit) => ({
    id: `hit-${hit.conversationId}-${hit.messageId}`,
    category: "Messages",
    title: hit.title || "Untitled conversation",
    subtitle: hit.role === "user" ? "You" : "Assistant",
    snippet: hit.snippet,
    icon: MessageSquare,
    run: () => void openMessageHit(hit),
  }));

  const items = useMemo<PaletteItem[]>(() => {
    const list: PaletteItem[] = [
      {
        id: "new-chat",
        category: "Actions",
        title: "New chat",
        icon: Plus,
        run: onNewChat,
      },
      {
        id: "toggle-theme",
        category: "Actions",
        title: `Toggle theme (currently ${theme ?? "system"})`,
        icon: theme === "dark" ? Sun : Moon,
        run: () => setTheme(theme === "dark" ? "light" : "dark"),
      },
    ];

    if (activeConversation) {
      list.push(
        {
          id: "export-chat",
          category: "Actions",
          title: "Export conversation as Markdown",
          icon: Download,
          run: onExport,
        },
        ...(onExportJson
          ? [{ id: "export-chat-json", category: "Actions" as const, title: "Export conversation as JSON", icon: Download, run: onExportJson }]
          : []),
        ...(onExportPdf
          ? [{ id: "export-chat-pdf", category: "Actions" as const, title: "Export conversation as PDF (print)", icon: Download, run: onExportPdf }]
          : []),
        {
          id: "share-chat",
          category: "Actions",
          title: "Share conversation link",
          icon: Share2,
          run: onShare,
        },
        {
          id: "chat-settings",
          category: "Actions",
          title: "Conversation settings (model & prompt)",
          icon: SlidersHorizontal,
          run: onOpenSettings,
        },
      );
    }

    list.push(
      {
        id: "nav-prompts",
        category: "Navigation",
        title: "Prompt library",
        icon: BookMarked,
        run: onOpenPromptLibrary,
      },
      {
        id: "nav-documents",
        category: "Navigation",
        title: "Documents library",
        icon: FileUp,
        run: () => navigate("/documents"),
      },
      {
        id: "nav-skills",
        category: "Navigation",
        title: "Skills library",
        icon: Sparkles,
        run: () => navigate("/skills"),
      },
      {
        id: "nav-tools",
        category: "Navigation",
        title: "Custom HTTP tools",
        icon: Wrench,
        run: () => navigate("/tools"),
      },
      {
        id: "nav-usage",
        category: "Navigation",
        title: "Token usage & costs",
        icon: Gauge,
        run: () => navigate("/usage"),
      },
      {
        id: "nav-preferences",
        category: "Navigation",
        title: "Preferences (custom instructions)",
        icon: Settings,
        run: () => navigate("/preferences"),
      },
    );

    if (conversations && conversations.length > 0) {
      for (const c of conversations.slice(0, 15)) {
        list.push({
          id: `conv-${c.id}`,
          category: "Conversations",
          title: cleanConversationTitle(c.title),
          subtitle: c.model || undefined,
          icon: isFileTitle(c.title) ? FileText : MessageSquare,
          run: () => navigate(`/chat/${c.id}`),
        });
      }
    }

    list.push({
      id: "open-shortcuts",
      category: "Navigation",
      title: "Keyboard shortcuts",
      icon: Search,
      run: onOpenShortcuts,
    });

    const q = query.trim().toLowerCase();
    if (!q) return list;
    const local = list.filter(
      (item) =>
        item.title.toLowerCase().includes(q) ||
        item.category.toLowerCase().includes(q) ||
        (item.subtitle && item.subtitle.toLowerCase().includes(q)),
    );
    return [...messageItems, ...local];
  }, [
    activeConversation,
    messageItems,
    conversations,
    navigate,
    onExport,
    onExportJson,
    onExportPdf,
    onNewChat,
    onOpenPromptLibrary,
    onOpenSettings,
    onOpenShortcuts,
    onShare,
    query,
    setTheme,
    theme,
  ]);

  const activeIndex = items.length === 0 ? 0 : Math.min(selectedIndex, items.length - 1);

  function handleKeyDown(e: React.KeyboardEvent) {
    if (e.key === "ArrowDown") {
      e.preventDefault();
      setSelectedIndex((prev) => (items.length === 0 ? 0 : (prev + 1) % items.length));
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      setSelectedIndex((prev) => (items.length === 0 ? 0 : (prev - 1 + items.length) % items.length));
    } else if (e.key === "Enter") {
      e.preventDefault();
      if (items[activeIndex]) {
        onOpenChange(false);
        items[activeIndex].run();
      }
    }
  }

  useEffect(() => {
    if (!semanticAvailable) setSemantic(false);
  }, [semanticAvailable]);

  function handleOpenChange(nextOpen: boolean) {
    if (!nextOpen) {
      setQuery("");
      setSemantic(false);
      setSelectedIndex(0);
    }
    onOpenChange(nextOpen);
  }

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent showCloseButton={false} className="overflow-hidden p-0 sm:max-w-lg">
        <div className="flex items-center border-b px-3">
          <Search className="mr-2 size-4 shrink-0 text-muted-foreground" />
          <input
            ref={inputRef}
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
              setSelectedIndex(0);
            }}
            onKeyDown={handleKeyDown}
            placeholder="Type a command, or search chats and messages…"
            role="combobox"
            aria-expanded="true"
            aria-controls="command-palette-list"
            aria-autocomplete="list"
            aria-activedescendant={items.length > 0 ? `command-palette-item-${activeIndex}` : undefined}
            aria-label="Command palette input"
            className="h-12 w-full bg-transparent text-sm outline-none placeholder:text-muted-foreground"
            autoFocus
          />
          {semanticAvailable && (
            <label className="ml-2 flex shrink-0 items-center gap-1 text-[11px] text-muted-foreground">
              <input
                type="checkbox"
                checked={semantic}
                onChange={(e) => setSemantic(e.target.checked)}
                aria-label="Semantic message rerank"
                title="Reranks keyword matches (top candidates) by embedding similarity; it does not find messages lacking the keywords."
              />
              Semantic rerank
            </label>
          )}
        </div>
        {searching && query.trim().length >= 2 && (
          <p role="status" className="border-b px-4 py-1.5 text-[11px] text-muted-foreground">
            {semantic ? "Reranking keyword matches…" : "Searching messages…"}
          </p>
        )}
        {semantic && !searching && searchData?.semantic === false && query.trim().length >= 2 && (
          <p role="status" className="border-b px-4 py-1.5 text-[11px] text-muted-foreground">
            Semantic rerank unavailable; showing keyword order.
          </p>
        )}
        <ScrollArea className="max-h-80">
          <div className="p-2">
            {items.length === 0 ? (
              <p role="status" className="p-4 text-center text-sm text-muted-foreground">No commands found.</p>
            ) : (
              <div className="space-y-1" role="listbox" id="command-palette-list" aria-label="Results">
                {items.map((item, idx) => {
                  const Icon = item.icon;
                  const isSelected = idx === activeIndex;
                  return (
                    <button
                      key={item.id}
                      id={`command-palette-item-${idx}`}
                      type="button"
                      role="option"
                      aria-selected={isSelected}
                      tabIndex={-1}
                      onClick={() => {
                        onOpenChange(false);
                        item.run();
                      }}
                      onMouseEnter={() => setSelectedIndex(idx)}
                      className={`flex w-full items-center gap-3 rounded-lg px-3 py-2 text-left text-sm transition-colors ${
                        isSelected
                          ? "bg-accent text-accent-foreground"
                          : "text-foreground hover:bg-accent/50"
                      }`}
                    >
                      <Icon className="size-4 shrink-0 text-muted-foreground" />
                      <span className="min-w-0 flex-1">
                        <span className="block truncate">{item.title}</span>
                        {item.snippet && (
                          <span className="block truncate text-xs text-muted-foreground">
                            <HighlightedSnippet snippet={item.snippet} />
                          </span>
                        )}
                      </span>
                      {item.subtitle && (
                        <span className="shrink-0 text-xs text-muted-foreground">
                          {item.subtitle}
                        </span>
                      )}
                    </button>
                  );
                })}
              </div>
            )}
          </div>
        </ScrollArea>
      </DialogContent>
    </Dialog>
  );
}
