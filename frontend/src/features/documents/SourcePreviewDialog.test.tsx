import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { SourcePreviewDialog } from "./SourcePreviewDialog";

const server = setupServer(
  http.get("*/api/documents/:id/pages/:page", ({ params }) => {
    if (params.id === "doc-1" && params.page === "3") {
      return HttpResponse.json({
        documentId: "doc-1",
        filename: "scan.pdf",
        page: 3,
        pageCount: 7,
        text: "Total due is 4200 dollars.",
        ocr: true,
      });
    }
    return HttpResponse.json({ error: { code: "not_found", message: "page not found" } }, { status: 404 });
  }),
);

beforeAll(() => server.listen({ onUnhandledRequest: "error" }));
afterEach(() => server.resetHandlers());
afterAll(() => server.close());

function renderDialog(ui: React.ReactElement) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

describe("SourcePreviewDialog", () => {
  it("shows the cited page text, page number and OCR badge", async () => {
    const onOpenDocument = vi.fn();
    renderDialog(
      <SourcePreviewDialog open onOpenChange={vi.fn()} title="scan.pdf" documentId="doc-1" page={3} onOpenDocument={onOpenDocument} />,
    );
    expect(await screen.findByText("Total due is 4200 dollars.")).toBeInTheDocument();
    expect(screen.getByText("Page 3 of 7")).toBeInTheDocument();
    expect(screen.getByText("OCR")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /open full document/i }));
    expect(onOpenDocument).toHaveBeenCalled();
  });

  it("explains when the page is unavailable", async () => {
    renderDialog(<SourcePreviewDialog open onOpenChange={vi.fn()} title="scan.pdf" documentId="doc-1" page={9} />);
    expect(await screen.findByRole("alert")).toHaveTextContent(/not available/i);
  });
});
