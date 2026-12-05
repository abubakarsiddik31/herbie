// toSpeakable strips Markdown so a reader doesn't pronounce syntax.
export function toSpeakable(md: string): string {
  return md
    .replace(/```[\s\S]*?```/g, " code block. ")
    .replace(/`([^`]*)`/g, "$1")
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/\[([^\]]+)\]\([^)]*\)/g, "$1")
    .replace(/^\s{0,3}#{1,6}\s+/gm, "")
    .replace(/^\s*>\s?/gm, "")
    .replace(/^\s*[-*+]\s+/gm, "")
    .replace(/^\s*\d+\.\s+/gm, "")
    .replace(/(\*\*|__|\*|_|~~)/g, "")
    .replace(/\|/g, " ")
    .replace(/\[(\d+)\]/g, "")
    .replace(/\s+/g, " ")
    .trim();
}

// chunkText splits text at sentence boundaries into pieces of at most max
// characters (hard-splitting only a single over-long sentence).
export function chunkText(text: string, max: number): string[] {
  const sentences = text.match(/[^.!?。！？]+[.!?。！？]*\s*/g) ?? [text];
  const out: string[] = [];
  let cur = "";
  const flush = () => {
    if (cur.trim()) out.push(cur.trim());
    cur = "";
  };
  for (const s of sentences) {
    if (s.length > max) {
      flush();
      for (let i = 0; i < s.length; i += max) out.push(s.slice(i, i + max).trim());
      continue;
    }
    if (cur.length + s.length > max) flush();
    cur += s;
  }
  flush();
  return out.filter(Boolean);
}

const STRUCTURAL_LINE = /^\s{0,3}(#{1,6}\s|[-*+]\s|\d+\.\s)/;

// punctuateStructural ends headings and list items with a full stop so a
// speech engine pauses between them instead of running them together.
function punctuateStructural(md: string): string {
  return md
    .split("\n")
    .map((l) => (STRUCTURAL_LINE.test(l) && !/[.!?:;,)]\s*$/.test(l) ? `${l.trimEnd()}.` : l))
    .join("\n");
}

// chunkDocument splits a long Markdown document into speakable pieces of at
// most max characters, breaking at paragraph boundaries first and sentences
// only inside an over-long paragraph, so a chunk never starts mid-thought.
export function chunkDocument(md: string, max: number): string[] {
  const paragraphs = md
    .replace(/```[\s\S]*?```/g, "\n\ncode block.\n\n")
    .split(/\n\s*\n/)
    .map((p) => toSpeakable(punctuateStructural(p)))
    .filter(Boolean);
  const out: string[] = [];
  let cur = "";
  const flush = () => {
    if (cur) out.push(cur);
    cur = "";
  };
  for (const p of paragraphs) {
    if (p.length > max) {
      flush();
      out.push(...chunkText(p, max));
      continue;
    }
    if (cur && cur.length + 1 + p.length > max) flush();
    cur = cur ? `${cur} ${p}` : p;
  }
  flush();
  return out;
}
