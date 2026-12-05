import { createElement, type ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const api = vi.hoisted(() => ({ apiFetch: vi.fn() }));
vi.mock("@/lib/api", () => ({ ...api, ApiError: class extends Error {} }));

import { useAddWorkItem, useCancelFollowup, useDeleteWorkItem, useUpdateWorkItem, useWorklist } from "./useWorklist";

function wrapper() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return ({ children }: { children: ReactNode }) => createElement(QueryClientProvider, { client }, children);
}

beforeEach(() => {
  api.apiFetch.mockReset();
  api.apiFetch.mockResolvedValue({ items: [], followups: [] });
});

describe("worklist hooks", () => {
  it("loads the list for a bot and is disabled without one", async () => {
    const { result } = renderHook(() => useWorklist("b1"), { wrapper: wrapper() });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(api.apiFetch).toHaveBeenCalledWith("/api/bots/b1/worklist");
    api.apiFetch.mockClear();
    renderHook(() => useWorklist(null), { wrapper: wrapper() });
    expect(api.apiFetch).not.toHaveBeenCalled();
  });

  it("calls the item and follow-up endpoints", async () => {
    const w = wrapper();
    const add = renderHook(() => useAddWorkItem("b1"), { wrapper: w });
    await add.result.current.mutateAsync("Call Dana");
    expect(api.apiFetch).toHaveBeenLastCalledWith("/api/bots/b1/worklist", { method: "POST", json: { text: "Call Dana" } });

    const upd = renderHook(() => useUpdateWorkItem("b1"), { wrapper: w });
    await upd.result.current.mutateAsync({ itemId: "i1", status: "done" });
    expect(api.apiFetch).toHaveBeenLastCalledWith("/api/bots/b1/worklist/i1", { method: "PATCH", json: { status: "done" } });

    const del = renderHook(() => useDeleteWorkItem("b1"), { wrapper: w });
    await del.result.current.mutateAsync("i1");
    expect(api.apiFetch).toHaveBeenLastCalledWith("/api/bots/b1/worklist/i1", { method: "DELETE" });

    const cancel = renderHook(() => useCancelFollowup("b1"), { wrapper: w });
    await cancel.result.current.mutateAsync("f1");
    expect(api.apiFetch).toHaveBeenLastCalledWith("/api/bots/b1/followups/f1", { method: "DELETE" });
  });
});
