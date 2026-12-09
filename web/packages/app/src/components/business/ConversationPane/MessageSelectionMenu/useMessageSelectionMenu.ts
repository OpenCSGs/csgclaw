import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { RefObject } from "react";
import {
  messageRowSelector,
  selectionMenuLayout,
  selectionMessageBody,
  selectionRangeText,
  selectionVisibleInContainer,
  type SelectionMenuAnchor,
  type SelectionRect,
} from "@/models/messageSelection";

export type MessageSelection = {
  /** Plain text of the selection, before any quote-specific truncation. */
  text: string;
  messageID: string;
};

export type MessageSelectionMenuState = {
  selection: MessageSelection;
};

/**
 * Owns the "quote / copy" menu that follows a text selection inside the message
 * list. It decides *whether* a selection is actionable and *where* the menu goes;
 * what the menu does is the caller's decision.
 *
 * Positioning is written straight to the menu element instead of going through
 * state: scrolling re-measures on every frame, and a state update there would
 * re-render the whole transcript. React only learns about opening, closing and
 * which text is selected.
 *
 * The menu is rendered inside the scrolling list, so offsets live in the list's
 * content coordinate space and the menu travels with the text rather than
 * hovering above the viewport.
 */
export function useMessageSelectionMenu(
  containerRef: RefObject<HTMLElement | null>,
  menuRef: RefObject<HTMLElement | null>,
): { menu: MessageSelectionMenuState | null; close: () => void } {
  const [selection, setSelection] = useState<MessageSelection | null>(null);
  const rangeRef = useRef<Range | null>(null);
  const anchorRef = useRef<SelectionRect | null>(null);
  const boxRef = useRef<SelectionMenuAnchor["container"] | null>(null);
  const sizeRef = useRef<{ width: number; height: number } | null>(null);
  const frameRef = useRef(0);
  const placeFrameRef = useRef(0);
  const readPendingRef = useRef(false);
  const placePendingRef = useRef(false);
  const pointerRef = useRef(false);

  const close = useCallback(() => {
    rangeRef.current = null;
    anchorRef.current = null;
    boxRef.current = null;
    sizeRef.current = null;
    setSelection(null);
  }, []);

  /** Write the measured geometry onto the menu. No React state involved. */
  const place = useCallback(() => {
    const menu = menuRef.current;
    const anchor = anchorRef.current;
    const box = boxRef.current;
    if (!menu) return;
    if (!anchor || !box) {
      menu.style.visibility = "hidden";
      return;
    }
    const size = sizeRef.current ?? { width: menu.offsetWidth, height: menu.offsetHeight };
    sizeRef.current = size;
    const layout = selectionMenuLayout({ anchor, container: box, menu: size });
    menu.style.transform = `translate(${layout.left}px, ${layout.top}px)`;
    menu.style.visibility = "visible";
  }, [menuRef]);

  /** Read the live selection and either open the menu or drop a stale one. */
  const readSelection = useCallback(() => {
    frameRef.current = 0;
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
    // The selection must sit inside exactly one rendered message body. A
    // selection spanning two messages has no single owner to quote from.
    const body = selectionMessageBody(range.commonAncestorContainer, container);
    const row = body?.closest<HTMLElement>(messageRowSelector) ?? null;
    const anchor = range.getBoundingClientRect();
    const text = body && row ? selectionRangeText(range) : "";
    if (!body || !row || !text || (!anchor.width && !anchor.height)) {
      close();
      return;
    }
    rangeRef.current = range.cloneRange();
    anchorRef.current = rectOf(anchor);
    boxRef.current = containerBox(container);
    sizeRef.current = null;
    const next = { text, messageID: row.dataset.messageId ?? "" };
    setSelection((current) =>
      current && current.text === next.text && current.messageID === next.messageID ? current : next,
    );
  }, [close, containerRef]);

  const scheduleRead = useCallback(() => {
    if (readPendingRef.current) return;
    readPendingRef.current = true;
    frameRef.current = window.requestAnimationFrame(readSelection);
  }, [readSelection]);

  /**
   * Move an open menu with its selection. Text is not re-read: scrolling cannot
   * change the selection, and re-walking the DOM every frame is wasted work.
   */
  const reposition = useCallback(() => {
    const container = containerRef.current;
    const range = rangeRef.current;
    if (!container || !range) return;
    if (!range.startContainer.isConnected) {
      // Streaming or a collapse toggle replaced the rendered HTML.
      close();
      return;
    }
    const anchor = range.getBoundingClientRect();
    if (!anchor.width && !anchor.height) {
      close();
      return;
    }
    const box = containerBox(container);
    if (!selectionVisibleInContainer(rectOf(anchor), box)) {
      close();
      return;
    }
    anchorRef.current = rectOf(anchor);
    boxRef.current = box;
    place();
  }, [close, containerRef, place]);

  /** Coalesce scroll/resize/mutation bursts into one measurement per frame. */
  const schedulePlace = useCallback(() => {
    if (placePendingRef.current) return;
    placePendingRef.current = true;
    placeFrameRef.current = window.requestAnimationFrame(() => {
      placeFrameRef.current = 0;
      placePendingRef.current = false;
      reposition();
    });
  }, [reposition]);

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
      // Dismissing must stick: no keyup handler re-reads the still-live selection.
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
      if (frameRef.current) {
        window.cancelAnimationFrame(frameRef.current);
        frameRef.current = 0;
      }
      readPendingRef.current = false;
    };
  }, [close, containerRef, menuRef, scheduleRead]);

  // Keep an open menu glued to its sentence; drop it once that sentence is gone.
  useEffect(() => {
    if (!selection) return undefined;
    const container = containerRef.current;
    if (!container) return undefined;

    container.addEventListener("scroll", schedulePlace, { passive: true, capture: true });
    window.addEventListener("resize", schedulePlace);
    window.visualViewport?.addEventListener("resize", schedulePlace);

    // Rendered HTML can be replaced (streaming, collapse toggle) without resizing
    // the list, so watch the subtree. The menu lives there too; its own label
    // changes are not movement and must be ignored.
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
    sizeRef.current = null;
    place();
  }, [place, selection]);

  // Menu content changes (copy confirmation, error) change its width.
  useEffect(() => {
    if (!selection || typeof ResizeObserver === "undefined") return undefined;
    const menu = menuRef.current;
    if (!menu) return undefined;
    const observer = new ResizeObserver(() => {
      sizeRef.current = null;
      place();
    });
    observer.observe(menu);
    return () => observer.disconnect();
  }, [menuRef, place, selection]);

  const menu = useMemo<MessageSelectionMenuState | null>(() => (selection ? { selection } : null), [selection]);

  return { menu, close };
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

function rectOf(rect: DOMRect): SelectionRect {
  return { top: rect.top, left: rect.left, width: rect.width, height: rect.height };
}

function isInside(target: EventTarget | null, element: HTMLElement | null): boolean {
  return Boolean(element && target instanceof Node && element.contains(target));
}
