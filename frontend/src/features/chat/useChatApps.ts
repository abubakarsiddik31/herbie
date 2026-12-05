import { useMemo } from "react";
import { useToolOAuthProviders, useWorkflows } from "@/features/workflows/useWorkflows";
import { useTools } from "@/features/tools/useTools";
import { useMCPServers } from "@/features/mcp/useMCPServers";

export interface ChatApp {
  id: string;
  name: string;
  mention: string;
  description: string;
  type: "oauth" | "builtin" | "workflow" | "custom_tool" | "mcp";
  iconName: "calendar" | "github" | "slack" | "globe" | "workflow" | "wrench" | "drive" | "mail";
  connected: boolean;
  connectedVia?: "oauth" | "mcp" | "both";
  mcpServerId?: string;
  mcpServerName?: string;
  configured: boolean;
  requiresConnection: boolean;
}

export function useChatApps() {
  const { data: oauthProviders, isLoading: isOAuthLoading } = useToolOAuthProviders();
  const { data: workflows, isLoading: isWorkflowsLoading } = useWorkflows();
  const { data: customTools, isLoading: isToolsLoading } = useTools();
  const { data: mcpServers, isLoading: isMCPLoading } = useMCPServers();

  const apps = useMemo<ChatApp[]>(() => {
    const list: ChatApp[] = [];

    // 1. Google Calendar
    const gcal = oauthProviders?.find((p) => p.id === "google_calendar");
    list.push({
      id: "google_calendar",
      name: "Google Calendar",
      mention: "calendar",
      description: "Check schedule, view upcoming meetings, and create events",
      type: gcal?.connectedVia === "mcp" ? "mcp" : "oauth",
      iconName: "calendar",
      connected: !!gcal?.connected,
      connectedVia: gcal?.connectedVia,
      mcpServerId: gcal?.mcpServerId,
      mcpServerName: gcal?.mcpServerName,
      configured: gcal ? gcal.configured : true,
      requiresConnection: true,
    });

    // 2. GitHub
    const gh = oauthProviders?.find((p) => p.id === "github");
    list.push({
      id: "github",
      name: "GitHub",
      mention: "github",
      description: "Search repositories, manage pull requests, and file issues",
      type: gh?.connectedVia === "mcp" ? "mcp" : "oauth",
      iconName: "github",
      connected: !!gh?.connected,
      connectedVia: gh?.connectedVia,
      mcpServerId: gh?.mcpServerId,
      mcpServerName: gh?.mcpServerName,
      configured: gh ? gh.configured : true,
      requiresConnection: true,
    });

    // 3. Slack
    const slk = oauthProviders?.find((p) => p.id === "slack");
    list.push({
      id: "slack",
      name: "Slack",
      mention: "slack",
      description: "Send notifications and broadcast updates to Slack channels",
      type: slk?.connectedVia === "mcp" ? "mcp" : "oauth",
      iconName: "slack",
      connected: !!slk?.connected,
      connectedVia: slk?.connectedVia,
      mcpServerId: slk?.mcpServerId,
      mcpServerName: slk?.mcpServerName,
      configured: slk ? slk.configured : true,
      requiresConnection: true,
    });

    for (const g of [
      { id: "google_drive", name: "Google Drive", mention: "drive", description: "Search and read Drive files, or import them for retrieval", iconName: "drive" as const },
      { id: "gmail", name: "Gmail", mention: "gmail", description: "Search and read recent mail (read-only)", iconName: "mail" as const },
    ]) {
      const prov = oauthProviders?.find((p) => p.id === g.id);
      list.push({
        ...g,
        type: "oauth",
        connected: !!prov?.connected,
        connectedVia: prov?.connectedVia,
        configured: prov ? prov.configured : true,
        requiresConnection: true,
      });
    }

    // 4. Web Search (Built-in)
    list.push({
      id: "web_search",
      name: "Web Search",
      mention: "web",
      description: "Real-time search across the public web for latest sources",
      type: "builtin",
      iconName: "globe",
      connected: true,
      configured: true,
      requiresConnection: false,
    });

    // 5. Curated MCP Apps if linked
    const webFetchServer = mcpServers?.find((s) => s.appId === "web_fetch" && s.enabled);
    if (webFetchServer) {
      list.push({
        id: "web_fetch",
        name: "Web Reader & Fetch",
        mention: "web_fetch",
        description: "Fetch web articles, extract clean text, and parse HTML content",
        type: "mcp",
        iconName: "globe",
        connected: true,
        connectedVia: "mcp",
        mcpServerId: webFetchServer.id,
        mcpServerName: webFetchServer.name,
        configured: true,
        requiresConnection: false,
      });
    }

    const codeRunnerServer = mcpServers?.find((s) => s.appId === "code_runner" && s.enabled);
    if (codeRunnerServer) {
      list.push({
        id: "code_runner",
        name: "Code Sandbox",
        mention: "code_runner",
        description: "Execute mathematical calculations and format data in sandbox",
        type: "mcp",
        iconName: "wrench",
        connected: true,
        connectedVia: "mcp",
        mcpServerId: codeRunnerServer.id,
        mcpServerName: codeRunnerServer.name,
        configured: true,
        requiresConnection: false,
      });
    }

    // 5. Active Workflows exposed as chat tools
    if (workflows) {
      for (const wf of workflows) {
        if (wf.exposeAsTool) {
          const mentionName = wf.toolName?.replace(/^workflow_/, "") || wf.name.toLowerCase().replace(/\s+/g, "_");
          list.push({
            id: `workflow_${wf.id}`,
            name: wf.name,
            mention: mentionName,
            description: wf.toolDescription || wf.description || "Automated multi-step workflow",
            type: "workflow",
            iconName: "workflow",
            connected: true,
            configured: true,
            requiresConnection: false,
          });
        }
      }
    }

    // 6. Custom HTTP Tools
    if (customTools) {
      for (const t of customTools) {
        if (t.enabled) {
          list.push({
            id: `tool_${t.id}`,
            name: t.name,
            mention: t.name.toLowerCase().replace(/\s+/g, "_"),
            description: t.description || "Custom HTTP API tool",
            type: "custom_tool",
            iconName: "wrench",
            connected: true,
            configured: true,
            requiresConnection: false,
          });
        }
      }
    }

    // 7. General/Standalone Enabled MCP Servers
    if (mcpServers) {
      for (const s of mcpServers) {
        if (s.enabled && !s.appId) {
          list.push({
            id: `mcp_${s.id}`,
            name: s.name,
            mention: s.name.toLowerCase().replace(/\s+/g, "_"),
            description: `Model Context Protocol server (${s.url})`,
            type: "mcp",
            iconName: "workflow",
            connected: true,
            connectedVia: "mcp",
            mcpServerId: s.id,
            mcpServerName: s.name,
            configured: true,
            requiresConnection: false,
          });
        }
      }
    }

    return list;
  }, [oauthProviders, workflows, customTools, mcpServers]);

  const filterApps = (query: string): ChatApp[] => {
    const q = query.toLowerCase().trim();
    if (!q) return apps;
    return apps.filter(
      (a) =>
        a.mention.toLowerCase().includes(q) ||
        a.name.toLowerCase().includes(q) ||
        a.description.toLowerCase().includes(q),
    );
  };

  const getAppByMention = (mention: string): ChatApp | undefined => {
    const clean = mention.replace(/^@/, "").toLowerCase().trim();
    return apps.find((a) => a.mention.toLowerCase() === clean || a.id.toLowerCase() === clean);
  };

  return {
    apps,
    filterApps,
    getAppByMention,
    isLoading: isOAuthLoading || isWorkflowsLoading || isToolsLoading || isMCPLoading,
  };
}

/**
 * Extracts any `connect:<provider>` links from text to render interactive connect cards.
 */
export function extractAppConnectProviders(text: string): string[] {
  const matches = text.matchAll(/connect:([a-zA-Z0-9_-]+)/g);
  const set = new Set<string>();
  for (const m of matches) {
    if (m[1]) {
      set.add(m[1]);
    }
  }
  return Array.from(set);
}
