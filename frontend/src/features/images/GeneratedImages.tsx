import { Link } from "react-router";
import { Download, GalleryHorizontal, ImageOff, Pencil } from "lucide-react";
import { toast } from "sonner";
import { Skeleton } from "@/components/ui/skeleton";
import type { PendingImage } from "@/lib/images";
import { blobToPendingImage, imageFileName, useImageBlob, useObjectUrl } from "./useImages";

function GeneratedImageCard({
  id,
  onUseAsInput,
}: {
  id: string;
  onUseAsInput?: (image: PendingImage) => void;
}) {
  const { data: blob, isLoading, isError } = useImageBlob(id);
  const url = useObjectUrl(blob);

  if (isError) {
    return (
      <div className="flex h-32 w-56 flex-col items-center justify-center gap-1 rounded-xl border border-dashed text-xs text-muted-foreground">
        <ImageOff className="size-4" />
        <span>Image no longer available</span>
      </div>
    );
  }
  if (isLoading || !blob || !url) {
    return <Skeleton className="size-56 rounded-xl" />;
  }

  async function attachToChat() {
    if (!blob || !onUseAsInput) return;
    try {
      onUseAsInput(await blobToPendingImage(id, blob));
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Could not attach the image");
    }
  }

  return (
    <figure className="group/img relative w-fit max-w-full overflow-hidden rounded-xl border bg-muted/30 shadow-sm">
      <img src={url} alt="Generated image" className="max-h-80 max-w-full object-contain" />
      <figcaption className="absolute inset-x-0 bottom-0 flex items-center justify-end gap-1 bg-gradient-to-t from-black/60 to-transparent p-1.5 opacity-0 transition-opacity focus-within:opacity-100 group-hover/img:opacity-100">
        {onUseAsInput && (
          <button
            type="button"
            onClick={() => void attachToChat()}
            aria-label="Edit this image in chat"
            title="Attach to your next message to edit it"
            className="rounded-md bg-black/40 p-1.5 text-white hover:bg-black/60"
          >
            <Pencil className="size-3.5" />
          </button>
        )}
        <a
          href={url}
          download={imageFileName(id, blob.type)}
          aria-label="Download image"
          title="Download"
          className="rounded-md bg-black/40 p-1.5 text-white hover:bg-black/60"
        >
          <Download className="size-3.5" />
        </a>
        <Link
          to={`/gallery?image=${id}`}
          aria-label="Open in gallery"
          title="Open in gallery"
          className="rounded-md bg-black/40 p-1.5 text-white hover:bg-black/60"
        >
          <GalleryHorizontal className="size-3.5" />
        </Link>
      </figcaption>
    </figure>
  );
}

/** Images a run generated, shown under the answer that describes them. */
export function GeneratedImages({
  images,
  onUseAsInput,
}: {
  images?: { id: string }[];
  onUseAsInput?: (image: PendingImage) => void;
}) {
  if (!images || images.length === 0) return null;
  return (
    <div className="flex flex-wrap gap-2 pt-1" data-testid="generated-images">
      {images.map((img) => (
        <GeneratedImageCard key={img.id} id={img.id} onUseAsInput={onUseAsInput} />
      ))}
    </div>
  );
}
