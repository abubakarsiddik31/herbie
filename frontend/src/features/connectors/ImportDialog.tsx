import { useState } from "react";
import { CheckCircle2, Loader2, Search } from "lucide-react";
import { ApiError } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import {
  IMPORT_STATUS_LABEL,
  useDriveFiles,
  useGmailMessages,
  useImportItems,
  type ImportResult,
} from "./useConnectors";

interface Row {
  id: string;
  title: string;
  detail: string;
  imported: boolean;
}

function errorHint(err: unknown, name: string): string {
  if (err instanceof ApiError && err.code === "auth_expired") return `${name} authorization expired — reconnect it from the Connectors page.`;
  if (err instanceof ApiError && err.code === "not_connected") return `${name} is not connected.`;
  return err instanceof Error ? err.message : `Could not load ${name}.`;
}

export function ImportDialog({
  kind,
  open,
  onOpenChange,
}: {
  kind: "drive" | "gmail";
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const name = kind === "drive" ? "Google Drive" : "Gmail";
  const [draft, setDraft] = useState("");
  const [query, setQuery] = useState("");
  const [selected, setSelected] = useState<string[]>([]);
  const [results, setResults] = useState<ImportResult[] | null>(null);

  const drive = useDriveFiles(query, open && kind === "drive");
  const mail = useGmailMessages(query, open && kind === "gmail");
  const active = kind === "drive" ? drive : mail;
  const importItems = useImportItems(kind);

  const rows: Row[] =
    kind === "drive"
      ? (drive.data ?? []).map((f) => ({
          id: f.id,
          title: f.name,
          detail: `${f.mimeType.replace("application/vnd.google-apps.", "Google ")} · ${f.modifiedTime.slice(0, 10)}`,
          imported: f.imported,
        }))
      : (mail.data ?? []).map((m) => ({
          id: m.id,
          title: m.subject || "(no subject)",
          detail: `${m.from} · ${m.snippet}`,
          imported: m.imported,
        }));

  function toggle(id: string) {
    setSelected((cur) => (cur.includes(id) ? cur.filter((x) => x !== id) : [...cur, id]));
  }

  function reset(next: boolean) {
    if (!next) {
      setSelected([]);
      setResults(null);
    }
    onOpenChange(next);
  }

  async function runImport() {
    setResults(await importItems.mutateAsync(selected));
    setSelected([]);
  }

  return (
    <Dialog open={open} onOpenChange={reset}>
      <DialogContent className="max-w-xl">
        <DialogHeader>
          <DialogTitle>Import from {name}</DialogTitle>
          <DialogDescription>
            Selected {kind === "drive" ? "files" : "messages"} are added to your document library so chat can search them.
            Re-importing an edited file replaces the earlier copy.
          </DialogDescription>
        </DialogHeader>

        <form
          className="flex gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            setQuery(draft.trim());
          }}
        >
          <Input
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            aria-label={`Search ${name}`}
            placeholder={kind === "drive" ? "Search names and contents…" : "Gmail search, e.g. from:ann newer_than:7d"}
          />
          <Button type="submit" variant="outline" size="icon" aria-label="Search">
            <Search className="size-4" />
          </Button>
        </form>

        {results ? (
          <ul className="max-h-72 space-y-1 overflow-y-auto text-xs" aria-label="Import results">
            {results.map((r) => (
              <li key={r.id} className="flex items-center gap-2 rounded-md border px-2.5 py-1.5">
                <CheckCircle2 className="size-3.5 shrink-0 text-emerald-600" />
                <span className="min-w-0 flex-1 truncate">{r.name}</span>
                <span className="shrink-0 text-muted-foreground">{IMPORT_STATUS_LABEL[r.status] ?? r.status}</span>
              </li>
            ))}
          </ul>
        ) : active.isLoading ? (
          <div className="flex items-center gap-2 py-6 text-xs text-muted-foreground">
            <Loader2 className="size-4 animate-spin" /> Loading…
          </div>
        ) : active.isError ? (
          <p role="alert" className="py-4 text-xs text-destructive">
            {errorHint(active.error, name)}
          </p>
        ) : rows.length === 0 ? (
          <p className="py-6 text-center text-xs text-muted-foreground">Nothing found.</p>
        ) : (
          <ul className="max-h-72 space-y-1 overflow-y-auto" aria-label={`${name} items`}>
            {rows.map((r) => (
              <li key={r.id}>
                <label className="flex cursor-pointer items-start gap-2.5 rounded-md border px-2.5 py-1.5 text-xs hover:bg-muted/40">
                  <input
                    type="checkbox"
                    className="mt-0.5"
                    checked={selected.includes(r.id)}
                    onChange={() => toggle(r.id)}
                    aria-label={`Select ${r.title}`}
                  />
                  <span className="min-w-0 flex-1">
                    <span className="block truncate font-medium">{r.title}</span>
                    <span className="block truncate text-muted-foreground">{r.detail}</span>
                  </span>
                  {r.imported && <span className="shrink-0 text-[10px] text-emerald-700 dark:text-emerald-400">Imported</span>}
                </label>
              </li>
            ))}
          </ul>
        )}

        {importItems.isError && (
          <p role="alert" className="text-xs text-destructive">
            {errorHint(importItems.error, name)}
          </p>
        )}

        <div className="flex justify-end gap-2">
          <Button variant="ghost" onClick={() => reset(false)}>
            {results ? "Done" : "Cancel"}
          </Button>
          {!results && (
            <Button disabled={selected.length === 0 || importItems.isPending} onClick={() => void runImport()}>
              {importItems.isPending && <Loader2 className="size-3.5 animate-spin" />}
              Import {selected.length > 0 ? `(${selected.length})` : ""}
            </Button>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
