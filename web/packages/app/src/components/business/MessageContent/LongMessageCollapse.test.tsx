import { useRef } from "react";
import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { createTranslator } from "@/shared/i18n";
import { useMessageListAutoScroll } from "@/hooks/workspace/useMessageListAutoScroll";
import { sourceSelection } from "@/models/messageSelection";
import { MESSAGE_LIST_NAVIGATE_EVENT } from "@/shared/constants/workspace";
import { MessageContent } from "./MessageContent";
import styles from "./MessageContent.module.css";

const t = createTranslator("zh");
const summary = [
  "第②项执行时停止。各项结果：",
  "① B-Planner（task-16）：已完成",
  "② B-Developer（task-17）：已取消",
  "③ B-QA（task-18）：未执行",
  "④ B-Reviewer（task-19）：未执行",
  "工作区现状：/private/tmp/scion-B32-r5f29kfz/PLAN_B32.md",
  "待验证项：task-5",
].join("\n");

function mockHeight(height: number) {
  vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockImplementation(function (this: HTMLElement) {
    return this.matches(".message-content") ? height : 0;
  });
}

afterEach(() => vi.restoreAllMocks());

function Transcript() {
  const messageListRef = useRef<HTMLDivElement>(null);
  useMessageListAutoScroll({ active: true, conversationId: "room", messageListRef, visibleMessagesKey: "1" });
  return (
    <div ref={messageListRef} role="log">
      <MessageContent collapsible content={summary} t={t} />
    </div>
  );
}

describe("chat reading and folding", () => {
  it("anchors the preview on expansion and the button on collapse", async () => {
    mockHeight(1000);
    const user = userEvent.setup();
    render(<Transcript />);
    const list = screen.getByRole("log");
    const toggle = screen.getByRole("button", { name: "展开" });
    vi.spyOn(toggle, "getBoundingClientRect").mockImplementation(() => {
      const top = toggle.getAttribute("aria-expanded") === "true" ? 1200 : 400;
      return new DOMRect(0, top - list.scrollTop, 90, 28);
    });
    const settle = () =>
      act(() => new Promise<void>((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))));
    await settle();
    list.scrollTop = 200;
    await user.click(toggle);
    await settle();
    expect(list.scrollTop).toBe(200);
    list.scrollTop = 1000;
    await user.click(toggle);
    await settle();
    expect(list.scrollTop).toBe(200);
  });

  it.each(["messages", "thread-panel-body"])("reveals a focused link after expanding in .%s", async (listClass) => {
    mockHeight(2400);
    const user = userEvent.setup();
    const { container } = render(
      <div className={listClass}>
        <MessageContent collapsible content="[Details](https://example.com)" t={t} />
      </div>,
    );
    const list = container.firstElementChild!;
    const navigate = vi.fn();
    list.addEventListener(MESSAGE_LIST_NAVIGATE_EVENT, navigate);
    vi.spyOn(list, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 50, 300, 400));
    const link = screen.getByRole("link", { name: "Details" });
    vi.spyOn(link, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 500, 40, 24));
    const scroll = vi.spyOn(link, "scrollIntoView");
    await user.tab();
    expect(link).toHaveFocus();
    expect(screen.getByRole("button", { name: "收起" })).toHaveAttribute("aria-expanded", "true");
    expect(navigate).toHaveBeenCalledOnce();
    expect(scroll).toHaveBeenCalledWith({ block: "nearest" });
  });

  it("preserves the original text and selection across keyboard expansion and collapse", async () => {
    mockHeight(425);
    const user = userEvent.setup();
    const { container } = render(<MessageContent agentReport collapsible content={summary} t={t} />);
    const body = container.querySelector<HTMLElement>(".message-content")!;
    const lines = body.querySelectorAll("[data-report-line]");
    expect(lines).toHaveLength(7);
    expect(Array.from(body.querySelectorAll("." + styles.marker), (e) => e.textContent)).toEqual([
      "① ",
      "② ",
      "③ ",
      "④ ",
    ]);
    expect(body.querySelectorAll("." + styles.numberedLine)).toHaveLength(4);
    expect(body.textContent).toEqual(summary);
    const expand = screen.getByRole("button", { name: "展开" });
    const viewport = document.getElementById(expand.getAttribute("aria-controls")!)!;
    expect(viewport).toContainElement(body);
    expect(viewport.style.maxHeight).not.toBe("");
    expand.focus();
    await user.keyboard("{Enter}");
    expect(expand).toHaveAttribute("aria-expanded", "true");
    expect(viewport.style.maxHeight).toBe("");
    const range = document.createRange();
    range.selectNodeContents(body);
    expect(sourceSelection(range)).toBe(summary);
    await user.keyboard(" ");
    expect(expand).toHaveFocus();
    expect(expand).toHaveAttribute("aria-expanded", "false");
    expect(container.querySelector(".message-content")).toBe(body);
    expect(sourceSelection(range)).toBe(summary);
  });

  it("does not fold short text, images or direct answers that did not opt in", () => {
    mockHeight(385);
    const { rerender } = render(<MessageContent agentFormatting content={summary} t={t} />);
    expect(screen.queryByRole("button", { name: "展开" })).toBeNull();
    rerender(<MessageContent collapsible content={'<img src="file.png" alt="图片">'} t={t} />);
    expect(screen.getByRole("img")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "展开" })).toBeNull();
    mockHeight(60);
    rerender(<MessageContent collapsible content="已收到。" t={t} />);
    expect(screen.queryByRole("button", { name: "展开" })).toBeNull();
  });

  it("shows the live answer until completion and reopens with the same Markdown", async () => {
    mockHeight(365);
    const content = "## 结果\n\n" + summary + "\n\n```txt\n┌──┐\n│  │\n└──┘\n```";
    const running = {
      metadata: {
        csgclaw: {
          turn_progress: { id: "reply", revision: 1, status: "running", started_at: "2026-11-26T08:00:00Z", items: [] },
        },
      },
    };
    const answer = (streaming: boolean) => (
      <MessageContent
        agentReport
        collapsible
        showTurnProgress={false}
        message={streaming ? running : undefined}
        content={content}
        t={t}
      />
    );
    const { container, rerender, unmount } = render(answer(true));
    expect(container.querySelector("[data-streaming-text]")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "展开" })).toBeNull();
    rerender(answer(false));
    const body = container.querySelector<HTMLElement>(".message-content")!;
    expect(within(body).getByRole("heading", { name: "结果" })).toBeVisible();
    expect(screen.getByRole("button", { name: "展开" })).toBeVisible();
    const html = body.innerHTML;
    unmount();
    expect(render(answer(false)).container.querySelector(".message-content")?.innerHTML).toBe(html);
  });
});
