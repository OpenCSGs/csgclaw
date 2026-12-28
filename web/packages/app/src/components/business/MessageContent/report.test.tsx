import { render, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { bindMessageSource, sourceSelection } from "@/models/messageSelection";
import { createTranslator } from "@/shared/i18n";
import { MessageContent } from "./MessageContent";
import { renderMarkdownWithCitations } from "./markdown";
import styles from "./MessageContent.module.css";

const t = createTranslator("zh");
const path = "/private/tmp/scion-B32-r5f29kfz/PLAN_B32.md";
const summary = [
  "各项结果：",
  "① B-Planner (task-16)：已完成  规划  ",
  "②A-Developer (task-5)：已取消",
  "③ C-Reviewer：未执行",
  "④ D-Tester：等待 T1-T10",
  "工作区现状：" + path,
  "待验证项（本次未完成）：重试",
].join("\n");

function report(content: string) {
  const { container } = render(<MessageContent content={content} agentReport t={t} enableLongMessageCollapse />);
  return container.querySelector<HTMLElement>(".message-content")!;
}

describe("hosted agent reports", () => {
  it("does not add unselected leading or trailing spaces", () => {
    const body = report("  文字  ");
    const text = body.querySelector("[data-report-line]")!.firstChild!;
    const range = document.createRange();
    range.setStart(text, 2);
    range.setEnd(text, 4);
    expect(sourceSelection(range)).toBe("文字");
    range.selectNodeContents(body);
    expect(sourceSelection(range)).toBe("  文字  ");
  });

  it("renders Scion references only in prose and preserves the selected raw tag", () => {
    const tag =
      '<scion_ref>{"repository":"OpenCSG/agentichub","type":"issue","id":"32","label":"issue · #32 · export | fix","url":"https://scion.opencsg.com/OpenCSG/agentichub/requirements/issues/32"}</scion_ref>';
    const body = report("前面 " + tag + " 后面\n\n`" + tag + "`\n\n```text\n" + tag + "\n```");
    const anchor = body.querySelector("a.message-scion-reference")!;
    expect(anchor.textContent).toBe("#issue · #32 · export | fix");
    expect(anchor).toHaveAttribute("title", "OpenCSG/agentichub · issue · 32");
    expect(body.querySelectorAll("a")).toHaveLength(1);
    expect(body.querySelector("code")?.textContent).toBe(tag);
    expect(body.querySelector("pre code")?.textContent).toBe(tag + "\n");
    const range = document.createRange();
    range.selectNodeContents(anchor);
    expect(sourceSelection(range)).toBe(tag);
    range.setStart(anchor.previousSibling!, 0);
    range.setEnd(anchor.nextSibling!, 2);
    expect(sourceSelection(range)).toBe("前面 " + tag + " 后");
  });

  it.each(["javascript:alert(1)", "https://scion.opencsg.com.evil.example/x", "https://other.example/x"])(
    "rejects untrusted Scion URL %s",
    (url) => {
      const body = report(
        "<scion_ref>" +
          JSON.stringify({ repository: "OpenCSG/agentichub", type: "issue", id: "32", label: "test", url }) +
          "</scion_ref>",
      );
      expect(body.querySelector("a")).toBeNull();
    },
  );

  it("keeps A32 identifiers together without adding characters to the flow", () => {
    const text = "10:58 改派 A-Developer（task-5），t2→t3→t4 等待 T1-T10";
    const body = report(text);
    expect(body.textContent).toBe(text);
    expect(Array.from(body.querySelectorAll("." + styles.identifier), (node) => node.textContent)).toEqual([
      "A-Developer",
      "task-5",
      "T1-T10",
    ]);
    expect(body.querySelectorAll("." + styles.arrow)).toHaveLength(2);
  });

  it("preserves each explicit line, its spacing and the original text of the selection", () => {
    const body = report(summary);
    expect(body.textContent).toBe(summary);
    expect(body.querySelector("p")).toBeNull();
    const lines = body.querySelectorAll("[data-report-line]");
    expect(Array.from(lines, (line) => line.textContent)).toEqual(summary.split("\n"));
    expect(body.querySelector("strong, h1, h2, h3, ol, ul")).toBeNull();
    expect(body.querySelector("." + styles.path)?.textContent).toBe(path);
    expect(body.querySelector("." + styles.path + " span")).toBeNull();
    const range = document.createRange();
    range.setStart(lines[1], 0);
    range.setEnd(lines[4], lines[4].childNodes.length);
    const selected = summary.split("\n").slice(1, 5).join("\n");
    expect(range.toString()).toBe(selected);
    expect(sourceSelection(range)).toBe(selected);
  });

  it.each([
    "已收到。",
    "10:58",
    "https://example.org/task-5",
    "A-abcdefghijklmnopqrstuvwxyz",
    "  两个空格  \n\n\n  原样保留\t\n",
  ])("leaves ordinary text alone (%s)", (text) => {
    const body = report(text);
    expect(body.textContent).toBe(text);
    expect(body.querySelector("span, strong")).toBeNull();
  });

  it.each([
    "普通长句中的中文冒号：这句话不应被加粗。",
    "注意：请保留原格式。",
    "说明：这是普通说明。",
    "例如：task-5 应保持原样。",
    "本次检查：没有发现问题。",
  ])("does not treat ordinary Chinese prose as a section heading (%s)", (text) => {
    const body = report(text);
    expect(body.textContent).toBe(text);
    expect(body.querySelector("strong, h1, h2, h3")).toBeNull();
  });

  it("keeps only short identifiers unbreakable", () => {
    const short = "A-Developer-Test";
    const at23 = "a".repeat(11) + "-" + "b".repeat(11);
    const at24 = "a".repeat(11) + "-" + "b".repeat(12);
    const text = [short, at23, at24].join(" ");
    expect(at23).toHaveLength(23);
    expect(at24).toHaveLength(24);
    const body = report(text);
    expect(body.textContent).toBe(text);
    expect(Array.from(body.querySelectorAll("." + styles.identifier), (node) => node.textContent)).toEqual([short]);
  });

  it("preserves Markdown, protects literal content and scrolls wide tables independently", () => {
    const diagram = "┌────┴────┐\n│ task-5  │\n└─────────┘";
    const text = [
      "# 标题",
      "## 二级",
      "### 三级",
      "#### 四级",
      "**加粗** 和 `task-5`、[A-Developer](https://example.org/task-5)",
      "- 一\n- 二",
      "1. 三",
      "> 引用",
      "```txt\n① A-Developer：t2→t3  \n```",
      diagram,
      "|角色|编号|任务|负责人|依赖|状态|路径|结果|\n|---|---|---|---|---|---|---|---|\n|甲|1|T1|乙|无|完成|/a/b|通过|",
    ].join("\n\n");
    const body = report(text);
    expect(body.querySelectorAll("h1,h2,h3,h4")).toHaveLength(4);
    expect(body.querySelector("strong")?.textContent).toBe("加粗");
    expect(body.querySelectorAll("ul li,ol li")).toHaveLength(3);
    expect(body.querySelector("blockquote")).not.toBeNull();
    expect(body.querySelector("a span, code span, pre span")).toBeNull();
    expect(body.querySelector("code")?.textContent).toBe("task-5");
    expect(body.querySelector("pre code")?.textContent).toBe("① A-Developer：t2→t3  \n");
    expect(body.querySelectorAll("pre code")[1].textContent).toBe(diagram);
    expect(body.querySelector("table")?.parentElement).toHaveClass(styles.tableScroll);
    const range = document.createRange();
    range.selectNodeContents(body);
    expect(sourceSelection(range)).toBe(text);
  });

  it.each([
    "① A-Developer：完成 ② B-Planner：等待③ C-Reviewer：未执行④ D-Tester：未执行",
    "① B-Planner：完成验收，已检查第①项、②项。",
    "① 方案：对照①和②，保留原文。",
    "① B-Planner：检查 ② 项，见第③条。",
    "① First: done ② Second: pending",
    "① 開始：完了 ② 終了：未確認",
  ])("preserves a single line of prose with circled numbers (%s)", (text) => {
    const body = report(text);
    expect(body.querySelectorAll("[data-report-line]")).toHaveLength(1);
    expect(body.querySelector("ol, ul, strong")).toBeNull();
    expect(body.textContent).toBe(text);
    const range = document.createRange();
    range.selectNodeContents(body);
    expect(sourceSelection(range)).toBe(text);
  });

  it("uses Markdown structure for headings, numbered lists and emphasis in any language", () => {
    const body = report("## Résultats\n\n3. **確認**：第①項\n4. **Review**: see ②\n\n- 下一步");
    expect(body.querySelector("h2")?.textContent).toBe("Résultats");
    expect(body.querySelector("ol")?.start).toBe(3);
    expect(Array.from(body.querySelectorAll("ol li"), (item) => item.textContent)).toEqual([
      "確認：第①項",
      "Review: see ②",
    ]);
    expect(body.querySelectorAll("ol strong")).toHaveLength(2);
    expect(body.querySelector("ul li")?.textContent).toBe("下一步");
  });

  it.each([
    ["前 [查看](https://example.com/task-5) task-5 已完成。", "task-5 已完成", "task-5 已完成"],
    [
      "前 [查看](https://example.com/task-5) task-5 已完成。",
      "查看 task-5",
      "[查看](https://example.com/task-5) task-5",
    ],
    ["前 **重点** 和后文。", "重点 和后文", "**重点** 和后文"],
    ["前 **重点** 和后文。", "点 和后文", "点 和后文"],
    ["前 **重点** 和后文。", "前 重", "前 重"],
    ["前 **重点** 和后文。", "前 重点", "前 **重点**"],
    ["前 [查看](https://example.com/task-5) task-5 已完成。", "看 task-5", "看 task-5"],
    ["前 &amp; 后文", "& 后文", "& 后文"],
    ["前 [任务](https://example.com/task-5) task-5 task-5。", "task-5 task-5", "task-5 task-5"],
  ])("copies only the selected text or complete Markdown in %s", (text, selected, expected) => {
    const body = report(text);
    const start = body.textContent!.indexOf(selected);
    const range = document.createRange();
    const walker = document.createTreeWalker(body, NodeFilter.SHOW_TEXT);
    let offset = 0;
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
      const end = offset + node.textContent!.length;
      if (offset <= start && start < end) range.setStart(node, start - offset);
      if (end >= start + selected.length) {
        range.setEnd(node, start + selected.length - offset);
        break;
      }
      offset = end;
    }
    expect(range.toString()).toBe(selected);
    expect(sourceSelection(range)).toBe(expected);
  });

  it("copies the original Markdown between partial selection boundaries", () => {
    const body = report("开头 alpha **重点** 和 beta 结尾，另有 alpha 重点 和 beta");
    const line = body.querySelector("." + styles.line)!;
    const range = document.createRange();
    range.setStart(line.firstChild!, 3);
    range.setEnd(line.lastChild!, 7);
    expect(sourceSelection(range)).toBe("alpha **重点** 和 beta");
  });

  it("keeps the original mention when a partial selection starts with a displayed name", () => {
    const mention = '<at user_id="u1">Alice</at>';
    const body = report("开头 " + mention + "：task-5 后续");
    const range = document.createRange();
    range.setStart(body.querySelector(".message-mention")!.firstChild!, 0);
    range.setEnd(body.querySelector("." + styles.identifier)!.firstChild!, 6);
    expect(sourceSelection(range)).toBe(mention + "：task-5");
  });

  it("does not treat a timestamp as a role or a long identifier as a short one", () => {
    const text = "⑳ 10:58 已更新\n" + "A".repeat(40) + "-B-Planner";
    const body = report(text);
    expect(body.textContent).toBe(text);
    expect(body.querySelector("strong, ." + styles.identifier)).toBeNull();
  });

  it("uses the same markup during streaming, after completion and on reopen", async () => {
    const frame = (status: string, content = summary) => (
      <MessageContent
        agentReport
        showTurnProgress={false}
        enableLongMessageCollapse
        content={content}
        t={t}
        message={{
          content,
          metadata: {
            csgclaw: { turn_progress: { id: "a", started_at: "2026-12-25T10:58:00Z", status, revision: 1, items: [] } },
          },
        }}
      />
    );
    const { container, rerender, unmount } = render(frame("running"));
    const html = container.querySelector("[data-streaming-text]")!.innerHTML;
    const updated = summary + "  **更新**";
    rerender(frame("running", updated));
    // The reveal animation still shows the previous prefix. Copy exactly what
    // is on screen rather than jumping ahead to text that has not appeared yet.
    const range = document.createRange();
    range.selectNodeContents(container.querySelector("[data-streaming-text]")!);
    expect(sourceSelection(range)).toBe(summary);
    await waitFor(() => {
      const revealed = document.createRange();
      revealed.selectNodeContents(container.querySelector("[data-streaming-text]")!);
      expect(sourceSelection(revealed)).toBe(updated);
    });
    range.selectNodeContents(container.querySelector("[data-streaming-text]")!);
    expect(sourceSelection(range)).toBe(updated);
    rerender(frame("succeeded"));
    expect(container.querySelector(".long-message-content")!.innerHTML).toBe(html);
    unmount();
    expect(report(summary).innerHTML).toBe(html);
  });

  it("keeps every streaming prefix copyable and never draws Markdown table rows as diagrams", () => {
    const text = ["前言 alpha", "", "### 标题", "", "| 角色 | 状态 |", "| --- | --- |", "| A-Developer | 完成 |"].join(
      "\n",
    );
    const host = document.createElement("div");
    host.dataset.agentSource = "";
    const body = document.createElement("div");
    body.className = "message-content";
    host.append(body);
    document.body.append(host);
    try {
      for (let end = 1; end <= text.length; end += 1) {
        const prefix = text.slice(0, end);
        body.innerHTML = renderMarkdownWithCitations(prefix, undefined, null, null, true).html;
        bindMessageSource(host, prefix);
        expect(body.querySelector("pre")).toBeNull();
        const range = document.createRange();
        range.selectNodeContents(body);
        expect(sourceSelection(range)).toBe(prefix);
      }
      expect(body.querySelector("table")?.parentElement).toHaveClass(styles.tableScroll);
    } finally {
      host.remove();
    }
  });
});
