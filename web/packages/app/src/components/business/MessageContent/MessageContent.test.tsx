// @vitest-environment jsdom

import { act, fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { sourceSelection } from "@/models/messageSelection";
import { createTranslator } from "@/shared/i18n";
import { MessageContent } from "./MessageContent";
import styles from "./MessageContent.module.css";

const translate = createTranslator("zh");

function visibleRange(body: HTMLElement, selected: string) {
  const walker = document.createTreeWalker(body, NodeFilter.SHOW_TEXT);
  const entries: { node: Text; start: number }[] = [];
  let text = "";
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    const value = node.textContent ?? "";
    entries.push({ node: node as Text, start: text.length });
    text += value;
  }
  const start = text.indexOf(selected);
  expect(start).toBeGreaterThanOrEqual(0);
  function locate(offset: number) {
    const entry = entries.find(
      (item) => offset >= item.start && offset <= item.start + (item.node.textContent?.length ?? 0),
    )!;
    return [entry.node, offset - entry.start] as const;
  }
  const [startNode, startOffset] = locate(start);
  const [endNode, endOffset] = locate(start + selected.length);
  const range = document.createRange();
  range.setStart(startNode, startOffset);
  range.setEnd(endNode, endOffset);
  return range;
}

function streamingFrame(reasoning: string, content = "\u200b", status = "running") {
  return (
    <MessageContent
      t={translate}
      content={content}
      message={{
        content,
        metadata: {
          csgclaw: {
            turn_progress: {
              id: "streaming-turn",
              revision: 1,
              status,
              started_at: "2026-11-26T08:00:00Z",
              items: [{ id: "reasoning", kind: "reasoning", text: reasoning }],
            },
          },
        },
      }}
    />
  );
}

describe("chat Markdown", () => {
  it("only adds overflowing code blocks to the keyboard order and disconnects on unmount", () => {
    let resize = () => {};
    const disconnect = vi.fn();
    vi.stubGlobal(
      "ResizeObserver",
      class {
        constructor(callback: () => void) {
          resize = callback;
        }
        observe() {}
        disconnect = disconnect;
      },
    );
    try {
      const view = render(<MessageContent content={"```\nlong code\n```"} />);
      const block = view.container.querySelector("pre")!;
      expect(block).not.toHaveAttribute("tabindex");
      Object.defineProperty(block, "scrollWidth", { value: 400 });
      resize();
      expect(block).toHaveAttribute("tabindex", "0");
      Object.defineProperty(block, "clientWidth", { value: 400 });
      resize();
      expect(block).not.toHaveAttribute("tabindex");
      view.unmount();
      expect(disconnect).toHaveBeenCalled();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("preserves heading levels and rich content", () => {
    const title = "CSGClaw Skill 修复意见：Team Task → Team Room Task，补齐 GUI 可见性与过程进展";
    const content = [`# ${title}`, "---", "## 适用对象", "- 使用 `csgclaw` 的智能体", "> 保留任务进展"].join("\n\n");
    render(<MessageContent t={translate} content={content} />);

    expect(screen.getByRole("heading", { level: 1, name: title })).toBeVisible();
    expect(screen.getByRole("heading", { level: 2, name: "适用对象" })).toBeVisible();
    expect(screen.getByRole("separator")).toBeVisible();
    expect(screen.getByRole("listitem")).toHaveTextContent("使用 csgclaw 的智能体");
    expect(screen.getByText("保留任务进展")).toBeVisible();
  });
});

describe("shared chat typography", () => {
  it("applies the shared chat wrapper to plain user text without agent formatting or report behavior", () => {
    const { container } = render(<MessageContent t={translate} content="你好" chatTypography />);
    const body = container.querySelector("[data-chat-typography]");

    expect(body).toBeInTheDocument();
    expect(body?.querySelector(".message-content p")).toHaveTextContent("你好");
    expect(container.querySelector("[data-agent-formatting]")).toBeNull();
    expect(container.querySelector("[data-agent-report]")).toBeNull();
    expect(body?.querySelector("[data-report-line]")).toBeNull();
  });

  it("applies agent formatting independently from report mode", () => {
    const content = "① B-Planner (task-16)：已完成计划。\n\n工作区现状：待验证。";
    const { container } = render(<MessageContent t={translate} content={content} agentFormatting />);
    const body = container.querySelector("[data-agent-formatting]");

    expect(body).toBeInTheDocument();
    expect(body?.querySelector("[data-chat-typography]")).toBeInTheDocument();
    expect(container.querySelector("[data-agent-report]")).toBeNull();
    expect(body?.querySelectorAll("[data-report-line]")).toHaveLength(2);
    expect(body).toHaveTextContent("B-Planner");
  });

  it("keeps report mode opted in explicitly while still applying both shared wrappers", () => {
    const { container } = render(<MessageContent t={translate} content="普通回复" agentReport />);

    expect(container.querySelector("[data-chat-typography]")).toBeInTheDocument();
    expect(container.querySelector("[data-agent-formatting]")).toBeInTheDocument();
    expect(container.querySelector("[data-agent-report]")).toBeInTheDocument();
  });

  it("leaves non-chat MessageContent consumers on their existing markup", () => {
    const { container } = render(<MessageContent t={translate} content="活动详情" />);

    expect(container.querySelector("[data-chat-typography]")).toBeNull();
    expect(container.querySelector("[data-agent-formatting]")).toBeNull();
    expect(container.querySelector("[data-agent-report]")).toBeNull();
  });

  it("binds the untouched source of a non-report agent message for drag selection", () => {
    const content = [
      "① A-Developer：task-5  ",
      "路径：/private/tmp/scion-B32-r5f29kfz/PLAN_B32.md",
      "流程：t2→t3，t3→t4",
      "",
      "```",
      "t2→t3",
      "```",
      "",
    ].join("\n");
    const { container } = render(<MessageContent t={translate} content={content} agentFormatting />);
    const body = container.querySelector<HTMLElement>(".message-content")!;
    const range = document.createRange();
    range.selectNodeContents(body);

    expect(sourceSelection(range)).toBe(content);
    expect(body.closest("[data-agent-formatting]")).not.toBeNull();
    expect(body.closest("[data-agent-source]")).not.toBeNull();
  });

  it.each([
    ["x *em* and \\*stars\\* tail", "em and *stars* tail", "*em* and \\*stars\\* tail"],
    ["run `npm test` now", "run npm test", "run `npm test`"],
    ["foo &amp; **bold** tail", "foo & bold", "foo & bold"],
    ["foo **bold** baz", "foo bold", "foo **bold**"],
    ["foo &amp; bar **baz** tail", "foo & bar baz", "foo & bar baz"],
    ["a `code` and \\*escaped\\* tail", "code and *escaped* tail", "`code` and \\*escaped\\* tail"],
    ["before [docs](https://example.com) after", "before docs", "before [docs](https://example.com)"],
  ])("copies visible text or complete Markdown for a partial selection %#", (content, selected, expected) => {
    const { container, unmount } = render(<MessageContent t={translate} content={content} agentFormatting />);
    const body = container.querySelector<HTMLElement>("[data-agent-formatting] .message-content")!;
    const range = visibleRange(body, selected);

    expect(range.toString()).toBe(selected);
    expect(sourceSelection(range)).toBe(expected);
    unmount();
  });

  it("keeps the original Markdown when a partial selection includes complete inline syntax", () => {
    const { container } = render(
      <MessageContent
        t={translate}
        content="prefix run `npm test` now [docs](https://example.com) after suffix"
        agentFormatting
      />,
    );
    const body = container.querySelector<HTMLElement>("[data-agent-formatting] .message-content")!;
    const range = visibleRange(body, "run npm test now docs after");

    expect(sourceSelection(range)).toBe("run `npm test` now [docs](https://example.com) after");
  });

  it("does not bind a source override to user chat text", () => {
    const { container } = render(<MessageContent t={translate} content="  你好  " chatTypography />);
    const body = container.querySelector<HTMLElement>(".message-content")!;
    const range = document.createRange();
    range.selectNodeContents(body);

    expect(sourceSelection(range)).toBeUndefined();
  });

  it("reuses the complete structured Markdown treatment for non-report agent replies", () => {
    const diagram = "┌────┴────┐\n│ task-5  │\n└─────────┘";
    const content = [
      "① A-Developer：task-5",
      "② B-Planner：等待 t2→t3→t4",
      "",
      "工作区现状：/private/tmp/scion-B32-r5f29kfz/PLAN_B32.md",
      "",
      "### 标题",
      "**加粗** 和 `task-5`",
      "",
      "- 一\n- 二",
      "",
      "```txt\n① A-Developer：t2→t3  \n```",
      "",
      diagram,
      "",
      "|角色|编号|任务|负责人|依赖|状态|路径|结果|\n|---|---|---|---|---|---|---|---|\n|甲|1|T1|乙|无|完成|/a/b|通过|",
    ].join("\n");
    const { container } = render(<MessageContent t={translate} content={content} agentFormatting />);
    const body = container.querySelector<HTMLElement>("[data-agent-formatting] .message-content")!;

    expect(container.querySelector("[data-agent-report]")).toBeNull();
    expect(Array.from(body.querySelectorAll("ul li"), (node) => node.textContent)).toEqual(["一", "二"]);
    expect(Array.from(body.querySelectorAll("." + styles.identifier), (node) => node.textContent)).toEqual([
      "A-Developer",
      "task-5",
      "B-Planner",
    ]);
    expect(body.querySelectorAll("." + styles.arrow)).toHaveLength(2);
    expect(body.querySelector("." + styles.path)?.textContent).toBe("/private/tmp/scion-B32-r5f29kfz/PLAN_B32.md");
    expect(body.querySelector("h3")?.textContent).toBe("标题");
    expect(body.querySelector("strong")?.textContent).toBe("加粗");
    expect(body.querySelector("code")?.textContent).toBe("task-5");
    expect(body.querySelector("pre code")?.textContent).toBe("① A-Developer：t2→t3  \n");
    expect(body.querySelectorAll("pre code")[1].textContent).toBe(diagram);
    expect(body.querySelector("table")?.parentElement).toHaveClass(styles.tableScroll);
    const range = document.createRange();
    range.selectNodeContents(body);
    expect(sourceSelection(range)).toBe(content);
  });
});

describe("streaming agent messages", () => {
  it("reveals appended reasoning and answer text with just one active cursor, then renders the final Markdown", () => {
    vi.useFakeTimers();
    try {
      const { rerender, container } = render(streamingFrame("先检查"));
      const activeText = () => container.querySelector("[data-streaming-text]");
      expect(activeText()).toHaveTextContent("先检查");

      rerender(streamingFrame("先检查配置并运行测试"));
      expect(screen.queryByText("先检查配置并运行测试")).not.toBeInTheDocument();
      act(() => vi.advanceTimersByTime(24));
      expect(activeText()).toHaveTextContent(/^先检查配置并$/);

      rerender(streamingFrame("先检查配置并运行测试", "检查结果"));
      expect(screen.getByText("先检查配置并运行测试").closest("[data-streaming-text]")).toBeNull();
      expect(activeText()).toHaveTextContent(/^检查结果$/);
      expect(container.querySelectorAll("[data-streaming-text]")).toHaveLength(1);

      rerender(streamingFrame("先检查配置并运行测试", "检查结果已发送👩‍💻"));
      expect(activeText()).toHaveTextContent(/^检查结果$/);
      act(() => vi.advanceTimersByTime(24));
      expect(activeText()).toHaveTextContent(/^检查结果已发送$/);
      act(() => vi.advanceTimersByTime(24));
      expect(activeText()).toHaveTextContent(/^检查结果已发送👩‍💻$/);

      rerender(streamingFrame("先检查配置并运行测试", "**检查结果已发送👩‍💻**", "succeeded"));
      expect(activeText()).toBeNull();
      expect(screen.getByText("检查结果已发送👩‍💻").tagName).toBe("STRONG");
    } finally {
      vi.useRealTimers();
    }
  });

  it("shows deltas immediately when reduced motion is enabled", () => {
    vi.stubGlobal("matchMedia", () => ({
      matches: true,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    }));
    try {
      const { rerender } = render(streamingFrame("先检查"));
      rerender(streamingFrame("先检查配置并运行测试"));
      expect(screen.getByText("先检查配置并运行测试")).toBeVisible();
    } finally {
      vi.unstubAllGlobals();
    }
  });
});

function questionMessage(status: "pending" | "answered") {
  return {
    id: "question-request-1",
    content: "## Questions\n\n- demo_kind：What kind of demo?\n  - Bug fix (Recommended) (Plans a focused repair.)",
    metadata: {
      csgclaw: {
        agent_activity: {
          type: "com.opencsg.csgclaw.agent.activity",
          version: 1,
          event_id: "question-request-1",
          sender: "u-manager",
          channel: "csgclaw",
          room_id: "room-1",
          origin_server_ts: 1,
          content: {
            msgtype: "com.opencsg.csgclaw.agent.question",
            body: `Question ${status}`,
            question: {
              id: "request-1",
              status,
              questions: [
                {
                  id: "demo_kind",
                  header: "Demo kind",
                  question: "What kind of demo?",
                  options: [
                    {
                      label: "Bug fix (Recommended)",
                      description: "Plans a focused repair.",
                    },
                  ],
                },
              ],
            },
          },
        },
      },
    },
  };
}

it("localizes recorded stop notices when the language changes and preserves ordinary messages", () => {
  const content = "Conversation interrupted";
  const message = { metadata: { csgclaw: { delivery_kind: "turn_stopped" } } };
  const { rerender } = render(<MessageContent content={content} message={message} t={createTranslator("en")} />);
  expect(screen.getByText("This turn stopped as requested.")).toBeVisible();

  rerender(<MessageContent content={content} message={message} t={createTranslator("zh")} />);
  expect(screen.getByText("已按停止请求结束本轮执行。")).toBeVisible();

  rerender(<MessageContent content={content} t={createTranslator("zh")} />);
  expect(screen.getByText(content)).toBeVisible();
});

describe("MessageContent question transcripts", () => {
  it("highlights both tagged and plain mentions resolved by the server", () => {
    const content =
      '请 @dev 检查，<at user_id="user-manager">manager</at> 验收，@unknown 保持普通文本。`@dev` [@dev](https://example.com) @"notes @dev" /@dev/file';
    const { container } = render(
      <MessageContent
        content={content}
        message={{
          content,
          mentions: [
            { id: "user-manager", name: "manager" },
            { id: "user-ljbpmz", name: "dev" },
          ],
        }}
      />,
    );

    const mentions = [...container.querySelectorAll<HTMLElement>(".message-mention")];
    expect(mentions.map((mention) => [mention.textContent, mention.dataset.userId])).toEqual([
      ["@dev", "user-ljbpmz"],
      ["@manager", "user-manager"],
    ]);
    expect(screen.getByRole("link", { name: "@dev" })).toBeVisible();
  });

  it("renders backend-provided runtime error content without client-side rewriting", () => {
    const content =
      "Runtime error: unexpected status 402 Payment Required. The model service balance is insufficient. Add funds or contact an administrator.\n\n👉 [Recharge your account](https://opencsg-stg.com/settings/billing) to continue., url: http://127.0.0.1:49229/api/v1/agents/agent-manager/llm/responses, request id: secret";
    render(
      <MessageContent
        content={content}
        message={{ id: "runtime-error-1", metadata: { csgclaw: { runtime_error: true } } }}
        t={(key) => {
          if (key === "errors.insufficient_balance") return "模型服务余额不足，请充值或联系管理员后重试。";
          if (key === "rechargeAccount") return "前往充值";
          return key;
        }}
      />,
    );

    expect(screen.getByText(/unexpected status 402 Payment Required/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Recharge your account" })).toHaveAttribute(
      "href",
      "https://opencsg-stg.com/settings/billing",
    );
    expect(screen.getByText(/127\.0\.0\.1/)).toBeInTheDocument();
  });

  it("does not localize human-authored text that quotes a runtime error", () => {
    const content =
      "Runtime error: unexpected status 402 Payment Required. The model service balance is insufficient.\n\n👉 [Recharge your account](https://example.com/settings/billing) to continue.";
    render(
      <MessageContent
        content={content}
        message={{ id: "human-message-1", metadata: { codex: { delivery_kind: "final" } } }}
        t={(key) => key}
      />,
    );

    expect(screen.getByText(/unexpected status 402 Payment Required/)).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "rechargeAccount" })).not.toBeInTheDocument();
  });

  it("does not parse legacy runtime status strings", () => {
    render(
      <MessageContent
        content="Runtime error: unexpected status 503 Service Unavailable: Unknown error, url: http://127.0.0.1:54212/api/v1/agents/agent-1/llm/responses"
        message={{ id: "runtime-error-503", metadata: { csgclaw: { runtime_error: true } } }}
        t={(key) => (key === "errors.upstream_unavailable" ? "模型服务暂时不可用，请稍后重试。" : key)}
      />,
    );

    expect(screen.getAllByText(/Unknown error|127\.0\.0\.1/).length).toBeGreaterThan(0);
  });

  it("uses structured metadata for a pending interactive question", () => {
    const message = questionMessage("pending");
    render(<MessageContent content={message.content} message={message} t={(key) => key} />);

    expect(screen.getByText("questionRequest")).toBeInTheDocument();
    expect(screen.getByText("What kind of demo?")).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Questions" })).not.toBeInTheDocument();
  });

  it("opens the selected question in the composer with the original option number", () => {
    const message = questionMessage("pending");
    const questions = message.metadata.csgclaw.agent_activity.content.question.questions;
    questions.push({
      id: "scope",
      header: "Scope",
      question: "Which scope?",
      options: [{ label: "Current conversation", description: "" }],
    });
    const onQuestionSelect = vi.fn();
    render(
      <MessageContent
        content={message.content}
        message={message}
        onQuestionSelect={onQuestionSelect}
        t={(key) => key}
      />,
    );

    expect(screen.queryByText("Which scope?")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "questionNext" }));
    expect(screen.getByText("Which scope?")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Current conversation" }));
    expect(onQuestionSelect).toHaveBeenLastCalledWith("request-1", "scope", 1);
    fireEvent.click(screen.getByRole("button", { name: "questionAnswer" }));
    expect(onQuestionSelect).toHaveBeenLastCalledWith("request-1", "scope", undefined);
  });

  it("renders the same resolved question message as ordinary Markdown", () => {
    const message = questionMessage("answered");
    render(<MessageContent content={message.content} message={message} t={(key) => key} />);

    expect(screen.getByRole("heading", { name: "Questions" })).toBeInTheDocument();
    expect(screen.getByText(/demo_kind：What kind of demo/)).toBeInTheDocument();
    expect(screen.queryByText("questionRequest")).not.toBeInTheDocument();
  });

  it("keeps historical resolved JSON activity readable as an activity card", () => {
    const message = questionMessage("answered");
    const legacyContent = JSON.stringify(message.metadata.csgclaw.agent_activity);
    render(
      <MessageContent content={legacyContent} message={{ id: message.id, content: legacyContent }} t={(key) => key} />,
    );

    expect(screen.getByText("questionRequest")).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Questions" })).not.toBeInTheDocument();
  });

  it("renders a local-user answer transcript as ordinary Markdown", () => {
    const content = "## Answers\n\n- demo_kind：Bug fix (Recommended) (Plans a focused repair.)";
    const message = {
      id: "answer-request-1",
      content,
      metadata: {
        csgclaw: {
          request_user_input: { kind: "answer", request_id: "request-1" },
        },
      },
    };
    render(<MessageContent content={content} message={message} />);

    expect(screen.getByRole("heading", { name: "Answers" })).toBeInTheDocument();
    expect(screen.getByText(/demo_kind：Bug fix/)).toBeInTheDocument();
  });
});

it("isolates application styles from reasoning and answers while preserving fenced CSS examples", () => {
  const css = "<style>body{display:flex}svg{width:min(96vw,900px)}</style>";
  const html = 'Example\n\n<div style="position:fixed">' + css + "visible</div>";
  const { container, rerender } = render(streamingFrame(html));
  expect(screen.getByText("visible")).toBeInTheDocument();
  expect(container.querySelector(".message-content style, .message-content [style]")).toBeNull();
  rerender(<MessageContent content={html + "\n\n```html\n" + css + "\n```"} t={translate} />);
  expect(container.querySelector(".message-content style, .message-content [style]")).toBeNull();
  expect(container.querySelector("code")).toHaveTextContent(css);
});
