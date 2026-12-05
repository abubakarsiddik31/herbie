import { parseMarkdown, plain, type Block } from "./markdown";

// Hand-written PDF 1.4 writer using the standard Helvetica/Courier fonts (no
// embedding, so no font dependency). Text is WinAnsi; characters outside
// Latin-1 are replaced with "?".

const PAGE_W = 612;
const PAGE_H = 792;
const MARGIN = 54;

interface Line {
  text: string;
  size: number;
  font: "F1" | "F2" | "F3"; // Helvetica, Helvetica-Bold, Courier
  indent: number;
  gapBefore: number;
}

function charWidth(ch: string, font: Line["font"]): number {
  if (font === "F3") return 0.6;
  if ("ijl.,:;'!|()[]/ ft".includes(ch)) return 0.3;
  if ("mwMW@".includes(ch)) return 0.85;
  if (/[A-Z0-9]/.test(ch)) return 0.68;
  return font === "F2" ? 0.58 : 0.54;
}

function width(s: string, size: number, font: Line["font"]): number {
  let w = 0;
  for (const ch of s) w += charWidth(ch, font);
  return w * size;
}

function wrap(text: string, size: number, font: Line["font"], max: number): string[] {
  const out: string[] = [];
  let cur = "";
  for (const word of text.split(/\s+/).filter(Boolean)) {
    let w = word;
    while (width(w, size, font) > max) {
      // hard-break very long tokens
      let n = w.length;
      while (n > 1 && width(w.slice(0, n), size, font) > max) n--;
      if (cur) {
        out.push(cur);
        cur = "";
      }
      out.push(w.slice(0, n));
      w = w.slice(n);
    }
    const next = cur ? `${cur} ${w}` : w;
    if (width(next, size, font) > max && cur) {
      out.push(cur);
      cur = w;
    } else cur = next;
  }
  if (cur) out.push(cur);
  return out.length ? out : [""];
}

function layout(blocks: Block[]): Line[] {
  const lines: Line[] = [];
  const max = PAGE_W - 2 * MARGIN;
  const add = (text: string, size: number, font: Line["font"], indent = 0, gap = 0) => {
    wrap(text, size, font, max - indent).forEach((t, i) =>
      lines.push({ text: t, size, font, indent, gapBefore: i === 0 ? gap : 0 }),
    );
  };
  for (const b of blocks) {
    switch (b.type) {
      case "heading":
        add(plain(b.runs), [0, 22, 18, 15, 13, 12, 11][b.level], "F2", 0, 10);
        break;
      case "paragraph":
        add(plain(b.runs), 11, "F1", 0, 6);
        break;
      case "quote":
        add(plain(b.runs), 11, "F1", 18, 6);
        break;
      case "rule":
        add("-".repeat(40), 11, "F1", 0, 6);
        break;
      case "list":
        b.items.forEach((it, n) => add(`${b.ordered ? `${n + 1}.` : "-"} ${plain(it)}`, 11, "F1", 14, n === 0 ? 6 : 2));
        break;
      case "code":
        b.text.split("\n").forEach((l, n) => add(l || " ", 9, "F3", 8, n === 0 ? 6 : 0));
        break;
      case "table":
        [b.header, ...b.rows].forEach((r, n) => add(r.join("  |  "), 10, n === 0 ? "F2" : "F1", 0, n === 0 ? 6 : 2));
        break;
    }
  }
  return lines;
}

function pdfText(s: string): string {
  let out = "";
  for (const ch of s) {
    const c = ch.codePointAt(0)!;
    if (ch === "\\" || ch === "(" || ch === ")") out += "\\" + ch;
    else if (c >= 32 && c <= 126) out += ch;
    else if (c >= 160 && c <= 255) out += "\\" + c.toString(8).padStart(3, "0");
    else if (c === 0x2022) out += "\\225";
    else if (c === 0x2013 || c === 0x2014) out += "-";
    else if (c === 0x2018 || c === 0x2019) out += "'";
    else if (c === 0x201c || c === 0x201d) out += '"';
    else out += "?";
  }
  return out;
}

export function markdownToPdf(markdown: string, title = "Document"): Uint8Array {
  const lines = layout(parseMarkdown(markdown));
  const pages: string[] = [];
  let content: string[] = [];
  let y = PAGE_H - MARGIN;
  const flush = () => {
    pages.push(content.join("\n"));
    content = [];
    y = PAGE_H - MARGIN;
  };
  for (const l of lines) {
    const lead = l.size * 1.3;
    if (y - l.gapBefore - lead < MARGIN && content.length) flush();
    y -= l.gapBefore + lead;
    content.push(`BT /${l.font} ${l.size} Tf ${MARGIN + l.indent} ${y.toFixed(2)} Td (${pdfText(l.text)}) Tj ET`);
  }
  flush();

  // Object layout: 1 catalog, 2 pages, 3-5 fonts, 6 info, then page/content pairs.
  const objs: string[] = [];
  const kids = pages.map((_, i) => `${7 + i * 2} 0 R`).join(" ");
  objs[1] = "<< /Type /Catalog /Pages 2 0 R >>";
  objs[2] = `<< /Type /Pages /Kids [${kids}] /Count ${pages.length} >>`;
  objs[3] = "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>";
  objs[4] = "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>";
  objs[5] = "<< /Type /Font /Subtype /Type1 /BaseFont /Courier /Encoding /WinAnsiEncoding >>";
  objs[6] = `<< /Title (${pdfText(title)}) /Producer (Herbie) >>`;
  pages.forEach((c, i) => {
    objs[7 + i * 2] = `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 ${PAGE_W} ${PAGE_H}] /Resources << /Font << /F1 3 0 R /F2 4 0 R /F3 5 0 R >> >> /Contents ${8 + i * 2} 0 R >>`;
    objs[8 + i * 2] = `<< /Length ${c.length} >>\nstream\n${c}\nendstream`;
  });

  // All content is ASCII (non-ASCII is octal-escaped), so string length == bytes.
  let out = "%PDF-1.4\n";
  const offsets: number[] = [];
  for (let i = 1; i < objs.length; i++) {
    offsets[i] = out.length;
    out += `${i} 0 obj\n${objs[i]}\nendobj\n`;
  }
  const xref = out.length;
  out += `xref\n0 ${objs.length}\n0000000000 65535 f \n`;
  for (let i = 1; i < objs.length; i++) out += `${String(offsets[i]).padStart(10, "0")} 00000 n \n`;
  out += `trailer\n<< /Size ${objs.length} /Root 1 0 R /Info 6 0 R >>\nstartxref\n${xref}\n%%EOF\n`;
  return new TextEncoder().encode(out);
}
