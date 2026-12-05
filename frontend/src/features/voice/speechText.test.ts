import { describe, expect, it } from "vitest";
import { chunkText, toSpeakable } from "./speechText";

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
