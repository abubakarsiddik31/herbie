import { createZip } from "./zip";
import { parseMarkdown, xmlEscape } from "./markdown";

export type Sheet = { name: string; rows: string[][] };

// parseCsv handles quoted fields, escaped quotes and embedded newlines.
export function parseCsv(src: string, delim = ","): string[][] {
  const rows: string[][] = [];
  let row: string[] = [];
  let cur = "";
  let q = false;
  const s = src.replace(/\r\n?/g, "\n");
  for (let i = 0; i < s.length; i++) {
    const c = s[i];
    if (q) {
      if (c === '"' && s[i + 1] === '"') {
        cur += '"';
        i++;
      } else if (c === '"') q = false;
      else cur += c;
    } else if (c === '"') q = true;
    else if (c === delim) {
      row.push(cur);
      cur = "";
    } else if (c === "\n") {
      row.push(cur);
      rows.push(row);
      row = [];
      cur = "";
    } else cur += c;
  }
  if (cur !== "" || row.length) {
    row.push(cur);
    rows.push(row);
  }
  return rows;
}

// sheetsFromMarkdown turns every table in a document into a sheet; a document
// with no table yields one sheet with a line per row.
export function sheetsFromMarkdown(md: string): Sheet[] {
  const sheets: Sheet[] = [];
  for (const b of parseMarkdown(md)) {
    if (b.type === "table") sheets.push({ name: `Table ${sheets.length + 1}`, rows: [b.header, ...b.rows] });
  }
  if (!sheets.length) {
    const lines = md.split(/\r?\n/).filter((l) => l.trim());
    sheets.push({ name: "Sheet1", rows: lines.map((l) => [l]) });
  }
  return sheets;
}

function colName(i: number): string {
  let s = "";
  for (let n = i + 1; n > 0; n = Math.floor((n - 1) / 26)) s = String.fromCharCode(65 + ((n - 1) % 26)) + s;
  return s;
}

const NUM = /^-?(0|[1-9]\d*)(\.\d+)?([eE][+-]?\d+)?$/;

// Excel keeps 15 significant digits; longer digit runs (IDs, card numbers)
// stay text so they are not silently rounded.
function isNumber(v: string): boolean {
  const t = v.trim();
  return NUM.test(t) && t.replace(/[^0-9]/g, "").length <= 15;
}

function sheetXml(rows: string[][]): string {
  const data = rows
    .map((r, ri) => {
      const cells = r
        .map((v, ci) => {
          const ref = `${colName(ci)}${ri + 1}`;
          if (v === "") return "";
          if (isNumber(v)) return `<c r="${ref}"><v>${v.trim()}</v></c>`;
          return `<c r="${ref}" t="inlineStr"><is><t xml:space="preserve">${xmlEscape(v)}</t></is></c>`;
        })
        .join("");
      return `<row r="${ri + 1}">${cells}</row>`;
    })
    .join("");
  return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>${data}</sheetData></worksheet>`;
}

export function sheetsToXlsx(input: Sheet[]): Uint8Array {
  const sheets = input.length ? input : [{ name: "Sheet1", rows: [] }];
  const seen = new Set<string>();
  const names = sheets.map((s, i) => {
    const base = s.name.replace(/[\\/?*[\]:']/g, " ").slice(0, 28).trim() || `Sheet${i + 1}`;
    let name = base;
    for (let n = 2; seen.has(name.toLowerCase()); n++) name = `${base} ${n}`;
    seen.add(name.toLowerCase());
    return xmlEscape(name);
  });
  const R = "http://schemas.openxmlformats.org/officeDocument/2006/relationships";
  return createZip([
    {
      name: "[Content_Types].xml",
      data: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>${sheets
        .map(
          (_, i) =>
            `<Override PartName="/xl/worksheets/sheet${i + 1}.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`,
        )
        .join("")}</Types>`,
    },
    {
      name: "_rels/.rels",
      data: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="${R}/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
    },
    {
      name: "xl/workbook.xml",
      data: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="${R}"><sheets>${names
        .map((n, i) => `<sheet name="${n}" sheetId="${i + 1}" r:id="rId${i + 1}"/>`)
        .join("")}</sheets></workbook>`,
    },
    {
      name: "xl/_rels/workbook.xml.rels",
      data: `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">${sheets
        .map((_, i) => `<Relationship Id="rId${i + 1}" Type="${R}/worksheet" Target="worksheets/sheet${i + 1}.xml"/>`)
        .join("")}</Relationships>`,
    },
    ...sheets.map((s, i) => ({ name: `xl/worksheets/sheet${i + 1}.xml`, data: sheetXml(s.rows) })),
  ]);
}

// csvToMarkdown renders parsed CSV rows as a GFM table so the document
// exporters (PDF, DOCX, Markdown) can treat a CSV artifact like any other.
export function csvToMarkdown(rows: string[][]): string {
  if (!rows.length) return "";
  const width = Math.max(...rows.map((r) => r.length), 1);
  const cell = (v = "") => v.replace(/\|/g, "\\|").replace(/\n/g, " ");
  const line = (r: string[]) => `| ${Array.from({ length: width }, (_, i) => cell(r[i])).join(" | ")} |`;
  const [head, ...body] = rows;
  return [line(head), `| ${Array.from({ length: width }, () => "---").join(" | ")} |`, ...body.map(line)].join("\n");
}
