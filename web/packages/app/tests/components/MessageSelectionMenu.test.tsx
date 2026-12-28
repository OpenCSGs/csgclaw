import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useRef } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createTranslator } from "@/shared/i18n";
import { writeTextToClipboard } from "@/shared/lib/clipboard";
import {
  MessageSelectionMenu,
  useMessageSelectionMenu,
} from "@/components/business/ConversationPane/MessageSelectionMenu";
import type { MessageSelection } from "@/components/business/ConversationPane/MessageSelectionMenu";
import { MessageContent } from "@/components/business/MessageContent";

vi.mock("@/shared/lib/clipboard", () => ({ writeTextToClipboard: vi.fn(async () => true) }));

const t = createTranslator("en");

function Harness({
  onQuote,
  repeated,
  longMessage,
  report,
}: {
  onQuote?: (selection: MessageSelection) => void;
  repeated?: boolean;
  longMessage?: boolean;
  report?: string;
}) {
  const listRef = useRef<HTMLElement | null>(null);
  const menuRef = useRef<HTMLDivElement | null>(null);
  const { menu, close } = useMessageSelectionMenu(listRef, menuRef);
  return (
    <section ref={listRef} data-testid="list">
      <div data-message-id="m1" data-message-author="Manager" data-message-time="22:02">
        {longMessage || report ? (
          <MessageContent
            agentReport={Boolean(report)}
            content={report ?? "alpha beta\n\ndelta epsilon"}
            enableLongMessageCollapse
            longMessageExpanded
            onLongMessageExpandedChange={() => undefined}
            t={t}
          />
        ) : (
          <div className="message-content">
            <p>alpha beta</p>
            {repeated ? <p>alpha beta</p> : null}
          </div>
        )}
      </div>
      <div data-message-id="m2">
        <div className="message-content">
          <p>gamma</p>
        </div>
      </div>
      <MessageSelectionMenu menu={menu} menuRef={menuRef} onQuote={onQuote} onDismiss={close} t={t} />
    </section>
  );
}

/** jsdom has no layout, so both the range and its container need a size. */
function stubGeometry(target: { top: number; left: number; width: number; height: number }): () => void {
  const rect = () => ({
    ...target,
    right: target.left + target.width,
    bottom: target.top + target.height,
    x: target.left,
    y: target.top,
  });
  const box = { top: 0, left: 0, width: 800, height: 600, right: 800, bottom: 600, x: 0, y: 0 };
  const originalRange = Range.prototype.getBoundingClientRect;
  const originalElement = Element.prototype.getBoundingClientRect;
  const originalClientHeight = Object.getOwnPropertyDescriptor(Element.prototype, "clientHeight");
  const originalClientWidth = Object.getOwnPropertyDescriptor(Element.prototype, "clientWidth");
  Range.prototype.getBoundingClientRect = () => ({ ...rect(), toJSON: rect }) as DOMRect;
  Element.prototype.getBoundingClientRect = () => ({ ...box, toJSON: () => box }) as DOMRect;
  Object.defineProperty(Element.prototype, "clientHeight", { configurable: true, get: () => 600 });
  Object.defineProperty(Element.prototype, "clientWidth", { configurable: true, get: () => 800 });
  return () => {
    Range.prototype.getBoundingClientRect = originalRange;
    Element.prototype.getBoundingClientRect = originalElement;
    if (originalClientHeight) Object.defineProperty(Element.prototype, "clientHeight", originalClientHeight);
    if (originalClientWidth) Object.defineProperty(Element.prototype, "clientWidth", originalClientWidth);
  };
}

function selectText(element: Element): void {
  const node = element.firstChild as Text;
  const range = document.createRange();
  range.setStart(node, 0);
  range.setEnd(node, node.textContent!.length);
  const selection = window.getSelection()!;
  selection.removeAllRanges();
  selection.addRange(range);
}

describe("MessageSelectionMenu", () => {
  let restoreGeometry: () => void = () => undefined;
  const anchor = { top: 200, left: 120, width: 80, height: 16 };
  const originalRaf = window.requestAnimationFrame;

  beforeEach(() => {
    vi.mocked(writeTextToClipboard).mockResolvedValue(true);
    window.getSelection()?.removeAllRanges();
    anchor.top = 200;
    anchor.left = 120;
    restoreGeometry = stubGeometry(anchor);
    // The menu reads the selection on the next frame; run it synchronously.
    window.requestAnimationFrame = (callback: FrameRequestCallback) => {
      callback(0);
      return 1;
    };
  });

  afterEach(() => {
    restoreGeometry();
    window.requestAnimationFrame = originalRaf;
    vi.useRealTimers();
    vi.clearAllMocks();
  });

  it("opens for a selection inside one message", () => {
    render(<Harness onQuote={() => true} />);
    selectText(screen.getByText("alpha beta"));

    fireEvent.pointerUp(document);

    const menu = screen.getByRole("group", { name: /selection actions/i });
    expect(menu).toBeTruthy();
    expect(screen.getByRole("button", { name: /^quote$/i })).toBeTruthy();
    expect(screen.getByRole("button", { name: /^copy$/i })).toBeTruthy();
    // Placed in the list's content coordinate space, not with fixed positioning.
    expect(menu.style.transform).toBe("translate(200px, 192px)");
    expect(menu.style.position).toBe("");
  });

  it("preserves the selected text when opening the menu on an expanded long message", () => {
    const height = vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockReturnValue(480);
    try {
      render(<Harness longMessage onQuote={() => true} />);
      expect(screen.getByRole("button", { expanded: true })).toBeTruthy();
      const paragraph = screen.getByText("alpha beta");
      fireEvent.pointerDown(paragraph);
      selectText(paragraph);
      fireEvent.pointerUp(paragraph);
      fireEvent(document, new Event("selectionchange"));

      expect(window.getSelection()?.toString()).toBe("alpha beta");
      expect(screen.getByRole("button", { name: /^quote$/i })).toBeTruthy();
      expect(screen.getByRole("button", { name: /^copy$/i })).toBeTruthy();
    } finally {
      height.mockRestore();
    }
  });

  it("keeps the menu in place while the list scrolls", () => {
    render(<Harness onQuote={() => true} />);
    selectText(screen.getByText("alpha beta"));
    fireEvent.pointerUp(document);
    const menu = screen.getByRole("group", { name: /selection actions/i });

    const list = screen.getByTestId("list");
    list.scrollTop = 200;
    fireEvent.scroll(list);

    // Same viewport rect, 200px further into the content space.
    expect(menu.style.transform).toBe("translate(200px, 392px)");
  });

  it("repositions when the same phrase is selected at another spot", () => {
    render(<Harness onQuote={() => true} repeated />);
    const [first, second] = screen.getAllByText("alpha beta");
    selectText(first);
    fireEvent.pointerUp(document);
    const menu = screen.getByRole("group", { name: /selection actions/i });
    expect(menu.style.transform).toBe("translate(200px, 192px)");

    // Identical text in the same message: the state object cannot change, so
    // only an explicit re-measure can move the open menu.
    anchor.top = 400;
    selectText(second);
    fireEvent.pointerUp(document);

    expect(screen.getByRole("group", { name: /selection actions/i })).toBe(menu);
    expect(menu.style.transform).toBe("translate(200px, 392px)");
  });

  it("closes on Escape and does not reopen on the following keyup", () => {
    render(<Harness onQuote={() => true} />);
    selectText(screen.getByText("alpha beta"));
    fireEvent.pointerUp(document);
    expect(screen.queryByRole("group", { name: /selection actions/i })).toBeTruthy();

    fireEvent.keyDown(document, { key: "Escape" });
    fireEvent.keyUp(document, { key: "Escape" });

    expect(screen.queryByRole("group", { name: /selection actions/i })).toBeNull();
  });

  it("closes when the user presses outside the menu", () => {
    render(<Harness onQuote={() => true} />);
    selectText(screen.getByText("alpha beta"));
    fireEvent.pointerUp(document);

    fireEvent.pointerDown(document.body);

    expect(screen.queryByRole("group", { name: /selection actions/i })).toBeNull();
  });

  it("stays closed when the click that dismissed the menu lands outside the list", () => {
    render(<Harness onQuote={() => true} />);
    selectText(screen.getByText("alpha beta"));
    fireEvent.pointerUp(document);
    expect(screen.queryByRole("group", { name: /selection actions/i })).toBeTruthy();

    // The browser keeps the Selection alive when the click lands on an
    // unfocusable area, so re-reading on release would reopen the menu right
    // behind the click that just closed it.
    fireEvent.pointerDown(document.body);
    fireEvent.pointerUp(document.body);

    expect(screen.queryByRole("group", { name: /selection actions/i })).toBeNull();
  });

  it("Escape closes the menu and a later click on blank space does not reopen it", () => {
    render(<Harness onQuote={() => true} />);
    selectText(screen.getByText("alpha beta"));
    fireEvent.pointerUp(document);
    expect(screen.queryByRole("group", { name: /selection actions/i })).toBeTruthy();

    // Escape drops the anchored range, but the browser keeps the Selection on
    // screen; the release of a later click must not read it back in.
    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.queryByRole("group", { name: /selection actions/i })).toBeNull();

    fireEvent.pointerDown(document.body);
    fireEvent.pointerUp(document.body);

    expect(screen.queryByRole("group", { name: /selection actions/i })).toBeNull();
  });

  it("does not reopen after scrolling the selection out and clicking outside", () => {
    render(<Harness onQuote={() => true} />);
    selectText(screen.getByText("alpha beta"));
    fireEvent.pointerUp(document);
    const list = screen.getByTestId("list");

    // Scrolling the anchored sentence out of the list closes the menu through
    // the same path as Escape.
    anchor.top = -800;
    list.scrollTop = 1000;
    fireEvent.scroll(list);
    expect(screen.queryByRole("group", { name: /selection actions/i })).toBeNull();

    fireEvent.pointerDown(document.body);
    fireEvent.pointerUp(document.body);

    expect(screen.queryByRole("group", { name: /selection actions/i })).toBeNull();
  });

  it("opens for a new selection after the menu was dismissed", () => {
    render(<Harness onQuote={() => true} />);
    selectText(screen.getByText("alpha beta"));
    fireEvent.pointerUp(document);

    // A press inside the list may start a new selection, so it still reads.
    const gamma = screen.getByText("gamma");
    fireEvent.pointerDown(gamma);
    selectText(gamma);
    fireEvent.pointerUp(gamma);

    expect(screen.getByRole("group", { name: /selection actions/i })).toBeTruthy();
  });

  it("does not pop the menu when a cancelled press leaves the selection unchanged", () => {
    render(<Harness onQuote={() => true} />);
    const alpha = screen.getByText("alpha beta");
    // The drag got as far as selecting something before scrolling took over.
    selectText(alpha);
    fireEvent(document, new Event("selectionchange"));

    fireEvent.pointerDown(alpha);
    fireEvent.pointerCancel(document);
    // The browser still reports the half-finished selection after the interrupt.
    fireEvent(document, new Event("selectionchange"));

    // Scrolling interrupted the drag: that selection is the same reading we
    // already declined, so the cancelled gesture must not pop the menu over a
    // list the user is scrolling.
    expect(screen.queryByRole("group", { name: /selection actions/i })).toBeNull();
  });

  it("still opens for a new selection made after a cancelled drag", () => {
    render(<Harness onQuote={() => true} />);
    const alpha = screen.getByText("alpha beta");
    selectText(alpha);
    fireEvent(document, new Event("selectionchange"));
    fireEvent.pointerDown(alpha);
    fireEvent.pointerCancel(document);

    // Suppressing the interrupted reading must not be sticky: a selection the
    // user makes afterwards is a new request for the menu.
    const gamma = screen.getByText("gamma");
    selectText(gamma);
    fireEvent(document, new Event("selectionchange"));

    expect(screen.getByRole("group", { name: /selection actions/i })).toBeTruthy();
  });

  it("drops a selection read that was already queued when it closed", () => {
    const queued: FrameRequestCallback[] = [];
    const originalCancel = window.cancelAnimationFrame;
    window.requestAnimationFrame = (callback: FrameRequestCallback) => {
      queued.push(callback);
      return queued.length;
    };
    window.cancelAnimationFrame = (handle: number) => {
      queued[handle - 1] = () => undefined;
    };

    try {
      render(<Harness onQuote={() => true} />);
      selectText(screen.getByText("alpha beta"));
      // The read is queued for the next frame and has not run yet.
      fireEvent.pointerUp(document);
      fireEvent.keyDown(document, { key: "Escape" });

      act(() => queued.splice(0).forEach((callback) => callback(0)));

      // Closing has to cancel the queue, or the pending read reopens the menu.
      expect(screen.queryByRole("group", { name: /selection actions/i })).toBeNull();
    } finally {
      window.cancelAnimationFrame = originalCancel;
    }
  });

  it("closes when streaming replaces the selected message body", async () => {
    render(<Harness onQuote={() => true} />);
    selectText(screen.getByText("alpha beta"));
    fireEvent.pointerUp(document);
    expect(screen.queryByRole("group", { name: /selection actions/i })).toBeTruthy();

    // Streaming rewrites the message HTML, so the anchored Range goes stale.
    screen.getByText("alpha beta").textContent = "alpha beta and then some more";

    await waitFor(() => expect(screen.queryByRole("group", { name: /selection actions/i })).toBeNull());
  });

  it("closes when the selection is cleared", () => {
    render(<Harness onQuote={() => true} />);
    selectText(screen.getByText("alpha beta"));
    fireEvent.pointerUp(document);

    window.getSelection()!.removeAllRanges();
    fireEvent(document, new Event("selectionchange"));

    expect(screen.queryByRole("group", { name: /selection actions/i })).toBeNull();
  });

  it("offers only copy when the surface has no composer", () => {
    render(<Harness />);
    selectText(screen.getByText("alpha beta"));
    fireEvent.pointerUp(document);

    expect(screen.queryByRole("button", { name: /^quote$/i })).toBeNull();
    expect(screen.getByRole("button", { name: /^copy$/i })).toBeTruthy();
  });

  it("quotes the selected text, with its source, and closes", async () => {
    const onQuote = vi.fn();
    render(<Harness onQuote={onQuote} />);
    selectText(screen.getByText("alpha beta"));
    fireEvent.pointerUp(document);

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /^quote$/i }));
    });

    expect(onQuote).toHaveBeenCalledWith(
      expect.objectContaining({ text: "alpha beta", messageID: "m1", author: "Manager", time: "22:02" }),
    );
    expect(screen.queryByRole("group", { name: /selection actions/i })).toBeNull();
  });

  it("copies hosted Markdown verbatim but quotes only visible text and the original line breaks", async () => {
    const onQuote = vi.fn();
    const report = '① **计划**：[文档](https://example.org/internal)\n② <at user_id="u1">Alice</at>：task-5  \n\n';
    const { container } = render(<Harness onQuote={onQuote} report={report} />);
    const range = document.createRange();
    range.selectNodeContents(container.querySelector("[data-agent-report] .message-content")!);
    window.getSelection()!.addRange(range);
    fireEvent.pointerUp(document);

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /^copy$/i }));
    });
    expect(writeTextToClipboard).toHaveBeenCalledWith(report);
    fireEvent.click(screen.getByRole("button", { name: /^quote$/i }));
    expect(onQuote).toHaveBeenCalledWith({
      text: "① 计划：文档\n② @Alice：task-5",
      messageID: "m1",
      author: "Manager",
      time: "22:02",
    });
  });

  it("uses the same selected text for keyboard and menu copy after a link with a repeated task ID", async () => {
    const report = "前 [查看](https://example.com/task-5) task-5 已完成。";
    const { container } = render(<Harness report={report} />);
    const line = container.querySelector("[data-report-line]")!;
    const range = document.createRange();
    range.setStart(line.querySelector("span")!.firstChild!, 0);
    range.setEnd(line.lastChild!, 4);
    window.getSelection()!.addRange(range);
    fireEvent.pointerUp(document);
    const setData = vi.fn();
    fireEvent.copy(document.body, { clipboardData: { setData } });
    expect(setData).toHaveBeenCalledWith("text/plain", "task-5 已完成");
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /^copy$/i }));
    });
    expect(writeTextToClipboard).toHaveBeenCalledWith("task-5 已完成");
  });

  it("leaves native copy alone outside the hosted answer", () => {
    render(<Harness report="① A-Developer：task-5" />);
    selectText(screen.getByText("gamma"));
    const setData = vi.fn();
    expect(fireEvent.copy(document.body, { clipboardData: { setData } })).toBe(true);
    expect(setData).not.toHaveBeenCalled();
  });

  it("does not open when the selection spans two messages", () => {
    render(<Harness onQuote={() => true} />);
    const range = document.createRange();
    range.setStart(screen.getByText("alpha beta").firstChild!, 0);
    range.setEnd(screen.getByText("gamma").firstChild!, 5);
    const selection = window.getSelection()!;
    selection.removeAllRanges();
    selection.addRange(range);

    fireEvent.pointerUp(document);

    expect(screen.queryByRole("group", { name: /selection actions/i })).toBeNull();
  });

  it("keeps the new selection's menu when the previous copy timer fires", async () => {
    // Only timers: the frame callback must stay synchronous so the menu opens.
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    render(<Harness onQuote={() => {}} repeated />);
    const [first, second] = screen.getAllByText("alpha beta");

    selectText(first);
    fireEvent.pointerUp(document);
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /^copy$/i }));
    });
    expect(screen.getByRole("status")).toHaveTextContent("Copied");

    // Same words at another spot: new selection, so the old confirmation and its
    // timer belong to a menu that no longer exists.
    anchor.top = 400;
    selectText(second);
    fireEvent.pointerUp(document);

    act(() => {
      vi.advanceTimersByTime(1000);
    });

    expect(screen.getByRole("group", { name: /selection actions/i })).toBeTruthy();
    expect(screen.getByRole("status").textContent).toBe("");
  });

  it("keeps the new selection's menu while the previous copy is still pending", async () => {
    // Only timers: the frame callback must stay synchronous so the menu opens.
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    let resolveClipboard!: (value: boolean) => void;
    vi.mocked(writeTextToClipboard).mockImplementation(
      () =>
        new Promise<boolean>((resolve) => {
          resolveClipboard = resolve;
        }),
    );
    render(<Harness onQuote={() => {}} repeated />);
    const [first, second] = screen.getAllByText("alpha beta");

    selectText(first);
    fireEvent.pointerUp(document);
    fireEvent.click(screen.getByRole("button", { name: /^copy$/i }));

    // The clipboard promise has not resolved yet, so the first menu is busy.
    expect(screen.getByRole("button", { name: /^copy$/i })).toBeDisabled();

    // Swap to the other selection before the pending copy returns: the new menu
    // replaces the old one.
    anchor.top = 400;
    selectText(second);
    fireEvent.pointerUp(document);

    await act(async () => {
      resolveClipboard(true);
    });

    // The stale continuation must not announce Copied on the menu the user is on.
    expect(screen.getByRole("group", { name: /selection actions/i })).toBeTruthy();
    expect(screen.getByRole("status").textContent).toBe("");

    act(() => {
      vi.advanceTimersByTime(1000);
    });

    // Nor may a leftover timer from the old copy close the new menu.
    expect(screen.getByRole("group", { name: /selection actions/i })).toBeTruthy();
    expect(screen.getByRole("status").textContent).toBe("");
  });

  it("does not announce a failed copy on the new selection while the previous copy is pending", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    let resolveClipboard!: (value: boolean) => void;
    vi.mocked(writeTextToClipboard).mockImplementation(
      () =>
        new Promise<boolean>((resolve) => {
          resolveClipboard = resolve;
        }),
    );
    render(<Harness onQuote={() => {}} repeated />);
    const [first, second] = screen.getAllByText("alpha beta");

    selectText(first);
    fireEvent.pointerUp(document);
    fireEvent.click(screen.getByRole("button", { name: /^copy$/i }));

    anchor.top = 400;
    selectText(second);
    fireEvent.pointerUp(document);

    await act(async () => {
      resolveClipboard(false);
    });

    expect(screen.getByRole("group", { name: /selection actions/i })).toBeTruthy();
    expect(screen.getByRole("status").textContent).toBe("");
  });

  it("copies plain text and announces it without resizing the menu", async () => {
    render(<Harness onQuote={() => {}} />);
    selectText(screen.getByText("alpha beta"));
    fireEvent.pointerUp(document);

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /^copy$/i }));
    });

    expect(writeTextToClipboard).toHaveBeenCalledWith("alpha beta");
    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("Copied"));
  });

  it("reports a failed copy and stays open", async () => {
    vi.mocked(writeTextToClipboard).mockResolvedValue(false);
    render(<Harness onQuote={() => {}} />);
    selectText(screen.getByText("alpha beta"));
    fireEvent.pointerUp(document);

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /^copy$/i }));
    });

    await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent(/could not copy/i));
    expect(screen.getByRole("group", { name: /selection actions/i })).toBeTruthy();
  });
});
