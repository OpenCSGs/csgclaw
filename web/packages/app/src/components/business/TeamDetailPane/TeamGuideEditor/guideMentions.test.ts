import { indexComposerMentionNames, splitTextSegmentByMentions } from "@/models/composer";
import { guideMentionAt, insertGuideMention } from "./guideMentions";

describe("plain-text guide mentions", () => {
  it.each([
    ["@", { start: 0, end: 1, query: "" }],
    ["Review\n@开发", { start: 7, end: 10, query: "开发" }],
    ["Ask @Dev", { start: 4, end: 8, query: "Dev" }],
    ["你好，@开发", { start: 3, end: 6, query: "开发" }],
    ["Hello,@Dev", { start: 6, end: 10, query: "Dev" }],
    ["你好@开发", { start: 2, end: 5, query: "开发" }],
    ["mail@example.com", null],
    ["a@b", null],
    ["v1@x", null],
    ["foo_bar@x", null],
    ["/@Dev", null],
    ["@@Dev", null],
    ["@Developer Herry", null],
    ["@Dev ", null],
  ])("recognizes a mention at the caret in %s", (value, expected) => {
    expect(guideMentionAt(value as string, (value as string).length)).toEqual(expected);
  });

  it("keeps an inserted mention parseable right after CJK text", () => {
    const value = "你好@开";
    const mention = guideMentionAt(value, value.length);
    expect(mention).toEqual({ start: 2, end: 4, query: "开" });

    const inserted = insertGuideMention(value, mention!, "开发");
    expect(inserted.value).toBe("你好 @开发 ");

    const names = indexComposerMentionNames([{ id: "u-1", name: "开发" }]);
    expect(splitTextSegmentByMentions(inserted.value, names)).toEqual(
      expect.arrayContaining([{ type: "mention", userId: "u-1", userName: "开发" }]),
    );
  });

  it("does not replace selected text and preserves content after the caret", () => {
    const value = "Ask @De to review";
    expect(guideMentionAt(value, 5, 7)).toBeNull();
    const mention = guideMentionAt(value, 7);
    expect(mention).toEqual({ start: 4, end: 7, query: "De" });
    expect(insertGuideMention(value, mention!, "开发工程师 Herry")).toEqual({
      value: "Ask @开发工程师 Herry  to review",
      caret: 17,
    });
  });
});
