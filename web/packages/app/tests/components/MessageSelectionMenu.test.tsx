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

vi.mock("@/shared/lib/clipboard", () => ({ writeTextToClipboard: vi.fn(async () => true) }));

const t = createTranslator("en");

function Harness({ onQuote }: { onQuote?: (selection: MessageSelection) => boolean }) {
  const listRef = useRef<HTMLElement | null>(null);
  const menuRef = useRef<HTMLDivElement | null>(null);
  const { menu, close } = useMessageSelectionMenu(listRef, menuRef);
  return (
    <section ref={listRef} data-testid="list">
      <div data-message-id="m1">
        <div className="message-content">
          <p>alpha beta</p>
        </div>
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
function stubGeometry(): () => void {
  const anchor = { top: 200, left: 120, width: 80, height: 16, right: 200, bottom: 216, x: 120, y: 200 };
  const box = { top: 0, left: 0, width: 800, height: 600, right: 800, bottom: 600, x: 0, y: 0 };
  const originalRange = Range.prototype.getBoundingClientRect;
  const originalElement = Element.prototype.getBoundingClientRect;
  const originalClientHeight = Object.getOwnPropertyDescriptor(Element.prototype, "clientHeight");
  const originalClientWidth = Object.getOwnPropertyDescriptor(Element.prototype, "clientWidth");
  Range.prototype.getBoundingClientRect = () => ({ ...anchor, toJSON: () => anchor }) as DOMRect;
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
  const originalRaf = window.requestAnimationFrame;

  beforeEach(() => {
    vi.mocked(writeTextToClipboard).mockResolvedValue(true);
    window.getSelection()?.removeAllRanges();
    restoreGeometry = stubGeometry();
    // The menu reads the selection on the next frame; run it synchronously.
    window.requestAnimationFrame = (callback: FrameRequestCallback) => {
      callback(0);
      return 1;
    };
  });

  afterEach(() => {
    restoreGeometry();
    window.requestAnimationFrame = originalRaf;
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
    expect(menu.style.transform).toBe("translate(160px, 192px)");
    expect(menu.style.position).toBe("");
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
    expect(menu.style.transform).toBe("translate(160px, 392px)");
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

  it("quotes the selected text and closes", async () => {
    const onQuote = vi.fn(() => true);
    render(<Harness onQuote={onQuote} />);
    selectText(screen.getByText("alpha beta"));
    fireEvent.pointerUp(document);

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /^quote$/i }));
    });

    expect(onQuote).toHaveBeenCalledWith(expect.objectContaining({ text: "alpha beta", messageID: "m1" }));
    expect(screen.queryByRole("group", { name: /selection actions/i })).toBeNull();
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

  it("copies plain text and shows the copied state", async () => {
    render(<Harness onQuote={() => true} />);
    selectText(screen.getByText("alpha beta"));
    fireEvent.pointerUp(document);

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /^copy$/i }));
    });

    expect(writeTextToClipboard).toHaveBeenCalledWith("alpha beta");
    await waitFor(() => expect(screen.getByRole("button", { name: /copied/i })).toBeTruthy());
  });

  it("reports a failed quote without closing", async () => {
    render(<Harness onQuote={() => false} />);
    selectText(screen.getByText("alpha beta"));
    fireEvent.pointerUp(document);

    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /^quote$/i }));
    });

    expect(screen.getByRole("status")).toBeTruthy();
    expect(screen.getByRole("group", { name: /selection actions/i })).toBeTruthy();
  });
});
