import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderHook, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { toast } from "sonner";
import { useAuth } from "@/stores/auth";
import { useMediaTranscriptions } from "./useMediaTranscriptions";

vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

let rows: unknown[] = [];
let listed = 0;
const server = setupServer(
  http.get("*/api/conversations/c1/attachments", () => {
    listed++;
    return HttpResponse.json({ attachments: rows });
  }),
);

beforeAll(() => server.listen({ onUnhandledRequest: "error" }));
beforeEach(() => {
  useAuth.setState({ user: { id: "u1", email: "a@b.co" }, accessToken: "tok" });
  rows = [];
  listed = 0;
  vi.clearAllMocks();
});
afterEach(() => {
  server.resetHandlers();
  useAuth.getState().clear();
});
afterAll(() => server.close());

function wrap() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return ({ children }: { children: React.ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
}

describe("useMediaTranscriptions", () => {
  it("makes no request until enabled", async () => {
    renderHook(() => useMediaTranscriptions("c1", false), { wrapper: wrap() });
    await new Promise((r) => setTimeout(r, 30));
    expect(listed).toBe(0);
  });

  it("lists only unfinished and failed media", async () => {
    rows = [
      { id: "a", filename: "a.mp3", mime: "audio/mpeg", status: "processing", progress: 10 },
      { id: "b", filename: "b.pdf", mime: "application/pdf", status: "processing" },
      { id: "c", filename: "c.mp3", mime: "audio/mpeg", status: "ready" },
      { id: "d", filename: "d.wav", mime: "audio/wav", status: "failed", error: "bad" },
    ];
    const { result } = renderHook(() => useMediaTranscriptions("c1", true), { wrapper: wrap() });
    await waitFor(() => expect(result.current.items.map((i) => i.id)).toEqual(["a", "d"]));
  });

  it("toasts when a transcription finishes", async () => {
    rows = [{ id: "a", filename: "a.mp3", mime: "audio/mpeg", status: "processing", progress: 50 }];
    const { result } = renderHook(() => useMediaTranscriptions("c1", true), { wrapper: wrap() });
    await waitFor(() => expect(result.current.items).toHaveLength(1));
    rows = [{ id: "a", filename: "a.mp3", mime: "audio/mpeg", status: "ready", progress: 100 }];
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("a.mp3 is transcribed and searchable"), { timeout: 6000 });
    expect(result.current.items).toHaveLength(0);
  });

  it("retries a failed transcription", async () => {
    rows = [{ id: "d", filename: "d.wav", mime: "audio/wav", status: "failed", error: "bad" }];
    let retried = "";
    server.use(
      http.post("*/api/documents/:id/retry", ({ params }) => {
        retried = String(params.id);
        return HttpResponse.json({});
      }),
    );
    const { result } = renderHook(() => useMediaTranscriptions("c1", true), { wrapper: wrap() });
    await waitFor(() => expect(result.current.items).toHaveLength(1));
    result.current.retry("d");
    await waitFor(() => expect(retried).toBe("d"));
  });
});
