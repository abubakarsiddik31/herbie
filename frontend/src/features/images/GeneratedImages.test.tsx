import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { MemoryRouter } from "react-router";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { MAX_IMAGE_BYTES } from "@/lib/images";
import { GeneratedImages } from "./GeneratedImages";
import { blobToPendingImage, imageFileName } from "./useImages";

const PNG = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 1, 2, 3]);

const server = setupServer(
  http.get("*/api/images/img-ok/content", () => new HttpResponse(PNG, { headers: { "Content-Type": "image/png" } })),
  http.get("*/api/images/img-gone/content", () => HttpResponse.json({ error: { code: "not_found", message: "image not found" } }, { status: 404 })),
);

beforeAll(() => server.listen({ onUnhandledRequest: "error" }));
beforeEach(() => {
  URL.createObjectURL = vi.fn(() => "blob:generated");
  URL.revokeObjectURL = vi.fn();
});
afterEach(() => {
  cleanup();
  server.resetHandlers();
});
afterAll(() => server.close());

function renderImages(ui: React.ReactNode) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("GeneratedImages", () => {
  it("renders nothing without images", () => {
    renderImages(<GeneratedImages images={[]} />);
    expect(screen.queryByTestId("generated-images")).not.toBeInTheDocument();
  });

  it("loads the image with auth and offers download and a gallery link", async () => {
    renderImages(<GeneratedImages images={[{ id: "img-ok" }]} />);
    const img = await screen.findByAltText("Generated image");
    expect(img).toHaveAttribute("src", "blob:generated");
    expect(screen.getByLabelText("Download image")).toHaveAttribute("download", "herbie-img-ok.png");
    expect(screen.getByLabelText("Open in gallery")).toHaveAttribute("href", "/gallery?image=img-ok");
  });

  it("attaches the image to the next message when edit is clicked", async () => {
    const onUse = vi.fn();
    renderImages(<GeneratedImages images={[{ id: "img-ok" }]} onUseAsInput={onUse} />);
    await userEvent.click(await screen.findByLabelText("Edit this image in chat"));
    await waitFor(() => expect(onUse).toHaveBeenCalledTimes(1));
    const pending = onUse.mock.calls[0][0];
    expect(pending.mediaType).toBe("image/png");
    expect(pending.data).toBe(btoa(String.fromCharCode(...PNG)));
    expect(pending.previewUrl).toBe("blob:generated");
  });

  it("hides the edit action when no composer can take it", async () => {
    renderImages(<GeneratedImages images={[{ id: "img-ok" }]} />);
    await screen.findByAltText("Generated image");
    expect(screen.queryByLabelText("Edit this image in chat")).not.toBeInTheDocument();
  });

  it("shows a placeholder for a deleted image", async () => {
    renderImages(<GeneratedImages images={[{ id: "img-gone" }]} />);
    expect(await screen.findByText("Image no longer available")).toBeInTheDocument();
  });
});

describe("image helpers", () => {
  it("rejects images over the attachment cap", async () => {
    const big = new Blob([new Uint8Array(MAX_IMAGE_BYTES + 1)], { type: "image/png" });
    await expect(blobToPendingImage("abc12345", big)).rejects.toThrow(/too large/i);
  });

  it("names downloads after the id and type", () => {
    expect(imageFileName("12345678-aaaa", "image/jpeg")).toBe("herbie-12345678.jpg");
    expect(imageFileName("12345678-aaaa", "image/webp")).toBe("herbie-12345678.webp");
  });
});
