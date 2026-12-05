import { createZip } from "./zip";
import { parseMarkdown, xmlEscape, type Block, type Run } from "./markdown";

const NS = 'xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"';

function runXml(r: Run, extra = ""): string {
  const props =
    (r.code ? '<w:rFonts w:ascii="Courier New" w:hAnsi="Courier New"/>' : "") +
    (r.bold ? "<w:b/>" : "") +
    (r.italic ? "<w:i/>" : "") +
    extra;
  return `<w:r>${props ? `<w:rPr>${props}</w:rPr>` : ""}<w:t xml:space="preserve">${xmlEscape(r.text)}</w:t></w:r>`;
}

function para(runs: Run[], style?: string, extraPPr = ""): string {
  const ppr = (style ? `<w:pStyle w:val="${style}"/>` : "") + extraPPr;
  return `<w:p>${ppr ? `<w:pPr>${ppr}</w:pPr>` : ""}${runs.map((r) => runXml(r)).join("")}</w:p>`;
}

function table(header: string[], rows: string[][]): string {
  const grid = `<w:tblGrid>${header.map(() => '<w:gridCol w:w="2000"/>').join("")}</w:tblGrid>`;
  const cell = (t: string, bold: boolean) =>
    `<w:tc><w:tcPr><w:tcW w:w="0" w:type="auto"/></w:tcPr>${para([{ text: t, bold }])}</w:tc>`;
  const tr = (cells: string[], bold: boolean) => `<w:tr>${cells.map((c) => cell(c, bold)).join("")}</w:tr>`;
  return (
    '<w:tbl><w:tblPr><w:tblStyle w:val="TableGrid"/><w:tblW w:w="0" w:type="auto"/>' +
    '<w:tblBorders><w:top w:val="single" w:sz="4"/><w:left w:val="single" w:sz="4"/><w:bottom w:val="single" w:sz="4"/><w:right w:val="single" w:sz="4"/><w:insideH w:val="single" w:sz="4"/><w:insideV w:val="single" w:sz="4"/></w:tblBorders></w:tblPr>' +
    grid +
    tr(header, true) +
    rows.map((r) => tr(header.map((_, i) => r[i] ?? ""), false)).join("") +
    "</w:tbl>"
  );
}

function blockXml(b: Block): string {
  switch (b.type) {
    case "heading":
      return para(b.runs, `Heading${Math.min(b.level, 6)}`);
    case "paragraph":
      return para(b.runs);
    case "quote":
      return para(b.runs, undefined, '<w:ind w:left="720"/>');
    case "rule":
      return '<w:p><w:pPr><w:pBdr><w:bottom w:val="single" w:sz="6" w:space="1" w:color="999999"/></w:pBdr></w:pPr></w:p>';
    case "code":
      return b.text
        .split("\n")
        .map((l) => para([{ text: l, code: true }]))
        .join("");
    case "list":
      return b.items
        .map((it, n) =>
          para([{ text: b.ordered ? `${n + 1}. ` : "• " }, ...it], undefined, '<w:ind w:left="720" w:hanging="360"/>'),
        )
        .join("");
    case "table":
      return table(b.header, b.rows) + "<w:p/>";
  }
}

const styles = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:styles ${NS}><w:docDefaults><w:rPrDefault><w:rPr><w:rFonts w:ascii="Calibri" w:hAnsi="Calibri"/><w:sz w:val="22"/></w:rPr></w:rPrDefault></w:docDefaults><w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/></w:style>${[1, 2, 3, 4, 5, 6]
  .map(
    (n) =>
      `<w:style w:type="paragraph" w:styleId="Heading${n}"><w:name w:val="heading ${n}"/><w:basedOn w:val="Normal"/><w:pPr><w:keepNext/><w:spacing w:before="240" w:after="80"/><w:outlineLvl w:val="${n - 1}"/></w:pPr><w:rPr><w:b/><w:sz w:val="${Math.max(24, 44 - n * 4)}"/></w:rPr></w:style>`,
  )
  .join("")}<w:style w:type="table" w:styleId="TableGrid"><w:name w:val="Table Grid"/></w:style></w:styles>`;

export function markdownToDocx(markdown: string): Uint8Array {
  const body = parseMarkdown(markdown).map(blockXml).join("");
  const document = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:document ${NS}><w:body>${body}<w:sectPr><w:pgSz w:w="12240" w:h="15840"/><w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440" w:header="720" w:footer="720" w:gutter="0"/></w:sectPr></w:body></w:document>`;
  return createZip([
    {
      name: "[Content_Types].xml",
      data: '<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/><Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/></Types>',
    },
    {
      name: "_rels/.rels",
      data: '<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>',
    },
    {
      name: "word/_rels/document.xml.rels",
      data: '<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/></Relationships>',
    },
    { name: "word/styles.xml", data: styles },
    { name: "word/document.xml", data: document },
  ]);
}
