import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import type { RefObject } from "react";
import {
  messageRowSelector,
  selectionMenuLayout,
  selectionMessageBody,
  selectionRangeText,
  selectionVisibleInContainer,
  sourceSelection,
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
  /** Keep Markdown source out of the quote sent to the composer. */
  copyText?: string;
  /**
   * Identity of this selection, not of its text: re-selecting the same words in
   * another message or at another spot gets a new key. Consumers that hold
   * per-selection state (the copy confirmation and its timer) must key on this,
   * otherwise a stale timer closes the menu the user is looking at.
   */
  key: number;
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
  const [menuState, setMenuState] = useState<MessageSelectionMenuState | null>(null);
  const selectionKeyRef = useRef(0);
  const rangeRef = useRef<Range | null>(null);
  const readFrameRef = useRef(0);
  const placeFrameRef = useRef(0);
  const readPendingRef = useRef(false);
  const placePendingRef = useRef(false);
  const pointerRef = useRef(false);
  /** This press dismissed an open menu from outside the list, so it must stay closed. */
  const dismissRef = useRef(false);
  /**
   * The menu was closed while the Selection may still be alive (Escape, scroll
   * out, blur, copy confirmation). The browser keeps that Selection across a
   * click on blank space, so the next release must not read it back in; only a
   * new selection clears the flag.
   */
  const suppressReadRef = useRef(false);
  /** The Selection that was on screen when the menu closed; see `suppressReadRef`. */
  const closedRangeRef = useRef<Range | null>(null);

  const close = useCallback(() => {
    const live = window.getSelection();
    closedRangeRef.current = live && live.rangeCount > 0 ? live.getRangeAt(0).cloneRange() : null;
    rangeRef.current = null;
    suppressReadRef.current = true;
    // A read already queued for this frame would reopen the menu right after it
    // closed, so closing has to cancel the queue, not just drop the state.
    if (readFrameRef.current) window.cancelAnimationFrame(readFrameRef.current);
    readFrameRef.current = 0;
    readPendingRef.current = false;
    setMenuState(null);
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
    // Same words at a different spot are a different selection: the range bounds
    // decide the identity, not the text.
    const boundsUnchanged = sameRangeBounds(rangeRef.current, range);
    rangeRef.current = range.cloneRange();
    const next: MessageSelection = {
      text,
      messageID: row.dataset.messageId ?? "",
      author: row.dataset.messageAuthor ?? "",
      time: row.dataset.messageTime ?? "",
    };
    const copyText = sourceSelection(range);
    const key = selectionKeyRef.current + 1;
    selectionKeyRef.current = key;
    setMenuState((current) =>
      current && boundsUnchanged && current.copyText === copyText && sameSelection(current.selection, next)
        ? current
        : { selection: next, copyText, key },
    );
    // A re-read of an unchanged selection leaves the state alone, so the layout
    // effect will not fire: move the open menu here instead.
    place();
  }, [close, containerRef, place]);

  const scheduleRead = useCallback(() => {
    if (readPendingRef.current) return;
    readPendingRef.current = true;
    readFrameRef.current = window.requestAnimationFrame(readSelection);
  }, [readSelection]);

  /** No selection at all, or still the one that was on screen when the menu closed. */
  const sameAsClosedSelection = useCallback((): boolean => {
    const live = window.getSelection();
    const current = live && live.rangeCount > 0 ? live.getRangeAt(0) : null;
    if (!current) return true;
    return sameRangeBounds(closedRangeRef.current, current);
  }, []);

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
      // A press outside the list that dismisses an open menu is a dismissal:
      // the browser usually keeps the old Selection alive there, so reading it
      // again on release would reopen the menu the user just clicked away.
      // A press inside the list can start a new selection, so that one reads.
      dismissRef.current = rangeRef.current !== null && !isInside(event.target, containerRef.current);
      close();
    };
    const onPointerUp = (event: PointerEvent) => {
      const dismissed = dismissRef.current;
      dismissRef.current = false;
      pointerRef.current = false;
      if (isInside(event.target, menuRef.current)) return;
      // A menu closed earlier (Escape, scrolled out, blur, copy confirmation)
      // must not come back from the Selection the browser keeps alive under this
      // click: that is the same reading, not a new request for the menu. A
      // selection the user changed in the meantime is a new request.
      if (dismissed || (suppressReadRef.current && sameAsClosedSelection())) {
        suppressReadRef.current = false;
        closedRangeRef.current = null;
        return;
      }
      scheduleRead();
    };
    const onPointerCancel = () => {
      // A touch drag taken over by scrolling (or another gesture) ends with
      // pointercancel and no pointerup: release the press flags the same way a
      // release would, otherwise pointerRef stays true and every later
      // selectionchange is dropped. Do not read here — the interrupt changed
      // no selection, so scrolling must not pop the menu.
      dismissRef.current = false;
      pointerRef.current = false;
      // The half-finished selection the drag left behind is not a request for
      // the menu either; closing records it so the selectionchange the browser
      // emits after the interrupt reads as the same reading, not a new one.
      close();
    };
    const onSelectionChange = () => {
      // A live change usually means a new selection, so reading is allowed
      // again even if the menu was closed while the old one was on screen.
      // The exception is the selection we already declined to show a menu for:
      // a drag the browser cut short to scroll leaves it on screen, and popping
      // the menu over a scrolling list is worse than staying quiet.
      if (suppressReadRef.current && sameAsClosedSelection()) return;
      suppressReadRef.current = false;
      closedRangeRef.current = null;
      // Mid-drag selection changes are noise; pointerup decides.
      if (pointerRef.current) return;
      scheduleRead();
    };
    // Chromium can dispatch copy on the document body for a mouse selection.
    const onCopy = (event: ClipboardEvent) => {
      if (event.defaultPrevented || !event.clipboardData) return;
      const live = window.getSelection();
      if (!live?.rangeCount || live.isCollapsed) return;
      const range = live.getRangeAt(0);
      if (!container.contains(range.commonAncestorContainer)) return;
      const source = sourceSelection(range);
      if (source === undefined) return;
      event.clipboardData.setData("text/plain", source);
      event.preventDefault();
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
    document.addEventListener("pointercancel", onPointerCancel, true);
    document.addEventListener("selectionchange", onSelectionChange);
    document.addEventListener("copy", onCopy);
    document.addEventListener("keydown", onKeyDown);
    document.addEventListener("compositionend", onSelectionChange);
    window.addEventListener("blur", onBlur);

    return () => {
      document.removeEventListener("pointerdown", onPointerDown, true);
      document.removeEventListener("pointerup", onPointerUp, true);
      document.removeEventListener("pointercancel", onPointerCancel, true);
      document.removeEventListener("selectionchange", onSelectionChange);
      document.removeEventListener("copy", onCopy);
      document.removeEventListener("keydown", onKeyDown);
      document.removeEventListener("compositionend", onSelectionChange);
      window.removeEventListener("blur", onBlur);
      if (readFrameRef.current) window.cancelAnimationFrame(readFrameRef.current);
      readFrameRef.current = 0;
      readPendingRef.current = false;
    };
  }, [close, containerRef, menuRef, sameAsClosedSelection, scheduleRead]);

  // Keep an open menu glued to its sentence.
  useEffect(() => {
    if (!menuState) return undefined;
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
  }, [containerRef, menuRef, schedulePlace, menuState]);

  // Place once the menu exists; before this runs it stays hidden, unpositioned.
  useLayoutEffect(() => {
    if (!menuState) return;
    place();
  }, [place, menuState]);

  return { menu: menuState, close };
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

/** Identical bounds mean the same selection; same text elsewhere does not. */
function sameRangeBounds(current: Range | null, next: Range): boolean {
  return (
    current !== null &&
    current.startContainer === next.startContainer &&
    current.startOffset === next.startOffset &&
    current.endContainer === next.endContainer &&
    current.endOffset === next.endOffset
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
