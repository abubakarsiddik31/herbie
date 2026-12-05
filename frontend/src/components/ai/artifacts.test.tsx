import { act, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { artifactInfo, buildIteratePrompt, useArtifactDraft } from "./artifacts";

afterEach(() => {
  localStorage.clear();
  vi.restoreAllMocks();
});

describe("artifactInfo", () => {
  it("opens document, html, svg and mermaid as preview and plain markdown/csv as code", () => {
    expect(artifactInfo("document")).toEqual({ kind: "document", defaultTab: "preview" });
    expect(artifactInfo("html")?.defaultTab).toBe("preview");
    expect(artifactInfo("md")).toEqual({ kind: "document", defaultTab: "code" });
    expect(artifactInfo("markdown")?.defaultTab).toBe("code");
    expect(artifactInfo("csv")).toEqual({ kind: "csv", defaultTab: "code" });
    expect(artifactInfo("python")).toBeNull();
    expect(artifactInfo("")).toBeNull();
  });
});

describe("buildIteratePrompt", () => {
  it("quotes the artifact and asks for a complete replacement", () => {
    const p = buildIteratePrompt({ language: "document", content: "# Hi", edited: false });
    expect(p).toContain("```document\n# Hi\n```");
    expect(p).toContain("complete updated artifact in a single `document` code block");
    expect(p.endsWith("Changes: ")).toBe(true);
  });

  it("says the user edited the artifact and normalizes markdown fences to document", () => {
    const p = buildIteratePrompt({ language: "md", content: "x", edited: true });
    expect(p).toContain("I edited it");
    expect(p).toContain("```document\nx\n```");
  });

  it("uses a longer fence when the content contains backtick fences", () => {
    const p = buildIteratePrompt({ language: "document", content: "```js\nx\n```", edited: false });
    expect(p).toContain("````document\n```js\nx\n```\n````");
  });
});

describe("useArtifactDraft", () => {
  it("saves edits, persists them per content, and reverts", () => {
    const first = renderHook(() => useArtifactDraft("original", true));
    expect(first.result.current.edited).toBeNull();
    act(() => first.result.current.save("changed"));
    expect(first.result.current.edited).toBe("changed");
    first.unmount();

    const again = renderHook(() => useArtifactDraft("original", true));
    expect(again.result.current.edited).toBe("changed");
    const other = renderHook(() => useArtifactDraft("different", true));
    expect(other.result.current.edited).toBeNull();

    act(() => again.result.current.revert());
    expect(again.result.current.edited).toBeNull();
    expect(renderHook(() => useArtifactDraft("original", true)).result.current.edited).toBeNull();
  });

  it("treats typing the original text back as no edit", () => {
    const { result } = renderHook(() => useArtifactDraft("original", true));
    act(() => result.current.save("changed"));
    act(() => result.current.save("original"));
    expect(result.current.edited).toBeNull();
  });

  it("does nothing while disabled (streaming)", () => {
    const { result } = renderHook(() => useArtifactDraft("original", false));
    act(() => result.current.save("changed"));
    expect(result.current.edited).toBeNull();
    expect(localStorage.length).toBe(0);
  });

  it("keeps edits in memory when storage is unavailable", () => {
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("quota");
    });
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("denied");
    });
    const { result } = renderHook(() => useArtifactDraft("original", true));
    act(() => result.current.save("changed"));
    expect(result.current.edited).toBe("changed");
  });
});
