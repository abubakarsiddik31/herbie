import { useEffect, useState } from "react";
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { apiFetch, apiFetchBlob } from "@/lib/api";
import { MAX_IMAGE_BYTES, type PendingImage } from "@/lib/images";

export interface GalleryImage {
  id: string;
  conversationId?: string;
  projectId?: string;
  sourceImageId?: string;
  mediaType: string;
  sizeBytes: number;
  prompt: string;
  revisedPrompt?: string;
  provider: string;
  model: string;
  createdAt: string;
}

export interface ImageConfig {
  enabled: boolean;
  providers: { name: string; model: string }[];
  maxPerCall: number;
  requireApproval: boolean;
}

export type ImageSize = "auto" | "square" | "landscape" | "portrait";

export interface GenerateImageInput {
  prompt: string;
  provider?: string;
  size?: ImageSize;
  count?: number;
  sourceImageId?: string;
}

export const GALLERY_PAGE_SIZE = 60;

const OFF: ImageConfig = { enabled: false, providers: [], maxPerCall: 1, requireApproval: true };

// useImageConfig reports whether any image provider is usable. Failure reads
// as "off" so the UI hides create controls instead of breaking.
export function useImageConfig(): ImageConfig {
  const q = useQuery({
    queryKey: ["image-config"],
    queryFn: () => apiFetch<ImageConfig>("/api/images/config"),
    staleTime: 60_000,
    retry: false,
  });
  return q.data ?? OFF;
}

export function useGalleryImages(filter: { conversationId?: string; projectId?: string } = {}) {
  return useInfiniteQuery({
    queryKey: ["images", filter],
    initialPageParam: "",
    queryFn: async ({ pageParam }) => {
      const params = new URLSearchParams({ limit: String(GALLERY_PAGE_SIZE) });
      if (filter.conversationId) params.set("conversationId", filter.conversationId);
      if (filter.projectId) params.set("projectId", filter.projectId);
      if (pageParam) params.set("before", pageParam);
      const res = await apiFetch<{ images: GalleryImage[] }>(`/api/images?${params}`);
      return res.images;
    },
    getNextPageParam: (last) => (last.length >= GALLERY_PAGE_SIZE ? last[last.length - 1].id : undefined),
  });
}

export function useGenerateImage() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (input: GenerateImageInput) =>
      apiFetch<{ images: GalleryImage[] }>("/api/images/generate", { method: "POST", json: input }),
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: ["images"] }),
  });
}

export function useDeleteImage() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => apiFetch<void>(`/api/images/${id}`, { method: "DELETE" }),
    onSuccess: (_data, id) => {
      queryClient.removeQueries({ queryKey: ["image-blob", id] });
      void queryClient.invalidateQueries({ queryKey: ["images"] });
    },
  });
}

// useImageBlob fetches the bytes with the bearer token (an <img src> cannot
// send it) and exposes an object URL for display.
export function useImageBlob(id: string | null, enabled = true) {
  return useQuery({
    queryKey: ["image-blob", id],
    enabled: id !== null && enabled,
    queryFn: () => apiFetchBlob(`/api/images/${id}/content`),
    staleTime: Infinity,
    gcTime: 10 * 60_000,
    retry: false,
  });
}

// useNearViewport turns true once the element is on (or near) screen and stays
// true. Without IntersectionObserver support it is true immediately.
export function useNearViewport<T extends Element>(): [(node: T | null) => void, boolean] {
  const [node, setNode] = useState<T | null>(null);
  const [near, setNear] = useState(() => typeof IntersectionObserver === "undefined");
  useEffect(() => {
    if (near || !node) return;
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) setNear(true);
      },
      { rootMargin: "200px" },
    );
    observer.observe(node);
    return () => observer.disconnect();
  }, [node, near]);
  return [setNode, near];
}

/** Object URL for a blob, revoked when it changes or the component unmounts. */
export function useObjectUrl(blob: Blob | undefined): string | null {
  const [url, setUrl] = useState<string | null>(null);
  useEffect(() => {
    if (!blob) {
      setUrl(null);
      return;
    }
    const next = URL.createObjectURL(blob);
    setUrl(next);
    return () => URL.revokeObjectURL(next);
  }, [blob]);
  return url;
}

export function imageFileName(id: string, mediaType: string): string {
  const ext = mediaType === "image/jpeg" ? "jpg" : mediaType.split("/")[1] ?? "png";
  return `herbie-${id.slice(0, 8)}.${ext}`;
}

async function blobToBase64(blob: Blob): Promise<string> {
  const bytes = new Uint8Array(await blob.arrayBuffer());
  let binary = "";
  const chunk = 0x8000;
  for (let i = 0; i < bytes.length; i += chunk) {
    binary += String.fromCharCode(...bytes.subarray(i, i + chunk));
  }
  return btoa(binary);
}

// blobToPendingImage turns a stored image into a composer attachment so the
// next run receives it as vision input. It rejects images over the attach cap.
export async function blobToPendingImage(id: string, blob: Blob): Promise<PendingImage> {
  if (blob.size > MAX_IMAGE_BYTES) {
    throw new Error("This image is too large to attach (4 MB max). Ask Herbie to edit it by describing the change instead.");
  }
  const name = imageFileName(id, blob.type);
  return {
    mediaType: blob.type,
    data: await blobToBase64(blob),
    previewUrl: URL.createObjectURL(blob),
    name,
  };
}

export async function fetchPendingImage(id: string): Promise<PendingImage> {
  return blobToPendingImage(id, await apiFetchBlob(`/api/images/${id}/content`));
}
