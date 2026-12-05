import { describe, expect, it } from "vitest";
import { exportArtifact, exportFormatsFor, slugify } from "./index";
import { createZip, readZip } from "./zip";
import { parseMarkdown } from "./markdown";
import { csvToMarkdown, parseCsv, sheetsFromMarkdown, sheetsToXlsx } from "./xlsx";
import { markdownToDocx } from "./docx";
import { markdownToPdf } from "./pdf";
import { slidesFromMarkdown, slidesToPptx } from "./pptx";

const dec = new TextDecoder();
const DOC = `# Quarterly Report

Intro with **bold**, *italic*, \`code\` and a [link](https://example.com).

## Numbers

| Region | Revenue |
| --- | --- |
| EMEA | 1200 |
| APAC | 007 |

- one
- two

1. first
2. second

> quoted

\`\`\`go
fmt.Println("hi")
\`\`\`

---

## Next steps

Ship it.
`;

function parts(bytes: Uint8Array) {
  return readZip(bytes);
}

function assertXml(bytes: Uint8Array) {
  for (const [name, data] of parts(bytes)) {
    if (!/\.(xml|rels)$/.test(name)) continue;
    const doc = new DOMParser().parseFromString(dec.decode(data), "application/xml");
    expect(doc.getElementsByTagName("parsererror"), `${name} must be well-formed`).toHaveLength(0);
  }
}

describe("zip", () => {
  it("round-trips entries and verifies CRCs", () => {
    const z = createZip([
      { name: "a.txt", data: "hello" },
      { name: "dir/b.bin", data: new Uint8Array([1, 2, 3]) },
    ]);
    const m = readZip(z);
    expect(dec.decode(m.get("a.txt"))).toBe("hello");
    expect([...m.get("dir/b.bin")!]).toEqual([1, 2, 3]);
  });

  it("detects corruption", () => {
    const z = createZip([{ name: "a.txt", data: "hello world" }]);
    z[30 + "a.txt".length + 2] ^= 0xff;
    expect(() => readZip(z)).toThrow(/crc/);
  });
});

describe("markdown model", () => {
  it("parses the supported block types", () => {
    const types = parseMarkdown(DOC).map((b) => b.type);
    expect(types).toEqual(["heading", "paragraph", "heading", "table", "list", "list", "quote", "code", "rule", "heading", "paragraph"]);
  });

  it("keeps escaped pipes inside table cells", () => {
    const [t] = parseMarkdown(csvToMarkdown([["a", "b|c"], ["1", "2"]]));
    expect(t).toMatchObject({ type: "table", header: ["a", "b|c"], rows: [["1", "2"]] });
  });
});

describe("csv", () => {
  it("handles quotes, escaped quotes and embedded newlines", () => {
    expect(parseCsv('a,"b,c","d ""q"""\n1,"x\ny",3\n')).toEqual([
      ["a", "b,c", 'd "q"'],
      ["1", "x\ny", "3"],
    ]);
  });

  it("pads ragged rows when rendering markdown", () => {
    expect(csvToMarkdown([["a", "b"], ["1"]])).toBe("| a | b |\n| --- | --- |\n| 1 |  |");
  });
});

describe("docx", () => {
  it("emits a well-formed package with headings, runs and a gridded table", () => {
    const bytes = markdownToDocx(DOC);
    assertXml(bytes);
    const p = parts(bytes);
    expect([...p.keys()]).toEqual(
      expect.arrayContaining(["[Content_Types].xml", "_rels/.rels", "word/document.xml", "word/styles.xml"]),
    );
    const body = dec.decode(p.get("word/document.xml"));
    expect(body).toContain('w:pStyle w:val="Heading1"');
    expect(body).toContain("Quarterly Report");
    expect(body).toContain("<w:tblGrid><w:gridCol");
    expect(body).toMatch(/<w:rPr><w:rFonts[^>]*\/><w:b\/>|<w:rPr><w:b\/>/);
  });

  it("escapes markup and strips control characters", () => {
    const body = dec.decode(parts(markdownToDocx("a <b> & \u0001 c")).get("word/document.xml"));
    expect(body).toContain("a &lt;b&gt; &amp;  c");
  });
});

describe("xlsx", () => {
  it("makes one sheet per table and keeps leading-zero values as text", () => {
    const sheets = sheetsFromMarkdown(DOC);
    expect(sheets).toHaveLength(1);
    const bytes = sheetsToXlsx(sheets);
    assertXml(bytes);
    const sheet = dec.decode(parts(bytes).get("xl/worksheets/sheet1.xml"));
    expect(sheet).toContain('<c r="B2"><v>1200</v></c>');
    expect(sheet).toContain("<t xml:space=\"preserve\">007</t>");
  });

  it("does not turn long digit runs into lossy numbers", () => {
    const sheet = dec.decode(parts(sheetsToXlsx([{ name: "s", rows: [["12345678901234567890"]] }])).get("xl/worksheets/sheet1.xml"));
    expect(sheet).toContain("inlineStr");
  });

  it("never writes cell text as a formula", () => {
    const sheet = dec.decode(parts(sheetsToXlsx([{ name: "s", rows: [["=HYPERLINK(\"x\")"]] }])).get("xl/worksheets/sheet1.xml"));
    expect(sheet).not.toContain("<f>");
    expect(sheet).toContain("inlineStr");
  });

  it("sanitizes and de-duplicates sheet names", () => {
    const bytes = sheetsToXlsx([
      { name: "a/b", rows: [] },
      { name: "A B", rows: [] },
    ]);
    assertXml(bytes);
    const wb = dec.decode(parts(bytes).get("xl/workbook.xml"));
    expect(wb).toContain('name="a b"');
    expect(wb).toContain('name="A B 2"');
  });
});

describe("pptx", () => {
  it("starts a slide at every H1/H2 and on rules", () => {
    const slides = slidesFromMarkdown(DOC);
    expect(slides.map((s) => s.title)).toEqual(["Quarterly Report", "Numbers", "Next steps"]);
    expect(slides[1].bullets).toEqual(expect.arrayContaining(["one", "two", "Region | Revenue"]));
  });

  it("emits a well-formed package with one part per slide", () => {
    const bytes = slidesToPptx(slidesFromMarkdown(DOC));
    assertXml(bytes);
    const p = parts(bytes);
    expect(p.has("ppt/slides/slide3.xml")).toBe(true);
    expect(dec.decode(p.get("ppt/slides/slide1.xml"))).toContain("Quarterly Report");
    expect(dec.decode(p.get("[Content_Types].xml"))).toContain("/ppt/slides/slide3.xml");
  });

  it("is valid for an empty deck", () => {
    assertXml(slidesToPptx([]));
  });
});

describe("pdf", () => {
  it("writes a structurally valid single-pass PDF with a correct xref", () => {
    const text = dec.decode(markdownToPdf(DOC, "Quarterly Report"));
    expect(text.startsWith("%PDF-1.4")).toBe(true);
    expect(text.trimEnd().endsWith("%%EOF")).toBe(true);
    const xrefAt = Number(/startxref\n(\d+)/.exec(text)![1]);
    expect(text.slice(xrefAt, xrefAt + 4)).toBe("xref");
    const entries = [...text.slice(xrefAt).matchAll(/^(\d{10}) 00000 n $/gm)];
    for (const [i, e] of entries.entries()) {
      expect(text.slice(Number(e[1])).startsWith(`${i + 1} 0 obj`)).toBe(true);
    }
    expect(text).toContain("Quarterly Report");
  });

  it("paginates long documents and escapes string delimiters", () => {
    const long = Array.from({ length: 200 }, (_, i) => `Line (${i}) \\ end`).join("\n\n");
    const text = dec.decode(markdownToPdf(long));
    const pages = Number(/\/Count (\d+)/.exec(text)![1]);
    expect(pages).toBeGreaterThan(1);
    expect(text).toContain("Line \\(0\\) \\\\ end");
  });

  it("degrades non-Latin text instead of emitting invalid bytes", () => {
    const text = dec.decode(markdownToPdf("café 你好"));
    expect(text).toContain("caf\\351 ??");
  });
});

describe("exportArtifact", () => {
  it("names files from the document title and sets the mime type", () => {
    const f = exportArtifact("document", DOC, "docx");
    expect(f.filename).toBe("quarterly-report.docx");
    expect(f.mime).toContain("wordprocessingml");
    expect(exportArtifact("document", DOC, "md").filename).toBe("quarterly-report.md");
    expect(dec.decode(exportArtifact("document", DOC, "md").bytes)).toBe(DOC);
  });

  it("converts csv to office formats via a table", () => {
    const csv = "name,qty\nbolt,10\nnut,20\n";
    expect(exportArtifact("csv", csv, "csv").filename).toBe("table.csv");
    expect(dec.decode(exportArtifact("csv", csv, "csv").bytes)).toBe(csv);
    const x = exportArtifact("csv", csv, "xlsx");
    expect(dec.decode(parts(x.bytes).get("xl/worksheets/sheet1.xml"))).toContain("<v>10</v>");
    expect(dec.decode(exportArtifact("csv", csv, "md").bytes)).toContain("| name | qty |");
    const d = exportArtifact("csv", csv, "docx");
    expect(dec.decode(parts(d.bytes).get("word/document.xml"))).toContain("<w:tbl>");
  });

  it("exports html, svg and mermaid source untouched", () => {
    expect(exportArtifact("html", "<p>x</p>", "html")).toMatchObject({ filename: "document.html", mime: expect.stringContaining("text/html") });
    expect(exportArtifact("svg", "<svg/>", "svg").mime).toBe("image/svg+xml");
    expect(dec.decode(exportArtifact("mermaid", "graph TD;A-->B", "mmd").bytes)).toBe("graph TD;A-->B");
  });

  it("rejects formats a kind does not support", () => {
    expect(() => exportArtifact("svg", "<svg/>", "pdf")).toThrow();
    expect(exportFormatsFor("document").map((f) => f.id)).toEqual(["md", "pdf", "docx", "xlsx", "pptx"]);
  });

  it("slugifies titles safely", () => {
    expect(slugify("  Q3: Plan / 2026! ")).toBe("q3-plan-2026");
    expect(slugify("???")).toBe("document");
  });
});
