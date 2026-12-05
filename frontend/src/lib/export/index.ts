import { documentTitle, parseMarkdown } from "./markdown";
import { markdownToDocx } from "./docx";
import { markdownToPdf } from "./pdf";
import { csvToMarkdown, parseCsv, sheetsFromMarkdown, sheetsToXlsx } from "./xlsx";
import { slidesFromMarkdown, slidesToPptx } from "./pptx";

export type ArtifactKind = "document" | "csv" | "html" | "svg" | "mermaid";
export type ExportFormat = "md" | "pdf" | "docx" | "xlsx" | "pptx" | "csv" | "html" | "svg" | "mmd";

const FORMAT_META: Record<ExportFormat, { label: string; mime: string }> = {
  md: { label: "Markdown (.md)", mime: "text/markdown;charset=utf-8" },
  pdf: { label: "PDF (.pdf)", mime: "application/pdf" },
  docx: {
    label: "Word (.docx)",
    mime: "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
  },
  xlsx: {
    label: "Excel (.xlsx)",
    mime: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
  },
  pptx: {
    label: "PowerPoint (.pptx)",
    mime: "application/vnd.openxmlformats-officedocument.presentationml.presentation",
  },
  csv: { label: "CSV (.csv)", mime: "text/csv;charset=utf-8" },
  html: { label: "HTML (.html)", mime: "text/html;charset=utf-8" },
  svg: { label: "SVG (.svg)", mime: "image/svg+xml" },
  mmd: { label: "Mermaid (.mmd)", mime: "text/plain;charset=utf-8" },
};

const KIND_FORMATS: Record<ArtifactKind, ExportFormat[]> = {
  document: ["md", "pdf", "docx", "xlsx", "pptx"],
  csv: ["csv", "xlsx", "md", "pdf", "docx"],
  html: ["html"],
  svg: ["svg"],
  mermaid: ["mmd"],
};

export function exportFormatsFor(kind: ArtifactKind): { id: ExportFormat; label: string }[] {
  return KIND_FORMATS[kind].map((id) => ({ id, label: FORMAT_META[id].label }));
}

export interface ExportedFile {
  filename: string;
  mime: string;
  bytes: Uint8Array;
}

export function slugify(s: string, fallback = "document"): string {
  return (
    s
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, "-")
      .replace(/^-+|-+$/g, "")
      .slice(0, 40) || fallback
  );
}

function asMarkdown(kind: ArtifactKind, source: string): string {
  return kind === "csv" ? csvToMarkdown(parseCsv(source)) : source;
}

// exportArtifact renders an artifact to a downloadable file entirely in the
// browser. Document and CSV artifacts convert across office formats; HTML,
// SVG and Mermaid artifacts export their source as-is.
export function exportArtifact(kind: ArtifactKind, source: string, format: ExportFormat): ExportedFile {
  if (!KIND_FORMATS[kind].includes(format)) throw new Error(`cannot export ${kind} as ${format}`);
  const md = asMarkdown(kind, source);
  const title = kind === "csv" ? "table" : documentTitle(parseMarkdown(md), "document");
  const base = slugify(title, kind === "csv" ? "table" : "document");
  let bytes: Uint8Array;
  switch (format) {
    case "pdf":
      bytes = markdownToPdf(md, title);
      break;
    case "docx":
      bytes = markdownToDocx(md);
      break;
    case "xlsx":
      bytes = sheetsToXlsx(kind === "csv" ? [{ name: "Sheet1", rows: parseCsv(source) }] : sheetsFromMarkdown(md));
      break;
    case "pptx":
      bytes = slidesToPptx(slidesFromMarkdown(md));
      break;
    case "md":
      bytes = new TextEncoder().encode(md);
      break;
    default:
      bytes = new TextEncoder().encode(source);
  }
  return { filename: `${base}.${format}`, mime: FORMAT_META[format].mime, bytes };
}

export function downloadFile(f: ExportedFile) {
  const url = URL.createObjectURL(new Blob([f.bytes as BlobPart], { type: f.mime }));
  const a = document.createElement("a");
  a.href = url;
  a.download = f.filename;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}
