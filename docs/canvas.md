# Artifacts / Canvas

Fenced code blocks in assistant answers become **artifacts**: they render in place, can be edited, exported to files, and sent back to Herbie to be revised. Everything except the model call runs in the browser; there is no backend component and no new dependency.

## Artifact types

| Fence | Opens as | Edit | Export |
|-------|----------|------|--------|
| `document` | rendered Markdown | yes | `.md` `.pdf` `.docx` `.xlsx` `.pptx` |
| `markdown` / `md` | code (Preview tab available) | yes | same as `document` |
| `csv` | code (Preview tab renders a table) | yes | `.csv` `.xlsx` `.md` `.pdf` `.docx` |
| `html` | sandboxed iframe | yes | `.html` |
| `svg` | rendered vector | yes | `.svg` |
| `mermaid` | rendered diagram | yes | `.mmd` |

`document` is the canvas fence; plain `markdown`/`csv` fences open as code because they are often syntax examples. To get a canvas, ask Herbie to "write it as a document".

## Editing

The pencil button opens an editor above the preview; the expanded view shows editor and live preview side by side. Edits are stored in this browser's `localStorage`, keyed by a hash of the generated text. They survive reloads, never change the stored message, and can be undone with the revert button. They do not sync across devices. Editing and export are disabled while an answer is still streaming.

## Iterating

The sparkles button appends a prompt to the composer containing the current (possibly edited) artifact, asks for the complete updated artifact in a single `document` block, and focuses the composer so the user can type the change. The reply is a new artifact, so each iteration is its own editable, exportable block in the conversation.

## Export library (`frontend/src/lib/export`)

A dependency-free writer for the office formats:

- `zip.ts` STORE-only ZIP writer/reader (OOXML readers accept uncompressed entries).
- `markdown.ts` small block model (headings, paragraphs, lists, tables, code, quotes, rules) shared by all exporters.
- `docx.ts`, `xlsx.ts`, `pptx.ts` OOXML packages; `pdf.ts` a PDF 1.4 writer using the built-in Helvetica/Courier fonts.

Known limits: inline bold/italic is dropped in PDF and PPTX; the PDF uses WinAnsi fonts, so characters outside Latin-1 are written as `?`; nested lists are flattened; slides start at every H1/H2 or `---`; XLSX writes cell text as inline strings (never formulas) and keeps leading-zero and 16+ digit values as text.
