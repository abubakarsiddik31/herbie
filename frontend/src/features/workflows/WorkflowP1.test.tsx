import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { WorkflowRunsDialog } from "./WorkflowRunsDialog";
import { WorkflowSettingsDialog } from "./WorkflowSettingsDialog";
import { getNodeDefinition } from "./nodeTypes";
import type { Workflow } from "@/lib/types";

const run = {
  id: "run-1111-aaaa",
  workflowId: "wf-1",
  status: "success",
  triggerSource: "schedule",
  inputData: {},
  outputData: {},
  nodeResults: {
    n1: { nodeId: "n1", nodeName: "Fetch", nodeType: "http_request", status: "success", durationMs: 5, attempts: 3 },
  },
  durationMs: 12,
  createdAt: "2026-12-05T10:00:00Z",
  workflowVersion: 2,
};

const replayBodies: unknown[] = [];
const rollbackBodies: unknown[] = [];

const server = setupServer(
  http.get("*/api/workflows/wf-1/runs", () => HttpResponse.json({ runs: [run] })),
  http.post("*/api/workflows/wf-1/runs/:runId/replay", async ({ request }) => {
    replayBodies.push(await request.json());
    return HttpResponse.json({ run: { ...run, id: "run-2222-bbbb", triggerSource: "replay", replayOf: run.id } });
  }),
  http.get("*/api/workflows/wf-1/versions", () =>
    HttpResponse.json({
      versions: [
        { version: 3, name: "wf", note: "", createdAt: "2026-12-05T10:00:00Z" },
        { version: 2, name: "wf", note: "", createdAt: "2026-12-04T10:00:00Z" },
      ],
    }),
  ),
  http.post("*/api/workflows/wf-1/rollback", async ({ request }) => {
    rollbackBodies.push(await request.json());
    return HttpResponse.json({ id: "wf-1" });
  }),
);

beforeAll(() => server.listen({ onUnhandledRequest: "error" }));
afterEach(() => {
  cleanup();
  server.resetHandlers();
  replayBodies.length = 0;
  rollbackBodies.length = 0;
  vi.restoreAllMocks();
});
afterAll(() => server.close());

function withClient(ui: React.ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

const workflow: Workflow = {
  id: "wf-1",
  name: "wf",
  description: "",
  triggerType: "schedule",
  nodes: [],
  edges: [],
  exposeAsTool: false,
  toolName: "",
  toolDescription: "",
  isActive: true,
  createdAt: "2026-12-01T00:00:00Z",
  updatedAt: "2026-12-01T00:00:00Z",
  scheduleCron: "0 9 * * 1-5",
  scheduleTimezone: "Europe/Berlin",
  version: 3,
};

describe("workflow P1 UI", () => {
  it("registers the schedule trigger and loop nodes", () => {
    expect(getNodeDefinition("schedule").category).toBe("trigger");
    expect(getNodeDefinition("loop").defaultData).toMatchObject({ maxIterations: 100 });
  });

  it("replays a run, optionally pinned to the run's graph version", async () => {
    const user = userEvent.setup();
    withClient(<WorkflowRunsDialog workflowId="wf-1" open onOpenChange={() => {}} />);
    expect(await screen.findByText(/3 attempts/)).toBeInTheDocument();

    await user.click(await screen.findByRole("button", { name: /^Replay$/ }));
    await waitFor(() => expect(replayBodies).toEqual([{ useRunVersion: false }]));

    const pinned = await screen.findByRole("button", { name: /Replay on v2/ });
    await waitFor(() => expect(pinned).toBeEnabled());
    await user.click(pinned);
    await waitFor(() => expect(replayBodies).toEqual([{ useRunVersion: false }, { useRunVersion: true }]));
  });

  it("shows schedule settings and version history with rollback", async () => {
    const user = userEvent.setup();
    const onSave = vi.fn();
    vi.spyOn(window, "confirm").mockReturnValue(true);
    withClient(<WorkflowSettingsDialog workflow={workflow} open onOpenChange={() => {}} onSave={onSave} />);

    expect(screen.getByDisplayValue("0 9 * * 1-5")).toBeInTheDocument();
    expect((screen.getByLabelText("Timezone") as HTMLSelectElement).value).toBe("Europe/Berlin");

    await user.click(await screen.findByRole("button", { name: "Restore" }));
    await waitFor(() => expect(rollbackBodies).toEqual([{ version: 2 }]));

    await user.click(screen.getByRole("button", { name: /Save Changes/ }));
    expect(onSave).toHaveBeenCalledWith(
      expect.objectContaining({ triggerType: "schedule", scheduleCron: "0 9 * * 1-5", scheduleTimezone: "Europe/Berlin" }),
    );
  });
});
