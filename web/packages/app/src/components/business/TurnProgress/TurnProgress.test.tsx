import { act, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { StandaloneToolStep, TurnProgress } from "./TurnProgress";
import { ModelRetryHistory } from "./ModelRequestFeedback";
import type { TurnProgress as Progress } from "@/models/turnProgress";
import { createTranslator } from "@/shared/i18n";
const t = createTranslator("zh");
const tEnglish = createTranslator("en");
const progress: Progress = {
  id: "turn",
  revision: 1,
  status: "running",
  started_at: new Date().toISOString(),
  updated_at: new Date().toISOString(),
  items: [
    { id: "intro", kind: "commentary", text: "正在检查文件" },
    {
      id: "read",
      kind: "tool",
      tool: {
        name: "Shell",
        actions: ["read"],
        status: "completed",
        summary: "README.md",
        command: "cat README.md",
        output: "contents",
      },
    },
    { id: "reasoning", kind: "reasoning", text: "Detailed reasoning" },
  ],
};
const renderText = (text: string) => <p>{text}</p>;
describe("TurnProgress", () => {
  it("provides English history controls and keeps long commands behind their disclosure", async () => {
    const user = userEvent.setup();
    const command = "echo " + "long command ".repeat(120) + "end";
    const tool = { ...progress.items[1], tool: { ...progress.items[1].tool!, command } };
    render(
      <TurnProgress
        progress={{ ...progress, items: [progress.items[0], tool, progress.items[2]] }}
        t={tEnglish}
        renderText={renderText}
      />,
    );
    await user.click(screen.getByRole("button", { name: /Show all activity/ }));
    expect(screen.getByText("正在检查文件")).toBeVisible();
    expect(screen.queryByText(command)).toBeNull();
    const toggle = screen.getByRole("button", { name: /README.md/ });
    await user.click(toggle);
    expect(screen.getByText(command)).toBeVisible();
    await user.click(toggle);
    expect(screen.queryByText(command)).toBeNull();
    await user.click(screen.getByRole("button", { name: "Show latest activity only" }));
    expect(screen.queryByText("正在检查文件")).toBeNull();
  });

  it("shows the latest activity while running and collapses the process on completion", async () => {
    const user = userEvent.setup();
    const { rerender } = render(<TurnProgress progress={progress} t={t} renderText={renderText} />);
    expect(screen.queryByText("正在检查文件")).toBeNull();
    expect(document.querySelector('[data-preserve-scroll="true"]')).toBeNull();
    expect(document.querySelector("[data-scroll-anchor-toggle]")).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText("README.md")).toBeVisible();
    expect(screen.getByText("工具进度 1/1")).toBeVisible();
    expect(screen.queryByText("cat README.md")).not.toBeInTheDocument();
    expect(screen.queryByText("contents")).toBeNull();
    expect(screen.getByText("Detailed reasoning")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: /展开全部过程/ }));
    expect(screen.getByText("正在检查文件")).toBeVisible();
    rerender(
      <TurnProgress
        progress={{ ...progress, revision: 2, status: "succeeded", ended_at: new Date().toISOString() }}
        t={t}
        renderText={renderText}
        answer={<p>最终答案</p>}
      />,
    );
    expect(screen.queryByText("正在检查文件")).toBeNull();
    expect(screen.queryByText("Detailed reasoning")).toBeNull();
    expect(screen.getByText("最终答案")).toBeTruthy();
    expect(screen.getByText("1 个工具步骤")).toBeVisible();
    expect(screen.getByRole("button", { name: /^回复用时/ }).getAttribute("aria-expanded")).toBe("false");
  });
  it("groups consecutive reasoning chunks and allows the reasoning section to collapse independently", async () => {
    const items: Progress["items"] = [...progress.items, { id: "next", kind: "reasoning", text: "Next chunk" }];
    render(<TurnProgress progress={{ ...progress, items }} t={t} renderText={renderText} />);
    const reasoning = screen.getByRole("region", { name: "思考过程" });
    expect(within(reasoning).getByText("Detailed reasoning")).toBeVisible();
    expect(within(reasoning).getByText("Next chunk")).toBeVisible();
    const toggle = screen.getByRole("button", { name: "正在思考" });
    expect(within(toggle).getByText("正在思考")).toHaveAttribute("data-progress-shimmer");
    await userEvent.setup().click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(reasoning).not.toBeInTheDocument();
    expect(screen.queryByText("正在检查文件")).toBeNull();
  });

  it("shows the latest reasoning and command first, while keeping earlier activity expandable in order", async () => {
    const user = userEvent.setup();
    const items: Progress["items"] = [
      { id: "old-reasoning", kind: "reasoning", text: "Earlier reasoning" },
      {
        id: "old-command",
        kind: "tool",
        tool: { name: "Shell", actions: ["execute"], status: "completed", command: "old command" },
      },
      { id: "latest-reasoning", kind: "reasoning", text: "Latest reasoning" },
      {
        id: "current-command",
        kind: "tool",
        tool: { name: "Shell", actions: ["execute"], status: "running", command: "current command" },
      },
    ];
    render(<TurnProgress progress={{ ...progress, items }} t={t} renderText={renderText} />);

    expect(screen.queryByText("Earlier reasoning")).not.toBeInTheDocument();
    expect(screen.getByText("Latest reasoning")).toBeVisible();
    expect(screen.getAllByRole("list", { name: "工具调用" })).toHaveLength(1);
    const expand = screen.getByRole("button", { name: "展开全部过程（2 条历史）" });
    expect(expand).toHaveAttribute("aria-expanded", "false");

    await user.click(expand);
    expect(screen.getByText("Earlier reasoning")).toBeVisible();
    expect(screen.getByText("Latest reasoning")).toBeVisible();
    expect(screen.getAllByRole("list", { name: "工具调用" })).toHaveLength(2);
    expect(screen.getByRole("button", { name: "仅显示最新过程" })).toHaveAttribute("aria-expanded", "true");
    const body = screen.getByRole("region", { name: "工作过程" });
    expect(body.textContent?.indexOf("Earlier reasoning")).toBeLessThan(
      body.textContent?.indexOf("Latest reasoning") ?? -1,
    );
  });

  it("shows the title shimmer on running tools and clears it when the turn is waiting", () => {
    const items: Progress["items"] = [
      ...progress.items,
      { id: "executing", kind: "tool", tool: { name: "Shell", actions: ["execute"], status: "running" } },
    ];
    const { rerender } = render(<TurnProgress progress={{ ...progress, items }} t={t} renderText={renderText} />);
    expect(screen.getByText("运行命令")).toHaveAttribute("data-progress-shimmer");
    expect(screen.queryByText("读取文件")).not.toBeInTheDocument();
    expect(screen.getByText("思考过程")).not.toHaveAttribute("data-progress-shimmer");

    rerender(<TurnProgress progress={{ ...progress, items, status: "waiting" }} t={t} renderText={renderText} />);
    expect(screen.getByText("运行命令")).not.toHaveAttribute("data-progress-shimmer");
  });

  it("follows streamed reasoning only while the reader stays near the bottom", () => {
    const frame = (text: string) => (
      <TurnProgress
        progress={{ ...progress, items: [{ id: "reasoning", kind: "reasoning", text }] }}
        t={t}
        renderText={renderText}
      />
    );
    const { rerender } = render(frame("First chunk"));
    const reasoning = screen.getByRole("region", { name: "思考过程" });
    let height = 500;
    Object.defineProperties(reasoning, { scrollHeight: { get: () => height }, clientHeight: { value: 150 } });
    rerender(frame("New chunk"));
    expect(reasoning.scrollTop).toBe(500);

    reasoning.scrollTop = 10;
    fireEvent.scroll(reasoning);
    height = 700;
    rerender(frame("Another chunk"));
    expect(reasoning.scrollTop).toBe(10);

    reasoning.scrollTop = 526;
    fireEvent.scroll(reasoning);
    height = 750;
    rerender(frame("Last chunk"));
    expect(reasoning.scrollTop).toBe(750);
  });

  it("restores the reading position and resumes following with the reasoning control", async () => {
    const user = userEvent.setup();
    const frame = (text: string) => (
      <TurnProgress
        progress={{ ...progress, items: [{ id: "reasoning", kind: "reasoning", text }] }}
        t={t}
        renderText={renderText}
      />
    );
    const { rerender } = render(frame("First chunk"));
    const toggle = screen.getByRole("button", { name: "正在思考" });
    const reasoning = () => screen.getByRole("region", { name: "思考过程" });
    const jump = () => screen.queryByRole("button", { name: "跳到最新思考" });
    expect(jump()).not.toBeInTheDocument();
    Object.defineProperties(reasoning(), { scrollHeight: { value: 500 }, clientHeight: { value: 150 } });
    reasoning().scrollTop = 120;
    fireEvent.scroll(reasoning());
    expect(jump()).toBeVisible();

    await user.click(toggle);
    rerender(frame("More content while collapsed"));
    expect(jump()).not.toBeInTheDocument();
    await user.click(toggle);
    expect(reasoning().scrollTop).toBe(120);

    let height = 700;
    Object.defineProperties(reasoning(), { scrollHeight: { get: () => height }, clientHeight: { value: 150 } });
    await user.click(jump()!);
    expect(reasoning()).toHaveFocus();
    expect(reasoning().scrollTop).toBe(700);
    expect(jump()).not.toBeInTheDocument();
    height = 750;
    rerender(frame("Newest content"));
    expect(reasoning().scrollTop).toBe(750);
  });

  it("shows a short structured file target in the row and the full path in details", async () => {
    const path = "/workspace/project/docs/README.md";
    render(
      <StandaloneToolStep
        tool={{
          name: "Shell",
          actions: ["read"],
          status: "completed",
          target_path: path,
          command: "cat docs/README.md",
        }}
        t={t}
      />,
    );
    const target = screen.getByText("…/docs/README.md");
    expect(target).toHaveAttribute("title", path);
    expect(screen.queryByText(path)).not.toBeInTheDocument();
    await userEvent.setup().click(screen.getByRole("button", { name: /读取文件.*docs\/README.md/ }));
    expect(screen.getByText(path)).toBeVisible();
    expect(screen.getByText("cat docs/README.md")).toBeVisible();
  });

  it("collapses the whole process even if a command was expanded while running", async () => {
    const user = userEvent.setup();
    const { rerender } = render(<TurnProgress progress={progress} t={t} renderText={renderText} />);
    await user.click(screen.getByRole("button", { name: /第 1 步：读取文件.*README.md/ }));
    expect(screen.getByText("contents")).toBeTruthy();
    rerender(
      <TurnProgress progress={{ ...progress, revision: 2, status: "succeeded" }} t={t} renderText={renderText} />,
    );
    expect(screen.queryByText("contents")).toBeNull();
    expect(screen.getByRole("button", { name: /回复用时/ })).toHaveAttribute("aria-expanded", "false");
    await user.click(screen.getByRole("button", { name: /回复用时/ }));
    expect(screen.getByRole("button", { name: /第 1 步/ })).toBeTruthy();
    expect(screen.queryByText("cat README.md")).not.toBeInTheDocument();
  });
  it("labels historical 429s without guessing the limiting service", () => {
    const error = "exceeded retry limit, last status: 429 Too Many Requests";
    render(<TurnProgress progress={{ ...progress, status: "failed", error }} t={t} renderText={renderText} />);
    expect(screen.getByRole("status")).toHaveTextContent("429");
    expect(screen.getByRole("status")).toHaveTextContent("限流来源未确认");
    expect(screen.getByRole("status")).toHaveAttribute("title", error);
  });

  it("keeps a failure visible outside the collapsed process", () => {
    render(
      <TurnProgress progress={{ ...progress, status: "failed", error: "连接失败" }} t={t} renderText={renderText} />,
    );
    expect(screen.getByRole("status").textContent).toBe("连接失败");
  });
  it("shows the process failure ahead of an old 429 and discloses only safe process and tool details", async () => {
    const user = userEvent.setup();
    render(
      <TurnProgress
        progress={{
          ...progress,
          status: "failed",
          error: "Codex 进程因非法内存访问退出（退出码 0xC0000005）。",
          runtime_exit: { at: "2026-12-13T04:08:01Z", reason: "access_violation", pid: 1942, version: "0.167.1" },
          model_request: {
            state: "failed",
            category: "rate_limit",
            source: "upstream",
            request_id: "old",
            http_status: 429,
          },
        }}
        t={t}
        renderText={renderText}
      />,
    );
    expect(screen.getByRole("status")).toHaveTextContent("非法内存访问退出（退出码 0xC0000005）");
    expect(screen.getByRole("status")).not.toHaveTextContent("429");
    const summary = screen.getByText("查看进程退出详情");
    await user.click(summary);
    expect(screen.getByText("PID 1942")).toBeVisible();
    expect(screen.getByText("Codex 0.167.1")).toBeVisible();
    expect(screen.getByText(/已成功完成 1\/1 个工具步骤，最后记录的工具操作为「读取文件」/)).toBeVisible();
    expect(summary.closest("details")).not.toHaveTextContent("README.md");
  });

  it("explains why a restored in-flight snapshot stopped and does not blame an old 429", () => {
    render(
      <TurnProgress
        progress={{
          ...progress,
          status: "interrupted",
          model_request: {
            state: "failed",
            category: "rate_limit",
            source: "upstream",
            request_id: "old",
            http_status: 429,
          },
        }}
        t={t}
        renderText={renderText}
      />,
    );
    expect(screen.getByRole("status")).toHaveTextContent("上次退出时本轮尚未完成");
    expect(screen.queryByText(/429/)).toBeNull();
  });

  it("shows the transport cause and actual number of attempts", () => {
    render(
      <TurnProgress
        progress={{
          ...progress,
          status: "failed",
          model_request: {
            state: "failed",
            category: "tls_timeout",
            source: "client",
            request_id: "tls",
            attempt: 5,
            max_attempts: 5,
          },
        }}
        t={t}
        renderText={renderText}
      />,
    );
    expect(screen.getByRole("status")).toHaveTextContent(/TLS 握手超时.*已尝试 5 次/);
  });

  it("distinguishes the cumulative retry budget from a gateway reset time", () => {
    render(
      <TurnProgress
        progress={{
          ...progress,
          status: "failed",
          model_request: {
            state: "failed",
            category: "rate_limit",
            source: "gateway",
            http_status: 429,
            request_id: "req-global",
            retry_budget_seconds: 90,
          },
        }}
        t={t}
        renderText={renderText}
      />,
    );
    expect(screen.getByRole("status")).toHaveTextContent(
      "再次重试将超过累计等待上限（最多 90 秒）。请稍后手动重试，或切换模型。",
    );
    expect(screen.getByRole("status")).not.toHaveTextContent("网关要求等待");
  });

  it("gives a next step when the gateway wait exceeds the automatic retry limit", () => {
    render(
      <TurnProgress
        progress={{
          ...progress,
          status: "failed",
          model_request: {
            state: "failed",
            category: "rate_limit",
            source: "gateway",
            http_status: 429,
            request_id: "req-global",
            retry_after_seconds: 67,
            retry_wait_limit_seconds: 60,
          },
        }}
        t={t}
        renderText={renderText}
      />,
    );
    expect(screen.getByRole("status")).toHaveTextContent(
      "网关要求等待 67 秒，超过自动重试上限（60 秒）。请等待后手动重试，或切换模型。",
    );
  });

  it("localizes the retry budget recovery step in English", () => {
    render(
      <TurnProgress
        progress={{
          ...progress,
          status: "failed",
          model_request: {
            state: "failed",
            category: "rate_limit",
            source: "gateway",
            http_status: 429,
            request_id: "req-global-en",
            retry_budget_seconds: 90,
          },
        }}
        t={tEnglish}
        renderText={renderText}
      />,
    );
    expect(screen.getByRole("status")).toHaveTextContent(
      "Another retry would exceed the total wait limit (90s). Retry manually later or switch models.",
    );
  });

  it("reports a client idle timeout while the runtime reconnects after HTTP 200", () => {
    render(
      <TurnProgress
        progress={{
          ...progress,
          status: "running",
          model_request: {
            state: "retrying",
            category: "timeout",
            source: "client",
            code: "model_idle_timeout",
            http_status: 200,
            request_id: "idle",
            attempt: 1,
            max_attempts: 5,
          },
        }}
        t={t}
        renderText={renderText}
      />,
    );
    expect(screen.getByText(/客户端等待模型继续输出超时/)).toHaveTextContent("正在重试（第 1/5 次）");
    expect(screen.queryByText(/AI Gateway/)).toBeNull();
  });

  it("omits non-error HTTP status codes like 200 in user-facing failure feedback", () => {
    render(
      <TurnProgress
        progress={{
          ...progress,
          status: "failed",
          model_request: {
            state: "failed",
            category: "stream_interrupted",
            source: "gateway",
            http_status: 200,
            request_id: "req-200",
          },
        }}
        t={t}
        renderText={renderText}
      />,
    );
    expect(screen.getByRole("status").textContent).toBe("请求失败 · AI Gateway · 响应流中断");
  });
  it("explains why a retry failed when it differs from why it was scheduled", () => {
    const retry = {
      request_id: "request",
      category: "rate_limit",
      source: "upstream",
      http_status: 429,
      attempt: 2,
      max_attempts: 5,
      wait_ms: 1000,
      outcome: "failed" as const,
    };
    render(
      <ModelRetryHistory
        retries={[
          { ...retry, failure: { category: "stream_interrupted", source: "gateway", http_status: 200 } },
          { ...retry, request_id: "same", failure: { category: "rate_limit", source: "upstream", http_status: 429 } },
          { ...retry, request_id: "legacy" },
        ]}
        t={t}
      />,
    );
    expect(screen.getAllByRole("listitem").map((item) => item.textContent)).toEqual([
      "推理上游限流 (429) · 第 2/5 次尝试失败：AI Gateway · 响应流中断",
      "推理上游限流 (429) · 第 2/5 次尝试失败",
      "推理上游限流 (429) · 第 2/5 次尝试失败",
    ]);
  });
  it.each([
    ["gateway", "capacity_exceeded", "zh", "请求失败 · AI Gateway · 模型容量已满 (429)"],
    ["gateway", "queue_full", "zh", "请求失败 · AI Gateway · 请求队列已满 (429)"],
    ["gateway", "user_g_rate_limit_exceeded", "zh", "请求失败 · AI Gateway · 账号全局速率超限 (429)"],
    ["gateway", "user_rate_limit_exceeded", "zh", "请求失败 · AI Gateway · 当前模型速率超限 (429)"],
    ["gateway", "token_plan_quota_exceeded", "zh", "请求失败 · AI Gateway · Token Plan 额度已用尽 (429)"],
    ["upstream", "rate_limit_exceeded", "zh", "请求失败 · 推理上游限流 (429)"],
    ["unknown", "", "zh", "请求失败 · 限流来源未确认 (429)"],
    ["gateway", "capacity_exceeded", "en", "Request failed · AI Gateway · Model capacity exceeded (429)"],
    ["gateway", "queue_full", "en", "Request failed · AI Gateway · Request queue full (429)"],
    ["gateway", "user_g_rate_limit_exceeded", "en", "Request failed · AI Gateway · Account global rate limit (429)"],
    ["gateway", "user_rate_limit_exceeded", "en", "Request failed · AI Gateway · Model rate limit (429)"],
    ["gateway", "token_plan_quota_exceeded", "en", "Request failed · AI Gateway · Token Plan quota exhausted (429)"],
    ["upstream", "rate_limit_exceeded", "en", "Request failed · Upstream inference rate limit (429)"],
  ] as const)("renders precise 429 feedback for %s/%s (%s)", (source, code, locale, expected) => {
    render(
      <TurnProgress
        progress={{
          ...progress,
          status: "failed",
          model_request: {
            state: "failed",
            category: "rate_limit",
            source,
            code: code || undefined,
            http_status: 429,
            request_id: "req-429",
          },
        }}
        t={createTranslator(locale)}
        renderText={renderText}
      />,
    );
    expect(screen.getByRole("status").textContent).toBe(expected);
  });
  it("distinguishes gateway 429 codes in retry history when failure code changes", () => {
    render(
      <ModelRetryHistory
        retries={[
          {
            request_id: "req-shift",
            category: "rate_limit",
            source: "gateway",
            code: "queue_full",
            http_status: 429,
            attempt: 2,
            max_attempts: 5,
            wait_ms: 1000,
            outcome: "failed",
            failure: {
              category: "rate_limit",
              source: "gateway",
              code: "token_plan_quota_exceeded",
              http_status: 429,
            },
          },
        ]}
        t={t}
      />,
    );
    expect(screen.getByRole("listitem").textContent).toBe(
      "AI Gateway · 请求队列已满 (429) · 第 2/5 次尝试失败：AI Gateway · Token Plan 额度已用尽 (429)",
    );
  });
  it.each([
    ["unsupported_encrypted_reasoning_input", "zh", "加密推理历史", "gateway-id", "gateway-id"],
    ["unsupported_web_search_history", "en", "web search history", undefined, "local-id"],
    ["auto_routing_too_many_tools", "zh", "超出自动路由上限", "gateway-id", "gateway-id"],
  ] as const)(
    "shows %s feedback and its request ID outside the collapsed process",
    (code, locale, message, gatewayId, requestId) => {
      render(
        <TurnProgress
          progress={{
            ...progress,
            status: "failed",
            model_request: {
              state: "failed",
              category: "rejected",
              source: "model",
              code,
              http_status: 400,
              request_id: "local-id",
              gateway_request_id: gatewayId,
            },
          }}
          t={createTranslator(locale)}
          renderText={renderText}
        />,
      );
      expect(screen.getByRole("status")).toHaveTextContent(message);
      expect(screen.getByRole("status")).toHaveTextContent(requestId);
    },
  );
  it("does not mount an empty process for a completed text-only answer", () => {
    render(
      <TurnProgress
        progress={{ ...progress, status: "succeeded", items: [] }}
        t={t}
        renderText={renderText}
        answer={<p>回答</p>}
      />,
    );
    expect(screen.queryByRole("button")).toBeNull();
  });
  it.each(["/workspace/project", String.raw`C:\Users\Alice\My Project`])(
    "lists commands separately and preserves the selected command directory %s",
    async (cwd) => {
      const user = userEvent.setup();
      const items: Progress["items"] = [
        {
          id: "one",
          kind: "tool",
          tool: {
            name: "Run shell command",
            actions: ["execute"],
            status: "completed",
            command: "cat README.md",
            output: "first output",
            cwd,
            exit_code: 0,
            duration_ms: 100,
          },
        },
        {
          id: "two",
          kind: "tool",
          tool: {
            name: "Run shell command",
            actions: ["execute"],
            status: "completed",
            command: "rg missing",
            output: "second output",
            exit_code: 1,
          },
        },
      ];
      render(<TurnProgress progress={{ ...progress, items }} t={t} renderText={renderText} />);
      const list = screen.getByRole("list", { name: "工具调用" });
      expect(within(list).getAllByRole("listitem")).toHaveLength(2);
      expect(screen.getByText("工具进度 2/2")).toBeVisible();
      expect(screen.getByText("1 个未成功")).toBeVisible();
      expect(within(list).getByText("失败")).toBeTruthy();
      expect(within(list).queryByText("已完成")).not.toBeInTheDocument();
      expect(screen.getByText("100 ms")).toBeVisible();
      expect(screen.queryByText("cat README.md")).not.toBeInTheDocument();
      expect(screen.queryByText("rg missing")).not.toBeInTheDocument();
      expect(screen.queryByText("first output")).toBeNull();
      expect(screen.queryByText(/工作目录/)).toBeNull();
      const first = within(list).getByRole("button", { name: /第 1 步：运行命令/ });
      first.focus();
      await user.keyboard("{Enter}");
      expect(first.getAttribute("aria-expanded")).toBe("true");
      expect(screen.getByText("cat README.md")).toBeVisible();
      expect(screen.getByText("first output")).toBeTruthy();
      expect(screen.queryByText("second output")).toBeNull();
      expect(screen.getByText(`工作目录：${cwd}`)).toBeTruthy();
      expect(screen.getByText("退出码：0")).toBeTruthy();
      await user.click(first);
      expect(screen.queryByText("first output")).toBeNull();
    },
  );
  it("preserves manual process collapse and lets users expand history after completion", async () => {
    const user = userEvent.setup();
    const { rerender } = render(
      <TurnProgress progress={progress} t={t} renderText={renderText} answer={<p>最终答案</p>} />,
    );
    await user.click(screen.getByRole("button", { name: /正在处理/ }));
    expect(screen.queryByText("正在检查文件")).toBeNull();
    expect(screen.getByText("最终答案")).toBeTruthy();
    rerender(
      <TurnProgress
        progress={{ ...progress, status: "succeeded" }}
        t={t}
        renderText={renderText}
        answer={<p>最终答案</p>}
      />,
    );
    expect(screen.queryByText("正在检查文件")).toBeNull();
    await user.click(screen.getByRole("button", { name: /回复用时/ }));
    expect(screen.queryByText("正在检查文件")).toBeNull();
    expect(screen.getByText("Detailed reasoning")).toBeTruthy();
    expect(screen.getByRole("button", { name: /第 1 步/ })).toBeTruthy();
    await user.click(screen.getByRole("button", { name: /展开全部过程/ }));
    expect(screen.getByText("正在检查文件")).toBeVisible();
  });
  it("numbers all commands in the turn after expanding history, even when explanations split groups", async () => {
    const user = userEvent.setup();
    const first: Progress["items"][number] = {
      id: "a",
      kind: "tool",
      tool: { name: "Shell", actions: ["execute"], status: "completed", command: "pwd" },
    };
    const last: Progress["items"][number] = {
      id: "b",
      kind: "tool",
      tool: { name: "Shell", actions: ["read"], status: "completed", command: "cat README.md" },
    };
    const explanation: Progress["items"][number] = { id: "text", kind: "commentary", text: "Check files next." };
    const { rerender } = render(
      <TurnProgress progress={{ ...progress, items: [first, explanation, last] }} t={t} renderText={renderText} />,
    );
    await user.click(screen.getByRole("button", { name: /展开全部过程/ }));
    expect(screen.getByRole("button", { name: /第 1 步：运行命令/ })).toBeTruthy();
    expect(screen.getByRole("button", { name: /第 2 步：读取文件/ })).toBeTruthy();
    // The last group's items keep their identity, so its memo must also track the number offset.
    const inserted: Progress["items"][number] = {
      id: "inserted",
      kind: "tool",
      tool: { name: "Shell", actions: ["execute"], status: "completed", command: "ls" },
    };
    rerender(
      <TurnProgress
        progress={{ ...progress, revision: 2, items: [first, inserted, explanation, last] }}
        t={t}
        renderText={renderText}
      />,
    );
    expect(screen.getByRole("button", { name: /第 2 步：运行命令/ })).toBeTruthy();
    expect(screen.getByRole("button", { name: /第 3 步：读取文件/ })).toBeTruthy();
    expect(screen.getAllByRole("list", { name: "工具调用" })[1].getAttribute("start")).toBe("3");
  });
  it("keeps running controls outside the disclosure and removes them at completion", async () => {
    const user = userEvent.setup();
    const controls = <button type="button">Stop this turn</button>;
    const { rerender } = render(
      <TurnProgress progress={progress} t={t} renderText={renderText} headerControls={controls} />,
    );
    await user.click(screen.getByRole("button", { name: /正在处理/ }));
    expect(screen.getByRole("button", { name: "Stop this turn" })).toBeVisible();
    rerender(
      <TurnProgress
        progress={{ ...progress, status: "succeeded" }}
        t={t}
        renderText={renderText}
        headerControls={controls}
      />,
    );
    expect(screen.queryByRole("button", { name: "Stop this turn" })).toBeNull();
  });
  it("places context controls beside the time without nesting interactive buttons", async () => {
    const user = userEvent.setup();
    render(
      <TurnProgress
        progress={progress}
        t={t}
        renderText={renderText}
        headerControls={<button type="button">Context usage</button>}
      />,
    );
    const context = screen.getByRole("button", { name: "Context usage" });
    expect(context.parentElement?.closest("button")).toBeNull();
    await user.click(context);
    expect(screen.queryByText("正在检查文件")).toBeNull();
    await user.click(screen.getByRole("button", { name: /展开全部过程/ }));
    expect(screen.getByText("正在检查文件")).toBeVisible();
    await user.click(screen.getByRole("button", { name: /正在处理/ }));
    expect(context).toBeVisible();
  });
  it("loads finished turns collapsed and preserves a manual reopen across updates", async () => {
    const user = userEvent.setup();
    const completed = { ...progress, status: "succeeded" };
    const { rerender } = render(<TurnProgress progress={completed} t={t} renderText={renderText} />);
    expect(screen.queryByText("正在检查文件")).toBeNull();
    await user.click(screen.getByRole("button", { name: /回复用时/ }));
    rerender(<TurnProgress progress={{ ...completed, revision: 2 }} t={t} renderText={renderText} />);
    expect(screen.queryByText("正在检查文件")).toBeNull();
    expect(screen.getByText("Detailed reasoning")).toBeVisible();
  });
});

it("keeps the video clock running without restoring completed runtime stop controls", () => {
  vi.useFakeTimers();
  const origin = new Date("2026-09-30T02:44:00Z");
  vi.setSystemTime(new Date(origin.getTime() + 10000));
  const completed = {
    ...progress,
    status: "succeeded",
    started_at: origin.toISOString(),
    ended_at: new Date(origin.getTime() + 9000).toISOString(),
  };
  const video = {
    content: "",
    metadata: {
      video_generation: { state: "generating", started_at: new Date(origin.getTime() + 6000).toISOString() },
    },
  };
  try {
    const view = render(
      <TurnProgress
        progress={completed}
        videoMessages={[video]}
        t={t}
        renderText={renderText}
        controls={<button>停止</button>}
      />,
    );
    expect(screen.getByRole("button", { name: /正在生成视频.*10s/ })).toBeTruthy();
    act(() => vi.advanceTimersByTime(60000));
    expect(screen.getByRole("button", { name: /正在生成视频.*1m 10s/ })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "停止" })).toBeNull();
    view.rerender(
      <TurnProgress
        progress={completed}
        videoMessages={[
          {
            ...video,
            metadata: {
              video_generation: {
                ...video.metadata.video_generation,
                state: "completed",
                ended_at: new Date(origin.getTime() + 70000).toISOString(),
              },
            },
          },
        ]}
        t={t}
        renderText={renderText}
      />,
    );
    act(() => vi.advanceTimersByTime(60000));
    expect(screen.getByRole("button", { name: /总用时.*1m 10s/ })).toBeTruthy();
    view.unmount();
  } finally {
    vi.useRealTimers();
  }
});
