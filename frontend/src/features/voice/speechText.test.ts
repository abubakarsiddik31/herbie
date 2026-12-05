import { describe, expect, it } from "vitest";
import { chunkDocument, chunkText, toSpeakable } from "./speechText";

describe("toSpeakable", () => {
  it("strips markdown syntax", () => {
    const md = "# Title\n\n**Bold** and [a link](http://x.y) with `code`.\n\n- one\n- two\n\n```js\nx()\n```";
    expect(toSpeakable(md)).toBe("Title Bold and a link with code. one two code block.");
  });
});

describe("chunkText", () => {
  it("packs sentences up to the limit", () => {
    expect(chunkText("One. Two. Three.", 10)).toEqual(["One. Two.", "Three."]);
  });
  it("hard-splits an over-long sentence", () => {
    expect(chunkText("abcdefghij", 4)).toEqual(["abcd", "efgh", "ij"]);
  });
  it("returns nothing for empty text", () => {
    expect(chunkText("", 10)).toEqual([]);
  });
});

describe("chunkDocument", () => {
  it("keeps paragraphs whole and packs them up to the limit", () => {
    const md = "First paragraph here.\n\nSecond one.\n\nThird paragraph is a little longer.";
    expect(chunkDocument(md, 40)).toEqual(["First paragraph here. Second one.", "Third paragraph is a little longer."]);
  });

  it("splits only an over-long paragraph, at sentences", () => {
    const md = "Short.\n\nOne long. Sentences follow. In a single paragraph.";
    expect(chunkDocument(md, 28)).toEqual(["Short.", "One long. Sentences follow.", "In a single paragraph."]);
  });

  it("gives headings and list items a stop so they read as separate beats", () => {
    expect(chunkDocument("# Intro\n\n- apples\n- pears\n\nDone.", 200)).toEqual(["Intro. apples. pears. Done."]);
  });

  it("reads a fenced block as one phrase even when it holds blank lines", () => {
    expect(chunkDocument("Before.\n\n```py\na = 1\n\nb = 2\n```\n\nAfter.", 200)).toEqual(["Before. code block. After."]);
  });

  it("returns nothing for empty or syntax-only input", () => {
    expect(chunkDocument("", 100)).toEqual([]);
    expect(chunkDocument("\n\n  \n", 100)).toEqual([]);
  });
});
