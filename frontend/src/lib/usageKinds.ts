// Human labels for usage kinds (see internal/httpapi usage events).
// Unknown kinds fall back to the raw string so new backend kinds still render.
const KINDS: Record<string, { label: string; description: string }> = {
  chat: { label: "Chat", description: "Model generations" },
  embedding: { label: "Embedding", description: "Query and document embeddings" },
  ocr: { label: "OCR", description: "Scanned PDF page transcription" },
  rerank: { label: "Rerank", description: "LLM re-ordering of retrieved chunks" },
  compaction: { label: "Compaction", description: "History summarization" },
  memory_capture: { label: "Memory capture", description: "Suggesting memories from chats" },
  title: { label: "Title", description: "Conversation title generation" },
  web_search: { label: "Web Search", description: "Live web retrieval queries" },
  document_search: { label: "Doc Search", description: "Knowledge base retrieval queries" },
  tool: { label: "Tool", description: "Tool and sandbox executions" },
  image: { label: "Images", description: "Image generation and edits" },
};

export function kindLabel(kind: string): string {
  return KINDS[kind]?.label ?? kind;
}

export function kindDescription(kind: string): string {
  return KINDS[kind]?.description ?? "";
}

export function formatEngineOrToolName(name: string): string {
  if (!name) return "";
  const lower = name.toLowerCase().trim();
  if (lower === "wigolo" || lower === "web_search") return "Web Search";
  if (lower === "code_runner" || lower === "sandbox" || lower === "code_sandbox") return "Code Sandbox";
  if (lower === "google_calendar") return "Google Calendar";
  if (lower === "google_drive") return "Google Drive";
  if (lower === "gmail") return "Gmail";
  if (lower === "slack") return "Slack";
  if (lower === "notion") return "Notion";
  if (lower === "connector_digest") return "Connector Digest";
  if (lower === "remember") return "Memory Store";
  if (lower === "generate_image") return "Image Generation";
  if (lower === "edit_image") return "Image Edit";
  if (lower === "view_image") return "Image Viewer";
  if (lower === "search_documents") return "Doc Retrieval";
  if (lower === "list_documents") return "Doc List";
  if (lower === "read_document") return "Doc Reader";
  if (lower.startsWith("mcp_")) {
    const parts = name.slice(4).split("_");
    return parts.map((p) => p.charAt(0).toUpperCase() + p.slice(1)).join(" ");
  }
  return name.replace(/_/g, " ").replace(/\b\w/g, (c) => c.toUpperCase());
}
