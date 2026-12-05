import { useEffect, useState } from "react";
import { useSearchParams } from "react-router";
import { toast } from "sonner";
import { Download, FolderOpen, Loader2, Mail, NotebookText, Plug, Sidebar, Unplug } from "lucide-react";
import { useSidebar } from "@/components/layout/SidebarContext";
import { apiFetch } from "@/lib/api";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { DigestCard } from "@/features/connectors/DigestCard";
import { ImportDialog } from "@/features/connectors/ImportDialog";
import { SlackAssistantCard } from "@/features/connectors/SlackAssistantCard";
import { useConnectors, type Connector, type ConnectorId, type Digest } from "@/features/connectors/useConnectors";
import { MCPServersDialog } from "@/features/mcp/MCPServersDialog";
import { useLinkCatalogApp, useUnlinkCatalogApp } from "@/features/mcp/useMCPCatalog";
import { OAuthPopupDialog } from "@/features/workflows/OAuthPopupDialog";
import { useDisconnectToolOAuth } from "@/features/workflows/useWorkflows";

const DESCRIPTION: Record<ConnectorId, string> = {
  google_drive: "Search files, read them in chat, and import them into your document library for retrieval.",
  gmail: "Search and read recent mail in chat, or import selected messages into your library. Read-only.",
  notion: "Search and read pages shared with your Notion integration, in chat and in digests.",
  slack: "Let the assistant post to channels (with your approval) and answer you inside Slack.",
  obsidian: "Search and read your notes through an Obsidian MCP server.",
};

const ICON: Record<ConnectorId, typeof Mail> = {
  google_drive: FolderOpen,
  gmail: Mail,
  notion: NotebookText,
  slack: Plug,
  obsidian: NotebookText,
};

const NOT_CONFIGURED_HINT: Partial<Record<ConnectorId, string>> = {
  google_drive: "Add Google OAuth credentials to connect.",
  gmail: "Add Google OAuth credentials to connect.",
  slack: "Add Slack OAuth credentials to connect.",
};

function ConnectorCard({
  connector,
  onImport,
}: {
  connector: Connector;
  onImport?: () => void;
}) {
  const [connecting, setConnecting] = useState(false);
  const [oauthOpen, setOauthOpen] = useState(false);
  const [mcpOpen, setMcpOpen] = useState(false);
  const [token, setToken] = useState("");
  const disconnect = useDisconnectToolOAuth();
  const link = useLinkCatalogApp();
  const unlink = useUnlinkCatalogApp();
  const Icon = ICON[connector.id];
  const id = connector.id;

  async function connect() {
    setConnecting(true);
    try {
      const data = await apiFetch<{ url: string }>(`/api/tool-oauth/${id}/start?return_to=${encodeURIComponent("/connectors")}`);
      window.location.href = data.url;
    } catch (err) {
      toast.error(err instanceof Error ? err.message : `Failed to start ${connector.name} connection`);
      setConnecting(false);
    }
  }

  return (
    <article className="flex flex-col gap-3 rounded-xl border bg-card p-4 shadow-2xs" aria-label={connector.name}>
      <div className="flex items-start gap-3">
        <div className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
          <Icon className="size-4" />
        </div>
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <h2 className="text-sm font-semibold">{connector.name}</h2>
            <Badge variant={connector.connected ? "default" : "outline"} className="h-4 px-1.5 py-0 text-[9px]">
              {connector.connected ? "Connected" : "Not connected"}
            </Badge>
          </div>
          <p className="mt-0.5 text-xs text-muted-foreground">{DESCRIPTION[id]}</p>
        </div>
      </div>

      <div className="mt-auto flex flex-wrap items-center gap-2">
        {connector.kind === "oauth" &&
          (connector.connected ? (
            <>
              {onImport && (
                <Button size="sm" variant="outline" onClick={onImport}>
                  <Download className="size-3.5" /> Import
                </Button>
              )}
              <Button
                size="sm"
                variant="ghost"
                disabled={disconnect.isPending}
                onClick={() =>
                  disconnect.mutate(id, {
                    onSuccess: () => {
                      toast.success(`${connector.name} disconnected`);
                      window.location.reload();
                    },
                  })
                }
              >
                <Unplug className="size-3.5" /> Disconnect
              </Button>
            </>
          ) : connector.configured ? (
            <Button size="sm" onClick={() => void connect()} disabled={connecting}>
              {connecting && <Loader2 className="size-3.5 animate-spin" />}
              Connect
            </Button>
          ) : (
            <>
              <span className="text-xs text-muted-foreground">{NOT_CONFIGURED_HINT[id]}</span>
              <Button size="sm" variant="outline" onClick={() => setOauthOpen(true)}>
                Set up OAuth
              </Button>
            </>
          ))}

        {id === "notion" &&
          (connector.connected ? (
            <Button size="sm" variant="ghost" disabled={unlink.isPending} onClick={() => unlink.mutate("notion", { onSuccess: () => window.location.reload() })}>
              <Unplug className="size-3.5" /> Disconnect
            </Button>
          ) : (
            <form
              className="flex w-full gap-2"
              onSubmit={(e) => {
                e.preventDefault();
                if (!token.trim()) return;
                link.mutate({ appId: "notion", token: token.trim() }, { onSuccess: () => window.location.reload() });
              }}
            >
              <Input
                type="password"
                autoComplete="off"
                aria-label="Notion integration token"
                placeholder="Internal integration token (secret_…)"
                className="h-8 text-xs"
                value={token}
                onChange={(e) => setToken(e.target.value)}
              />
              <Button size="sm" type="submit" disabled={!token.trim() || link.isPending}>
                {link.isPending && <Loader2 className="size-3.5 animate-spin" />}
                Link
              </Button>
            </form>
          ))}

        {id === "obsidian" && (
          <>
            {!connector.connected && (
              <span className="text-xs text-muted-foreground">
                Add an Obsidian MCP server (for example the Local REST API plugin) named “obsidian”.
              </span>
            )}
            <Button size="sm" variant="outline" onClick={() => setMcpOpen(true)}>
              Manage MCP servers
            </Button>
            <MCPServersDialog open={mcpOpen} onOpenChange={setMcpOpen} />
          </>
        )}
      </div>

      {connector.kind === "oauth" && <OAuthPopupDialog open={oauthOpen} onOpenChange={setOauthOpen} providerId={id} />}
    </article>
  );
}

const EMPTY_DIGEST: Digest = { configured: false, enabled: true, sources: [] };

export function ConnectorsPage() {
  const { toggleSidebar, setMobileOpen } = useSidebar();
  const [params, setParams] = useSearchParams();
  const overview = useConnectors();
  const [importKind, setImportKind] = useState<"drive" | "gmail" | null>(null);

  useEffect(() => {
    const connected = params.get("connected");
    if (!connected) return;
    toast.success(`${connected.replace("_", " ")} connected`);
    params.delete("connected");
    setParams(params, { replace: true });
  }, [params, setParams]);

  const data = overview.data;
  const connected = (id: ConnectorId) => !!data?.connectors.find((c) => c.id === id)?.connected;

  return (
    <div className="flex h-full flex-col bg-background">
      <header className="z-10 flex shrink-0 items-center gap-2 border-b border-border/60 bg-background/80 px-4 py-2.5 backdrop-blur-xs">
        <Button
          variant="ghost"
          size="icon-xs"
          onClick={() => (window.innerWidth < 768 ? setMobileOpen(true) : toggleSidebar())}
          aria-label="Toggle sidebar"
          className="text-muted-foreground hover:text-foreground"
        >
          <Sidebar className="size-4" />
        </Button>
        <div className="flex size-7 items-center justify-center rounded-lg bg-primary/10 text-primary">
          <Plug className="size-3.5" />
        </div>
        <h1 className="text-sm font-semibold tracking-tight">Connectors</h1>
      </header>

      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto w-full max-w-4xl space-y-5 px-4 py-5">
          {overview.isLoading ? (
            <div className="grid gap-3 sm:grid-cols-2">
              {Array.from({ length: 4 }, (_, i) => (
                <Skeleton key={i} className="h-28 rounded-xl" />
              ))}
            </div>
          ) : overview.isError || !data ? (
            <p role="alert" className="text-sm text-destructive">
              Could not load connectors.
            </p>
          ) : (
            <>
              {!data.ragEnabled && (
                <p role="status" className="rounded-md bg-amber-500/10 px-3 py-2 text-xs text-amber-800 dark:text-amber-300">
                  Document retrieval is disabled on this server, so Drive and Gmail imports are unavailable. Chat can still search
                  and read them live.
                </p>
              )}
              <div className="grid gap-3 sm:grid-cols-2">
                {data.connectors.map((c) => (
                  <ConnectorCard
                    key={c.id}
                    connector={c}
                    onImport={
                      data.ragEnabled && (c.id === "google_drive" || c.id === "gmail")
                        ? () => setImportKind(c.id === "google_drive" ? "drive" : "gmail")
                        : undefined
                    }
                  />
                ))}
              </div>

              <DigestCard
                key={data.digest?.configured ? `${data.digest.schedule}|${data.digest.windowHours}|${data.digest.slackChannel}` : "new"}
                digest={data.digest ?? EMPTY_DIGEST}
                slackConnected={connected("slack")}
              />
              <SlackAssistantCard slack={data.slack} connected={connected("slack")} />
            </>
          )}
        </div>
      </div>

      {importKind && <ImportDialog kind={importKind} open onOpenChange={(o) => !o && setImportKind(null)} />}
    </div>
  );
}
