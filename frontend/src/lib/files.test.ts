import { describe, expect, it, vi } from "vitest";
import {
  extractFilesAndPrompt,
  formatPromptWithFiles,
  isSupportedDocOrCodeFile,
  MAX_ATTACHED_FILES,
  MAX_ATTACHED_CHARS,
} from "./files";

describe("files utility", () => {
  it("enforces max attached files and characters constants", () => {
    expect(MAX_ATTACHED_FILES).toBe(3);
    expect(MAX_ATTACHED_CHARS).toBe(400_000);
  });
  it("recognizes supported document and code files", () => {
    expect(isSupportedDocOrCodeFile(new File([], "app.py"))).toBe(true);
    expect(isSupportedDocOrCodeFile(new File([], "doc.pdf"))).toBe(true);
    expect(isSupportedDocOrCodeFile(new File([], "report.docx"))).toBe(true);
    expect(isSupportedDocOrCodeFile(new File([], "sheet.xlsx"))).toBe(true);
    expect(isSupportedDocOrCodeFile(new File([], "slides.pptx"))).toBe(true);
    expect(isSupportedDocOrCodeFile(new File([], "notes.md"))).toBe(true);
    expect(isSupportedDocOrCodeFile(new File([], "script.sh"))).toBe(true);
    expect(isSupportedDocOrCodeFile(new File([], "data.csv"))).toBe(true);
    expect(isSupportedDocOrCodeFile(new File([], "data.tsv"))).toBe(true);
    expect(isSupportedDocOrCodeFile(new File([], "binary.exe"))).toBe(false);
  });

  it("formats prompt with files properly", () => {
    const files = [
      {
        id: "1",
        name: "test.py",
        size: 100,
        type: "text/x-python",
        content: "print('hello')",
      },
    ];
    const formatted = formatPromptWithFiles("Explain this code", files);
    expect(formatted).toContain("--- File: test.py ---");
    expect(formatted).toContain("print('hello')");
    expect(formatted).toContain("Explain this code");
  });

  it("handles empty user prompt with default analysis instruction", () => {
    const files = [
      {
        id: "1",
        name: "data.json",
        size: 50,
        type: "application/json",
        content: "{\"status\": \"ok\"}",
      },
    ];
    const formatted = formatPromptWithFiles("", files);
    expect(formatted).toContain("Please analyze the attached file(s) above.");
  });

  it("extracts filenames and clean user prompt from formatted content", () => {
    const content = `--- File: sample.pdf ---
\`\`\`pdf
# Section 1
Detailed extracted text across paragraphs...

# Section 2
More lines of extracted document text...
\`\`\`

Can you give me a summary of this paper?`;

    const { filenames, files, userPrompt } = extractFilesAndPrompt(content);
    expect(filenames).toEqual(["sample.pdf"]);
    expect(files).toHaveLength(1);
    expect(files[0].name).toBe("sample.pdf");
    expect(files[0].ext).toBe("pdf");
    expect(files[0].content).toContain("Detailed extracted text");
    expect(userPrompt).toBe("Can you give me a summary of this paper?");
    expect(userPrompt).not.toContain("Detailed extracted text");
  });

  it("strips null bytes when processing text files", async () => {
    const { processAttachedFile } = await import("./files");
    const file = new File(["hello\0world\0!"], "test.txt", { type: "text/plain" });
    const processed = await processAttachedFile(file);
    expect(processed.content).toBe("helloworld!");
  });

  it("marks oversized files as persist-only instead of rejecting them", async () => {
    const { processAttachedFile, MAX_ATTACHED_CHARS } = await import("./files");
    const big = new File(["a".repeat(MAX_ATTACHED_CHARS + 1)], "big.txt", { type: "text/plain" });
    const processed = await processAttachedFile(big);
    expect(processed.persistOnly).toBe(true);
    expect(processed.content).toBe("");
    expect(processed.file).toBe(big);
  });

  it("refers to persist-only files by a note, not by content", () => {
    const formatted = formatPromptWithFiles("Summarise", [
      { id: "1", name: "huge.pdf", size: 30 << 20, type: "pdf", content: "", persistOnly: true },
    ]);
    expect(formatted).toContain('"huge.pdf"');
    expect(formatted).toContain("search_documents");
    expect(formatted).not.toContain("--- File:");
  });

  it("polls until attachments are ready", async () => {
    const api = await import("./api");
    const calls: string[] = [];
    const spy = vi.spyOn(api, "apiFetch").mockImplementation(async (path: string) => {
      calls.push(path);
      return { attachments: [{ id: "d1", filename: "a.pdf", status: calls.length < 2 ? "processing" : "ready" }] } as never;
    });
    const { waitForAttachments } = await import("./files");
    const left = await waitForAttachments("c1", ["d1"], { timeoutMs: 5_000, intervalMs: 1 });
    expect(left).toEqual([]);
    expect(calls.length).toBe(2);
    spy.mockRestore();
  });
});
