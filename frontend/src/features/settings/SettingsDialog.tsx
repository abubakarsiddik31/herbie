import React, { useState, useEffect } from "react";
import { Link } from "react-router";
import { useTheme } from "next-themes";
import { toast } from "sonner";
import {
  Brain,
  Calendar,
  CheckCircle2,
  FileText,
  Gauge,
  GitBranch,
  Globe,
  Laptop,
  Loader2,
  MessageSquare,
  Moon,
  Plug,
  Plus,
  Power,
  Settings,
  ShieldCheck,
  Sun,
  Terminal,
  Trash2,
  User,
  Wrench,
  X,
} from "lucide-react";
import { ApiError, apiFetch } from "@/lib/api";
import { cn } from "@/lib/utils";
import { useAuth } from "@/stores/auth";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { useProfile, useUpdateProfile } from "@/features/profile/useProfile";
import {
  useMemories,
  useCreateMemory,
  useDeleteMemory,
  useClearMemories,
} from "@/features/memories/useMemories";
import { useTools, useUpdateTool } from "@/features/tools/useTools";
import { useDocuments } from "@/features/documents/useDocuments";
import { useToolOAuthProviders, useWorkflows } from "@/features/workflows/useWorkflows";
import { useMCPServers } from "@/features/mcp/useMCPServers";
import { useLinkCatalogApp, useUnlinkCatalogApp } from "@/features/mcp/useMCPCatalog";
import { useSessions, useRevokeSession, useRevokeAllSessions } from "@/features/account/useSessions";
import { useExportAccount, useDeleteAccount } from "@/features/account/useAccount";
import { useImportConversations } from "@/features/chat/useImport";
import { OAuthPopupDialog } from "@/features/workflows/OAuthPopupDialog";

export const MAX_INSTRUCTIONS_CHARS = 4000;
export const MAX_MEMORY_CHARS = 1000;

export type SettingsTab = "general" | "personalization" | "tools" | "documents" | "account";

interface Props {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  defaultTab?: SettingsTab;
}

export function SettingsDialog({ open, onOpenChange, defaultTab = "general" }: Props) {
  const [activeTab, setActiveTab] = useState<SettingsTab>(defaultTab);
  const { theme, setTheme } = useTheme();
  const user = useAuth((s) => s.user);
  const { data: sessions, isLoading: sessionsLoading } = useSessions();
  const revokeSession = useRevokeSession();
  const revokeAllSessions = useRevokeAllSessions();
  const exportAccount = useExportAccount();
  const importConversations = useImportConversations();
  const deleteAccount = useDeleteAccount();
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [deletePassword, setDeletePassword] = useState("");
  const [deleteConfirm, setDeleteConfirm] = useState("");

  async function handleLogout() {
    try {
      await apiFetch("/api/auth/logout", { method: "POST" });
    } catch { /* clearing local state regardless */ }
    useAuth.getState().clear();
    window.location.href = "/login";
  }

  // Profile / Custom instructions
  const { data: profileData, isLoading: profileLoading } = useProfile();
  const updateProfile = useUpdateProfile();
  const [instructionsDraft, setInstructionsDraft] = useState<string | null>(null);

  // Memories
  const { data: memories, isLoading: memoriesLoading } = useMemories();
  const createMemory = useCreateMemory();
  const deleteMemory = useDeleteMemory();
  const clearMemories = useClearMemories();
  const [newMemory, setNewMemory] = useState("");

  // Tools, Apps, Workflows & MCP
  const { data: tools } = useTools();
  const updateTool = useUpdateTool();
  const { data: oauthProviders } = useToolOAuthProviders();
  const { data: workflows } = useWorkflows();
  const { data: mcpServers } = useMCPServers();
  const { data: docs } = useDocuments();
  const linkCatalogApp = useLinkCatalogApp();
  const unlinkCatalogApp = useUnlinkCatalogApp();
  const [oauthPopupOpen, setOauthPopupOpen] = useState(false);
  const [oauthPopupProvider, setOauthPopupProvider] = useState<string>("google_calendar");

  function openOAuthPopup(providerId: string) {
    setOauthPopupProvider(providerId);
    setOauthPopupOpen(true);
  }

  useEffect(() => {
    if (open) {
      setActiveTab(defaultTab);
      setInstructionsDraft(null);
    }
  }, [open, defaultTab]);

  const currentInstructions =
    instructionsDraft !== null ? instructionsDraft : (profileData?.defaultInstructions ?? "");
  const dirtyInstructions =
    instructionsDraft !== null &&
    profileData !== undefined &&
    instructionsDraft !== profileData.defaultInstructions;
  const instructionsTooLong = currentInstructions.length > MAX_INSTRUCTIONS_CHARS;

  function saveInstructions() {
    if (instructionsDraft === null) return;
    updateProfile.mutate(instructionsDraft, {
      onSuccess: () => toast.success("Custom instructions saved"),
      onError: (err) =>
        toast.error(err instanceof ApiError ? err.message : "Failed to save preferences"),
    });
  }

  function handleAddMemory(e: React.FormEvent) {
    e.preventDefault();
    const trimmed = newMemory.trim();
    if (!trimmed) return;
    if (trimmed.length > MAX_MEMORY_CHARS) {
      toast.error(`Memory cannot exceed ${MAX_MEMORY_CHARS} characters`);
      return;
    }
    createMemory.mutate(trimmed, {
      onSuccess: () => {
        setNewMemory("");
        toast.success("Memory saved");
      },
      onError: (err) =>
        toast.error(err instanceof ApiError ? err.message : "Failed to save memory"),
    });
  }

  const tabs: Array<{ id: SettingsTab; label: string; icon: React.ComponentType<{ className?: string }> }> = [
    { id: "general", label: "General", icon: Settings },
    { id: "personalization", label: "Personalization", icon: Brain },
    { id: "tools", label: "Tools", icon: Wrench },
    { id: "documents", label: "Documents", icon: FileText },
    { id: "account", label: "Account", icon: User },
  ];

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent showCloseButton={false} className="sm:max-w-3xl md:max-w-4xl p-0 overflow-hidden rounded-2xl gap-0">
        <div className="flex items-center justify-between border-b px-5 py-3.5">
          <DialogTitle className="text-base font-semibold tracking-tight">Settings</DialogTitle>
          <Button
            variant="ghost"
            size="icon-xs"
            onClick={() => onOpenChange(false)}
            className="rounded-full text-muted-foreground hover:text-foreground"
          >
            <X className="size-4" />
          </Button>
        </div>

        <div className="flex flex-col md:flex-row min-h-[460px] max-h-[85vh]">
          {/* Tabs Sidebar */}
          <nav className="flex md:flex-col border-b md:border-b-0 md:border-r border-border p-2 gap-1 md:w-48 shrink-0 overflow-x-auto bg-muted/20">
            {tabs.map((tab) => {
              const Icon = tab.icon;
              const isActive = activeTab === tab.id;
              return (
                <button
                  key={tab.id}
                  type="button"
                  onClick={() => setActiveTab(tab.id)}
                  className={cn(
                    "flex items-center gap-2.5 rounded-lg px-3 py-2 text-xs font-medium transition-colors text-left shrink-0",
                    isActive
                      ? "bg-accent text-accent-foreground shadow-xs font-semibold"
                      : "text-muted-foreground hover:bg-accent/50 hover:text-foreground"
                  )}
                >
                  <Icon className="size-4 shrink-0" />
                  <span>{tab.label}</span>
                </button>
              );
            })}
          </nav>

          {/* Tab Content Area */}
          <div className="flex-1 min-w-0 overflow-y-auto p-5">
            {activeTab === "general" && (
              <div className="space-y-6">
                <div>
                  <h3 className="text-sm font-semibold text-foreground">Theme</h3>
                  <p className="text-xs text-muted-foreground mt-0.5">
                    Customize the interface appearance across devices.
                  </p>
                  <div className="mt-3 grid grid-cols-3 gap-2">
                    {[
                      { id: "light", label: "Light", icon: Sun },
                      { id: "dark", label: "Dark", icon: Moon },
                      { id: "system", label: "System", icon: Laptop },
                    ].map((mode) => {
                      const Icon = mode.icon;
                      const isSelected = theme === mode.id;
                      return (
                        <button
                          key={mode.id}
                          type="button"
                          onClick={() => setTheme(mode.id)}
                          className={cn(
                            "flex flex-col items-center gap-2 rounded-xl border p-3 text-xs font-medium transition-all",
                            isSelected
                              ? "border-primary bg-primary/5 text-primary shadow-xs ring-1 ring-primary"
                              : "border-border/60 hover:bg-accent/50 text-muted-foreground"
                          )}
                        >
                          <Icon className="size-4" />
                          <span>{mode.label}</span>
                        </button>
                      );
                    })}
                  </div>
                </div>

                <div className="border-t pt-4">
                  <h3 className="text-sm font-semibold text-foreground">Keyboard Shortcuts</h3>
                  <p className="text-xs text-muted-foreground mt-0.5">
                    Press <kbd className="font-mono bg-muted px-1.5 py-0.5 rounded text-[11px]">?</kbd> anywhere to view full cheat sheet.
                  </p>
                  <div className="mt-3 space-y-1.5 text-xs">
                    <div className="flex justify-between py-1 border-b border-border/40">
                      <span className="text-muted-foreground">Open Command Palette</span>
                      <kbd className="font-mono bg-muted px-1.5 py-0.5 rounded text-[11px]">⌘K / Ctrl+K</kbd>
                    </div>
                    <div className="flex justify-between py-1 border-b border-border/40">
                      <span className="text-muted-foreground">New Chat</span>
                      <kbd className="font-mono bg-muted px-1.5 py-0.5 rounded text-[11px]">⌘Shift+O</kbd>
                    </div>
                    <div className="flex justify-between py-1">
                      <span className="text-muted-foreground">Toggle Sidebar</span>
                      <kbd className="font-mono bg-muted px-1.5 py-0.5 rounded text-[11px]">⌘B / Ctrl+B</kbd>
                    </div>
                  </div>
                </div>
              </div>
            )}

            {activeTab === "personalization" && (
              <div className="space-y-6">
                {/* Custom Instructions */}
                <div>
                  <div className="flex items-center justify-between">
                    <div>
                      <h3 className="text-sm font-semibold text-foreground">Custom instructions</h3>
                      <p className="text-xs text-muted-foreground mt-0.5">
                        What would you like Herbie to know about you to provide better responses?
                      </p>
                    </div>
                  </div>

                  {profileLoading ? (
                    <Skeleton className="mt-3 h-28 w-full rounded-xl" />
                  ) : (
                    <div className="mt-3 space-y-2">
                      <textarea
                        aria-label="Custom instructions"
                        value={currentInstructions}
                        onChange={(e) => setInstructionsDraft(e.target.value)}
                        placeholder="e.g. I prefer concise code answers with TypeScript and modern standards..."
                        rows={4}
                        className={cn(
                          "w-full rounded-xl border border-input bg-transparent p-3 text-xs outline-none transition-colors",
                          "focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40",
                          instructionsTooLong && "border-destructive focus-visible:border-destructive"
                        )}
                      />
                      <div className="flex items-center justify-between">
                        <span
                          className={cn(
                            "text-[11px]",
                            instructionsTooLong ? "text-destructive font-medium" : "text-muted-foreground"
                          )}
                        >
                          {currentInstructions.length} / {MAX_INSTRUCTIONS_CHARS}
                        </span>
                        <Button
                          size="sm"
                          disabled={!dirtyInstructions || instructionsTooLong || updateProfile.isPending}
                          onClick={saveInstructions}
                        >
                          {updateProfile.isPending ? "Saving…" : "Save instructions"}
                        </Button>
                      </div>
                    </div>
                  )}
                </div>

                {/* Cross-chat Memories */}
                <div className="border-t pt-4">
                  <div className="flex items-center justify-between">
                    <div>
                      <div className="flex items-center gap-1.5">
                        <Brain className="size-4 text-primary" />
                        <h3 className="text-sm font-semibold text-foreground">Saved memories</h3>
                      </div>
                      <p className="text-xs text-muted-foreground mt-0.5">
                        Details Herbie has remembered across your conversations.
                      </p>
                    </div>
                    {memories && memories.length > 0 && (
                      <Button
                        variant="ghost"
                        size="xs"
                        className="text-destructive hover:text-destructive text-xs"
                        disabled={clearMemories.isPending}
                        onClick={() => {
                          if (confirm("Clear all remembered memories?")) {
                            clearMemories.mutate(undefined, {
                              onSuccess: () => toast.success("Memories cleared"),
                            });
                          }
                        }}
                      >
                        Clear all
                      </Button>
                    )}
                  </div>

                  <form onSubmit={handleAddMemory} className="mt-3 flex gap-2">
                    <input
                      aria-label="New memory"
                      value={newMemory}
                      onChange={(e) => setNewMemory(e.target.value)}
                      placeholder="Add something for Herbie to remember…"
                      className="flex-1 rounded-lg border border-input bg-transparent px-3 py-1.5 text-xs outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/40"
                    />
                    <Button
                      type="submit"
                      size="sm"
                      disabled={!newMemory.trim() || createMemory.isPending}
                    >
                      <Plus className="size-3.5" /> Add
                    </Button>
                  </form>

                  <div className="mt-3 max-h-44 space-y-1.5 overflow-y-auto">
                    {memoriesLoading && <Skeleton className="h-10 w-full rounded-lg" />}
                    {!memoriesLoading && (!memories || memories.length === 0) && (
                      <p className="py-4 text-center text-xs text-muted-foreground">
                        No memories yet. You can tell Herbie to remember things, or add them here.
                      </p>
                    )}
                    {memories?.map((m) => (
                      <div
                        key={m.id}
                        className="group flex items-center justify-between gap-2 rounded-lg border border-border/50 bg-card px-3 py-2 text-xs"
                      >
                        <span className="min-w-0 flex-1 truncate">{m.content}</span>
                        <Button
                          variant="ghost"
                          size="icon-xs"
                          className="opacity-0 group-hover:opacity-100 text-muted-foreground hover:text-destructive"
                          onClick={() => deleteMemory.mutate(m.id)}
                          aria-label={`Delete memory: ${m.content}`}
                        >
                          <Trash2 className="size-3" />
                        </Button>
                      </div>
                    ))}
                  </div>
                </div>
              </div>
            )}

            {activeTab === "tools" && (
              <div className="space-y-5">
                {/* Header & Quick stats */}
                <div className="flex flex-col sm:flex-row sm:items-center justify-between gap-3 pb-3 border-b border-border/60">
                  <div>
                    <h3 className="text-sm font-semibold text-foreground">Tools, Apps & Integrations</h3>
                    <p className="text-xs text-muted-foreground mt-0.5">
                      Services, web APIs, and external protocols Herbie can use autonomously during chat.
                    </p>
                  </div>
                  <div className="flex items-center gap-2 shrink-0">
                    <Button variant="outline" size="sm" asChild onClick={() => onOpenChange(false)}>
                      <Link to="/tools" className="text-xs">Tools Gallery</Link>
                    </Button>
                    <Button variant="outline" size="sm" asChild onClick={() => onOpenChange(false)}>
                      <Link to="/workflows" className="text-xs">Workflows</Link>
                    </Button>
                  </div>
                </div>

                {/* Status overview cards */}
                <div className="grid grid-cols-2 sm:grid-cols-4 gap-2">
                  <div className="rounded-xl border border-border bg-card p-2.5 text-xs shadow-2xs">
                    <span className="text-[11px] text-muted-foreground">HTTP Tools</span>
                    <p className="text-lg font-bold text-foreground mt-0.5">{tools?.length ?? 0}</p>
                    <span className="text-[10px] text-muted-foreground">{tools?.filter(t => t.enabled).length ?? 0} active</span>
                  </div>
                  <div className="rounded-xl border border-border bg-card p-2.5 text-xs shadow-2xs">
                    <span className="text-[11px] text-muted-foreground">Chat Apps</span>
                    <p className="text-lg font-bold text-foreground mt-0.5">
                      {(oauthProviders?.filter(p => p.connected).length ?? 0) + 1}
                    </p>
                    <span className="text-[10px] text-emerald-600 dark:text-emerald-400">OAuth & Built-in</span>
                  </div>
                  <div className="rounded-xl border border-border bg-card p-2.5 text-xs shadow-2xs">
                    <span className="text-[11px] text-muted-foreground">MCP Servers</span>
                    <p className="text-lg font-bold text-foreground mt-0.5">
                      {mcpServers?.filter(s => s.enabled).length ?? 0}
                    </p>
                    <span className="text-[10px] text-muted-foreground">JSON-RPC 2.0</span>
                  </div>
                  <div className="rounded-xl border border-border bg-card p-2.5 text-xs shadow-2xs">
                    <span className="text-[11px] text-muted-foreground">Workflows</span>
                    <p className="text-lg font-bold text-foreground mt-0.5">
                      {workflows?.filter(w => w.exposeAsTool).length ?? 0}
                    </p>
                    <span className="text-[10px] text-muted-foreground">Exposed to Chat</span>
                  </div>
                </div>

                {/* Integrated Apps Section */}
                <div className="space-y-2.5">
                  <div className="flex items-center justify-between">
                    <div>
                      <span className="text-xs font-semibold text-foreground">Integrated Apps & Tools</span>
                      <p className="text-[11px] text-muted-foreground">Manage your connected calendar, developer, and communication apps.</p>
                    </div>
                  </div>

                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                    {/* Google Calendar */}
                    {(() => {
                      const cal = oauthProviders?.find(p => p.id === "google_calendar");
                      const isConnected = !!cal?.connected;
                      const isUnlinking = unlinkCatalogApp.isPending && unlinkCatalogApp.variables === "google_calendar";
                      return (
                        <div className={cn(
                          "flex flex-col justify-between rounded-xl border p-3.5 text-xs shadow-2xs transition-colors min-h-[108px]",
                          isConnected
                            ? "border-emerald-500/30 bg-emerald-500/[0.03] dark:bg-emerald-500/[0.06]"
                            : "border-border/80 bg-card hover:border-border"
                        )}>
                          <div className="flex items-center justify-between gap-2">
                            <div className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-sky-500/10 text-sky-600 dark:text-sky-400">
                              <Calendar className="size-4" />
                            </div>
                            <div className="flex items-center gap-1.5 shrink-0">
                              {isConnected ? (
                                <>
                                  <Badge variant="outline" className="border-emerald-600/30 bg-emerald-600/10 text-emerald-700 dark:text-emerald-400 text-[10px] gap-1 px-1.5 py-0.5 font-medium shrink-0">
                                    <CheckCircle2 className="size-2.5 text-emerald-600 dark:text-emerald-400" />
                                    <span>Connected</span>
                                  </Badge>
                                  <Button
                                    size="xs"
                                    variant="ghost"
                                    type="button"
                                    disabled={isUnlinking}
                                    onClick={() => unlinkCatalogApp.mutate("google_calendar")}
                                    className="h-6 px-1.5 text-[10px] text-muted-foreground hover:text-destructive hover:bg-destructive/10 shrink-0"
                                  >
                                    {isUnlinking ? <Loader2 className="size-2.5 animate-spin" /> : "Disconnect"}
                                  </Button>
                                </>
                              ) : (
                                <Button
                                  size="xs"
                                  type="button"
                                  onClick={() => openOAuthPopup("google_calendar")}
                                  className="h-7 px-3 text-xs font-medium bg-emerald-600 hover:bg-emerald-700 text-white dark:bg-emerald-600 dark:hover:bg-emerald-500 shadow-2xs shrink-0 rounded-lg transition-colors"
                                >
                                  Connect
                                </Button>
                              )}
                            </div>
                          </div>
                          <div className="mt-2.5 min-w-0">
                            <div className="flex items-center gap-1.5 flex-wrap">
                              <span className="font-semibold text-foreground text-xs">Google Calendar</span>
                              <span className="rounded bg-muted/70 px-1 py-0.2 font-mono text-[9px] text-muted-foreground shrink-0">@calendar</span>
                            </div>
                            <p className="text-[11px] text-muted-foreground mt-0.5 leading-normal">
                              {isConnected ? "Connected via OAuth" : "Agenda & event creation"}
                            </p>
                          </div>
                        </div>
                      );
                    })()}

                    {/* GitHub */}
                    {(() => {
                      const gh = oauthProviders?.find(p => p.id === "github");
                      const isConnected = !!gh?.connected;
                      const isUnlinking = unlinkCatalogApp.isPending && unlinkCatalogApp.variables === "github";
                      return (
                        <div className={cn(
                          "flex flex-col justify-between rounded-xl border p-3.5 text-xs shadow-2xs transition-colors min-h-[108px]",
                          isConnected
                            ? "border-emerald-500/30 bg-emerald-500/[0.03] dark:bg-emerald-500/[0.06]"
                            : "border-border/80 bg-card hover:border-border"
                        )}>
                          <div className="flex items-center justify-between gap-2">
                            <div className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-muted text-foreground">
                              <GitBranch className="size-4" />
                            </div>
                            <div className="flex items-center gap-1.5 shrink-0">
                              {isConnected ? (
                                <>
                                  <Badge variant="outline" className="border-emerald-600/30 bg-emerald-600/10 text-emerald-700 dark:text-emerald-400 text-[10px] gap-1 px-1.5 py-0.5 font-medium shrink-0">
                                    <CheckCircle2 className="size-2.5 text-emerald-600 dark:text-emerald-400" />
                                    <span>Connected</span>
                                  </Badge>
                                  <Button
                                    size="xs"
                                    variant="ghost"
                                    type="button"
                                    disabled={isUnlinking}
                                    onClick={() => unlinkCatalogApp.mutate("github")}
                                    className="h-6 px-1.5 text-[10px] text-muted-foreground hover:text-destructive hover:bg-destructive/10 shrink-0"
                                  >
                                    {isUnlinking ? <Loader2 className="size-2.5 animate-spin" /> : "Disconnect"}
                                  </Button>
                                </>
                              ) : (
                                <Button
                                  size="xs"
                                  type="button"
                                  onClick={() => openOAuthPopup("github")}
                                  className="h-7 px-3 text-xs font-medium bg-emerald-600 hover:bg-emerald-700 text-white dark:bg-emerald-600 dark:hover:bg-emerald-500 shadow-2xs shrink-0 rounded-lg transition-colors"
                                >
                                  Connect
                                </Button>
                              )}
                            </div>
                          </div>
                          <div className="mt-2.5 min-w-0">
                            <div className="flex items-center gap-1.5 flex-wrap">
                              <span className="font-semibold text-foreground text-xs">GitHub</span>
                              <span className="rounded bg-muted/70 px-1 py-0.2 font-mono text-[9px] text-muted-foreground shrink-0">@github</span>
                            </div>
                            <p className="text-[11px] text-muted-foreground mt-0.5 leading-normal">
                              {isConnected ? "Connected via OAuth" : "Repos, PRs & issues"}
                            </p>
                          </div>
                        </div>
                      );
                    })()}

                    {/* Slack */}
                    {(() => {
                      const slk = oauthProviders?.find(p => p.id === "slack");
                      const isConnected = !!slk?.connected;
                      const isUnlinking = unlinkCatalogApp.isPending && unlinkCatalogApp.variables === "slack";
                      return (
                        <div className={cn(
                          "flex flex-col justify-between rounded-xl border p-3.5 text-xs shadow-2xs transition-colors min-h-[108px]",
                          isConnected
                            ? "border-emerald-500/30 bg-emerald-500/[0.03] dark:bg-emerald-500/[0.06]"
                            : "border-border/80 bg-card hover:border-border"
                        )}>
                          <div className="flex items-center justify-between gap-2">
                            <div className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-emerald-500/10 text-emerald-600 dark:text-emerald-400">
                              <MessageSquare className="size-4" />
                            </div>
                            <div className="flex items-center gap-1.5 shrink-0">
                              {isConnected ? (
                                <>
                                  <Badge variant="outline" className="border-emerald-600/30 bg-emerald-600/10 text-emerald-700 dark:text-emerald-400 text-[10px] gap-1 px-1.5 py-0.5 font-medium shrink-0">
                                    <CheckCircle2 className="size-2.5 text-emerald-600 dark:text-emerald-400" />
                                    <span>Connected</span>
                                  </Badge>
                                  <Button
                                    size="xs"
                                    variant="ghost"
                                    type="button"
                                    disabled={isUnlinking}
                                    onClick={() => unlinkCatalogApp.mutate("slack")}
                                    className="h-6 px-1.5 text-[10px] text-muted-foreground hover:text-destructive hover:bg-destructive/10 shrink-0"
                                  >
                                    {isUnlinking ? <Loader2 className="size-2.5 animate-spin" /> : "Disconnect"}
                                  </Button>
                                </>
                              ) : (
                                <Button
                                  size="xs"
                                  type="button"
                                  onClick={() => openOAuthPopup("slack")}
                                  className="h-7 px-3 text-xs font-medium bg-emerald-600 hover:bg-emerald-700 text-white dark:bg-emerald-600 dark:hover:bg-emerald-500 shadow-2xs shrink-0 rounded-lg transition-colors"
                                >
                                  Connect
                                </Button>
                              )}
                            </div>
                          </div>
                          <div className="mt-2.5 min-w-0">
                            <div className="flex items-center gap-1.5 flex-wrap">
                              <span className="font-semibold text-foreground text-xs">Slack</span>
                              <span className="rounded bg-muted/70 px-1 py-0.2 font-mono text-[9px] text-muted-foreground shrink-0">@slack</span>
                            </div>
                            <p className="text-[11px] text-muted-foreground mt-0.5 leading-normal">
                              {isConnected ? "Connected via OAuth" : "Channel notifications"}
                            </p>
                          </div>
                        </div>
                      );
                    })()}

                    {/* Web Search */}
                    <div className="flex flex-col justify-between rounded-xl border border-border/80 bg-card p-3.5 text-xs shadow-2xs hover:border-border transition-colors min-h-[108px]">
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-cyan-500/10 text-cyan-600 dark:text-cyan-400">
                          <Globe className="size-4" />
                        </div>
                        <Badge variant="outline" className="border-cyan-600/30 bg-cyan-600/10 text-cyan-700 dark:text-cyan-400 text-[10px] px-2 py-0.5 font-medium shrink-0">
                          Built-in
                        </Badge>
                      </div>
                      <div className="mt-2.5 min-w-0">
                        <div className="flex items-center gap-1.5 flex-wrap">
                          <span className="font-semibold text-foreground text-xs">Web Search</span>
                          <span className="rounded bg-muted/70 px-1 py-0.2 font-mono text-[9px] text-muted-foreground shrink-0">@web</span>
                        </div>
                        <p className="text-[11px] text-muted-foreground mt-0.5 leading-normal">Live public web retrieval</p>
                      </div>
                    </div>

                    {/* Web Reader & Fetch */}
                    {(() => {
                      const isConnected = mcpServers?.some((s) => s.appId === "web_fetch" && s.enabled);
                      const isUnlinking = unlinkCatalogApp.isPending && unlinkCatalogApp.variables === "web_fetch";
                      const isLinking = linkCatalogApp.isPending && linkCatalogApp.variables?.appId === "web_fetch";
                      return (
                        <div className={cn(
                          "flex flex-col justify-between rounded-xl border p-3.5 text-xs shadow-2xs transition-colors min-h-[108px]",
                          isConnected
                            ? "border-emerald-500/30 bg-emerald-500/[0.03] dark:bg-emerald-500/[0.06]"
                            : "border-border/80 bg-card hover:border-border"
                        )}>
                          <div className="flex items-center justify-between gap-2">
                            <div className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-blue-500/10 text-blue-600 dark:text-blue-400">
                              <Globe className="size-4" />
                            </div>
                            <div className="flex items-center gap-1.5 shrink-0">
                              {isConnected ? (
                                <>
                                  <Badge variant="outline" className="border-emerald-600/30 bg-emerald-600/10 text-emerald-700 dark:text-emerald-400 text-[10px] gap-1 px-1.5 py-0.5 font-medium shrink-0">
                                    <CheckCircle2 className="size-2.5 text-emerald-600 dark:text-emerald-400" />
                                    <span>Connected</span>
                                  </Badge>
                                  <Button
                                    size="xs"
                                    variant="ghost"
                                    type="button"
                                    disabled={isUnlinking}
                                    onClick={() => unlinkCatalogApp.mutate("web_fetch")}
                                    className="h-6 px-1.5 text-[10px] text-muted-foreground hover:text-destructive hover:bg-destructive/10 shrink-0"
                                  >
                                    {isUnlinking ? <Loader2 className="size-2.5 animate-spin" /> : "Disconnect"}
                                  </Button>
                                </>
                              ) : (
                                <Button
                                  size="xs"
                                  type="button"
                                  disabled={isLinking}
                                  onClick={() => linkCatalogApp.mutate({ appId: "web_fetch" })}
                                  className="h-7 px-3 text-xs font-medium bg-emerald-600 hover:bg-emerald-700 text-white dark:bg-emerald-600 dark:hover:bg-emerald-500 shadow-2xs shrink-0 rounded-lg transition-colors"
                                >
                                  {isLinking ? <Loader2 className="size-3 animate-spin mr-1" /> : null}
                                  <span>Connect</span>
                                </Button>
                              )}
                            </div>
                          </div>
                          <div className="mt-2.5 min-w-0">
                            <div className="flex items-center gap-1.5 flex-wrap">
                              <span className="font-semibold text-foreground text-xs">Web Reader</span>
                              <span className="rounded bg-muted/70 px-1 py-0.2 font-mono text-[9px] text-muted-foreground shrink-0">@web_fetch</span>
                            </div>
                            <p className="text-[11px] text-muted-foreground mt-0.5 leading-normal">
                              {isConnected ? "Connected via MCP" : "Article text extraction"}
                            </p>
                          </div>
                        </div>
                      );
                    })()}

                    {/* Code Sandbox */}
                    {(() => {
                      const isConnected = mcpServers?.some((s) => s.appId === "code_runner" && s.enabled);
                      const isUnlinking = unlinkCatalogApp.isPending && unlinkCatalogApp.variables === "code_runner";
                      const isLinking = linkCatalogApp.isPending && linkCatalogApp.variables?.appId === "code_runner";
                      return (
                        <div className={cn(
                          "flex flex-col justify-between rounded-xl border p-3.5 text-xs shadow-2xs transition-colors min-h-[108px]",
                          isConnected
                            ? "border-emerald-500/30 bg-emerald-500/[0.03] dark:bg-emerald-500/[0.06]"
                            : "border-border/80 bg-card hover:border-border"
                        )}>
                          <div className="flex items-center justify-between gap-2">
                            <div className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-amber-500/10 text-amber-600 dark:text-amber-400">
                              <Terminal className="size-4" />
                            </div>
                            <div className="flex items-center gap-1.5 shrink-0">
                              {isConnected ? (
                                <>
                                  <Badge variant="outline" className="border-emerald-600/30 bg-emerald-600/10 text-emerald-700 dark:text-emerald-400 text-[10px] gap-1 px-1.5 py-0.5 font-medium shrink-0">
                                    <CheckCircle2 className="size-2.5 text-emerald-600 dark:text-emerald-400" />
                                    <span>Connected</span>
                                  </Badge>
                                  <Button
                                    size="xs"
                                    variant="ghost"
                                    type="button"
                                    disabled={isUnlinking}
                                    onClick={() => unlinkCatalogApp.mutate("code_runner")}
                                    className="h-6 px-1.5 text-[10px] text-muted-foreground hover:text-destructive hover:bg-destructive/10 shrink-0"
                                  >
                                    {isUnlinking ? <Loader2 className="size-2.5 animate-spin" /> : "Disconnect"}
                                  </Button>
                                </>
                              ) : (
                                <Button
                                  size="xs"
                                  type="button"
                                  disabled={isLinking}
                                  onClick={() => linkCatalogApp.mutate({ appId: "code_runner" })}
                                  className="h-7 px-3 text-xs font-medium bg-emerald-600 hover:bg-emerald-700 text-white dark:bg-emerald-600 dark:hover:bg-emerald-500 shadow-2xs shrink-0 rounded-lg transition-colors"
                                >
                                  {isLinking ? <Loader2 className="size-3 animate-spin mr-1" /> : null}
                                  <span>Connect</span>
                                </Button>
                              )}
                            </div>
                          </div>
                          <div className="mt-2.5 min-w-0">
                            <div className="flex items-center gap-1.5 flex-wrap">
                              <span className="font-semibold text-foreground text-xs">Code Sandbox</span>
                              <span className="rounded bg-muted/70 px-1 py-0.2 font-mono text-[9px] text-muted-foreground shrink-0">@code_runner</span>
                            </div>
                            <p className="text-[11px] text-muted-foreground mt-0.5 leading-normal">
                              {isConnected ? "Connected via MCP" : "Sandbox calculations"}
                            </p>
                          </div>
                        </div>
                      );
                    })()}
                  </div>
                </div>

                {/* Configured Custom HTTP Tools */}
                <div className="space-y-2.5 pt-2 border-t border-border/60">
                  <div className="flex items-center justify-between">
                    <div>
                      <span className="text-xs font-semibold text-foreground">Configured HTTP Tools</span>
                      <p className="text-[11px] text-muted-foreground">Custom REST & Web API endpoints connected to Herbie.</p>
                    </div>
                    <Button variant="ghost" size="xs" asChild onClick={() => onOpenChange(false)}>
                      <Link to="/tools" className="text-[11px] text-primary gap-1">
                        <span>Add new tool</span>
                        <Plus className="size-3" />
                      </Link>
                    </Button>
                  </div>

                  {!tools || tools.length === 0 ? (
                    <p className="text-xs text-muted-foreground py-3 text-center border rounded-xl border-dashed">
                      No custom HTTP tools configured yet. Browse templates in the Tools gallery.
                    </p>
                  ) : (
                    <div className="space-y-2">
                      {tools.map((tool) => (
                        <div
                          key={tool.id}
                          className="flex flex-col gap-2 rounded-xl border border-border/70 bg-card p-3 text-xs shadow-2xs"
                        >
                          <div className="flex items-start justify-between gap-2">
                            <div className="min-w-0 flex-1">
                              <div className="flex flex-wrap items-center gap-2">
                                <p className="font-semibold text-foreground text-xs">{tool.name}</p>
                                <span className="font-mono text-[10px] px-1.5 py-0.5 rounded bg-muted text-muted-foreground font-semibold">
                                  {tool.method}
                                </span>
                                {tool.requireApproval && (
                                  <Badge variant="outline" className="text-[10px] border-amber-500/30 text-amber-600 px-1 py-0 gap-1 font-normal">
                                    <ShieldCheck className="size-2.5" />
                                    <span>Approval Gated</span>
                                  </Badge>
                                )}
                              </div>
                              <p className="text-muted-foreground text-xs mt-1 leading-relaxed">{tool.description}</p>
                            </div>

                            <Button
                              size="xs"
                              variant={tool.enabled ? "outline" : "ghost"}
                              onClick={() => updateTool.mutate({ id: tool.id, patch: { enabled: !tool.enabled } })}
                              className={cn(
                                "h-6 text-[10px] px-2 gap-1 font-medium shrink-0",
                                tool.enabled
                                  ? "text-emerald-600 border-emerald-600/30 bg-emerald-500/5 hover:bg-emerald-500/10"
                                  : "text-muted-foreground"
                              )}
                            >
                              <Power className="size-2.5" />
                              <span>{tool.enabled ? "Enabled" : "Disabled"}</span>
                            </Button>
                          </div>

                          <div className="flex items-center gap-1 text-[11px] font-mono text-muted-foreground bg-muted/40 px-2 py-1 rounded-md overflow-hidden">
                            <span className="text-foreground/70 font-semibold">{tool.method}</span>
                            <span className="truncate">{tool.urlTemplate}</span>
                          </div>
                        </div>
                      ))}
                    </div>
                  )}
                </div>

                {/* Model Context Protocol (MCP) Information Banner */}
                <div className="rounded-xl border border-purple-500/30 bg-purple-500/5 p-3 text-xs space-y-1.5">
                  <div className="flex items-center justify-between">
                    <div className="flex items-center gap-2">
                      <Plug className="size-4 text-purple-600 dark:text-purple-400" />
                      <span className="font-semibold text-foreground">Model Context Protocol (MCP)</span>
                    </div>
                    <Badge variant="outline" className="border-purple-500/40 text-purple-700 dark:text-purple-300 text-[10px] font-normal">
                      Active
                    </Badge>
                  </div>
                  <p className="text-[11px] text-muted-foreground leading-relaxed">
                    Herbie connects to external MCP servers and provides its own MCP endpoint at <code className="font-mono text-foreground font-semibold">POST /api/mcp</code> for clients like Cursor and Claude Desktop.
                  </p>
                </div>
              </div>
            )}

            {activeTab === "documents" && (
              <div className="space-y-4">
                <div className="flex items-center justify-between">
                  <div>
                    <h3 className="text-sm font-semibold text-foreground">Knowledge Base</h3>
                    <p className="text-xs text-muted-foreground mt-0.5">
                      Upload and index files for hybrid RAG search and citation.
                    </p>
                  </div>
                  <Button variant="outline" size="sm" asChild onClick={() => onOpenChange(false)}>
                    <Link to="/documents">Open Documents</Link>
                  </Button>
                </div>

                <div className="rounded-xl border border-border/60 bg-muted/10 p-3">
                  <div className="flex items-center justify-between text-xs">
                    <span className="text-muted-foreground">Indexed documents</span>
                    <span className="font-semibold">{docs?.length ?? 0}</span>
                  </div>
                </div>

                <div className="space-y-2">
                  {docs?.slice(0, 5).map((doc) => (
                    <div
                      key={doc.id}
                      className="flex items-center justify-between rounded-lg border border-border/50 p-2.5 text-xs"
                    >
                      <div className="min-w-0 flex-1">
                        <p className="font-medium truncate">{doc.filename}</p>
                        <p className="text-muted-foreground text-[11px]">{doc.chunkCount} chunks indexed</p>
                      </div>
                      <span className="rounded-full bg-emerald-500/10 px-2 py-0.5 text-[10px] font-medium text-emerald-600 dark:text-emerald-400">
                        {doc.status}
                      </span>
                    </div>
                  ))}
                </div>
              </div>
            )}

            {activeTab === "account" && (
              <div className="space-y-6">
                <div>
                  <h3 className="text-sm font-semibold text-foreground">User Profile</h3>
                  <p className="text-xs text-muted-foreground mt-0.5">
                    Account credentials and session information.
                  </p>
                  <div className="mt-3 rounded-xl border border-border/60 bg-muted/10 p-4 space-y-2 text-xs">
                    <div className="flex justify-between">
                      <span className="text-muted-foreground">Email</span>
                      <span className="font-medium">{user?.email ?? "Not logged in"}</span>
                    </div>
                    <div className="flex justify-between">
                      <span className="text-muted-foreground">User ID</span>
                      <span className="font-mono text-[11px] text-muted-foreground truncate max-w-[200px]">
                        {user?.id ?? "—"}
                      </span>
                    </div>
                  </div>
                </div>

                <div className="border-t pt-4">
                  <div className="flex items-center justify-between gap-3">
                    <div>
                      <h4 className="text-xs font-semibold">Sessions</h4>
                      <p className="text-[11px] text-muted-foreground">
                        Devices signed in with your account.
                      </p>
                    </div>
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={revokeAllSessions.isPending || !sessions?.length}
                      onClick={() =>
                        revokeAllSessions.mutate(undefined, {
                          onSuccess: () => {
                            useAuth.getState().clear();
                            window.location.href = "/login";
                          },
                          onError: (err) =>
                            toast.error(
                              err instanceof ApiError ? err.message : "Could not sign out",
                            ),
                        })
                      }
                    >
                      Sign out everywhere
                    </Button>
                  </div>
                  <div className="mt-3 space-y-2">
                    {sessionsLoading ? (
                      <Skeleton className="h-12 w-full" />
                    ) : sessions?.length ? (
                      sessions.map((session) => (
                        <div
                          key={session.id}
                          className="flex items-center justify-between gap-3 rounded-lg border border-border/50 p-2.5 text-xs"
                        >
                          <div className="min-w-0">
                            <p className="font-medium truncate">
                              {session.userAgent || "Unknown device"}
                              {session.current && (
                                <span className="ml-2 rounded-full bg-emerald-500/10 px-2 py-0.5 text-[10px] font-medium text-emerald-600 dark:text-emerald-400">
                                  This device
                                </span>
                              )}
                            </p>
                            <p className="text-muted-foreground text-[11px] truncate">
                              {session.ip || "unknown IP"} · Last used{" "}
                              {new Date(session.lastUsedAt).toLocaleString()}
                            </p>
                          </div>
                          <Button
                            variant="ghost"
                            size="sm"
                            disabled={revokeSession.isPending}
                            onClick={() =>
                              revokeSession.mutate(session.id, {
                                onSuccess: () => {
                                  if (session.current) {
                                    useAuth.getState().clear();
                                    window.location.href = "/login";
                                  }
                                },
                                onError: (err) =>
                                  toast.error(
                                    err instanceof ApiError
                                      ? err.message
                                      : "Could not revoke session",
                                  ),
                              })
                            }
                          >
                            {session.current ? "Sign out" : "Revoke"}
                          </Button>
                        </div>
                      ))
                    ) : (
                      <p className="text-[11px] text-muted-foreground">No active sessions.</p>
                    )}
                  </div>
                </div>

                <div className="border-t pt-4">
                  <h4 className="text-xs font-semibold">Data & account</h4>
                  <p className="text-[11px] text-muted-foreground">
                    Download everything, or permanently delete this account.
                  </p>
                  <div className="mt-3 flex flex-wrap gap-2">
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={exportAccount.isPending}
                      onClick={() =>
                        exportAccount.mutate(undefined, {
                          onError: (err) =>
                            toast.error(
                              err instanceof ApiError ? err.message : "Could not export data",
                            ),
                        })
                      }
                    >
                      {exportAccount.isPending ? "Preparing…" : "Export data"}
                    </Button>
                    <Button variant="outline" size="sm" asChild disabled={importConversations.isPending}>
                      <label className="cursor-pointer">
                        {importConversations.isPending ? "Importing…" : "Import ChatGPT / Claude export"}
                        <input
                          type="file"
                          accept=".json,application/json"
                          className="sr-only"
                          aria-label="Import conversations file"
                          onChange={(e) => {
                            const file = e.target.files?.[0];
                            e.target.value = "";
                            if (!file) return;
                            importConversations.mutate(file, {
                              onSuccess: (res) => toast.success(`Imported ${res.imported} conversations`),
                              onError: (err) =>
                                toast.error(err instanceof ApiError ? err.message : "Could not import file"),
                            });
                          }}
                        />
                      </label>
                    </Button>
                    <Button
                      variant="destructive"
                      size="sm"
                      onClick={() => {
                        setDeleteOpen((open) => !open);
                        setDeletePassword("");
                        setDeleteConfirm("");
                      }}
                    >
                      Delete account
                    </Button>
                  </div>
                  {deleteOpen && (
                    <div className="mt-3 space-y-2 rounded-xl border border-destructive/30 bg-destructive/5 p-3 text-xs">
                      <p className="text-muted-foreground">
                        This permanently deletes every conversation, document, and setting.
                        Type <span className="font-mono font-semibold">DELETE</span> to confirm.
                      </p>
                      <Input
                        type="password"
                        placeholder="Password (blank for OAuth-only accounts)"
                        autoComplete="current-password"
                        value={deletePassword}
                        onChange={(e) => setDeletePassword(e.target.value)}
                        className="h-9 text-xs"
                      />
                      <Input
                        placeholder="Type DELETE to confirm"
                        value={deleteConfirm}
                        onChange={(e) => setDeleteConfirm(e.target.value)}
                        className="h-9 text-xs"
                      />
                      <div className="flex justify-end gap-2">
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={() => {
                            setDeleteOpen(false);
                            setDeletePassword("");
                            setDeleteConfirm("");
                          }}
                          disabled={deleteAccount.isPending}
                        >
                          Cancel
                        </Button>
                        <Button
                          variant="destructive"
                          size="sm"
                          disabled={deleteAccount.isPending || deleteConfirm !== "DELETE"}
                          onClick={() =>
                            deleteAccount.mutate(
                              { password: deletePassword, confirm: deleteConfirm },
                              {
                                onSuccess: () => {
                                  useAuth.getState().clear();
                                  window.location.href = "/login";
                                },
                                onError: (err) =>
                                  toast.error(
                                    err instanceof ApiError
                                      ? err.message
                                      : "Could not delete account",
                                  ),
                              },
                            )
                          }
                        >
                          {deleteAccount.isPending ? "Deleting…" : "Permanently delete"}
                        </Button>
                      </div>
                    </div>
                  )}
                </div>

                <div className="border-t pt-4 flex items-center justify-between">
                  <div>
                    <h4 className="text-xs font-semibold">Usage & Ledger</h4>
                    <p className="text-[11px] text-muted-foreground">Check metered tokens and costs.</p>
                  </div>
                  <Button variant="outline" size="sm" asChild onClick={() => onOpenChange(false)}>
                    <Link to="/usage">
                      <Gauge className="size-3.5" /> View usage
                    </Link>
                  </Button>
                </div>

                <div className="border-t pt-4 flex justify-end">
                  <Button
                    variant="destructive"
                    size="sm"
                    onClick={() => {
                      onOpenChange(false);
                      void handleLogout();
                    }}
                  >
                    Log out
                  </Button>
                </div>
              </div>
            )}
          </div>
        </div>
      </DialogContent>

      <OAuthPopupDialog
        open={oauthPopupOpen}
        onOpenChange={setOauthPopupOpen}
        providerId={oauthPopupProvider}
      />
    </Dialog>
  );
}
