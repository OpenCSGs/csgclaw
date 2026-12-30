import type { ScionReviewDetail } from "@/api/scionRooms";

export function createReviewFixtures(names: Record<string, string>) {
  const now = Date.now();
  const items = [
    {
      number: 46,
      title: "补充两笔跨月差旅报销的原始凭证",
      author: "analyst",
      branch: "fix/travel-receipts",
      state: "open",
      description: "补齐 BX-1207 和 BX-1216 的凭证编号，便于按实际入账月份复核。",
      note: "跨月报销需同时记录费用发生日和实际入账日。",
      comment: "两笔凭证都已收到，请再确认 BX-1216 的入账月份。",
    },
    {
      number: 45,
      title: "调整第四季度部门费用汇总口径",
      author: "sean",
      branch: "reports/q4-summary",
      state: "open",
      approved: true,
      description: "统一季度汇总表中的预算、实际支出和差额口径。",
      note: "部门费用按实际入账金额汇总，统一以万元为单位。",
      comment: "汇总金额与明细一致，可以合入。",
    },
    {
      number: 44,
      title: "整理供应商付款记录与发票明细",
      author: "reviewer",
      branch: "docs/vendor-invoices",
      state: "open",
      draft: true,
      description: "按供应商关联付款记录，待发票收齐后再提交复核。",
      note: "供应商付款记录按发票编号索引。",
    },
    {
      number: 43,
      title: "更新季度预算执行说明",
      author: "analyst",
      branch: "docs/budget",
      state: "landed",
      description: "补充预算执行率的计算方式。",
      note: "预算执行率为实际支出除以预算金额。",
    },
    {
      number: 42,
      title: "合并重复的办公费用记录",
      author: "sean",
      branch: "fix/office-costs",
      state: "closed",
      description: "复核后确认两笔记录属于不同订单，保留原明细。",
      note: "按订单号检查办公费用重复项。",
    },
  ] as const;
  const reviews = items.map((row, index) => {
    const { number, title, author, state, branch, description, note } = row;
    const updated = now - [12, 78, 205, 1500, 3100][index] * 60000;
    const reviewer = author === "reviewer" ? "sean" : "reviewer";
    const review: ScionReviewDetail = {
      number,
      title,
      author,
      state,
      description,
      source_branch: branch,
      target: "main",
      revision: 1,
      head: "dfb" + number + "53a42a0",
      created_at_ms: updated - 3600000,
      updated_at_ms: updated,
      approved: "approved" in row,
      draft: "draft" in row,
      locked: state !== "open",
      checks_state: "draft" in row ? "pending" : "success",
      actor_display_names: names,
      assignees: state === "open" ? [author] : [],
      labels: [number === 44 || number === 46 ? "凭证" : "汇总"],
      milestone: state === "closed" ? undefined : 12,
      requested_reviewers: [reviewer],
      reviewer_requests: [{ name: reviewer }],
      comments:
        "comment" in row ? [{ id: number * 10, author: reviewer, created_at_ms: updated, body: row.comment }] : [],
    };
    return { review, note };
  });
  return (url: URL, init?: RequestInit) => {
    const match = url.pathname.match(/\/scion\/reviews(?:\/(\d+)(?:\/(comments|diff))?)?$/);
    if (!match) return;
    if (!match[1]) {
      const term = (url.searchParams.get("query") || "").toLowerCase();
      return {
        reviews: reviews
          .map(({ review }) => review)
          .filter((r) => [r.title, "#" + r.number, r.source_branch].some((s) => s?.toLowerCase().includes(term))),
        truncated: false,
        actor_display_names: names,
      };
    }
    const item = reviews.find(({ review }) => review.number === Number(match[1]));
    if (!item) return;
    const { review, note } = item;
    if (match[2] === "diff")
      return {
        files: [{ path: "README.md", status: "M", patch: "@@ -1,2 +1,3 @@\n # 第四季度财务结账\n \n+" + note }],
      };
    if (match[2] === "comments" && init?.method === "POST" && !review.locked) {
      const { body, reply_to_comment_id } = JSON.parse(String(init.body));
      const comment = { id: Date.now(), created_at_ms: Date.now(), author: "sean", body, parent: reply_to_comment_id };
      review.comments?.push(comment);
      review.updated_at_ms = comment.created_at_ms;
      return comment;
    }
    return review;
  };
}
