import { act } from "react";
import { renderHook } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { toast } from "sonner";
import { useChat } from "./useChat";

vi.mock("sonner", () => ({ toast: { error: vi.fn(), success: vi.fn() } }));
import { useAuth } from "@/stores/auth";

const sseBody = (frames: string[]) =>
  new ReadableStream({
    start(controller) {
      for (const frame of frames) controller.enqueue(new TextEncoder().encode(frame));
      controller.close();
    },
  });

const server = setupServer(
  http.post("*/api/auth/refresh", () => HttpResponse.json({ accessToken: "fresh" })),
  http.post("*/api/conversations/c1/messages", ({ request }) => {
    if (request.headers.get("Authorization") !== "Bearer fresh") {
      return HttpResponse.json({ error: { code: "unauthorized", message: "expired" } }, { status: 401 });
    }
    return new HttpResponse(
      sseBody([
        'event: delta\ndata: {"text":"pong"}\n\n',
        'event: done\ndata: {"messageId":"m1","inputTokens":1,"outputTokens":2,"requests":1,"costUsd":0.00001}\n\n',
      ]),
      { headers: { "Content-Type": "text/event-stream" } },
    );
  }),
);

beforeAll(() => {
  server.listen({ onUnhandledRequest: "error" });
});
beforeEach(() => {
  useAuth.setState({ user: { id: "u", email: "a@b.co" }, accessToken: "stale" });
});
afterEach(() => server.resetHandlers());
afterAll(() => server.close());

describe("useChat regenerate", () => {
  it("sends the model override for one regenerated branch", async () => {
    let body: unknown = null;
    server.use(
      http.post("*/api/conversations/c1/regenerate", async ({ request }) => {
        body = await request.json();
        return new HttpResponse(
          sseBody([
            'event: delta\ndata: {"text":"again"}\n\n',
            'event: done\ndata: {"messageId":"m2","inputTokens":1,"outputTokens":1,"requests":1,"costUsd":0.00001,"model":"gemini-3.5-pro"}\n\n',
          ]),
          { headers: { "Content-Type": "text/event-stream" } },
        );
      }),
    );
    const { result } = renderHook(() => useChat());
    act(() => {
      result.current.setMessages([
        { id: "u1", role: "user", content: "hi", truncated: false, createdAt: "2026-01-01T00:00:00Z" },
      ]);
    });
    await act(async () => {
      await result.current.regenerate("c1", "gemini-3.5-pro");
    });
    expect(body).toEqual({ model: "gemini-3.5-pro" });
    expect(result.current.messages.find((m) => m.role === "assistant")?.content).toBe("again");
  });
});

describe("useChat send", () => {
  it("refreshes once on 401 and retries the SSE stream with the new token", async () => {
    const { result } = renderHook(() => useChat());
    await act(async () => {
      await result.current.send("hi", "c1");
    });
    const assistant = result.current.messages.find((m) => m.role === "assistant");
    expect(assistant?.content).toBe("pong");
    expect(useAuth.getState().accessToken).toBe("fresh");
  });

  it("records an auto-fallback in the run trace", async () => {
    server.use(
      http.post("*/api/conversations/c1/messages", () =>
        new HttpResponse(
          sseBody([
            'event: meta\ndata: {"type":"fallback","requested":"auto","used":"gemini-3.5-flash"}\n\n',
            'event: delta\ndata: {"text":"hi"}\n\n',
            'event: done\ndata: {"messageId":"m1","inputTokens":1,"outputTokens":2,"requests":1,"costUsd":0.00001,"model":"gemini-3.5-flash"}\n\n',
          ]),
          { headers: { "Content-Type": "text/event-stream" } },
        ),
      ),
    );
    const { result } = renderHook(() => useChat());
    await act(async () => {
      await result.current.send("hi", "c1");
    });
    expect(result.current.trace).toContain("fell back to gemini-3.5-flash");
  });

  it("surfaces history compaction in the run trace", async () => {
    server.use(
      http.post("*/api/conversations/c1/messages", () =>
        new HttpResponse(
          sseBody([
            'event: meta\ndata: {"type":"compacted"}\n\n',
            'event: delta\ndata: {"text":"hi"}\n\n',
            'event: done\ndata: {"messageId":"m1","inputTokens":1,"outputTokens":2,"requests":1,"costUsd":0.00001}\n\n',
          ]),
          { headers: { "Content-Type": "text/event-stream" } },
        ),
      ),
    );
    const { result } = renderHook(() => useChat());
    await act(async () => {
      await result.current.send("hi", "c1");
    });
    expect(result.current.trace).toContain("earlier history summarized");
  });

  it("shows MCP tool progress in the run trace, collapsing ticks of the same tool", async () => {
    server.use(
      http.post("*/api/conversations/c1/messages", () =>
        new HttpResponse(
          sseBody([
            'event: meta\ndata: {"type":"tool_progress","name":"mcp_x_slow","completed":1,"total":3,"message":"fetching"}\n\n',
            'event: meta\ndata: {"type":"tool_progress","name":"mcp_x_slow","completed":2,"total":3,"message":"parsing"}\n\n',
            'event: delta\ndata: {"text":"hi"}\n\n',
            'event: done\ndata: {"messageId":"m1","inputTokens":1,"outputTokens":2,"requests":1,"costUsd":0.00001}\n\n',
          ]),
          { headers: { "Content-Type": "text/event-stream" } },
        ),
      ),
    );
    const { result } = renderHook(() => useChat());
    await act(async () => {
      await result.current.send("hi", "c1");
    });
    const lines = result.current.trace.filter((l) => l.includes("2/3") || l.includes("1/3"));
    expect(lines).toHaveLength(1);
    expect(lines[0]).toContain("2/3");
    expect(lines[0]).toContain("parsing");
  });

  it("surfaces run_active as a retryable error", async () => {
    server.use(
      http.get("*/api/conversations/c1/run", () => HttpResponse.json({ active: false })),
      http.post("*/api/conversations/c1/messages", () =>
        HttpResponse.json(
          { error: { code: "run_active", message: "A run is in progress" } },
          { status: 409 },
        ),
      ),
    );
    const onDone = vi.fn();
    const { result } = renderHook(() => useChat(onDone));
    await act(async () => {
      await expect(result.current.send("hi", "c1")).rejects.toThrow("A run is in progress");
    });
    const assistant = result.current.messages.find((m) => m.role === "assistant");
    expect(assistant).toMatchObject({ streaming: false, error: "A run is in progress" });
    expect(result.current.status).toBe("error");
    expect(result.current.canRetry).toBe(true);
    expect(onDone).toHaveBeenCalled();
  });

  it("tracks context status and compaction updates from stream frames", async () => {
    server.use(
      http.post("*/api/conversations/c1/messages", () =>
        new HttpResponse(
          sseBody([
            'event: meta\ndata: {"type":"context","estimatedTokens":2400,"thresholdTokens":40000,"keepRecent":10,"exact":true,"breakdown":{"systemTokens":800,"memoryTokens":100,"instructionsTokens":50,"historyTokens":1500,"promptTokens":60,"attachmentTokens":0,"totalTokens":2400,"exact":true,"model":"gemini-3.5-flash"}}\n\n',
            'event: meta\ndata: {"type":"compacted","thresholdTokens":40000,"keepRecent":10}\n\n',
            'event: delta\ndata: {"text":"hello"}\n\n',
            'event: done\ndata: {"messageId":"m1","inputTokens":10,"outputTokens":5,"requests":1,"costUsd":0.00001,"contextTokens":2415,"thresholdTokens":40000,"keepRecent":10}\n\n',
          ]),
          { headers: { "Content-Type": "text/event-stream" } },
        ),
      ),
    );
    const { result } = renderHook(() => useChat());
    await act(async () => {
      await result.current.send("hi", "c1");
    });
    expect(result.current.contextStatus).toMatchObject({
      estimatedTokens: 2415,
      thresholdTokens: 40000,
      keepRecent: 10,
      compacted: true,
      exact: false,
      breakdown: { totalTokens: 2415, exact: false, model: "gemini-3.5-flash" },
    });
  });
});

describe("useChat continue", () => {
  it("streams a continuation and replaces trailing assistant rows", async () => {
    server.use(
      http.post("*/api/conversations/c1/continue", () =>
        new HttpResponse(
          sseBody([
            'event: delta\ndata: {"text":" more text"}\n\n',
            'event: done\ndata: {"messageId":"a2","inputTokens":1,"outputTokens":1,"requests":1,"costUsd":0}\n\n',
          ]),
          { headers: { "Content-Type": "text/event-stream" } },
        ),
      ),
    );
    const { result } = renderHook(() => useChat());
    act(() =>
      result.current.setMessages([
        { id: "u1", role: "user", content: "question", truncated: false, createdAt: "" },
        { id: "a1", role: "assistant", content: "partial", truncated: true, createdAt: "" },
      ]),
    );
    await act(async () => {
      await result.current.continueRun("c1");
    });
    const assistant = result.current.messages[result.current.messages.length - 1];
    expect(assistant.role).toBe("assistant");
    expect(assistant.content).toContain("more text");
    expect(result.current.messages.filter((m) => m.role === "user")).toHaveLength(1);
    expect(result.current.messages.filter((m) => m.role === "assistant")).toHaveLength(2);
    expect(result.current.messages[1].content).toBe("partial");
  });
});

describe("useChat idempotent sends", () => {
  it("sends a clientMessageId and treats duplicate_send as already stored", async () => {
    const captured: { body: Record<string, unknown> | null } = { body: null };
    server.use(
      http.post("*/api/conversations/c1/messages", async ({ request }) => {
        captured.body = (await request.json()) as Record<string, unknown>;
        return HttpResponse.json(
          { error: { code: "duplicate_send", message: "already sent" } },
          { status: 409 },
        );
      }),
    );
    const onDone = vi.fn();
    const { result } = renderHook(() => useChat(onDone));
    await act(async () => {
      await result.current.send("hi", "c1");
    });
    expect(captured.body?.clientMessageId).toEqual(expect.any(String));
    expect(onDone).toHaveBeenCalled();
    expect(result.current.status).toBe("idle");
    expect(result.current.messages).toHaveLength(0);
  });
});

describe("useChat prompt id remap", () => {
  it("replaces the optimistic user id with the persisted prompt row id", async () => {
    server.use(
      http.post("*/api/conversations/c1/messages", () =>
        new HttpResponse(
          sseBody([
            'event: delta\ndata: {"text":"pong"}\n\n',
            'event: done\ndata: {"messageId":"m1","promptMessageId":"srv-user","inputTokens":1,"outputTokens":2,"requests":1,"costUsd":0.00001}\n\n',
          ]),
          { headers: { "Content-Type": "text/event-stream" } },
        ),
      ),
    );
    const { result } = renderHook(() => useChat());
    await act(async () => {
      await result.current.send("hi", "c1");
    });
    const user = result.current.messages.find((m) => m.role === "user");
    expect(user?.id).toBe("srv-user");
  });
});

describe("useChat budget errors", () => {
  beforeEach(() => {
    vi.mocked(toast.error).mockClear();
    server.use(http.get("*/api/conversations/c1/run", () => HttpResponse.json({ active: false })));
  });

  it("toasts the reset time when the server answers 429 budget_exceeded", async () => {
    server.use(
      http.post("*/api/conversations/c1/messages", () =>
        HttpResponse.json(
          {
            error: {
              code: "budget_exceeded", message: "usage budget reached",
              window: "daily", metric: "tokens", limit: 1000, used: 1000, resetsAt: "2026-12-05T00:00:00.000Z",
            },
          },
          { status: 429 },
        ),
      ),
    );
    const { result } = renderHook(() => useChat());
    await act(async () => {
      await expect(result.current.send("hi", "c1")).rejects.toMatchObject({ code: "budget_exceeded", status: 429 });
    });
    expect(toast.error).toHaveBeenCalledTimes(1);
    const text = vi.mocked(toast.error).mock.calls[0][0] as string;
    expect(text).toContain("daily token budget");
    expect(text).toContain("Dec 5, 00:00 UTC");
  });

  it("toasts a suspension message on 403 account_suspended", async () => {
    server.use(
      http.post("*/api/conversations/c1/messages", () =>
        HttpResponse.json({ error: { code: "account_suspended", message: "account suspended" } }, { status: 403 }),
      ),
    );
    const { result } = renderHook(() => useChat());
    await act(async () => {
      await expect(result.current.send("hi", "c1")).rejects.toMatchObject({ code: "account_suspended" });
    });
    expect(vi.mocked(toast.error).mock.calls[0][0]).toContain("suspended");
  });

  it("toasts when a run is cut off mid-stream by the budget", async () => {
    server.use(
      http.post("*/api/conversations/c1/messages", () =>
        new HttpResponse(
          sseBody([
            'event: delta\ndata: {"text":"par"}\n\n',
            'event: error\ndata: {"stage":"budget","message":"usage budget reached"}\n\n',
          ]),
          { headers: { "Content-Type": "text/event-stream" } },
        ),
      ),
    );
    const { result } = renderHook(() => useChat());
    await act(async () => {
      await result.current.send("hi", "c1");
    });
    expect(toast.error).toHaveBeenCalledTimes(1);
    expect(result.current.status).toBe("error");
  });
});

describe("useChat voice messages", () => {
  const clip = { id: "clip-1", mime: "audio/webm", durationMs: 3000, transcript: "what is on my calendar" };

  it("sends the clip ids and shows the transcript in the optimistic message", async () => {
    let body: Record<string, unknown> = {};
    server.use(
      http.post("*/api/conversations/c1/messages", async ({ request }) => {
        body = (await request.json()) as Record<string, unknown>;
        return new HttpResponse(
          sseBody([
            'event: delta\ndata: {"text":"ok"}\n\n',
            'event: done\ndata: {"messageId":"m1","inputTokens":1,"outputTokens":1,"requests":1,"costUsd":0}\n\n',
          ]),
          { headers: { "Content-Type": "text/event-stream" } },
        );
      }),
    );
    const { result } = renderHook(() => useChat());
    await act(async () => {
      await result.current.send("", "c1", undefined, undefined, undefined, undefined, [clip]);
    });
    expect(body.audioIds).toEqual(["clip-1"]);
    const user = result.current.messages.find((m) => m.role === "user");
    expect(user?.content).toBe("🎙️ what is on my calendar");
    expect(user?.audio).toEqual([clip]);
  });

  it("puts typed text before the transcript", async () => {
    const { withTranscripts } = await import("./useChat");
    expect(withTranscripts("look at this", [clip])).toBe("look at this\n\n🎙️ what is on my calendar");
    expect(withTranscripts("plain")).toBe("plain");
  });
});
