import { roomReference } from "@/models/scionRoomReference";
import { createReviewFixtures } from "./reviews";
import type { ScionIssue } from "@/api/scionRooms";
import type { IMConversation, IMMessage, IMUser } from "@/models/conversations";
import type { Target } from "@/components/business/ScionContext";
import type { ComposerSegment } from "@/models/composer";

export const repo = "OpenCSG/Finance/monthly-reports";
export const roomID = "finance-design-426";
export const users: IMUser[] = [
  { id: "sean", name: "申永范", avatar: "avatar/3D-4.png", role: "admin" },
  { id: "analyst", name: "财务分析师", role: "agent", avatar: "avatar/3D-2.png" },
  { id: "reviewer", name: "复核助手", role: "agent", avatar: "avatar/3D-6.png" },
];
export const usersById = new Map(users.map((u) => [u.id, u]));
const now = Date.now();
export function message(sender_id: string, content: string, minutes = 0): IMMessage {
  return {
    id: crypto.randomUUID(),
    sender_id,
    content,
    created_at: new Date(Date.now() - minutes * 60000).toISOString(),
  };
}
export const initial = [
  message("sean", "帮我核对一下第四季度的费用，看看哪些项目超了预算。", 18),
  message("analyst", "第四季度共支出 **86.4 万元**，低于预算 3.6 万元。只有差旅费超出预算。", 16),

  message("reviewer", "差旅费超出 1.2 万元。请补充两笔跨月报销的原始凭证，我来核对单号。", 14),
];
export const room: IMConversation = {
  id: roomID,
  type: "scion",
  coordinator_id: "analyst",
  title: "第四季度费用复核",
  scion_repository: repo,
  scion_branch: "main",
  members: users.map((u) => u.id),
  messages: initial,
};
const rows = [
  ["第四季度财务结账", "epic", "in_progress", "申永范", "汇总本季度的费用、发票与银行流水，完成年度结账前的复核。"],
  [
    "核对 12 月差旅费及报销凭证",
    "task",
    "in_progress",
    "财务分析师",
    "两笔差旅费跨月入账，合计 1.2 万元。请核对原始凭证中的费用日期与报销单号。",
  ],
  ["补充供应商付款凭证", "task", "open", "申永范", "将缺失的付款凭证归档到仓库，并关联对应的付款记录。"],
  ["整理各部门预算执行情况", "task", "open", "财务分析师", "按部门整理实际支出，标注超预算的科目并说明原因。"],
  ["复核季度费用汇总表", "task", "review", "复核助手", "请对照银行流水核验季度费用，确认总额和各科目明细一致。"],
  ["归档 11 月增值税发票", "task", "done", "复核助手", "将全部凭证按日期归档。"],
  ["合并各部门报销明细", "task", "done", "财务分析师", "核对报销单号，合并重复记录。"],
];
export const issues: ScionIssue[] = rows.map(([title, kind, board_lane, owner, body], i) => ({
  title,
  kind,
  board_lane,
  body,
  repo,
  number: 128 + i,
  author: "申永范",
  assignees: [owner],
  linked_to_room: i > 0,
  claim: i === 1 ? { agent_name: owner, last_progress: "" } : undefined,
  critical: false,
  layer: 1,
  state: board_lane === "done" ? "closed" : "open",
  parent_number: i ? 128 : undefined,
  child_summary: i ? undefined : { total: 6, done: 2 },
  created_at_ms: now - (9 - i) * 86400000,
  updated_at_ms: now - 3600000,
  permissions: { edit: false, write: false },
  comments: 1,
  comment_list: [
    {
      id: 50 + i,
      body: [
        "本次结账以 12 月 31 日为截止日。",
        "已核对报销单 BX-1207 和 BX-1216，等原始凭证。",
        "还缺两份银行回单。",
        "已收到各部门的预算表。",
        "支出合计 86.4 万元，金额一致。",
        "归档完成。",
        "已去重。",
      ][i],
      author: owner,
      created_at_ms: now - 1200000,
    },
  ],
}));
export function reference(target: Target): Extract<ComposerSegment, { type: "scion-reference" }> {
  return roomReference(repo, target);
}
export const chartName = "第四季度费用对比.png";
export const chart = makeChart();
function makeChart() {
  const canvas = document.createElement("canvas");
  canvas.width = 1400;
  canvas.height = 610;
  const c = canvas.getContext("2d")!;
  c.scale(2, 2);
  c.fillStyle = "#f7f9fd";
  c.fillRect(0, 0, 700, 305);
  function text(x: number, y: number, label: string, size = 14, color = "#65738c", bold = false) {
    c.fillStyle = color;
    c.font = (bold ? "600 " : "400 ") + size + "px system-ui, sans-serif";
    c.fillText(label, x, y);
  }
  text(30, 40, "第四季度费用对比", 19, "#172539", true);
  text(30, 65, "2026 年 10 月 — 12 月    /    单位：万元", 13);
  function bar(x: number, y: number, w: number, h: number, color: string) {
    c.fillStyle = color;
    c.beginPath();
    c.roundRect(x, y, w, h, 3);
    c.fill();
  }
  bar(490, 31, 11, 11, "#c9d7f8");
  text(507, 42, "预算");
  bar(575, 31, 11, 11, "#4466d0");
  text(592, 42, "实际支出");
  const actual = [31, 23, 16.2, 10.2, 6],
    plan = [33, 25.5, 15, 10.5, 6];
  actual.forEach((v, i) => {
    const x = 73 + 124 * i;
    const p = plan[i];
    bar(x, 249 - p * 4.5, 32, p * 4.5, "#c9d7f8");
    bar(x + 35, 249 - v * 4.5, 32, v * 4.5, i === 2 ? "#ea873e" : "#4466d0");
    c.textAlign = "center";
    text(x + 16, 240 - p * 4.5, String(p), 13);
    text(x + 51, 240 - v * 4.5, String(v), 14, i === 2 ? "#b8520e" : "#28499e", true);
    text(x + 34, 277, ["云服务", "市场推广", "差旅", "办公", "其他"][i], 14, "#33435d");
  });
  c.fillStyle = "#dce3ee";
  c.fillRect(30, 249, 640, 1);
  return canvas.toDataURL("image/png");
}
const chartFile = new File([Uint8Array.from(atob(chart.split(",")[1]), (x) => x.charCodeAt(0))], chartName, {
  type: "image/png",
});
export const files = new Map<string, File>([
  [chartName, chartFile],
  [
    "费用明细.csv",
    new File(
      ["科目,预算,支出\n云服务,33,31\n市场推广,25.5,23\n差旅,15,16.2\n办公,10.5,10.2\n其他,6,6"],
      "费用明细.csv",
      { type: "text/csv" },
    ),
  ],
  [
    "README.md",
    new File(
      [
        "# 第四季度财务结账\n\n费用明细以万元为单位，原始凭证按报销单号归档。\n\n- 核对报销日期和入账月份\n- 对照费用明细复核金额\n- 汇总差异并提交复核",
      ],
      "README.md",
      { type: "text/markdown" },
    ),
  ],
]);
export const params = new URLSearchParams(location.search);
let revision = 1;
export const revisions = new Map<string, Map<string, File>>();
function snapshot() {
  const key = "d47b0e" + revision.toString(16) + "ae43c92d5";
  revisions.set(key, new Map(files));
  return key;
}
let head = snapshot();
const base = head;
export function deliver(batch: File[]) {
  for (const f of batch) {
    let name = f.name;
    let n = 1;
    while (files.has(name)) name = ++n + "-" + f.name;
    files.set(name, f);
  }
  revision++;
  head = snapshot();
  return head;
}
const requests = new Map<number, number>();
export function install() {
  const reviewResponse = createReviewFixtures(Object.fromEntries(users.map((user) => [user.id, user.name || user.id])));
  const original = window.fetch.bind(window);
  const json = (v: unknown, status = 200) =>
    new Response(JSON.stringify(v), { status, headers: { "Content-Type": "application/json" } });
  const fail = () => json({ error: { code: "scion_unavailable", message: "Scion unavailable" } }, 503);
  window.fetch = async (input, init) => {
    const url = new URL(input instanceof Request ? input.url : String(input), location.href);
    const { pathname: path, searchParams: p } = url;
    if (!path.startsWith("/api/")) return original(input, init);
    if (path.includes("/scion/reviews")) {
      const response = reviewResponse(url, init);
      return response ? json(response) : fail();
    }
    if (init?.method === "POST" && path.endsWith("/comments")) {
      const issue = issues.find((i) => path.endsWith("/issues/" + i.number + "/comments"));
      if (!issue) return fail();
      const comment = {
        id: Date.now(),
        author: "申永范",
        body: JSON.parse(String(init.body)).body,
        created_at_ms: Date.now(),
      };
      issue.comment_list?.push(comment);
      issue.comments = issue.comment_list?.length;
      return json(comment);
    }
    if (init?.method && init.method !== "GET") return fail();
    await new Promise((resolve) => setTimeout(resolve, 180));
    if (init?.signal?.aborted) throw new DOMException("Aborted", "AbortError");
    if (path.endsWith("/conversations"))
      return json({
        rooms: p.get("archived") === "true" || !room.title?.includes(p.get("q") || "") ? [] : [room],
        total: 1,
        has_more: false,
      });
    if (path.endsWith("/conversations/filters")) return json([]);
    if (path.endsWith("/scion/files")) {
      const op = p.get("operation");
      if (op === "refs")
        return json({
          default_branch: "main",
          branches: [
            { name: "main", changeset: head },
            { name: "archive", changeset: base },
          ],
        });
      const items = revisions.get(p.get("revision") || "") || files;
      if (op === "list")
        return json({ entries: [...items].map(([name, f]) => ({ kind: "file", name, size: f.size })) });
      const file = items.get(p.get("path") || "");
      if (!file) return fail();
      const binary = !file.type.startsWith("text/");
      return json({ binary, path: file.name, content: binary ? null : await file.text(), truncated: false });
    }
    const matches = issues.filter((i) => (i.title + i.number + i.body + i.kind).includes(p.get("query") || ""));
    if (path.endsWith("/scion/references"))
      return json({
        references: matches.map((issue) => {
          const ref = reference({ issue });
          return {
            repository: repo,
            kind: issue.kind,
            title: issue.title,
            object_id: ref.objectID,
            object_type: "issue",
            label: ref.label,
            url: ref.url,
          };
        }),
      });
    if (path.endsWith("/scion")) {
      if (p.has("issue")) {
        const item = issues.find((i) => String(i.number) === p.get("issue"));
        if (!item) return fail();
        const syncCount = (requests.get(item.number) ?? 0) + 1;
        requests.set(item.number, syncCount);
        if (syncCount === 2 && params.get("case") === "sync") return fail();
        if (syncCount > 1 && item.comments === 1) {
          item.comment_list?.push({
            author: "复核助手",
            id: 900 + item.number,
            body: "已更新复核记录，请以仓库中的最新明细为准。",
            created_at_ms: Date.now(),
          });
          item.comments = 2;
          item.updated_at_ms = Date.now();
        }
        return json(item);
      }
      return json({ nodes: issues, edges: [], issues: matches, truncated: false });
    }
    return json({});
  };
}
