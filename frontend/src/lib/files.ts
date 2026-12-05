import { apiFetch } from "./api";

export interface AttachedFile {
  id: string;
  name: string;
  size: number;
  type: string;
  content: string;
  /** The original, kept so it can be persisted as a conversation document. */
  file?: File;
  /** Too large to inline: only the indexed copy (search_documents) carries it. */
  persistOnly?: boolean;
}

export const MAX_ATTACHED_FILES = 3;
export const MAX_FILE_SIZE_BYTES = 10 << 20; // 10 MB: largest file read inline
// Larger files are persisted and indexed instead (backend ATTACHMENT_MAX_BYTES).
export const MAX_PERSISTED_FILE_BYTES = 50 << 20;
export const MAX_ATTACHED_CHARS = 400_000; // ~100K tokens (4 chars per token)

export const BINARY_DOC_EXTENSIONS = new Set(["pdf", "docx", "xlsx", "pptx"]);

const TEXT_EXTENSIONS = new Set([
  "txt", "md", "markdown", "json", "csv", "tsv", "log",
  "py", "js", "jsx", "ts", "tsx", "go", "rs", "java", "c", "cpp", "h", "hpp",
  "cs", "rb", "php", "html", "css", "scss", "sass", "less",
  "yaml", "yml", "toml", "xml", "sh", "bash", "zsh", "sql", "env",
]);

export function isSupportedDocOrCodeFile(file: File): boolean {
  const ext = file.name.split(".").pop()?.toLowerCase() || "";
  if (BINARY_DOC_EXTENSIONS.has(ext)) return true;
  if (TEXT_EXTENSIONS.has(ext)) return true;
  if (file.type.startsWith("text/")) return true;
  return false;
}

function persistOnlyFile(file: File, ext: string): AttachedFile {
  return {
    id: `${file.name}-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`,
    name: file.name,
    size: file.size,
    type: file.type || ext,
    content: "",
    file,
    persistOnly: true,
  };
}

export async function processAttachedFile(file: File): Promise<AttachedFile> {
  if (file.size > MAX_PERSISTED_FILE_BYTES) {
    throw new Error(`${file.name} exceeds maximum size of ${MAX_PERSISTED_FILE_BYTES >> 20} MB`);
  }

  const ext = file.name.split(".").pop()?.toLowerCase() || "";
  // Too big to read inline: index it instead and let the model retrieve from it.
  if (file.size > MAX_FILE_SIZE_BYTES) return persistOnlyFile(file, ext);

  let content: string;
  if (BINARY_DOC_EXTENSIONS.has(ext)) {
    const formData = new FormData();
    formData.append("file", file);
    const res = await apiFetch<{ filename: string; text: string; size: number }>("/api/extract-text", {
      method: "POST",
      body: formData,
    });
    content = res.text;
  } else {
    content = await file.text();
  }

  content = content.replace(/\0/g, "");

  if (content.length > MAX_ATTACHED_CHARS) return persistOnlyFile(file, ext);

  return {
    id: `${file.name}-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`,
    name: file.name,
    size: file.size,
    type: file.type || ext,
    content,
    file,
  };
}

export function formatPromptWithFiles(prompt: string, files: AttachedFile[]): string {
  if (!files || files.length === 0) return prompt;

  const parts: string[] = [];
  for (const f of files) {
    if (f.persistOnly) {
      parts.push(`[Attached file "${f.name}" is too large to include here. It is being indexed: use list_documents, search_documents and read_document to read it.]`);
      continue;
    }
    const ext = f.name.split(".").pop()?.toLowerCase() || "";
    parts.push(`--- File: ${f.name} ---\n\`\`\`${ext}\n${f.content}\n\`\`\``);
  }

  if (prompt.trim()) {
    parts.push(prompt.trim());
  } else {
    parts.push("Please analyze the attached file(s) above.");
  }

  return parts.join("\n\n");
}

export interface PersistedAttachment {
  id: string;
  filename: string;
  status: "pending" | "processing" | "ready" | "failed";
  error?: string;
}

/** Persists a file as a document scoped to the conversation and queues it for ingestion. */
export async function uploadAttachment(conversationId: string, file: File): Promise<PersistedAttachment> {
  const form = new FormData();
  form.append("file", file);
  return apiFetch<PersistedAttachment>(`/api/conversations/${conversationId}/attachments`, { method: "POST", body: form });
}

export async function listAttachments(conversationId: string): Promise<PersistedAttachment[]> {
  const res = await apiFetch<{ attachments: PersistedAttachment[] }>(`/api/conversations/${conversationId}/attachments`);
  return res.attachments;
}

/** Polls until every id is ready or failed, or the timeout passes. Returns the ids still unfinished. */
export async function waitForAttachments(
  conversationId: string,
  ids: string[],
  { timeoutMs = 30_000, intervalMs = 1_500 }: { timeoutMs?: number; intervalMs?: number } = {},
): Promise<string[]> {
  const deadline = Date.now() + timeoutMs;
  let open = ids;
  while (open.length > 0 && Date.now() < deadline) {
    const rows = await listAttachments(conversationId);
    open = open.filter((id) => {
      const r = rows.find((x) => x.id === id);
      return !r || (r.status !== "ready" && r.status !== "failed");
    });
    if (open.length > 0) await new Promise((resolve) => setTimeout(resolve, intervalMs));
  }
  return open;
}

export interface ExtractedFile {
  name: string;
  ext: string;
  content: string;
}

export function extractFilesAndPrompt(content: string): {
  filenames: string[];
  files: ExtractedFile[];
  userPrompt: string;
} {
  const fileRegex = /--- File: (.*?) ---\n```(\w*)\n([\s\S]*?)```\n*/g;
  const filenames: string[] = [];
  const files: ExtractedFile[] = [];
  let match: RegExpExecArray | null;
  while ((match = fileRegex.exec(content)) !== null) {
    filenames.push(match[1]);
    files.push({
      name: match[1],
      ext: match[2] || "",
      content: match[3],
    });
  }

  let userPrompt = content.replace(fileRegex, "").trim();
  if (userPrompt === "Please analyze the attached file(s) above.") {
    userPrompt = "";
  }
  return { filenames, files, userPrompt };
}
