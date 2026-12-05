import { renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import type { ReactNode } from "react";
import { afterAll, afterEach, beforeAll, describe, expect, it } from "vitest";
import { useForkShared, useImportConversations } from "./useImport";

let importBody = "";
let forkPassword: string | null = null;
const server = setupServer(
  http.post("*/api/conversations/import", async ({ request }) => {
    importBody = await request.text();
    return HttpResponse.json({ imported: 2 });
  }),
  http.post("*/api/shared/:token/fork", ({ request }) => {
    forkPassword = request.headers.get("X-Share-Password");
    return HttpResponse.json({ id: "c9", title: "Fork of x" }, { status: 201 });
  }),
);
beforeAll(() => server.listen({ onUnhandledRequest: "error" }));
afterEach(() => server.resetHandlers());
afterAll(() => server.close());

function wrapper({ children }: { children: ReactNode }) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return <QueryClientProvider client={client}>{children}</QueryClientProvider>;
}

describe("useImport", () => {
  it("uploads the raw export file", async () => {
    const { result } = renderHook(() => useImportConversations(), { wrapper });
    result.current.mutate(new File(['[{"name":"a"}]'], "conversations.json", { type: "application/json" }));
    await waitFor(() => expect(result.current.data).toEqual({ imported: 2 }));
    expect(importBody).toBe('[{"name":"a"}]');
  });

  it("forks a shared thread, passing the link password", async () => {
    const { result } = renderHook(() => useForkShared(), { wrapper });
    result.current.mutate({ token: "t1", password: "pw" });
    await waitFor(() => expect(result.current.data?.id).toBe("c9"));
    expect(forkPassword).toBe("pw");
  });
});
