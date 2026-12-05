import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ReadAloud } from "@/features/voice/useReadAloud";
import { ArtifactActionsContext } from "./artifacts";
import { CodeBlock } from "./CodeBlock";

describe("CodeBlock", () => {
  it("renders non-previewable code blocks with language badge and copy button", async () => {
    const user = userEvent.setup();
    const writeSpy = vi.spyOn(navigator.clipboard, "writeText");
    render(
      <CodeBlock>
        <code className="language-python">{"def hello():\n    return 'world'"}</code>
      </CodeBlock>,
    );

    expect(screen.getByText("python")).toBeInTheDocument();
    expect(screen.queryByLabelText("View preview")).not.toBeInTheDocument();
    expect(screen.getByText(/def hello/)).toBeInTheDocument();

    const copyBtn = screen.getByRole("button", { name: "Copy code" });
    await user.click(copyBtn);
    expect(writeSpy).toHaveBeenCalledWith("def hello():\n    return 'world'");
    expect(screen.getByText("Copied")).toBeInTheDocument();
  });

  it("renders previewable svg block with preview and code tabs", async () => {
    const user = userEvent.setup();
    const svgCode = '<svg width="100" height="100"><circle cx="50" cy="50" r="40" fill="red" /></svg>';

    render(
      <CodeBlock>
        <code className="language-svg">{svgCode}</code>
      </CodeBlock>,
    );

    expect(screen.getByText("svg")).toBeInTheDocument();
    expect(screen.getByText("artifact")).toBeInTheDocument();

    // Default tab is preview
    expect(screen.getByTestId("svg-preview")).toBeInTheDocument();

    // Switch to Code tab
    const codeTab = screen.getByRole("button", { name: "View code" });
    await user.click(codeTab);
    expect(screen.getByText(svgCode)).toBeInTheDocument();

    // Switch back to Preview tab
    const previewTab = screen.getByRole("button", { name: "View preview" });
    await user.click(previewTab);
    expect(screen.getByTestId("svg-preview")).toBeInTheDocument();
  });

  it("renders previewable html block in a sandboxed iframe", async () => {
    const user = userEvent.setup();
    const htmlCode = "<h1>Interactive Mockup</h1><button>Click</button>";

    render(
      <CodeBlock>
        <code className="language-html">{htmlCode}</code>
      </CodeBlock>,
    );

    expect(screen.getByText("html")).toBeInTheDocument();
    const iframe = screen.getByTitle("HTML Preview") as HTMLIFrameElement;
    expect(iframe).toBeInTheDocument();
    expect(iframe.getAttribute("sandbox")).toBe("allow-scripts");
    expect(iframe.getAttribute("srcdoc")).toContain("<h1>Interactive Mockup</h1>");

    // Can reload the preview
    const reloadBtn = screen.getByLabelText("Reload preview");
    await user.click(reloadBtn);
    expect(screen.getByTitle("HTML Preview")).toBeInTheDocument();
  });

  it("renders mermaid diagram with loading state or rendered svg", async () => {
    render(
      <CodeBlock>
        <code className="language-mermaid">{"graph TD;\n  A-->B;"}</code>
      </CodeBlock>,
    );

    expect(screen.getByText("mermaid")).toBeInTheDocument();
    expect(screen.getByText("artifact")).toBeInTheDocument();
    // Loading indicator appears initially or SVG renders
    await waitFor(() => {
      const loading = screen.queryByTestId("mermaid-loading");
      const svg = screen.queryByTestId("mermaid-svg");
      const error = screen.queryByTestId("mermaid-error");
      expect(loading !== null || svg !== null || error !== null).toBe(true);
    });
  });

  it("opens fullscreen expanded dialog for artifacts", async () => {
    const user = userEvent.setup();
    render(
      <CodeBlock>
        <code className="language-html">{"<div>Expanded content</div>"}</code>
      </CodeBlock>,
    );

    const expandBtn = screen.getByLabelText("Expand view");
    await user.click(expandBtn);

    // Dialog content opens
    expect(screen.getByText("artifact preview")).toBeInTheDocument();
  });
});

describe("CodeBlock canvas artifacts", () => {
  const DOC = "# Plan\n\n- alpha\n- beta\n";

  function doc(lang = "document", body = DOC, props: { streaming?: boolean } = {}) {
    return (
      <CodeBlock {...props}>
        <code className={`language-${lang}`}>{body}</code>
      </CodeBlock>
    );
  }

  afterEach(() => {
    localStorage.clear();
    vi.restoreAllMocks();
  });

  it("renders a document fence as a rendered preview by default", () => {
    render(doc());
    expect(screen.getByText("artifact")).toBeInTheDocument();
    expect(within(screen.getByTestId("document-preview")).getByRole("heading", { name: "Plan" })).toBeInTheDocument();
    expect(screen.getAllByRole("listitem")).toHaveLength(2);
  });

  it("opens plain markdown and csv fences as code with a preview tab", async () => {
    const user = userEvent.setup();
    const { unmount } = render(doc("markdown"));
    expect(screen.queryByTestId("document-preview")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "View preview" }));
    expect(screen.getByTestId("document-preview")).toBeInTheDocument();
    unmount();

    render(doc("csv", "a,b\n1,2\n"));
    await user.click(screen.getByRole("button", { name: "View preview" }));
    const cells = within(screen.getByTestId("csv-preview")).getAllByRole("cell");
    expect(cells.map((c) => c.textContent)).toEqual(["a", "b", "1", "2"]);
  });

  it("does not execute raw html inside a markdown document", () => {
    render(doc("document", "hi <script>window.__pwned = 1</script><img src=x onerror=\"window.__pwned=1\">"));
    expect(document.querySelector("script")).toBeNull();
    expect(document.querySelector("img")).toBeNull();
  });

  it("edits inline, updates the live preview, and persists across remounts", async () => {
    const user = userEvent.setup();
    const { unmount } = render(doc());
    await user.click(screen.getByRole("button", { name: "Edit" }));
    const editor = screen.getByRole("textbox", { name: "Edit content" });
    expect(editor).toHaveValue(DOC);
    await user.clear(editor);
    await user.type(editor, "# Renamed");
    expect(screen.getByRole("heading", { name: "Renamed" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Stop editing" }));
    expect(screen.queryByRole("textbox", { name: "Edit content" })).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Renamed" })).toBeInTheDocument();
    unmount();

    render(doc());
    expect(screen.getByRole("heading", { name: "Renamed" })).toBeInTheDocument();
  });

  it("reverts edits to the generated version", async () => {
    const user = userEvent.setup();
    render(doc());
    await user.click(screen.getByRole("button", { name: "Edit" }));
    await user.type(screen.getByRole("textbox", { name: "Edit content" }), "extra line");
    await user.click(screen.getByRole("button", { name: "Revert edits" }));
    expect(screen.getByRole("textbox", { name: "Edit content" })).toHaveValue(DOC);
    expect(screen.queryByRole("button", { name: "Revert edits" })).not.toBeInTheDocument();
  });

  it("copies the edited text, not the generated text", async () => {
    const user = userEvent.setup();
    const writeSpy = vi.spyOn(navigator.clipboard, "writeText");
    render(doc("document", "# Plan"));
    await user.click(screen.getByRole("button", { name: "Edit" }));
    await user.type(screen.getByRole("textbox", { name: "Edit content" }), "!");
    await user.click(screen.getByRole("button", { name: "Copy code" }));
    expect(writeSpy).toHaveBeenCalledWith("# Plan!");
  });

  it("edits side by side with a live preview in the expanded view", async () => {
    const user = userEvent.setup();
    render(doc());
    await user.click(screen.getByRole("button", { name: "Expand view" }));
    const dialog = await screen.findByRole("dialog");
    await user.click(within(dialog).getByRole("button", { name: "Edit" }));
    const editor = within(dialog).getByRole("textbox", { name: "Edit content" });
    await user.clear(editor);
    await user.type(editor, "## Side");
    expect(within(dialog).getByRole("heading", { name: "Side" })).toBeInTheDocument();
  });

  describe("export", () => {
    function stubDownload() {
      const blobs: Blob[] = [];
      const names: string[] = [];
      Object.assign(URL, {
        createObjectURL: vi.fn((b: Blob) => {
          blobs.push(b);
          return "blob:x";
        }),
        revokeObjectURL: vi.fn(),
      });
      vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
        names.push(this.download);
      });
      return { blobs, names };
    }

    it("offers MD/PDF/DOCX/XLSX/PPTX for documents and downloads the edited content", async () => {
      const user = userEvent.setup();
      const { blobs, names } = stubDownload();
      render(doc());
      const select = screen.getByRole("combobox", { name: "Export as" });
      expect(within(select).getAllByRole("option").map((o) => o.textContent)).toEqual([
        "Export",
        "Markdown (.md)",
        "PDF (.pdf)",
        "Word (.docx)",
        "Excel (.xlsx)",
        "PowerPoint (.pptx)",
      ]);
      await user.click(screen.getByRole("button", { name: "Edit" }));
      await user.type(screen.getByRole("textbox", { name: "Edit content" }), "tail");
      await user.selectOptions(select, "md");
      expect(names).toEqual(["plan.md"]);
      expect(await blobs[0].text()).toBe(DOC + "tail");

      await user.selectOptions(select, "docx");
      expect(names).toEqual(["plan.md", "plan.docx"]);
      expect(blobs[1].type).toContain("wordprocessingml");
      expect(blobs[1].size).toBeGreaterThan(100);
    });

    it("exports csv as csv and xlsx", async () => {
      const user = userEvent.setup();
      const { names } = stubDownload();
      render(doc("csv", "a,b\n1,2\n"));
      const select = screen.getByRole("combobox", { name: "Export as" });
      await user.selectOptions(select, "csv");
      await user.selectOptions(select, "xlsx");
      expect(names).toEqual(["table.csv", "table.xlsx"]);
    });

    it("exports html, svg and mermaid source only", async () => {
      const user = userEvent.setup();
      const { names } = stubDownload();
      render(doc("html", "<p>hi</p>"));
      const select = screen.getByRole("combobox", { name: "Export as" });
      expect(within(select).getAllByRole("option")).toHaveLength(2);
      await user.selectOptions(select, "html");
      expect(names).toEqual(["document.html"]);
    });

    it("is absent for ordinary code blocks", () => {
      render(doc("python", "print(1)"));
      expect(screen.queryByRole("combobox", { name: "Export as" })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
    });
  });

  describe("listen", () => {
    const reader = (over: Record<string, unknown> = {}) =>
      ({
        supported: true,
        playingId: null,
        progress: null,
        paused: false,
        speak: vi.fn(),
        stop: vi.fn(),
        pause: vi.fn(),
        resume: vi.fn(),
        skip: vi.fn(),
        ...over,
      }) as unknown as ReadAloud;

    it("reads a document artifact aloud", async () => {
      const user = userEvent.setup();
      const r = reader();
      render(<ArtifactActionsContext.Provider value={{ reader: r }}>{doc("document", "# Plan")}</ArtifactActionsContext.Provider>);
      await user.click(screen.getByRole("button", { name: "Listen" }));
      expect(r.speak).toHaveBeenCalledWith(expect.stringMatching(/^artifact:/), "# Plan");
    });

    it("is not offered for other artifacts or without a reader", () => {
      render(<ArtifactActionsContext.Provider value={{ reader: reader() }}>{doc("csv", "a,b\n1,2")}</ArtifactActionsContext.Provider>);
      expect(screen.queryByRole("button", { name: "Listen" })).not.toBeInTheDocument();
    });
  });

  describe("iterate", () => {
    it("hands the current (edited) content to the page", async () => {
      const user = userEvent.setup();
      const onIterate = vi.fn();
      render(
        <ArtifactActionsContext.Provider value={{ onIterate }}>{doc("document", "# Plan")}</ArtifactActionsContext.Provider>,
      );
      await user.click(screen.getByRole("button", { name: "Ask Herbie to revise" }));
      expect(onIterate).toHaveBeenLastCalledWith({ language: "document", content: "# Plan", edited: false });
      await user.click(screen.getByRole("button", { name: "Edit" }));
      await user.type(screen.getByRole("textbox", { name: "Edit content" }), "!");
      await user.click(screen.getByRole("button", { name: "Ask Herbie to revise" }));
      expect(onIterate).toHaveBeenLastCalledWith({ language: "document", content: "# Plan!", edited: true });
    });

    it("is hidden where no chat can receive it", () => {
      render(doc());
      expect(screen.queryByRole("button", { name: "Ask Herbie to revise" })).not.toBeInTheDocument();
    });
  });

  it("locks editing and export while the answer is still streaming", () => {
    render(doc("document", "# Plan", { streaming: true }));
    expect(screen.queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
    expect(screen.queryByRole("combobox", { name: "Export as" })).not.toBeInTheDocument();
  });
});

describe("CodeBlock XSS hardening", () => {
  const evil = '<img src=x onerror="window.__pwned=1"><svg onload="window.__pwned=1"><script>window.__pwned=1</script><circle r="4"/></svg>';

  it("neutralizes event handlers and scripts in svg previews", () => {
    render(
      <CodeBlock>
        <code className="language-svg">{evil}</code>
      </CodeBlock>,
    );
    const html = screen.getByTestId("svg-preview").innerHTML;
    expect(html).not.toMatch(/onerror|onload|<script|<img/i);
    expect(html).toContain("<circle");
  });

  it("does not auto-render svg/html previews for untrusted content", () => {
    render(
      <CodeBlock untrusted>
        <code className="language-svg">{evil}</code>
      </CodeBlock>,
    );
    expect(screen.queryByTestId("svg-preview")).not.toBeInTheDocument();
    render(
      <CodeBlock untrusted>
        <code className="language-html">{"<h1>x</h1>"}</code>
      </CodeBlock>,
    );
    expect(screen.queryByTestId("html-preview")).not.toBeInTheDocument();
  });
});
