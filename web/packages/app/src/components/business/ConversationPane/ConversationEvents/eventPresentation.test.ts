import { expect, it } from "vitest";
import { buildUsersById, type IMMessage } from "@/models/conversations";
import { createTranslator } from "@/shared/i18n";
import { collaborationEvent } from "./eventPresentation";

const users = buildUsersById([
  { id: "user-dev", name: "Dev" },
  { id: "user-manager", name: "Manager" },
  { id: "user-qa", name: "QA" },
]);
const zh = createTranslator("zh");
const en = createTranslator("en");
const handoff = {
  event: { key: "scion_handoff", actor_id: "user-manager", title: "#48", target_ids: ["user-dev"] },
  metadata: { handoff_issue: "48", review_number: 0, revision: "" },
  content: "private instruction",
};

it("distinguishes assignments, review handoffs and downstream issues without changing the original delivery", () => {
  const source = structuredClone(handoff);
  expect(collaborationEvent(handoff, users, zh)?.summary).toBe("Manager 将议题 #48 指派给 @Dev");
  expect(handoff).toEqual(source);
  const review = {
    ...handoff,
    event: { ...handoff.event, title: "#31" },
    metadata: { ...handoff.metadata, review_number: 31, revision: "abc12345" },
  };
  expect(collaborationEvent(review, users, en)).toMatchObject({
    link: { number: 31, review: true },
    summary: "Manager handed off Review #31 to @Dev",
    preview: "",
  });
  expect(
    collaborationEvent({ ...review, metadata: { ...review.metadata, prerequisite: 12 } }, users, zh)?.link,
  ).toMatchObject({ number: 31, review: false });
});

it("keeps branch-only work independent of issue links", () => {
  const message = { ...handoff, event: { ...handoff.event, title: "topic/foo" }, metadata: { branch: "topic/foo" } };
  expect(collaborationEvent(message, users, en)).toMatchObject({
    link: { number: undefined },
    summary: "Manager handed off Branch topic/foo to @Dev",
  });
});

it("shows only known recipients once, with a localized overflow count and a compact comment", () => {
  const message: IMMessage = {
    ...handoff,
    event: { ...handoff.event, key: "scion_review_commented", target_ids: ["user-dev", "user-dev", "user-qa", "alex"] },
    metadata: { scion_comment_id: "21006", comment_excerpt: "@Dev @QA，**验收**通过\n请合入" },
  };
  expect(collaborationEvent(message, users, zh)).toMatchObject({
    link: { commentID: 21006, review: true },
    summary: "Manager 在评审 #48 的评论中提及了 @Dev、@QA 等 3 人",
    tooltip: expect.stringContaining("@Dev、@QA、@alex"),
    preview: "验收通过 请合入",
  });
  expect(collaborationEvent(message, users, en)?.summary).toContain("@Dev, @QA +1");
  const heading = { ...message, metadata: { comment_excerpt: "## 验收通过\n\n第二段包含测试记录" } };
  expect(collaborationEvent(heading, users, zh)).toMatchObject({
    preview: "验收通过",
    tooltip: expect.stringContaining("第二段包含测试记录"),
  });
  expect(collaborationEvent({ ...message, metadata: { comment_excerpt: "a".repeat(25) } }, users, en)?.preview).toBe(
    "a".repeat(24) + "…",
  );
});

it("preserves full titles, grapheme clusters, meaningful prefixes and legacy actions", () => {
  const title = "[feature] " + "👩🏽‍💻".repeat(21);
  const message = {
    ...handoff,
    event: { key: "scion_issue_changed", title: "#2" },
    metadata: { scion_action: "created", issue_title: title },
  };
  expect(collaborationEvent(message, users, en)).toMatchObject({
    tooltip: expect.stringContaining(title),
    preview: "👩🏽‍💻".repeat(20) + "…",
  });
  expect(
    collaborationEvent({ ...message, metadata: { ...message.metadata, issue_title: "[API] real title" } }, users, zh)
      ?.preview,
  ).toBe("[API] real title");
  const legacy = collaborationEvent({ ...message, metadata: { scion_action: "future" } }, users, zh);
  expect(legacy?.summary).toBeUndefined();
  expect(legacy?.link.number).toBe(2);
});
