import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { SidebarProvider } from "@/components/layout/SidebarContext";
import type { GalleryImage, ImageConfig } from "@/features/images/useImages";
import { GalleryPage } from "./GalleryPage";

const PNG = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 1]);

function image(over: Partial<GalleryImage> = {}): GalleryImage {
  return {
    id: "i1", mediaType: "image/png", sizeBytes: 5, prompt: "a lighthouse at dusk", provider: "openai",
    model: "gpt-image-1", createdAt: "2026-01-01T00:00:00Z", ...over,
  };
}

let rows: GalleryImage[] = [];
let config: ImageConfig = {
  enabled: true, providers: [{ name: "openai", model: "gpt-image-1" }, { name: "gemini", model: "gemini-2.5-flash-image" }],
  maxPerCall: 3, requireApproval: true,
};
let listUrls: string[] = [];
let generated: unknown[] = [];
let deleted: string[] = [];

const server = setupServer(
  http.get("*/api/images/config", () => HttpResponse.json(config)),
  http.get("*/api/images", ({ request }) => {
    const url = new URL(request.url);
    listUrls.push(url.search);
    return HttpResponse.json({ images: url.searchParams.get("before") ? [] : rows });
  }),
  http.get("*/api/images/:id/content", () => new HttpResponse(PNG, { headers: { "Content-Type": "image/png" } })),
  http.post("*/api/images/generate", async ({ request }) => {
    generated.push(await request.json());
    return HttpResponse.json({ images: [image({ id: "new" })] }, { status: 201 });
  }),
  http.delete("*/api/images/:id", ({ params }) => {
    deleted.push(String(params.id));
    rows = rows.filter((r) => r.id !== params.id);
    return new HttpResponse(null, { status: 204 });
  }),
);

beforeAll(() => server.listen({ onUnhandledRequest: "error" }));
beforeEach(() => {
  URL.createObjectURL = vi.fn(() => "blob:thumb");
  URL.revokeObjectURL = vi.fn();
});
afterEach(() => {
  cleanup();
  server.resetHandlers();
  rows = [];
  listUrls = [];
  generated = [];
  deleted = [];
  config = { ...config, enabled: true };
});
afterAll(() => server.close());

function Where() {
  const loc = useLocation();
  return <div data-testid="where">{loc.pathname + loc.search}</div>;
}

function renderGallery(path = "/gallery") {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[path]}>
        <SidebarProvider>
          <Routes>
            <Route path="/gallery" element={<GalleryPage />} />
            <Route path="/chat" element={<Where />} />
          </Routes>
        </SidebarProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("GalleryPage", () => {
  it("shows an empty state", async () => {
    renderGallery();
    expect(await screen.findByText("No images yet.")).toBeInTheDocument();
  });

  it("lists images and opens the detail dialog with the prompt", async () => {
    rows = [image(), image({ id: "i2", prompt: "a red barn", sourceImageId: "i1" })];
    renderGallery();
    await userEvent.click(await screen.findByLabelText("Open image: a red barn"));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("a red barn")).toBeInTheDocument();
    expect(within(dialog).getByText(/openai · gpt-image-1/)).toBeInTheDocument();
  });

  it("opens the image named in ?image=", async () => {
    rows = [image()];
    renderGallery("/gallery?image=i1");
    expect(await screen.findByRole("dialog")).toBeInTheDocument();
  });

  it("generates with the chosen options and refreshes the list", async () => {
    renderGallery();
    await screen.findByText("No images yet.");
    await userEvent.type(screen.getByLabelText("Image prompt"), "a paper boat");
    await userEvent.selectOptions(screen.getByLabelText("Provider"), "gemini");
    await userEvent.selectOptions(screen.getByLabelText("Shape"), "landscape");
    await userEvent.selectOptions(screen.getByLabelText("Number of images"), "2");
    const before = listUrls.length;
    await userEvent.click(screen.getByRole("button", { name: /Generate/ }));
    await waitFor(() => expect(generated).toHaveLength(1));
    expect(generated[0]).toEqual({ prompt: "a paper boat", provider: "gemini", size: "landscape", count: 2 });
    await waitFor(() => expect(listUrls.length).toBeGreaterThan(before));
    expect((screen.getByLabelText("Image prompt") as HTMLTextAreaElement).value).toBe("");
  });

  it("edits an existing image by sending it as the source", async () => {
    rows = [image()];
    renderGallery();
    await userEvent.click(await screen.findByLabelText("Open image: a lighthouse at dusk"));
    await userEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: /Edit/ }));
    expect(await screen.findByText(/Editing: a lighthouse at dusk/)).toBeInTheDocument();
    await userEvent.type(screen.getByLabelText("Image prompt"), "add stars");
    await userEvent.click(screen.getByRole("button", { name: /Edit image/ }));
    await waitFor(() => expect(generated).toHaveLength(1));
    expect(generated[0]).toMatchObject({ prompt: "add stars", sourceImageId: "i1" });
  });

  it("sends an image to the chat composer", async () => {
    rows = [image()];
    renderGallery();
    await userEvent.click(await screen.findByLabelText("Open image: a lighthouse at dusk"));
    await userEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: /Use in chat/ }));
    expect(await screen.findByTestId("where")).toHaveTextContent("/chat?attachImage=i1");
  });

  it("deletes after confirmation", async () => {
    rows = [image()];
    renderGallery();
    await userEvent.click(await screen.findByLabelText("Open image: a lighthouse at dusk"));
    await userEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: /Delete/ }));
    await userEvent.click(await screen.findByRole("button", { name: "Delete" }));
    await waitFor(() => expect(deleted).toEqual(["i1"]));
    await screen.findByText("No images yet.");
  });

  it("explains when generation is not configured but still lists images", async () => {
    config = { enabled: false, providers: [], maxPerCall: 1, requireApproval: true };
    rows = [image()];
    renderGallery();
    expect(await screen.findByText(/Image generation is not configured/)).toBeInTheDocument();
    expect(await screen.findByLabelText("Open image: a lighthouse at dusk")).toBeInTheDocument();
    expect(screen.queryByLabelText("Image prompt")).not.toBeInTheDocument();
  });

  it("only fetches thumbnails that scroll into view", async () => {
    const fetched: string[] = [];
    server.use(
      http.get("*/api/images/:id/content", ({ params }) => {
        fetched.push(String(params.id));
        return new HttpResponse(PNG, { headers: { "Content-Type": "image/png" } });
      }),
    );
    const observed = new Map<Element, () => void>();
    class FakeObserver {
      cb: IntersectionObserverCallback;
      constructor(cb: IntersectionObserverCallback) {
        this.cb = cb;
      }
      observe(el: Element) {
        observed.set(el, () => this.cb([{ isIntersecting: true, target: el } as IntersectionObserverEntry], this as never));
      }
      disconnect() {}
      unobserve() {}
    }
    vi.stubGlobal("IntersectionObserver", FakeObserver);
    try {
      rows = [image({ id: "a", prompt: "first" }), image({ id: "b", prompt: "second" })];
      renderGallery();
      const second = await screen.findByLabelText("Open image: second");
      await screen.findByLabelText("Open image: first");
      expect(fetched).toEqual([]);
      observed.get(second)?.();
      await waitFor(() => expect(fetched).toEqual(["b"]));
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("pages with the last id once a full page is returned", async () => {
    vi.stubGlobal("IntersectionObserver", class { observe() {} disconnect() {} unobserve() {} });
    rows = Array.from({ length: 60 }, (_, i) => image({ id: `p${i}`, prompt: `prompt ${i}` }));
    renderGallery();
    await screen.findByRole("button", { name: "Load more" });
    await new Promise((r) => setTimeout(r, 500));
    await userEvent.click(screen.getByRole("button", { name: "Load more" }));
    await waitFor(() => expect(listUrls.some((u) => u.includes("before=p59"))).toBe(true));
    vi.unstubAllGlobals();
  });
});
