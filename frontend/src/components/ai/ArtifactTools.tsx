import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { Download } from "lucide-react";
import { downloadFile, exportArtifact, exportFormatsFor, type ArtifactKind, type ExportFormat } from "@/lib/export";
import { parseCsv } from "@/lib/export/xlsx";

export function MarkdownDocPreview({ code }: { code: string }) {
  return (
    <div
      className="rounded-md border bg-background p-4 text-sm leading-relaxed break-words [&_a]:underline [&_blockquote]:border-l-2 [&_blockquote]:pl-3 [&_blockquote]:text-muted-foreground [&_code]:rounded [&_code]:bg-muted [&_code]:px-1 [&_code]:font-mono [&_h1]:mb-2 [&_h1]:text-xl [&_h1]:font-semibold [&_h2]:mb-1.5 [&_h2]:mt-4 [&_h2]:text-lg [&_h2]:font-semibold [&_h3]:mt-3 [&_h3]:font-semibold [&_ol]:list-decimal [&_ol]:pl-5 [&_p]:my-2 [&_pre]:overflow-x-auto [&_pre]:rounded-md [&_pre]:bg-muted [&_pre]:p-3 [&_table]:w-full [&_table]:text-xs [&_td]:border [&_td]:px-2 [&_td]:py-1 [&_th]:border [&_th]:bg-muted/40 [&_th]:px-2 [&_th]:py-1 [&_ul]:list-disc [&_ul]:pl-5"
      data-testid="document-preview"
    >
      <ReactMarkdown remarkPlugins={[remarkGfm]}>{code}</ReactMarkdown>
    </div>
  );
}

export function CsvPreview({ code }: { code: string }) {
  const rows = parseCsv(code);
  return (
    <div className="overflow-auto rounded-md border bg-background" data-testid="csv-preview">
      <table className="w-full text-xs">
        <tbody>
          {rows.map((r, i) => (
            <tr key={i} className={i === 0 ? "bg-muted/40 font-semibold" : ""}>
              {r.map((c, j) => (
                <td key={j} className="border px-2 py-1">
                  {c}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

export function ArtifactEditor({
  value,
  onChange,
  className = "",
}: {
  value: string;
  onChange: (v: string) => void;
  className?: string;
}) {
  return (
    <textarea
      aria-label="Edit content"
      value={value}
      onChange={(e) => onChange(e.target.value)}
      spellCheck={false}
      className={`block w-full min-h-[200px] resize-y rounded-md border bg-background p-3 font-mono text-xs text-foreground outline-none focus-visible:ring-1 focus-visible:ring-ring ${className}`}
    />
  );
}

export function ExportMenu({ kind, source }: { kind: ArtifactKind; source: string }) {
  const formats = exportFormatsFor(kind);
  return (
    <label className="relative flex items-center rounded-md border bg-background/80 text-muted-foreground hover:text-foreground">
      <Download className="pointer-events-none absolute left-1.5 size-3.5" />
      <select
        aria-label="Export as"
        className="cursor-pointer appearance-none bg-transparent py-1 pl-6 pr-2 text-[11px]"
        value=""
        onChange={(e) => {
          if (e.target.value) downloadFile(exportArtifact(kind, source, e.target.value as ExportFormat));
        }}
      >
        <option value="">Export</option>
        {formats.map((f) => (
          <option key={f.id} value={f.id}>
            {f.label}
          </option>
        ))}
      </select>
    </label>
  );
}
