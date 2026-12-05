import { useEffect, useMemo, useState } from "react";
import { useNavigate, useSearchParams } from "react-router";
import { toast } from "sonner";
import { Download, ImageIcon, Loader2, MessageSquarePlus, Pencil, Sidebar, Sparkles, Trash2, X } from "lucide-react";
import { useSidebar } from "@/components/layout/SidebarContext";
import { ApiError } from "@/lib/api";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Skeleton } from "@/components/ui/skeleton";
import {
  imageFileName,
  useDeleteImage,
  useGalleryImages,
  useGenerateImage,
  useImageBlob,
  useImageConfig,
  useNearViewport,
  useObjectUrl,
  type GalleryImage,
  type ImageSize,
} from "@/features/images/useImages";

const SIZES: { value: ImageSize; label: string }[] = [
  { value: "auto", label: "Auto" },
  { value: "square", label: "Square" },
  { value: "landscape", label: "Landscape" },
  { value: "portrait", label: "Portrait" },
];

const FIELD =
  "h-8 rounded-md border bg-background px-2 text-xs outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50";

function Thumb({ image, onOpen }: { image: GalleryImage; onOpen: () => void }) {
  const [ref, near] = useNearViewport<HTMLButtonElement>();
  const { data: blob, isError } = useImageBlob(image.id, near);
  const url = useObjectUrl(blob);
  return (
    <button
      ref={ref}
      type="button"
      onClick={onOpen}
      aria-label={`Open image: ${image.prompt}`}
      className="group relative aspect-square overflow-hidden rounded-xl border bg-muted/30 text-left outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50"
    >
      {url ? (
        <img src={url} alt={image.prompt} className="size-full object-cover transition-transform group-hover:scale-[1.03]" />
      ) : isError ? (
        <span className="flex size-full items-center justify-center text-xs text-muted-foreground">Unavailable</span>
      ) : (
        <Skeleton className="size-full" />
      )}
      {image.sourceImageId && (
        <Badge variant="secondary" className="absolute left-1.5 top-1.5 text-[10px]">
          edit
        </Badge>
      )}
    </button>
  );
}

function ImageDialog({
  image,
  onClose,
  onEdit,
  onUseInChat,
  onDelete,
}: {
  image: GalleryImage | null;
  onClose: () => void;
  onEdit: (image: GalleryImage) => void;
  onUseInChat: (image: GalleryImage) => void;
  onDelete: (image: GalleryImage) => void;
}) {
  const { data: blob } = useImageBlob(image?.id ?? null);
  const url = useObjectUrl(image ? blob : undefined);
  return (
    <Dialog open={image !== null} onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="max-w-3xl">
        {image && (
          <>
            <DialogHeader>
              <DialogTitle>Generated image</DialogTitle>
              <DialogDescription>
                {image.provider} · {image.model} · {new Date(image.createdAt).toLocaleString()}
              </DialogDescription>
            </DialogHeader>
            <div className="flex max-h-[60vh] justify-center overflow-auto rounded-lg bg-muted/30">
              {url ? (
                <img src={url} alt={image.prompt} className="max-h-[60vh] object-contain" />
              ) : (
                <Skeleton className="h-64 w-full" />
              )}
            </div>
            <div className="space-y-1 text-sm">
              <p className="whitespace-pre-wrap">{image.prompt}</p>
              {image.revisedPrompt && image.revisedPrompt !== image.prompt && (
                <p className="text-xs text-muted-foreground">Provider rewrote it as: {image.revisedPrompt}</p>
              )}
            </div>
            <DialogFooter className="gap-2 sm:justify-between">
              <Button variant="outline" size="sm" className="text-destructive" onClick={() => onDelete(image)}>
                <Trash2 className="size-3.5" /> Delete
              </Button>
              <div className="flex flex-wrap gap-2">
                {url && (
                  <Button variant="outline" size="sm" asChild>
                    <a href={url} download={imageFileName(image.id, image.mediaType)}>
                      <Download className="size-3.5" /> Download
                    </a>
                  </Button>
                )}
                <Button variant="outline" size="sm" onClick={() => onEdit(image)}>
                  <Pencil className="size-3.5" /> Edit
                </Button>
                <Button size="sm" variant="brand" onClick={() => onUseInChat(image)}>
                  <MessageSquarePlus className="size-3.5" /> Use in chat
                </Button>
              </div>
            </DialogFooter>
          </>
        )}
      </DialogContent>
    </Dialog>
  );
}

export function GalleryPage() {
  const { toggleSidebar, setMobileOpen } = useSidebar();
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();
  const config = useImageConfig();
  const gallery = useGalleryImages();
  const generate = useGenerateImage();
  const remove = useDeleteImage();

  const [prompt, setPrompt] = useState("");
  const [provider, setProvider] = useState("");
  const [size, setSize] = useState<ImageSize>("auto");
  const [count, setCount] = useState(1);
  const [editSource, setEditSource] = useState<GalleryImage | null>(null);
  const [selectedId, setSelectedId] = useState<string | null>(searchParams.get("image"));
  const [deleting, setDeleting] = useState<GalleryImage | null>(null);

  const images = useMemo(() => gallery.data?.pages.flat() ?? [], [gallery.data]);
  const selected = images.find((i) => i.id === selectedId) ?? null;

  useEffect(() => {
    if (searchParams.get("image")) {
      searchParams.delete("image");
      setSearchParams(searchParams, { replace: true });
    }
  }, [searchParams, setSearchParams]);

  function submit() {
    const text = prompt.trim();
    if (!text || generate.isPending) return;
    generate.mutate(
      { prompt: text, provider: provider || undefined, size, count, sourceImageId: editSource?.id },
      {
        onSuccess: () => {
          setPrompt("");
          setEditSource(null);
          toast.success(editSource ? "Edit created" : "Image created");
        },
        onError: (err) =>
          toast.error(err instanceof ApiError ? err.message : "Could not create the image"),
      },
    );
  }

  function confirmDelete() {
    if (!deleting) return;
    const target = deleting;
    remove.mutate(target.id, {
      onSuccess: () => {
        setDeleting(null);
        setSelectedId(null);
        if (editSource?.id === target.id) setEditSource(null);
        toast.success("Image deleted");
      },
      onError: () => toast.error("Could not delete the image"),
    });
  }

  const canCreate = config.enabled;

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
          <ImageIcon className="size-3.5" />
        </div>
        <h1 className="text-sm font-semibold tracking-tight">Gallery</h1>
        {images.length > 0 && (
          <span className="rounded-full bg-muted px-2 py-0.5 font-mono text-[10px] font-medium text-muted-foreground">
            {images.length}
            {gallery.hasNextPage ? "+" : ""}
          </span>
        )}
      </header>

      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto w-full max-w-5xl space-y-6 px-4 py-6 sm:px-6">
          <section className="space-y-3 rounded-xl border bg-card p-4 shadow-2xs" aria-label="Create an image">
            {canCreate ? (
              <>
                {editSource && (
                  <div className="flex items-center gap-2 rounded-lg bg-muted/50 px-2.5 py-1.5 text-xs">
                    <Pencil className="size-3 text-primary" />
                    <span className="min-w-0 flex-1 truncate">Editing: {editSource.prompt}</span>
                    <button
                      type="button"
                      aria-label="Stop editing"
                      onClick={() => setEditSource(null)}
                      className="text-muted-foreground hover:text-foreground"
                    >
                      <X className="size-3.5" />
                    </button>
                  </div>
                )}
                <textarea
                  value={prompt}
                  onChange={(e) => setPrompt(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) submit();
                  }}
                  rows={2}
                  aria-label="Image prompt"
                  placeholder={editSource ? "Describe the change…" : "Describe the image you want…"}
                  className="w-full resize-none rounded-lg border bg-background px-3 py-2 text-sm outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50"
                />
                <div className="flex flex-wrap items-center gap-2">
                  {config.providers.length > 1 && (
                    <select
                      aria-label="Provider"
                      value={provider}
                      onChange={(e) => setProvider(e.target.value)}
                      className={FIELD}
                    >
                      <option value="">Default provider</option>
                      {config.providers.map((p) => (
                        <option key={p.name} value={p.name}>
                          {p.name} · {p.model}
                        </option>
                      ))}
                    </select>
                  )}
                  <select
                    aria-label="Shape"
                    value={size}
                    onChange={(e) => setSize(e.target.value as ImageSize)}
                    className={FIELD}
                  >
                    {SIZES.map((s) => (
                      <option key={s.value} value={s.value}>
                        {s.label}
                      </option>
                    ))}
                  </select>
                  {config.maxPerCall > 1 && (
                    <select
                      aria-label="Number of images"
                      value={count}
                      onChange={(e) => setCount(Number(e.target.value))}
                      className={FIELD}
                    >
                      {Array.from({ length: config.maxPerCall }, (_, i) => i + 1).map((n) => (
                        <option key={n} value={n}>
                          {n} {n === 1 ? "image" : "images"}
                        </option>
                      ))}
                    </select>
                  )}
                  <Button
                    size="sm"
                    variant="brand"
                    className="ml-auto gap-1.5 text-xs"
                    disabled={!prompt.trim() || generate.isPending}
                    onClick={submit}
                  >
                    {generate.isPending ? <Loader2 className="size-3.5 animate-spin" /> : <Sparkles className="size-3.5" />}
                    {editSource ? "Edit image" : "Generate"}
                  </Button>
                </div>
                <p className="text-[11px] text-muted-foreground">
                  Images you ask Herbie to draw in chat land here too. Each generation is billed by the provider.
                </p>
              </>
            ) : (
              <p className="text-sm text-muted-foreground">
                Image generation is not configured. Ask an admin to set an OpenAI or Gemini API key; images you already
                made stay available below.
              </p>
            )}
          </section>

          {gallery.isLoading ? (
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 md:grid-cols-4">
              {Array.from({ length: 8 }, (_, i) => (
                <Skeleton key={i} className="aspect-square rounded-xl" />
              ))}
            </div>
          ) : gallery.isError ? (
            <div className="rounded-xl border border-destructive/30 bg-destructive/5 p-4 text-sm">
              Could not load your images.{" "}
              <button type="button" className="underline" onClick={() => void gallery.refetch()}>
                Retry
              </button>
            </div>
          ) : images.length === 0 ? (
            <div className="flex flex-col items-center gap-2 rounded-xl border border-dashed py-16 text-center text-sm text-muted-foreground">
              <ImageIcon className="size-6" />
              <p>No images yet.</p>
              {canCreate && <p className="text-xs">Describe one above, or ask Herbie to draw something in chat.</p>}
            </div>
          ) : (
            <>
              <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 md:grid-cols-4">
                {images.map((img) => (
                  <Thumb key={img.id} image={img} onOpen={() => setSelectedId(img.id)} />
                ))}
              </div>
              {gallery.hasNextPage && (
                <div className="flex justify-center">
                  <Button
                    variant="outline"
                    size="sm"
                    disabled={gallery.isFetchingNextPage}
                    onClick={() => void gallery.fetchNextPage()}
                  >
                    {gallery.isFetchingNextPage ? "Loading…" : "Load more"}
                  </Button>
                </div>
              )}
            </>
          )}
        </div>
      </div>

      <ImageDialog
        image={selected}
        onClose={() => setSelectedId(null)}
        onEdit={(img) => {
          setEditSource(img);
          setSelectedId(null);
        }}
        onUseInChat={(img) => navigate(`/chat?attachImage=${img.id}`)}
        onDelete={setDeleting}
      />

      <Dialog open={deleting !== null} onOpenChange={(open) => !open && setDeleting(null)}>
        <DialogContent className="max-w-sm">
          <DialogHeader>
            <DialogTitle>Delete this image?</DialogTitle>
            <DialogDescription>
              It disappears from the gallery and from any chat that shows it. Edits made from it keep working.
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" size="sm" onClick={() => setDeleting(null)}>
              Cancel
            </Button>
            <Button variant="destructive" size="sm" disabled={remove.isPending} onClick={confirmDelete}>
              Delete
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
