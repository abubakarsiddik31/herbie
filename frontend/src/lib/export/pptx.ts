import { createZip } from "./zip";
import { parseMarkdown, plain, xmlEscape, type Block } from "./markdown";

export interface Slide {
  title: string;
  bullets: string[];
}

// slidesFromMarkdown starts a new slide at every H1/H2 (or `---` rule). Lists
// become bullets, paragraphs become single bullets, tables become one bullet
// per row.
export function slidesFromMarkdown(md: string): Slide[] {
  const slides: Slide[] = [];
  let cur: Slide | null = null;
  const start = (title: string) => {
    cur = { title, bullets: [] };
    slides.push(cur);
  };
  for (const b of parseMarkdown(md) as Block[]) {
    if (b.type === "heading" && b.level <= 2) {
      start(plain(b.runs));
      continue;
    }
    if (b.type === "rule") {
      cur = null;
      continue;
    }
    if (!cur) start("");
    const s = cur as Slide | null;
    if (!s) continue;
    if (b.type === "heading" || b.type === "paragraph" || b.type === "quote") s.bullets.push(plain(b.runs));
    else if (b.type === "list") b.items.forEach((it) => s.bullets.push(plain(it)));
    else if (b.type === "code") s.bullets.push(...b.text.split("\n").filter(Boolean));
    else if (b.type === "table") [b.header, ...b.rows].forEach((r) => s.bullets.push(r.join(" | ")));
  }
  return slides.length ? slides : [{ title: "", bullets: [] }];
}

const A = "http://schemas.openxmlformats.org/drawingml/2006/main";
const P = "http://schemas.openxmlformats.org/presentationml/2006/main";
const R = "http://schemas.openxmlformats.org/officeDocument/2006/relationships";
const HDR = '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>';

function slideXml(s: Slide): string {
  const body = s.bullets
    .map(
      (t) =>
        `<a:p><a:pPr marL="285750" indent="-285750"><a:buChar char="&#8226;"/></a:pPr><a:r><a:rPr lang="en-US" sz="2000"/><a:t>${xmlEscape(t)}</a:t></a:r></a:p>`,
    )
    .join("");
  const sp = (id: number, name: string, x: number, y: number, cx: number, cy: number, paras: string) =>
    `<p:sp><p:nvSpPr><p:cNvPr id="${id}" name="${name}"/><p:cNvSpPr txBox="1"/><p:nvPr/></p:nvSpPr><p:spPr><a:xfrm><a:off x="${x}" y="${y}"/><a:ext cx="${cx}" cy="${cy}"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr><p:txBody><a:bodyPr wrap="square"><a:normAutofit/></a:bodyPr><a:lstStyle/>${paras}</p:txBody></p:sp>`;
  const title = `<a:p><a:r><a:rPr lang="en-US" sz="3200" b="1"/><a:t>${xmlEscape(s.title)}</a:t></a:r></a:p>`;
  return `${HDR}<p:sld xmlns:a="${A}" xmlns:r="${R}" xmlns:p="${P}"><p:cSld><p:spTree><p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr/>${sp(2, "Title", 457200, 274638, 8229600, 1143000, title)}${sp(3, "Body", 457200, 1600200, 8229600, 4525963, body || "<a:p><a:endParaRPr lang=\"en-US\"/></a:p>")}</p:spTree></p:cSld></p:sld>`;
}

const theme = `${HDR}<a:theme xmlns:a="${A}" name="Herbie"><a:themeElements><a:clrScheme name="Herbie"><a:dk1><a:srgbClr val="000000"/></a:dk1><a:lt1><a:srgbClr val="FFFFFF"/></a:lt1><a:dk2><a:srgbClr val="1F2937"/></a:dk2><a:lt2><a:srgbClr val="F3F4F6"/></a:lt2><a:accent1><a:srgbClr val="4F46E5"/></a:accent1><a:accent2><a:srgbClr val="0EA5E9"/></a:accent2><a:accent3><a:srgbClr val="10B981"/></a:accent3><a:accent4><a:srgbClr val="F59E0B"/></a:accent4><a:accent5><a:srgbClr val="EF4444"/></a:accent5><a:accent6><a:srgbClr val="8B5CF6"/></a:accent6><a:hlink><a:srgbClr val="2563EB"/></a:hlink><a:folHlink><a:srgbClr val="7C3AED"/></a:folHlink></a:clrScheme><a:fontScheme name="Herbie"><a:majorFont><a:latin typeface="Calibri"/><a:ea typeface=""/><a:cs typeface=""/></a:majorFont><a:minorFont><a:latin typeface="Calibri"/><a:ea typeface=""/><a:cs typeface=""/></a:minorFont></a:fontScheme><a:fmtScheme name="Herbie"><a:fillStyleLst><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:fillStyleLst><a:lnStyleLst><a:ln w="9525"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:ln><a:ln w="9525"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:ln><a:ln w="9525"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:ln></a:lnStyleLst><a:effectStyleLst><a:effectStyle><a:effectLst/></a:effectStyle><a:effectStyle><a:effectLst/></a:effectStyle><a:effectStyle><a:effectLst/></a:effectStyle></a:effectStyleLst><a:bgFillStyleLst><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:solidFill><a:schemeClr val="phClr"/></a:solidFill></a:bgFillStyleLst></a:fmtScheme></a:themeElements></a:theme>`;

const rel = (id: string, type: string, target: string) =>
  `<Relationship Id="${id}" Type="${R}/${type}" Target="${target}"/>`;
const RELS = (inner: string) =>
  `${HDR}<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">${inner}</Relationships>`;

export function slidesToPptx(input: Slide[]): Uint8Array {
  const slides = input.length ? input : [{ title: "", bullets: [] }];
  const ct = (part: string, type: string) => `<Override PartName="${part}" ContentType="application/vnd.openxmlformats-officedocument.${type}+xml"/>`;
  return createZip([
    {
      name: "[Content_Types].xml",
      data: `${HDR}<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>${ct("/ppt/presentation.xml", "presentationml.presentation.main")}${ct("/ppt/slideMasters/slideMaster1.xml", "presentationml.slideMaster")}${ct("/ppt/slideLayouts/slideLayout1.xml", "presentationml.slideLayout")}${ct("/ppt/theme/theme1.xml", "theme")}${slides.map((_, i) => ct(`/ppt/slides/slide${i + 1}.xml`, "presentationml.slide")).join("")}</Types>`,
    },
    { name: "_rels/.rels", data: RELS(rel("rId1", "officeDocument", "ppt/presentation.xml")) },
    {
      name: "ppt/presentation.xml",
      data: `${HDR}<p:presentation xmlns:a="${A}" xmlns:r="${R}" xmlns:p="${P}"><p:sldMasterIdLst><p:sldMasterId id="2147483648" r:id="rId1"/></p:sldMasterIdLst><p:sldIdLst>${slides.map((_, i) => `<p:sldId id="${256 + i}" r:id="rId${i + 2}"/>`).join("")}</p:sldIdLst><p:sldSz cx="9144000" cy="6858000"/><p:notesSz cx="6858000" cy="9144000"/></p:presentation>`,
    },
    {
      name: "ppt/_rels/presentation.xml.rels",
      data: RELS(
        rel("rId1", "slideMaster", "slideMasters/slideMaster1.xml") +
          slides.map((_, i) => rel(`rId${i + 2}`, "slide", `slides/slide${i + 1}.xml`)).join("") +
          rel(`rId${slides.length + 2}`, "theme", "theme/theme1.xml"),
      ),
    },
    {
      name: "ppt/slideMasters/slideMaster1.xml",
      data: `${HDR}<p:sldMaster xmlns:a="${A}" xmlns:r="${R}" xmlns:p="${P}"><p:cSld><p:spTree><p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr/></p:spTree></p:cSld><p:clrMap bg1="lt1" tx1="dk1" bg2="lt2" tx2="dk2" accent1="accent1" accent2="accent2" accent3="accent3" accent4="accent4" accent5="accent5" accent6="accent6" hlink="hlink" folHlink="folHlink"/><p:sldLayoutIdLst><p:sldLayoutId id="2147483649" r:id="rId1"/></p:sldLayoutIdLst></p:sldMaster>`,
    },
    {
      name: "ppt/slideMasters/_rels/slideMaster1.xml.rels",
      data: RELS(rel("rId1", "slideLayout", "../slideLayouts/slideLayout1.xml") + rel("rId2", "theme", "../theme/theme1.xml")),
    },
    {
      name: "ppt/slideLayouts/slideLayout1.xml",
      data: `${HDR}<p:sldLayout xmlns:a="${A}" xmlns:r="${R}" xmlns:p="${P}" type="blank"><p:cSld name="Blank"><p:spTree><p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr/></p:spTree></p:cSld></p:sldLayout>`,
    },
    {
      name: "ppt/slideLayouts/_rels/slideLayout1.xml.rels",
      data: RELS(rel("rId1", "slideMaster", "../slideMasters/slideMaster1.xml")),
    },
    { name: "ppt/theme/theme1.xml", data: theme },
    ...slides.flatMap((s, i) => [
      { name: `ppt/slides/slide${i + 1}.xml`, data: slideXml(s) },
      { name: `ppt/slides/_rels/slide${i + 1}.xml.rels`, data: RELS(rel("rId1", "slideLayout", "../slideLayouts/slideLayout1.xml")) },
    ]),
  ]);
}
