import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { RefObject } from "react";
import {
  messageRowSelector,
  selectionMenuLayout,
  selectionMessageBody,
  selectionRangeText,
  selectionVisibleInContainer,
  type SelectionMenuAnchor,
} from "@/models/messageSelection";

export type MessageSelection = {
  /** Plain text of the selection, before the quote-specific cap. */
  text: string;
  messageID: string;
  /** Source author and clock time, read from the message row for the chip. */
  author: string;
  time: string;
};

export type MessageSelectionMenuState = {
  selection: MessageSelection;
};

/**
 * Owns the "quote / copy" menu: whether a selection is actionable and where the
 * menu goes. The buttons themselves are the caller's decision.
 *
 * The menu is a child of the scrolling list, positioned in the list's content
 * coordinates, so it travels with the text instead of hovering over the viewport.
 * Geometry is written straight to the element: no state, no transcript re-render.
 */
export function useMessageSelectionMenu(
  containerRef: RefObject<HTMLElement | null>,
  menuRef: RefObject<HTMLElement | null>,
): { menu: MessageSelectionMenuState | null; close: () => void } {
  const [selection, setSelection] = useState<MessageSelection | null>(null);
  const rangeRef = useRef<Range | null>(null);
  const readFrameRef = useRef(0);
  const placeFrameRef = useRef(0);
  const readPendingRef = useRef(false);
  const placePendingRef = useRef(false);
  const pointerRef = useRef(false);

  const close = useCallback(() => {
    rangeRef.current = null;
    setSelection(null);
  }, []);

  /**
   * Move the menu onto the anchored range. Returns false when the range is gone,
   * collapsed or scrolled out of the list, i.e. when there is nothing to follow.
   */
  const place = useCallback((): boolean => {
    const container = containerRef.current;
    const range = rangeRef.current;
    const menu = menuRef.current;
    // Streaming or a collapse toggle can replace the rendered HTML under us.
    if (!container || !range || !range.startContainer.isConnected) return false;
    const rect = range.getBoundingClientRect();
    if (!rect.width && !rect.height) return false;
    const box = containerBox(container);
    const anchor = { top: rect.top, left: rect.left, width: rect.width, height: rect.height };
    if (!selectionVisibleInContainer(anchor, box)) return false;
    if (!menu) return true; // not mounted yet: the layout effect places it
    const layout = selectionMenuLayout({
      anchor,
      container: box,
      menu: { width: menu.offsetWidth, height: menu.offsetHeight },
    });
    const transform = `translate(${layout.left}px, ${layout.top}px)`;
    // Writing an identical value still invalidates style, and this runs per frame.
    if (menu.style.transform !== transform) menu.style.transform = transform;
    if (menu.style.visibility !== "visible") menu.style.visibility = "visible";
    return true;
  }, [containerRef, menuRef]);

  /** Coalesce scroll/resize/mutation bursts into one measure per frame. */
  const schedulePlace = useCallback(() => {
    if (placePendingRef.current) return;
    placePendingRef.current = true;
    placeFrameRef.current = window.requestAnimationFrame(() => {
      placeFrameRef.current = 0;
      placePendingRef.current = false;
      if (!place()) close();
    });
  }, [close, place]);

  /** Read the live selection and either open the menu or drop a stale one. */
  const readSelection = useCallback(() => {
    readFrameRef.current = 0;
    readPendingRef.current = false;
    const container = containerRef.current;
    if (!container) return;
    const live = window.getSelection();
    if (!live || live.rangeCount === 0 || live.isCollapsed) {
      close();
      return;
    }
    const range = live.getRangeAt(0);
    if (!container.contains(range.commonAncestorContainer)) {
      close();
      return;
    }
    // The selection must sit inside exactly one rendered message body: a
    // selection spanning two messages has no single owner to quote from.
    const body = selectionMessageBody(range.commonAncestorContainer, container);
    const row = body?.closest<HTMLElement>(messageRowSelector) ?? null;
    const rect = range.getBoundingClientRect();
    const text = body && row ? selectionRangeText(range) : "";
    if (!row || !text || (!rect.width && !rect.height)) {
      close();
      return;
    }
    rangeRef.current = range.cloneRange();
    const next: MessageSelection = {
      text,
      messageID: row.dataset.messageId ?? "",
      author: row.dataset.messageAuthor ?? "",
      time: row.dataset.messageTime ?? "",
    };
    setSelection((current) => (sameSelection(current, next) ? current : next));
    // A repeated phrase in the same message leaves the state untouched, so the
    // layout effect will not fire: move the open menu here instead.
    place();
  }, [close, containerRef, place]);

  const scheduleRead = useCallback(() => {
    if (readPendingRef.current) return;
    readPendingRef.current = true;
    readFrameRef.current = window.requestAnimationFrame(readSelection);
  }, [readSelection]);

  // Selection tracking runs for the life of the list: the menu can only appear
  // if these listeners already exist to notice the first selection.
  useEffect(() => {
    const container = containerRef.current;
    if (!container) return undefined;

    const onPointerDown = (event: PointerEvent) => {
      // Pressing the menu must not count as "clicked elsewhere"; the browser
      // would collapse the selection and close us before the click lands.
      pointerRef.current = true;
      if (isInside(event.target, menuRef.current)) return;
      close();
    };
    const onPointerUp = (event: PointerEvent) => {
      const insideMenu = isInside(event.target, menuRef.current);
      pointerRef.current = false;
      if (!insideMenu) scheduleRead();
    };
    const onSelectionChange = () => {
      // Mid-drag selection changes are noise; pointerup decides.
      if (pointerRef.current) return;
      scheduleRead();
    };
    const onKeyDown = (event: KeyboardEvent) => {
      // Dismissing must stick: no keyup handler re-reads the live selection.
      if (event.key === "Escape") close();
    };
    const onBlur = () => {
      // Leaving the window must not leave a menu pinned to a dead selection.
      if (!document.hasFocus()) close();
    };

    document.addEventListener("pointerdown", onPointerDown, true);
    document.addEventListener("pointerup", onPointerUp, true);
    document.addEventListener("selectionchange", onSelectionChange);
    document.addEventListener("keydown", onKeyDown);
    document.addEventListener("compositionend", onSelectionChange);
    window.addEventListener("blur", onBlur);

    return () => {
      document.removeEventListener("pointerdown", onPointerDown, true);
      document.removeEventListener("pointerup", onPointerUp, true);
      document.removeEventListener("selectionchange", onSelectionChange);
      document.removeEventListener("keydown", onKeyDown);
      document.removeEventListener("compositionend", onSelectionChange);
      window.removeEventListener("blur", onBlur);
      if (readFrameRef.current) window.cancelAnimationFrame(readFrameRef.current);
      readFrameRef.current = 0;
      readPendingRef.current = false;
    };
  }, [close, containerRef, menuRef, scheduleRead]);

  // Keep an open menu glued to its sentence.
  useEffect(() => {
    if (!selection) return undefined;
    const container = containerRef.current;
    if (!container) return undefined;

    container.addEventListener("scroll", schedulePlace, { passive: true, capture: true });
    window.addEventListener("resize", schedulePlace);
    window.visualViewport?.addEventListener("resize", schedulePlace);
    // Streaming and collapse toggles replace HTML without scrolling the list.
    // The menu lives in the same subtree; its own label changes are not movement.
    const observer = new MutationObserver((records) => {
      if (records.every((record) => isInside(record.target, menuRef.current))) return;
      schedulePlace();
    });
    observer.observe(container, { childList: true, characterData: true, subtree: true });

    return () => {
      container.removeEventListener("scroll", schedulePlace, true);
      window.removeEventListener("resize", schedulePlace);
      window.visualViewport?.removeEventListener("resize", schedulePlace);
      observer.disconnect();
      if (placeFrameRef.current) {
        window.cancelAnimationFrame(placeFrameRef.current);
        placeFrameRef.current = 0;
      }
      placePendingRef.current = false;
    };
  }, [containerRef, menuRef, schedulePlace, selection]);

  // Place once the menu exists; before this runs it stays hidden, unpositioned.
  useLayoutEffect(() => {
    if (!selection) return;
    place();
  }, [place, selection]);

  const menu = useMemo<MessageSelectionMenuState | null>(() => (selection ? { selection } : null), [selection]);

  return { menu, close };
}

function sameSelection(current: MessageSelection | null, next: MessageSelection): boolean {
  return (
    current !== null &&
    current.text === next.text &&
    current.messageID === next.messageID &&
    current.author === next.author &&
    current.time === next.time
  );
}

function containerBox(container: HTMLElement): SelectionMenuAnchor["container"] {
  const rect = container.getBoundingClientRect();
  return {
    top: rect.top,
    left: rect.left,
    // Client metrics exclude the scrollbar, which is what the visible band is.
    width: container.clientWidth || rect.width,
    height: container.clientHeight || rect.height,
    scrollTop: container.scrollTop,
    scrollLeft: container.scrollLeft,
  };
}

function isInside(target: EventTarget | null, element: HTMLElement | null): boolean {
  return Boolean(element && target instanceof Node && element.contains(target));
}
