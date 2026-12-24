import {
  serializeTaskPromptMentions,
  updateTaskPromptMentions,
  withoutTaskPromptFiles,
  type TaskPromptMention,
} from "@/pages/StartTaskPage/taskPromptMentions";

const mentions = [{ start: 2, end: 14, userId: "worker", userName: "Linda Smith" }];
const value = "请 @Linda Smith 检查";
const members = new Set(["worker"]);

it("keeps member identity through edits before and after a selected name", () => {
  const next = `现在${value}`;
  const moved = updateTaskPromptMentions(value, next, mentions);
  expect(serializeTaskPromptMentions(next, moved, members)).toBe('现在请 <at user_id="worker">Linda Smith</at> 检查');
  const appended = `${value}代码`;
  expect(serializeTaskPromptMentions(appended, updateTaskPromptMentions(value, appended, mentions), members)).toBe(
    '请 <at user_id="worker">Linda Smith</at> 检查代码',
  );
});

it("drops a reference when its visible name is edited or its member leaves the selected target", () => {
  const edited = value.replace("Linda", "Lina");
  expect(updateTaskPromptMentions(value, edited, mentions)).toEqual([]);
  expect(serializeTaskPromptMentions(value, mentions, new Set())).toBe(value);
  expect(serializeTaskPromptMentions(edited, mentions, members)).toBe(edited);
});

it("preserves the selected IDs for members with the same display name", () => {
  const mentions = [
    { start: 0, end: 4, userId: "one", userName: "Dev" },
    { start: 5, end: 9, userId: "two", userName: "Dev" },
  ];
  expect(serializeTaskPromptMentions("@Dev @Dev", mentions, new Set(["one", "two"]))).toBe(
    '<at user_id="one">Dev</at> <at user_id="two">Dev</at>',
  );
});

it("serializes Scion references in a start-task prompt with their selected version", () => {
  const reference = {
    repository: "demo/project",
    object_type: "review" as const,
    object_id: "32",
    revision: "2",
    label: "review · #32 · v2 → release",
    url: "https://scion.opencsg.com/demo/project/reviews/32?revision=2",
  };
  const prompt = "Please inspect #review · #32 · v2 → release";
  const start = prompt.indexOf("#review");
  const serialized = serializeTaskPromptMentions(
    prompt,
    [{ start, end: prompt.length, scionReference: reference }],
    new Set(),
  );
  expect(serialized).toContain('"revision":"2"');
  expect(serialized).toContain('"id":"32"');
});

it("removes a workspace file mention while keeping the surrounding text", () => {
  const file: TaskPromptMention = {
    start: 7,
    end: 14,
    reference: { source: "workspace", agent_id: "u-manager", path: "old.md", name: "old.md", label: "old.md" },
  };
  expect(withoutTaskPromptFiles("Review @old.md please", [file])).toEqual({
    text: "Review please",
    mentions: [],
  });
});

it("does not delete text when a file mention range is stale", () => {
  const stale: TaskPromptMention = {
    start: 7,
    end: 14,
    reference: { source: "workspace", agent_id: "u-manager", path: "old.md", name: "old.md", label: "old.md" },
  };
  expect(withoutTaskPromptFiles("Review plain text", [stale])).toEqual({
    text: "Review plain text",
    mentions: [],
  });
});

it("shifts a member mention after removing a file mention", () => {
  const file: TaskPromptMention = {
    start: 0,
    end: 6,
    reference: { source: "workspace", agent_id: "u-manager", path: "a.txt", name: "a.txt", label: "a.txt" },
  };
  const member = { start: 7, end: 13, userId: "u-1", userName: "Alice" };
  expect(withoutTaskPromptFiles("@a.txt @Alice hi", [file, member])).toEqual({
    text: "@Alice hi",
    mentions: [{ ...member, start: 0, end: 6 }],
  });
});

it("removes attachment file mentions as well", () => {
  const attachment: TaskPromptMention = {
    start: 0,
    end: 6,
    reference: { source: "attachment", attachment_id: "a-1", name: "a.txt", label: "a.txt" },
  };
  expect(withoutTaskPromptFiles("@a.txt keep", [attachment])).toEqual({
    text: "keep",
    mentions: [],
  });
});
