import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { useRef, useState } from "react";
import { MemoryRouter } from "react-router";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from "vitest";
import type { Skill } from "@/lib/types";
import { filterSkills, slashTrigger, useSkillSlash } from "./useSkillSlash";

const stamp = "2026-01-01T00:00:00.000Z";
function skill(over: Partial<Skill>): Skill {
  return {
    id: over.name ?? "x",
    name: "x",
    description: "d",
    steps: "s",
    source: "user",
    enabled: true,
    createdAt: stamp,
    updatedAt: stamp,
    ...over,
  };
}

let skills: Skill[] = [];
let requests = 0;
const server = setupServer(
  http.get("*/api/skills", () => {
    requests++;
    return HttpResponse.json({ skills, limit: 50 });
  }),
);
beforeAll(() => server.listen({ onUnhandledRequest: "error" }));
beforeEach(() => {
  requests = 0;
  skills = [
    skill({ name: "expense-report", description: "File the weekly expenses" }),
    skill({ name: "standup", description: "Daily standup summary", source: "bot" }),
    skill({ name: "old-process", description: "retired", enabled: false }),
  ];
});
afterEach(() => {
  cleanup();
  server.resetHandlers();
});
afterAll(() => server.close());

describe("slashTrigger", () => {
  it("opens at message start or after whitespace", () => {
    expect(slashTrigger("/", 1)).toEqual({ query: "", start: 0 });
    expect(slashTrigger("/exp", 4)).toEqual({ query: "exp", start: 0 });
    expect(slashTrigger("please run /sta", 15)).toEqual({ query: "sta", start: 11 });
    expect(slashTrigger("a\n/x", 4)).toEqual({ query: "x", start: 2 });
  });
  it("ignores slashes inside words, paths and finished tokens", () => {
    expect(slashTrigger("src/app", 7)).toBeNull();
    expect(slashTrigger("http://x", 8)).toBeNull();
    expect(slashTrigger("/standup go", 11)).toBeNull();
    expect(slashTrigger("no slash", 8)).toBeNull();
  });
});

describe("filterSkills", () => {
  it("lists only enabled skills, prefix matches first", () => {
    const list = [skill({ name: "weekly-standup" }), skill({ name: "standup" }), skill({ name: "off", enabled: false })];
    expect(filterSkills(list, "").map((s) => s.name)).toEqual(["weekly-standup", "standup"]);
    expect(filterSkills(list, "stand").map((s) => s.name)).toEqual(["standup", "weekly-standup"]);
    expect(filterSkills(list, "zzz")).toEqual([]);
  });
});

function Harness() {
  const [value, setValue] = useState("");
  const ref = useRef<HTMLTextAreaElement | null>(null);
  const slash = useSkillSlash({ value, setValue, textareaRef: ref });
  return (
    <div className="relative">
      {slash.menu}
      <textarea
        aria-label="composer"
        ref={ref}
        value={value}
        onChange={(e) => {
          setValue(e.target.value);
          slash.onChange(e.target.value, e.target.selectionStart);
        }}
        onKeyDown={(e) => void slash.onKeyDown(e)}
      />
    </div>
  );
}

function renderHarness() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <Harness />
      </MemoryRouter>
    </QueryClientProvider>,
  );
  return screen.getByLabelText("composer") as HTMLTextAreaElement;
}

describe("useSkillSlash", () => {
  it("does not fetch skills until a slash is typed", async () => {
    const box = renderHarness();
    await userEvent.type(box, "hello");
    expect(requests).toBe(0);
    expect(screen.queryByRole("listbox")).toBeNull();
  });

  it("opens on / and lists enabled skills", async () => {
    const box = renderHarness();
    await userEvent.type(box, "/");
    expect(await screen.findByRole("listbox", { name: "Skills" })).toBeInTheDocument();
    expect(screen.getByText("/expense-report")).toBeInTheDocument();
    expect(screen.getByText("/standup")).toBeInTheDocument();
    expect(screen.queryByText("/old-process")).toBeNull();
    expect(screen.getByText("Bot")).toBeInTheDocument();
  });

  it("filters as you type and inserts a reference on Enter", async () => {
    const box = renderHarness();
    await userEvent.type(box, "run /stan");
    expect(await screen.findByText("/standup")).toBeInTheDocument();
    expect(screen.queryByText("/expense-report")).toBeNull();
    await userEvent.keyboard("{Enter}");
    expect(box.value).toBe("run /standup ");
    expect(screen.queryByRole("listbox")).toBeNull();
  });

  it("navigates with arrows and selects with a click", async () => {
    const box = renderHarness();
    await userEvent.type(box, "/");
    await screen.findByRole("listbox");
    await userEvent.keyboard("{ArrowDown}{Enter}");
    expect(box.value).toBe("/standup ");

    await userEvent.type(box, "then /");
    await userEvent.click(await screen.findByRole("option", { name: /expense-report/ }));
    expect(box.value).toBe("/standup then /expense-report ");
  });

  it("closes on Escape and stays out of the way when nothing matches", async () => {
    const box = renderHarness();
    await userEvent.type(box, "/");
    await screen.findByRole("listbox");
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("listbox")).toBeNull();

    await userEvent.type(box, "usr/bin");
    expect(screen.queryByRole("listbox")).toBeNull();
    await userEvent.clear(box);
    await userEvent.type(box, "/zzz");
    await screen.findByDisplayValue("/zzz");
    expect(screen.queryByRole("listbox")).toBeNull();
    expect(screen.queryByRole("status")).toBeNull();
  });

  it("points to the library when there are no skills", async () => {
    skills = [];
    const box = renderHarness();
    await userEvent.type(box, "/");
    expect(await screen.findByText(/No skills yet/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Create one" })).toHaveAttribute("href", "/skills");
  });
});
