import { useEffect, useRef, type PointerEvent, type MouseEvent } from "react";
import type { BrowserCommand } from "@/api/browser";

// Keep the coordinate system stable while streaming swaps the image source.
function geometry(image: HTMLImageElement) {
  const { left, top, width, height } = image.getBoundingClientRect();
  const { naturalWidth, naturalHeight } = image;
  if (!width || !height || !naturalWidth || !naturalHeight) return null;
  return (event: MouseEvent<HTMLImageElement>) => ({
    x: Math.max(0, Math.min(naturalWidth - 1, ((event.clientX - left) * naturalWidth) / width)),
    y: Math.max(0, Math.min(naturalHeight - 1, ((event.clientY - top) * naturalHeight) / height)),
  });
}

type Point = { x: number; y: number };
type Gesture = { id: number; position: (event: ImagePointer) => Point; last: Point; pending?: Point; moving: boolean };
type ImagePointer = PointerEvent<HTMLImageElement>;

export function useBrowserPointer(enabled: boolean, live: boolean, send: (value: BrowserCommand) => Promise<boolean>) {
  const gesture = useRef<Gesture | null>(null);
  const dispatch = useRef(send);
  dispatch.current = send;
  useEffect(() => {
    function cancel() {
      const current = gesture.current;
      gesture.current = null;
      if (current) void dispatch.current({ action: "pointer_up", ...current.last });
    }
    if (!enabled || !live) {
      gesture.current = null;
      return;
    }
    window.addEventListener("blur", cancel);
    return () => {
      window.removeEventListener("blur", cancel);
      gesture.current = null;
    };
  }, [enabled, live]);

  // Keep at most one move in flight. The final release always carries its
  // own coordinates, even when the pointer has left the image.
  async function move(current: Gesture) {
    current.moving = true;
    while (gesture.current === current && current.pending) {
      const point = current.pending;
      current.pending = undefined;
      if (!(await send({ action: "pointer_move", ...point }))) {
        if (gesture.current === current) gesture.current = null;
        break;
      }
    }
    current.moving = false;
  }
  function finish(event: ImagePointer) {
    const current = gesture.current;
    if (!current || current.id !== event.pointerId) return;
    gesture.current = null;
    const point = event.type === "pointerup" ? current.position(event) : null;
    void send({ action: "pointer_up", ...(point ?? current.last) });
  }
  return {
    gesture,
    handlers: {
      onPointerDown(event: ImagePointer) {
        if (!live || !enabled || event.button !== 0 || gesture.current) return;
        const position = geometry(event.currentTarget);
        if (!position) return;
        const point = position(event);
        event.preventDefault();
        event.currentTarget.focus();
        event.currentTarget.setPointerCapture(event.pointerId);
        const current = { id: event.pointerId, position, last: point, moving: false };
        gesture.current = current;
        void send({ action: "pointer_down", ...point }).then((ok) => {
          if (!ok && gesture.current === current) gesture.current = null;
        });
      },
      onPointerMove(event: ImagePointer) {
        const current = gesture.current;
        if (!current || current.id !== event.pointerId) return;
        current.pending = current.last = current.position(event);
        if (!current.moving) void move(current);
      },
      onPointerUp: finish,
      onPointerCancel: finish,
      onLostPointerCapture: finish,
      onClick(event: MouseEvent<HTMLImageElement>) {
        // Physical clicks already reached Chromium as down/up.
        if (!enabled || (live && event.detail > 0)) return;
        const point = geometry(event.currentTarget)?.(event);
        if (!point) return;
        event.currentTarget.focus();
        void send({ action: "pointer", ...point });
      },
    },
  };
}
