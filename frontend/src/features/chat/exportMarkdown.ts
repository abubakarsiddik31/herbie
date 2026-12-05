import type { ChatMessage, Conversation } from "@/lib/types";

export function conversationFilename(title: string, now = new Date(), ext = "md"): string {
  const slug =
    title
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, "-")
      .replace(/^-+|-+$/g, "")
      .slice(0, 40) || "untitled";
  return `herbie-${slug}-${now.toISOString().slice(0, 10)}.${ext}`;
}

// toMarkdown renders a thread as a Markdown document. Message content
// passes through verbatim so code fences survive the round trip; image
// attachments become placeholder lines since their bytes stay in the app.
export function toMarkdown(conv: Conversation, messages: ChatMessage[]): string {
  const lines = [`# ${conv.title || "Untitled"}`, ""];
  let inTokens = 0;
  let outTokens = 0;
  let cost = 0;
  for (const m of messages) {
    if (m.role !== "user" && m.role !== "assistant") continue;
    lines.push(`**${m.role === "user" ? "User" : "Assistant"}** · ${m.createdAt}`, "");
    if (m.images) {
      for (const img of m.images) {
        lines.push(`> [image attachment: ${img.mediaType.replace("image/", "")}]`);
      }
      if (m.images.length > 0 && m.content) lines.push("");
    }
    if (m.content) lines.push(m.content.replace(/\s?\[\d+(?:,\s*\d+)*\]/g, ""), "");
    if (m.truncated) lines.push("*(stopped early)*", "");
    if (m.usage) {
      inTokens += m.usage.inputTokens;
      outTokens += m.usage.outputTokens;
      cost += m.usage.costUsd;
    }
  }
  lines.push(
    "---",
    `*Model: ${conv.model || "default"} · ${messages.length} messages · ` +
      `${inTokens} in / ${outTokens} out · $${cost.toFixed(5)} · Exported from Herbie*`,
  );
  return lines.join("\n");
}

// toJSON is a lossless-enough machine-readable dump: roles, text, timing,
// usage and cited sources; image bytes stay in the app.
export function toJSON(conv: Conversation, messages: ChatMessage[]): string {
  return JSON.stringify(
    {
      title: conv.title,
      model: conv.model,
      exportedAt: new Date().toISOString(),
      messages: messages
        .filter((m) => m.role === "user" || m.role === "assistant")
        .map((m) => ({
          role: m.role,
          content: m.content,
          createdAt: m.createdAt,
          truncated: m.truncated,
          usage: m.usage,
          sources: m.sources,
        })),
    },
    null,
    2,
  );
}

const escapeHtml = (s: string) =>
  s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");

export function toPrintHtml(conv: Conversation, messages: ChatMessage[]): string {
  const body = messages
    .filter((m) => (m.role === "user" || m.role === "assistant") && m.content)
    .map(
      (m) =>
        `<section class="${m.role}"><h2>${m.role === "user" ? "User" : "Assistant"}</h2>` +
        `<div>${escapeHtml(m.content)}</div></section>`,
    )
    .join("");
  return (
    `<!doctype html><meta charset="utf-8"><title>${escapeHtml(conv.title || "Untitled")}</title>` +
    `<style>body{font:14px/1.5 system-ui,sans-serif;max-width:48rem;margin:2rem auto;color:#111}` +
    `h1{font-size:1.4rem}h2{font-size:.75rem;text-transform:uppercase;color:#666;margin:1.2rem 0 .2rem}` +
    `section div{white-space:pre-wrap;word-break:break-word}section{break-inside:avoid-page}</style>` +
    `<h1>${escapeHtml(conv.title || "Untitled")}</h1>${body}`
  );
}

// printConversation opens the browser's print dialog on a clean rendering
// of the thread; "Save as PDF" there is the self-hosted PDF export.
export function printConversation(conv: Conversation, messages: ChatMessage[]): void {
  const frame = document.createElement("iframe");
  frame.style.cssText = "position:fixed;width:0;height:0;border:0;visibility:hidden";
  frame.srcdoc = toPrintHtml(conv, messages);
  frame.onload = () => {
    frame.contentWindow?.focus();
    frame.contentWindow?.print();
    setTimeout(() => frame.remove(), 60_000);
  };
  document.body.appendChild(frame);
}

export function downloadMarkdown(filename: string, text: string, type = "text/markdown"): void {
  const url = URL.createObjectURL(new Blob([text], { type }));
  const anchor = document.createElement("a");
  anchor.href = url;
  anchor.download = filename;
  anchor.click();
  URL.revokeObjectURL(url);
}
