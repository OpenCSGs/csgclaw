import { describe, expect, it } from "vitest";
import { mergeRestoredDraft, mergeRestoredList } from "../../src/hooks/workspace/useConversationController";

const withdrawn = [{ type: "text" as const, text: "queued message" }];

describe("mergeRestoredDraft", () => {
  it("replaces the draft while the user has not touched it", () => {
    const live = [{ type: "text" as const, text: "old" }];
    expect(mergeRestoredDraft(live, live, withdrawn)).toBe(withdrawn);
  });

  it("replaces a draft that was re-read from storage without being touched", () => {
    // The undo path parses the composer draft twice — once when the confirm opens
    // and once inside the store update — so the arrays never share an identity.
    const captured = [{ type: "text" as const, text: "old" }];
    const live = [{ type: "text" as const, text: "old" }];
    expect(mergeRestoredDraft(live, captured, withdrawn)).toBe(withdrawn);
  });

  it("keeps both when the user typed during the withdraw", () => {
    const captured = [{ type: "text" as const, text: "old" }];
    const live = [...captured, { type: "text" as const, text: " and more" }];
    const merged = mergeRestoredDraft(live, captured, withdrawn);
    expect(merged).toEqual([
      { type: "text", text: "old" },
      { type: "text", text: " and more" },
      { type: "text", text: "\n\n" },
      { type: "text", text: "queued message" },
    ]);
  });

  it("keeps both when the text differs only by trailing whitespace", () => {
    const captured = [{ type: "text" as const, text: "old" }];
    const live = [{ type: "text" as const, text: "old " }];
    const merged = mergeRestoredDraft(live, captured, withdrawn);
    expect(merged).toHaveLength(3);
    expect(merged[0]).toEqual({ type: "text", text: "old " });
  });

  it("replaces an empty draft rather than opening with a blank line", () => {
    const captured: { type: "text"; text: string }[] = [];
    const live: { type: "text"; text: string }[] = [];
    expect(mergeRestoredDraft(live, captured, withdrawn)).toBe(withdrawn);
    // A draft that was empty when the withdraw was confirmed, and stayed empty,
    // is not an object the restore has to preserve.
    expect(mergeRestoredDraft([], undefined, withdrawn)).toBe(withdrawn);
  });
});

describe("mergeRestoredList", () => {
  type Attachment = { id: string };

  it("replaces the attachments while the user has not added any", () => {
    const live: Attachment[] = [{ id: "a" }];
    const restored: Attachment[] = [{ id: "b" }];
    expect(mergeRestoredList(live, live, restored)).toBe(restored);
  });

  it("keeps the attachments the user added during the withdraw", () => {
    const captured: Attachment[] = [{ id: "a" }];
    const live: Attachment[] = [{ id: "a" }, { id: "c" }];
    const restored: Attachment[] = [{ id: "b" }];
    expect(mergeRestoredList(live, captured, restored)).toEqual([{ id: "a" }, { id: "c" }, { id: "b" }]);
  });

  it("replaces an empty attachment list", () => {
    const restored: Attachment[] = [{ id: "b" }];
    expect(mergeRestoredList([], undefined, restored)).toBe(restored);
  });
});