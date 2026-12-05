import { useQuery } from "@tanstack/react-query";
import { FileText, Loader2, ScanText } from "lucide-react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { apiFetch } from "@/lib/api";

export interface DocumentPage {
  documentId: string;
  filename: string;
  page: number;
  pageCount: number;
  text: string;
  ocr: boolean;
}

export interface SourcePreviewDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  documentId: string;
  page: number;
  /** Opens the whole parsed document instead. */
  onOpenDocument?: () => void;
}

/** Page-level preview behind a citation: the cited page's text with its page number. */
export function SourcePreviewDialog({
  open,
  onOpenChange,
  title,
  documentId,
  page,
  onOpenDocument,
}: SourcePreviewDialogProps) {
  const { data, isLoading, isError } = useQuery({
    queryKey: ["document-page", documentId, page],
    queryFn: () => apiFetch<DocumentPage>(`/api/documents/${documentId}/pages/${page}`),
    enabled: open,
    staleTime: 60_000,
  });

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="flex max-h-[80vh] flex-col gap-3 sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2 pr-6 text-sm">
            <FileText className="size-4 shrink-0 text-primary" />
            <span className="truncate" title={title}>
              {title}
            </span>
            <Badge variant="outline" className="shrink-0">
              Page {page}
              {data?.pageCount ? ` of ${data.pageCount}` : ""}
            </Badge>
            {data?.ocr && (
              <Badge variant="outline" className="shrink-0 gap-1">
                <ScanText className="size-3" /> OCR
              </Badge>
            )}
          </DialogTitle>
          <DialogDescription className="sr-only">Text of the cited page</DialogDescription>
        </DialogHeader>

        <div className="min-h-24 flex-1 overflow-y-auto rounded-lg border border-border/70 bg-muted/20 p-4 text-sm">
          {isLoading ? (
            <p className="flex items-center gap-2 text-muted-foreground">
              <Loader2 className="size-4 animate-spin" /> Loading page…
            </p>
          ) : isError || !data ? (
            <p role="alert" className="text-muted-foreground">
              This page is not available for preview.
            </p>
          ) : (
            <div className="prose prose-sm dark:prose-invert max-w-none">
              <ReactMarkdown remarkPlugins={[remarkGfm]}>{data.text}</ReactMarkdown>
            </div>
          )}
        </div>

        {onOpenDocument && (
          <div className="flex justify-end">
            <Button type="button" variant="outline" size="sm" onClick={onOpenDocument}>
              Open full document
            </Button>
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
