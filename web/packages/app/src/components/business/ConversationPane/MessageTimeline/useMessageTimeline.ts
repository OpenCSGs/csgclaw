import { useCallback, useEffect, useRef, useState, type RefObject } from "react";
import { MESSAGE_LIST_NAVIGATE_EVENT } from "@/shared/constants/workspace";
import { nearestMessageIndex, type MessageTimelineItem } from "./timelineUtils";

type MeasuredMessage = { index: number; node: HTMLElement; top: number };

export function useMessageTimeline(
  items: readonly MessageTimelineItem[],
  scrollRef: RefObject<HTMLElement | null>,
  locate?: (id: string, signal: AbortSignal) => Promise<void>,
) {
  const [readingIndex, setReadingIndex] = useState(0);
  const measuredRef = useRef<MeasuredMessage[]>([]);
  const pending = useRef<{ id: string; controller: AbortController; loading: boolean } | null>(null);
  const cancelPending = useCallback(() => {
    pending.current?.controller.abort();
    pending.current = null;
  }, []);
  useEffect(() => cancelPending, [cancelPending]);
  const positionsRef = useRef<number[]>([]);
  const navigationRef = useRef<{ index: number; scrollTop: number } | null>(null);

  const scrollToMessage = useCallback(
    (message: MeasuredMessage) => {
      const index = message.index;
      const scroll = scrollRef.current;
      if (!scroll) return;
      const top = Math.max(0, Math.min(message.top - 32, scroll.scrollHeight - scroll.clientHeight));
      if (navigationRef.current?.index === index && Math.abs(scroll.scrollTop - top) < 1) return;
      scroll.dispatchEvent(new Event(MESSAGE_LIST_NAVIGATE_EVENT));
      scroll.scrollTo({ top: Math.max(0, message.top - 32), behavior: "auto" });
      navigationRef.current = { index, scrollTop: scroll.scrollTop };
      setReadingIndex(index);
      if (!window.matchMedia("(prefers-reduced-motion: reduce)").matches) {
        const bubble = message.node.querySelector<HTMLElement>(".message-bubble") || message.node;
        bubble.animate?.(
          [
            { outline: "2px solid transparent", outlineOffset: "4px" },
            { outline: "2px solid var(--primary)", outlineOffset: "4px", offset: 0.2 },
            { outline: "2px solid transparent", outlineOffset: "4px" },
          ],
          { duration: 1100, easing: "ease-out" },
        );
      }
    },
    [scrollRef],
  );

  useEffect(() => {
    const scroll = scrollRef.current;
    if (!scroll || items.length < 2) return;
    let measureFrame = 0;
    let scrollFrame = 0;
    const applyScroll = () => {
      scrollFrame = 0;
      const positions = positionsRef.current;
      const slot = nearestMessageIndex(positions, scroll.scrollTop + 36);
      let index = measuredRef.current[slot]?.index ?? items.length - 1;
      if (positions[slot] > scroll.scrollTop + 36)
        index = slot > 0 ? measuredRef.current[slot - 1].index : Math.max(0, index - 1);
      if (scroll.scrollTop + scroll.clientHeight >= scroll.scrollHeight - 2) index = items.length - 1;
      if (navigationRef.current && Math.abs(scroll.scrollTop - navigationRef.current.scrollTop) < 1) {
        index = Math.min(items.length - 1, navigationRef.current.index);
      } else {
        navigationRef.current = null;
      }
      setReadingIndex(Math.max(0, index));
    };
    const indices = new Map(items.map((item, index) => [item.id, index]));
    const measure = () => {
      measureFrame = 0;
      const origin = scroll.getBoundingClientRect().top + scroll.clientTop - scroll.scrollTop;
      measuredRef.current = Array.from(scroll.querySelectorAll<HTMLElement>("[data-message-id]")).flatMap((node) => {
        const index = indices.get(node.dataset.messageId ?? "");
        return index !== undefined ? [{ index, node, top: node.getBoundingClientRect().top - origin }] : [];
      });
      positionsRef.current = measuredRef.current.map((message) => message.top);
      const target =
        pending.current && measuredRef.current.find((m) => m.node.dataset.messageId === pending.current?.id);
      if (target) {
        pending.current = null;
        scrollToMessage(target);
      }
      applyScroll();
    };
    const scheduleMeasure = () => {
      if (!measureFrame) measureFrame = requestAnimationFrame(measure);
    };
    const onScroll = () => {
      if (!scrollFrame) scrollFrame = requestAnimationFrame(applyScroll);
    };
    const resize = new ResizeObserver(scheduleMeasure);
    const observeContent = () => {
      resize.disconnect();
      resize.observe(scroll);
      Array.from(scroll.children).forEach((child) => resize.observe(child));
      scheduleMeasure();
    };
    const mutation = new MutationObserver(observeContent);
    mutation.observe(scroll, { childList: true });
    observeContent();
    scroll.addEventListener("wheel", cancelPending, { passive: true });
    scroll.addEventListener("pointerdown", cancelPending);
    scroll.addEventListener("touchstart", cancelPending, { passive: true });
    scroll.addEventListener("scroll", onScroll, { passive: true });
    return () => {
      resize.disconnect();
      mutation.disconnect();
      scroll.removeEventListener("scroll", onScroll);
      scroll.removeEventListener("wheel", cancelPending);
      scroll.removeEventListener("pointerdown", cancelPending);
      scroll.removeEventListener("touchstart", cancelPending);
      cancelAnimationFrame(measureFrame);
      cancelAnimationFrame(scrollFrame);
    };
  }, [items, scrollRef, scrollToMessage, cancelPending]);

  const navigate = useCallback(
    (index: number) => {
      const id = items[index]?.id;
      if (!id || (pending.current?.id === id && pending.current.loading)) return;
      cancelPending();
      const message = measuredRef.current.find((m) => m.node.dataset.messageId === id);
      if (message && scrollRef.current?.contains(message.node)) {
        scrollToMessage(message);
      } else if (locate) {
        const controller = new AbortController();
        const request = { id, controller, loading: true };
        pending.current = request;
        // The transcript may commit after this promise resolves. Its measurement
        // applies the jump once the requested element has actually mounted.
        void locate(id, controller.signal).then(
          () => {
            request.loading = false;
          },
          () => {
            if (pending.current === request) cancelPending();
          },
        );
      }
    },
    [items, locate, cancelPending, scrollRef, scrollToMessage],
  );

  const jumpToLatest = useCallback(() => {
    const scroll = scrollRef.current;
    if (!scroll) return;
    cancelPending();
    scroll.dispatchEvent(new CustomEvent(MESSAGE_LIST_NAVIGATE_EVENT, { detail: "follow" }));
    navigationRef.current = null;
    scroll.scrollTo({ top: scroll.scrollHeight, behavior: "auto" });
    setReadingIndex(items.length - 1);
  }, [items.length, scrollRef, cancelPending]);

  return { readingIndex, navigate, jumpToLatest };
}
