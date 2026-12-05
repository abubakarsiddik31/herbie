import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { apiFetch } from "@/lib/api";

export type ConnectorId = "google_drive" | "gmail" | "notion" | "slack" | "obsidian";

export interface Connector {
  id: ConnectorId;
  name: string;
  kind: "oauth" | "mcp" | "mcp_custom";
  configured: boolean;
  connected: boolean;
  capabilities: string[];
}

export interface SlackChannelState {
  linked: boolean;
  teamId?: string;
  slackUserId?: string;
  eventsConfigured: boolean;
  requestUrl: string;
}

export const DIGEST_SOURCES = ["drive", "gmail", "notion"] as const;
export type DigestSource = (typeof DIGEST_SOURCES)[number];

export interface Digest {
  configured: boolean;
  enabled: boolean;
  schedule?: string;
  timezone?: string;
  sources: string[];
  windowHours?: number;
  slackChannel?: string;
  botId?: string;
  conversationId?: string;
  lastRunAt?: string;
  nextRunAt?: string;
}

export interface ConnectorsOverview {
  connectors: Connector[];
  ragEnabled: boolean;
  slack: SlackChannelState;
  digest?: Digest;
}

export interface DriveFile {
  id: string;
  name: string;
  mimeType: string;
  modifiedTime: string;
  webViewLink?: string;
  imported: boolean;
}

export interface MailMessage {
  id: string;
  threadId: string;
  from: string;
  subject: string;
  date: string;
  snippet: string;
  imported: boolean;
}

export type ImportStatus =
  | "imported"
  | "updated"
  | "unchanged"
  | "duplicate"
  | "unsupported"
  | "too_large"
  | "quota_exceeded"
  | "failed";

export interface ImportResult {
  id: string;
  name: string;
  status: ImportStatus;
  documentId?: string;
  error?: string;
}

export interface DigestInput {
  schedule?: string;
  timezone?: string;
  sources?: string[];
  windowHours?: number;
  slackChannel?: string;
  enabled?: boolean;
}

const KEY = ["connectors"];

export function useConnectors() {
  return useQuery({
    queryKey: KEY,
    queryFn: () => apiFetch<ConnectorsOverview>("/api/connectors"),
  });
}

export function useDriveFiles(query: string, enabled: boolean) {
  return useQuery({
    queryKey: ["connectors", "drive-files", query],
    enabled,
    retry: false,
    queryFn: async () => (await apiFetch<{ files: DriveFile[] }>(`/api/connectors/drive/files?q=${encodeURIComponent(query)}`)).files,
  });
}

export function useGmailMessages(query: string, enabled: boolean) {
  return useQuery({
    queryKey: ["connectors", "gmail-messages", query],
    enabled,
    retry: false,
    queryFn: async () =>
      (await apiFetch<{ messages: MailMessage[] }>(`/api/connectors/gmail/messages?q=${encodeURIComponent(query)}`)).messages,
  });
}

export function useImportItems(kind: "drive" | "gmail") {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (ids: string[]) => {
      const body = kind === "drive" ? { fileIds: ids } : { messageIds: ids };
      return (await apiFetch<{ results: ImportResult[] }>(`/api/connectors/${kind}/import`, { method: "POST", json: body })).results;
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["documents"] });
      void qc.invalidateQueries({ queryKey: ["connectors", kind === "drive" ? "drive-files" : "gmail-messages"] });
    },
  });
}

export function useSaveDigest() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (input: DigestInput) =>
      (await apiFetch<{ digest: Digest }>("/api/connectors/digest", { method: "PUT", json: input })).digest,
    onSuccess: () => void qc.invalidateQueries({ queryKey: KEY }),
  });
}

export function useDeleteDigest() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => apiFetch<{ ok: boolean }>("/api/connectors/digest", { method: "DELETE" }),
    onSuccess: () => void qc.invalidateQueries({ queryKey: KEY }),
  });
}

export function useRunDigest() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => apiFetch<{ conversationId: string; botId: string }>("/api/connectors/digest/run", { method: "POST" }),
    onSuccess: () => void qc.invalidateQueries({ queryKey: KEY }),
  });
}

export function useUnlinkSlackAssistant() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => apiFetch<{ ok: boolean }>("/api/connectors/slack", { method: "DELETE" }),
    onSuccess: () => void qc.invalidateQueries({ queryKey: KEY }),
  });
}

export const IMPORT_STATUS_LABEL: Record<ImportStatus, string> = {
  imported: "Imported",
  updated: "Updated",
  unchanged: "Already up to date",
  duplicate: "Duplicate of an existing document",
  unsupported: "Unsupported type",
  too_large: "Too large",
  quota_exceeded: "Document quota reached",
  failed: "Failed",
};
